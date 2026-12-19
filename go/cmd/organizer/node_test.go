package main

// The Node server, only to record what it makes (NODE_GOLDEN=1, see internal/golden): data folders it wrote
// (testdata/node/<name>/: its databases, uploads and the scenario's notes in meta.json) and its answers. The tests
// read those files: they run without Node, and keep checking that Go opens and migrates what Node made, after
// server/ is gone. When Node is deleted, the recording side goes with it: nodeServer and the record functions given
// to nodeData (nodeData itself then only copies the fixture).

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/golden"
)

type nodeServer struct {
	url string
	cmd *exec.Cmd
}

// startNode runs server/index.js on dir (recording only: it fails without node).
func startNode(t *testing.T, dir string) *nodeServer {
	t.Helper()
	node := golden.Node(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	cmd := exec.Command(node, "--disable-warning=ExperimentalWarning", "server/index.js")
	cmd.Dir = config.AppRoot
	cmd.Env = append(os.Environ(), "DATA_DIR="+dir, fmt.Sprintf("PORT=%d", port), "HOST=127.0.0.1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	n := &nodeServer{url: fmt.Sprintf("http://127.0.0.1:%d", port), cmd: cmd}
	for i := 0; i < 100; i++ {
		if res, err := http.Get(n.url + "/healthz"); err == nil {
			res.Body.Close()
			return n
		}
		time.Sleep(50 * time.Millisecond)
	}
	cmd.Process.Kill()
	t.Fatalf("node server did not start: %s", out.String())
	return nil
}

// stop ends it with SIGTERM, as a deploy does: Node closes its databases (the WAL folds into the files).
func (n *nodeServer) stop() {
	n.cmd.Process.Signal(syscall.SIGTERM)
	n.cmd.Wait()
}

// call is a request to the Node server: status, decoded answer, and the session cookie when it sets one.
func (n *nodeServer) call(t *testing.T, method, path string, body any, headers map[string]string) (int, map[string]any, string) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, n.url+path, rd)
	req.Header.Set("X-Requested-With", "organizer")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	var m map[string]any
	json.Unmarshal(data, &m)
	cookie := ""
	for _, c := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "sid=") {
			cookie = strings.SplitN(c, ";", 2)[0]
		}
	}
	return res.StatusCode, m, cookie
}

// raw is a request to the Node server with a raw body: status and the answer's bytes.
func (n *nodeServer) raw(t *testing.T, method, path string, body []byte, cookie string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, n.url+path, bytes.NewReader(body))
	req.Header.Set("X-Requested-With", "organizer")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Cookie", cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, data
}

// nodeData is a copy (in a temporary folder, the test may change it) of testdata/node/<name>/ and the notes the
// recording kept (meta.json: tokens, cookies, ids). With NODE_GOLDEN=1, record runs first on an empty folder (it
// starts Node there, or writes what Node answered) and the folder is saved again: the databases compacted
// (VACUUM INTO: no WAL, no free pages) and, with the other binary files (.bin), gzipped (a workspace's file is
// 400 KB of mostly empty pages, 9 KB gzipped); Node's VAPID keys left out (Go makes its own).
func nodeData(t *testing.T, name string, record func(dir string) map[string]any) (string, map[string]any) {
	t.Helper()
	fixture := filepath.Join("testdata", "node", name)
	if golden.Update() {
		dir := filepath.Join(t.TempDir(), "record")
		os.MkdirAll(dir, 0o755)
		meta := record(dir)
		os.RemoveAll(fixture)
		saveFixture(t, dir, fixture)
		golden.WriteJSON(t, filepath.Join(fixture, "meta.json"), meta)
	}
	if _, err := os.Stat(fixture); err != nil {
		t.Fatalf("%v (record it with NODE_GOLDEN=1 while Node is in the repository)", err)
	}
	dir := filepath.Join(t.TempDir(), name)
	loadFixture(t, fixture, dir)
	var meta map[string]any
	golden.ReadJSON(t, filepath.Join(dir, "meta.json"), &meta)
	os.Remove(filepath.Join(dir, "meta.json"))
	return dir, meta
}

func saveFixture(t *testing.T, from, to string) {
	t.Helper()
	os.MkdirAll(to, 0o755)
	entries, _ := os.ReadDir(from)
	for _, e := range entries {
		src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
		switch {
		case e.IsDir():
			saveFixture(t, src, dst)
		case e.Name() == "vapid.json", strings.HasSuffix(e.Name(), "-wal"), strings.HasSuffix(e.Name(), "-shm"):
		case strings.HasSuffix(e.Name(), ".db"):
			tmp := filepath.Join(t.TempDir(), e.Name())
			d := db.OpenSqlite(src)
			d.Exec("VACUUM INTO ?", tmp)
			d.Close()
			data, err := os.ReadFile(tmp)
			if err != nil {
				t.Fatal(err)
			}
			golden.Write(t, dst+".gz", gz(t, data))
		default:
			data, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(e.Name(), ".bin") {
				dst, data = dst+".gz", gz(t, data)
			}
			golden.Write(t, dst, data)
		}
	}
}

func gz(t *testing.T, data []byte) []byte {
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// loadFixture copies a fixture into a data folder, the .gz files unpacked.
func loadFixture(t *testing.T, from, to string) {
	t.Helper()
	os.MkdirAll(to, 0o755)
	entries, _ := os.ReadDir(from)
	for _, e := range entries {
		src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
		if e.IsDir() {
			loadFixture(t, src, dst)
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(dst, ".gz") {
			r, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("%s: %v", src, err)
			}
			if data, err = io.ReadAll(r); err != nil {
				t.Fatalf("%s: %v", src, err)
			}
			dst = strings.TrimSuffix(dst, ".gz")
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
