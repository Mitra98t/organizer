package main

// The Node and the Go server on the same data folder: each opens what the other made (schema, migrations version,
// password hashes, sessions, API tokens), and both make the same schema. Needs node (skipped without it).

import (
	"bytes"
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

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/vis"
)

type nodeServer struct {
	url string
	cmd *exec.Cmd
}

func nodeOrSkip(t *testing.T) string {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	return node
}

// startNode runs server/index.js on dir.
func startNode(t *testing.T, dir string) *nodeServer {
	t.Helper()
	node := nodeOrSkip(t)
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

// schema lists what a database's schema is made of, to compare two of them.
func schema(t *testing.T, file string) string {
	t.Helper()
	d := db.OpenSqlite(file)
	defer d.Close()
	var b strings.Builder
	fmt.Fprintf(&b, "user_version %d\n", db.UserVersion(d))
	for _, r := range d.All("SELECT type, name, tbl_name, sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name") {
		fmt.Fprintf(&b, "%s %s %s\n%s\n", r.Str("type"), r.Str("name"), r.Str("tbl_name"), r.Str("sql"))
	}
	return b.String()
}

func version(t *testing.T, file string) int {
	d := db.OpenSqlite(file)
	defer d.Close()
	return db.UserVersion(d)
}

func TestNodeAndGoShareTheDataFolder(t *testing.T) {
	nodeOrSkip(t)
	nodeDir := filepath.Join(t.TempDir(), "node-data")

	// ---------- Node makes the data ----------
	var nodeCookie, nodeToken string
	{
		n := startNode(t, nodeDir)
		st, _, cookie := n.call(t, "POST", "/api/setup", map[string]any{"username": "fede", "password": "test-password"}, nil)
		if st != 200 || cookie == "" {
			n.stop()
			t.Fatalf("node setup: %d", st)
		}
		nodeCookie = cookie
		auth := map[string]string{"Cookie": cookie}
		n.call(t, "POST", "/api/workspaces", map[string]any{"name": "Lab"}, auth)
		n.call(t, "POST", "/api/workspaces/1/switch", nil, auth)
		_, tok, _ := n.call(t, "POST", "/api/tokens", map[string]any{"name": "cli"}, auth)
		nodeToken, _ = tok["token"].(string)
		if st, _, _ := n.call(t, "POST", "/api/items", map[string]any{"code": "SCH-042", "name": "Board"}, auth); st != 200 {
			t.Errorf("node item: %d", st)
		}
		n.stop()
	}
	accVersion, wsVersion := version(t, filepath.Join(nodeDir, "accounts.db")), version(t, filepath.Join(nodeDir, "ws-2.db"))
	// Node's migrations are the first of Go's: Go adds its own after them (agents, approved devices), Node runs nothing beyond its list.
	if accVersion > len(accounts.MIGRATIONS) || wsVersion > db.SchemaVersion {
		t.Fatalf("Node's versions %d/%d, Go's %d/%d: Node has migrations Go has not", accVersion, wsVersion, len(accounts.MIGRATIONS), db.SchemaVersion)
	}

	// ---------- Go opens it ----------
	t.Run("Go opens Node's data", func(t *testing.T) {
		srv := apitest.Open(t, nodeDir)
		if _, st := srv.Login("fede", "test-password"); st != 200 {
			t.Fatalf("Node's password in Go: %d", st)
		}
		// Node's session cookie and API token.
		viaCookie := srv.Anon()
		viaCookie.Cookie = nodeCookie
		_, me := viaCookie.Obj("GET", "/api/me", nil)
		if apitest.Path(me, "user", "username") != "fede" {
			t.Errorf("Node's session in Go: %v", me)
		}
		tok := srv.WithToken(nodeToken)
		tok.Headers["X-Workspace"] = "1"
		st, sync := tok.Obj("GET", "/api/sync", nil)
		if st != 200 || len(apitest.Path(sync, "workspaces").([]any)) != 2 {
			t.Errorf("Node's token in Go: %d %v", st, apitest.Path(sync, "workspaces"))
		}
		// Only Go's own migrations ran.
		if v := db.UserVersion(accounts.Acc); v != len(accounts.MIGRATIONS) {
			t.Errorf("accounts.db version %d → %d", accVersion, v)
		}
		// Every workspace opened once (migrated to Go's latest), for the comparison of the schemas below.
		for _, w := range accounts.Acc.All("SELECT file FROM workspaces WHERE deleted_at IS NULL") {
			db.OpenDataDB(w.Str("file"))
		}
		// An instance in use: approved devices stay off until its owner turns them on.
		if v := accounts.Acc.Get("SELECT value FROM instance_settings WHERE key = 'devices'").Str("value"); v != "off" {
			t.Errorf("devices on Node's data: %q", v)
		}
		if n := db.OpenDataDB("organizer.db").Get("SELECT COUNT(*) AS n FROM item_history").Int("n"); n != 1 {
			t.Errorf("history of Node's item: %d", n)
		}
	})

	// ---------- Go makes the data, Node opens it ----------
	// In the parent test's folder: a subtest's own temporary folder goes away when the subtest ends.
	goDir := filepath.Join(t.TempDir(), "go-data")
	var goCookie, goToken string
	t.Run("Go makes data", func(t *testing.T) {
		s := apitest.Open(t, goDir)
		anna := s.Setup("anna", "first-password")
		anna.JSON("POST", "/api/workspaces", map[string]any{"name": "Home"})
		anna.JSON("POST", "/api/workspaces/1/switch", nil)
		if st, _ := anna.JSON("PATCH", "/api/me", map[string]any{"current": "first-password", "password": "test-password"}); st != 200 {
			t.Fatalf("password change: %d", st)
		}
		_, tok := anna.Obj("POST", "/api/tokens", map[string]any{"name": "cli"})
		goToken, _ = tok["token"].(string)
		goCookie = anna.Cookie
	})
	t.Run("Node opens Go's data", func(t *testing.T) {
		n := startNode(t, goDir)
		defer n.stop()
		if st, _, _ := n.call(t, "POST", "/api/login", map[string]any{"username": "anna", "password": "test-password"}, nil); st != 200 {
			t.Errorf("Go's password in Node: %d", st)
		}
		if _, me, _ := n.call(t, "GET", "/api/me", nil, map[string]string{"Cookie": goCookie}); apitest.Path(me, "user", "username") != "anna" {
			t.Errorf("Go's session in Node: %v", me)
		}
		st, sync, _ := n.call(t, "GET", "/api/sync", nil, map[string]string{"Authorization": "Bearer " + goToken, "X-Workspace": "2"})
		if st != 200 || apitest.Path(sync, "workspace", "name") != "Home" {
			t.Errorf("Go's token in Node: %d %v", st, apitest.Path(sync, "workspace"))
		}
		if st, _, _ := n.call(t, "POST", "/api/items", map[string]any{"code": "SCH-042"}, map[string]string{"Authorization": "Bearer " + goToken, "X-Workspace": "2"}); st != 200 {
			t.Errorf("Node writes in Go's workspace: %d", st)
		}
	})

	// ---------- the same schema ----------
	t.Run("same schema", func(t *testing.T) {
		for _, f := range []string{"accounts.db", "organizer.db", "ws-2.db"} {
			a, b := schema(t, filepath.Join(nodeDir, f)), schema(t, filepath.Join(goDir, f))
			if a != b {
				t.Errorf("%s: the schemas differ\nnode:\n%s\ngo:\n%s", f, a, b)
			}
		}
	})
}

// The visibility conditions are Node's, character by character.
func TestVisibilitySQLIsNodes(t *testing.T) {
	node := nodeOrSkip(t)
	cmd := exec.Command(node, "--disable-warning=ExperimentalWarning", "--input-type=module", "-e", `
const api = await import('./server/api.js');
const { FVIS } = await import('./server/folderstate.js');
const { VIS_ANY, PVIS_ANY, CVIS_ANY, NVIS_ANY, VIS, TVIS_ANY, TRASH_ALONE } = api;
console.log(JSON.stringify({ VIS_ANY, PVIS_ANY, CVIS_ANY, NVIS_ANY, VIS, TVIS_ANY, TRASH_ALONE, FVIS }));
process.exit(0);`)
	cmd.Dir = config.AppRoot
	cmd.Env = append(os.Environ(), "DATA_DIR="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var want map[string]string
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// The agents' part (agent_scope) replaces Node's bots' part (bot_access): built with Node's instead, the rest
	// must be Node's character by character.
	nodeBots := func(area, owner, by string, sees func(who string) string, inProjects string) string {
		return "EXISTS (SELECT 1 FROM bot_access g WHERE g.bot_id = $uid AND g.area = " + area + `
  AND (` + owner + " = g.person_id OR (g.scope = 'sees' AND " + sees("g.person_id") + ")))"
	}
	visAny, pvisAny, cvisAny, nvisAny, tvisAny := vis.Conditions(nodeBots)
	got := map[string]string{"VIS_ANY": visAny, "PVIS_ANY": pvisAny, "CVIS_ANY": cvisAny, "NVIS_ANY": nvisAny,
		"VIS": "e.deleted_at IS NULL AND " + visAny, "TVIS_ANY": tvisAny, "TRASH_ALONE": vis.TRASH_ALONE, "FVIS": vis.FVIS}
	if vis.VIS != "e.deleted_at IS NULL AND "+vis.VIS_ANY {
		t.Error("VIS is not VIS_ANY outside the trash")
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s\n got %s\nwant %s", k, got[k], w)
		}
	}
}
