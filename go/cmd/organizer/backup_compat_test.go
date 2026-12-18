package main

// A workspace's backup made by one server is restored by the other: Node → Go → Node. Needs node (skipped without
// it).

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/db"
	"organizer/internal/util"
)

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

func TestBackupsBetweenNodeAndGo(t *testing.T) {
	nodeOrSkip(t)

	// ---------- Node: a workspace with an entry, downloaded ----------
	var fromNode []byte
	{
		n := startNode(t, filepath.Join(t.TempDir(), "node-a"))
		_, _, cookie := n.call(t, "POST", "/api/setup", map[string]any{"username": "fede", "password": "test-password"}, nil)
		h := map[string]string{"Cookie": cookie}
		if st, _, _ := n.call(t, "POST", "/api/entries", map[string]any{"text": "calibrate the scale #SCH-042"}, h); st != 200 {
			n.stop()
			t.Fatalf("node entry: %d", st)
		}
		st, data := n.raw(t, "GET", "/api/admin/backup", nil, cookie)
		n.stop()
		if st != 200 {
			t.Fatalf("node backup: %d", st)
		}
		fromNode = data
	}

	// ---------- Go: restores it, adds an entry, downloads ----------
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	st, v := fede.Obj("POST", "/api/admin/restore", fromNode, map[string]string{"Content-Type": "application/octet-stream"})
	if st != 200 {
		t.Fatalf("go restore of node's backup: %d %v", st, v)
	}
	ws := accounts.Scope(accounts.WorkspaceByID(1))
	if ws.Get("SELECT 1 FROM entries WHERE title LIKE 'calibrate the scale%'") == nil {
		t.Fatal("node's entry is not in the go workspace")
	}
	if ws.Get("SELECT 1 FROM items WHERE code = 'SCH-042'") == nil {
		t.Fatal("node's item is not in the go workspace")
	}
	now := util.Now()
	ws.Exec("INSERT INTO entries (kind, title, created_at, updated_at) VALUES ('note', 'written by go', ?, ?)", now, now)
	// The restore's inserts into items marked them in item_dirty (triggers); the history's AfterWrite empties it at
	// the end of the request, as Node's flushHistory does, so the backup has no rows there (restoring one that has
	// fails on the triggers, in Node as in Go).
	if ws.Get("SELECT 1 FROM item_dirty") != nil {
		t.Fatal("item_dirty is not empty after the restore")
	}
	res := fede.Do("GET", "/api/admin/backup", nil)
	fromGo, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("go backup: %d %s", res.StatusCode, fromGo)
	}

	// ---------- Node: restores Go's ----------
	dir := filepath.Join(t.TempDir(), "node-b")
	n := startNode(t, dir)
	_, _, cookie := n.call(t, "POST", "/api/setup", map[string]any{"username": "anna", "password": "test-password"}, nil)
	st, data := n.raw(t, "POST", "/api/admin/restore", fromGo, cookie)
	var out map[string]any
	json.Unmarshal(data, &out)
	n.stop()
	// Go's schema ahead of Node's (Go's own migrations, the agents): Node refuses Go's backups as any of a newer
	// version, the way back to Node is the data folder of before (see go/README.md, Migrations).
	if v := version(t, filepath.Join(dir, "organizer.db")); v < db.SchemaVersion {
		if st != 400 || !strings.Contains(string(data), "newer version") {
			t.Fatalf("node restore of go's newer backup: %d %s", st, data)
		}
		return
	}
	if st != 200 || out["users"] != 1.0 {
		t.Fatalf("node restore of go's backup: %d %s", st, data)
	}
	d := db.OpenSqlite(filepath.Join(dir, "organizer.db"))
	defer d.Close()
	for _, title := range []string{"written by go", "calibrate the scale #SCH-042"} {
		if d.Get("SELECT 1 FROM entries WHERE title LIKE ?", title[:12]+"%") == nil {
			t.Errorf("%q is not in node's workspace", title)
		}
	}
}
