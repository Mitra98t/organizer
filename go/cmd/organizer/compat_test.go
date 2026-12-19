package main

// The data folder of the Node server (0.35) in the Go server: Go opens what Node made (schema, migrations version,
// password hashes, sessions, API tokens, uploads), and makes the same schema. Node's data folder is a fixture recorded
// from it while it was in the repository (testdata/node/shared, see fixtures_test.go).

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/db"
	"organizer/internal/golden"
	"organizer/internal/vis"
)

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

// nodeUpload is the file Node's scenario uploads.
const nodeUpload = "bench notes: the 12 V rail is fine"

func TestNodeAndGoShareTheDataFolder(t *testing.T) {
	// ---------- the data Node made ----------
	// fede (test-password) set it up and made the workspace Lab, a session (meta.cookie) and an API token
	// (meta.token); the item SCH-042 in the first workspace; through the token, in Lab, the item PSU-12V with the
	// document notes.txt (nodeUpload, meta.doc) in uploads/.
	nodeDir, meta := nodeData(t, "shared")
	nodeCookie, nodeToken := meta["cookie"].(string), meta["token"].(string)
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
		// Node's upload, in the other workspace.
		res := tok.Do("GET", fmt.Sprintf("/api/docs/%v/file", meta["doc"]), nil, map[string]string{"X-Workspace": "2"})
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || string(data) != nodeUpload {
			t.Errorf("Node's upload in Go: %d %q", res.StatusCode, data)
		}
	})

	// ---------- Go makes the data ----------
	// In the parent test's folder: a subtest's own temporary folder goes away when the subtest ends.
	goDir := filepath.Join(t.TempDir(), "go-data")
	t.Run("Go makes data", func(t *testing.T) {
		s := apitest.Open(t, goDir)
		anna := s.Setup("anna", "first-password")
		anna.JSON("POST", "/api/workspaces", map[string]any{"name": "Home"})
		anna.JSON("POST", "/api/workspaces/1/switch", nil)
		if st, _ := anna.JSON("PATCH", "/api/me", map[string]any{"current": "first-password", "password": "test-password"}); st != 200 {
			t.Fatalf("password change: %d", st)
		}
		anna.Obj("POST", "/api/tokens", map[string]any{"name": "cli"})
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

// The visibility conditions are Node's, character by character (testdata/node/vis.json, recorded from the Node
// server's api.js and folderstate.js). A change of the visibility rules changes the file too, by hand (go/README.md,
// "Node's answers, recorded").
func TestVisibilitySQLIsNodes(t *testing.T) {
	file := filepath.Join("testdata", "node", "vis.json")
	var want map[string]string
	golden.ReadJSON(t, file, &want)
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
