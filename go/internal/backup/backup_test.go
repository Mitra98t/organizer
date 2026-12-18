package backup

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/db"
	"organizer/internal/util"

	_ "organizer/internal/core"
)

func download(t *testing.T, c *apitest.Client) []byte {
	t.Helper()
	res := c.Do("GET", "/api/admin/backup", nil)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("backup: %d", res.StatusCode)
	}
	b, _ := io.ReadAll(res.Body)
	return b
}

func addNote(ws *db.WS, text string) int64 {
	now := util.Now()
	return ws.Exec("INSERT INTO entries (kind, title, created_at, updated_at) VALUES ('note', ?, ?, ?)", text, now, now).LastInsertID
}

func hasNote(ws *db.WS, id int64) bool {
	return ws.Get("SELECT 1 FROM entries WHERE id = ?", id) != nil
}

func TestRestore(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	anna := s.Register(inv["code"].(string), "anna", "anna-password")
	ws := accounts.Scope(accounts.WorkspaceByID(1))

	keep := addNote(ws, "in the backup")
	file := download(t, fede)
	if string(file[:16]) != "SQLite format 3\x00" {
		t.Fatal("not an SQLite file")
	}
	lost := addNote(ws, "after the backup")

	for _, c := range []struct {
		who    *apitest.Client
		body   []byte
		status int
		msg    string
	}{
		{fede, []byte("not a database at all, really"), 400, "The file is not an SQLite database"},
		{fede, []byte{}, 400, "Empty file"},
		{anna, file, 403, "Workspace admins only"},
	} {
		st, v := c.who.Obj("POST", "/api/admin/restore", c.body, map[string]string{"Content-Type": "application/octet-stream"})
		if st != c.status || v["error"] != c.msg {
			t.Errorf("%d %v, want %d %s", st, v, c.status, c.msg)
		}
	}

	st, v := fede.Obj("POST", "/api/admin/restore", file, map[string]string{"Content-Type": "application/octet-stream"})
	if st != 200 || len(v) != 3 || v["users"] != 2.0 || v["missing"] != 0.0 ||
		!regexp.MustCompile(`^pre-restore-ws1-\d{4}-\d{2}-\d{2}-\d{2}-\d{2}-\d{2}\.db$`).MatchString(util.JSString(v["safetyCopy"])) {
		t.Fatalf("restore: %d %v", st, v)
	}
	if !hasNote(ws, keep) || hasNote(ws, lost) {
		t.Error("the entries are not the backup's")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, util.JSString(v["safetyCopy"]))); err != nil {
		t.Error("no safety copy")
	}
	// The members stay members (the mirror rows come from the accounts), the sessions stay.
	if n := ws.Get("SELECT COUNT(*) AS n FROM users WHERE member = 1").Int("n"); n != 2 {
		t.Errorf("%d members in the workspace's users", n)
	}
	if st, _ := anna.Obj("GET", "/api/me", nil); st != 200 {
		t.Errorf("anna signed out: %d", st)
	}
	// Nothing left in uploads/.
	if left, _ := os.ReadDir(filepath.Join(s.Dir, "uploads")); len(left) != 0 {
		t.Errorf("%d files left in uploads", len(left))
	}
	// Only the 3 most recent safety copies.
	for range 3 {
		fede.Obj("POST", "/api/admin/restore", file, map[string]string{"Content-Type": "application/octet-stream"})
	}
	all, _ := filepath.Glob(filepath.Join(s.Dir, "pre-restore-ws1-*.db"))
	if len(all) > 3 {
		t.Errorf("%d safety copies", len(all))
	}
}

// A backup made by an older version: brought to the latest schema, then restored.
func TestRestoreOldAndNewer(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	dir := t.TempDir()

	old := filepath.Join(dir, "old.db")
	d := db.OpenSqlite(old)
	db.RunMigrations(d, db.MIGRATIONS[:20])
	now := util.Now()
	d.Exec("INSERT INTO entries (kind, title, created_at, updated_at) VALUES ('note', 'from version 20', ?, ?)", now, now)
	d.Close()
	data, _ := os.ReadFile(old)
	st, v := fede.Obj("POST", "/api/admin/restore", data, map[string]string{"Content-Type": "application/octet-stream"})
	if st != 200 {
		t.Fatalf("old backup: %d %v", st, v)
	}
	ws := accounts.Scope(accounts.WorkspaceByID(1))
	if ws.Get("SELECT 1 FROM entries WHERE title = 'from version 20'") == nil {
		t.Error("the old backup's entry is not there")
	}
	if db.UserVersion(ws) != db.SchemaVersion {
		t.Error("the workspace is not at the latest schema")
	}

	newer := filepath.Join(dir, "newer.db")
	d = db.OpenSqlite(newer)
	db.Migrate(d)
	d.Exec("PRAGMA user_version = 999")
	d.Close()
	data, _ = os.ReadFile(newer)
	st, v = fede.Obj("POST", "/api/admin/restore", data, map[string]string{"Content-Type": "application/octet-stream"})
	if st != 400 || v["error"] != "The backup comes from a newer version of the app: update the app first" {
		t.Errorf("newer: %d %v", st, v)
	}

	other := filepath.Join(dir, "other.db")
	d = db.OpenSqlite(other)
	d.Exec("CREATE TABLE things (x)")
	d.Exec("PRAGMA user_version = 3")
	d.Close()
	data, _ = os.ReadFile(other)
	st, v = fede.Obj("POST", "/api/admin/restore", data, map[string]string{"Content-Type": "application/octet-stream"})
	if st != 400 || v["error"] != "The file is not an Organizer backup" {
		t.Errorf("not organizer: %d %v", st, v)
	}
}

func TestSnapshot(t *testing.T) {
	s := apitest.Start(t)
	s.Setup("fede", "test-password")
	addNote(accounts.Scope(accounts.WorkspaceByID(1)), "in the snapshot")
	os.WriteFile(filepath.Join(s.Dir, "vapid.json"), []byte(`{"publicKey":"x"}`), 0o600)
	out := filepath.Join(t.TempDir(), "snap")
	if err := Snapshot(s.Dir, out); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	entries, _ := os.ReadDir(out)
	for _, e := range entries {
		names = append(names, e.Name())
		if strings.Contains(e.Name(), ".db-") {
			t.Errorf("%s copied", e.Name())
		}
	}
	if !strings.Contains(strings.Join(names, " "), "accounts.db") {
		t.Errorf("snapshot: %v", names)
	}
	if fi, err := os.Lstat(filepath.Join(out, "vapid.json")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("vapid.json is not linked")
	}
	d := db.OpenSqlite(filepath.Join(out, accounts.WorkspaceByID(1).Str("file")))
	defer d.Close()
	if d.Get("SELECT 1 FROM entries WHERE title = 'in the snapshot'") == nil {
		t.Error("the entry is not in the copy")
	}
}
