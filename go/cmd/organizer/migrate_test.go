package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/config"
	"organizer/internal/db"
)

// copyDir copies a data folder (only its files: databases closed).
func copyDir(t *testing.T, from, to string) {
	t.Helper()
	os.MkdirAll(to, 0o755)
	entries, _ := os.ReadDir(from)
	for _, e := range entries {
		if e.IsDir() {
			copyDir(t, filepath.Join(from, e.Name()), filepath.Join(to, e.Name()))
			continue
		}
		data, err := os.ReadFile(filepath.Join(from, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(to, e.Name()), data, 0o644)
	}
}

// dump is what the old data became: the rows the migrations touch.
func dump(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []struct{ file, sql string }{
		{"accounts.db", "SELECT id, username, kind, owner_id, workspace_id, last_workspace_id FROM users ORDER BY id"},
		{"accounts.db", "SELECT workspace_id, user_id, role FROM memberships ORDER BY workspace_id, user_id"},
		{"accounts.db", "SELECT id, user_id, workspace_id FROM api_tokens ORDER BY id"},
		{"accounts.db", "SELECT id, user_id, actor_id, workspace_id FROM notifications ORDER BY id"},
		{"ws-2.db", "SELECT id, username, bot, bot_owner FROM users ORDER BY id"},
		{"ws-2.db", "SELECT id, created_by, thread_id FROM entries ORDER BY id"},
		{"ws-2.db", "SELECT id, owner_id, subject, topic_id FROM mail_threads ORDER BY id"},
		{"ws-2.db", "SELECT id, owner_id, title FROM mail_topics ORDER BY id"},
		{"ws-2.db", "SELECT item_id, user_id, snapshot FROM item_history ORDER BY id"},
		{"organizer.db", "SELECT id, username, bot FROM users ORDER BY id"},
		{"accounts.db", "SELECT id, policy, paused FROM users WHERE kind = 'agent' ORDER BY id"},
		{"ws-2.db", "SELECT agent_id, owner_id, scope FROM agent_scope ORDER BY agent_id"},
	} {
		d := db.OpenSqlite(filepath.Join(dir, q.file))
		fmt.Fprintf(&b, "%s: %s\n", q.file, q.sql)
		for _, r := range d.All(q.sql) {
			data, _ := r.MarshalJSON()
			b.Write(data)
			b.WriteByte('\n')
		}
		d.Close()
	}
	return b.String()
}

// Data of older versions (accounts.db before bots belonged to one workspace, a workspace before mail threads and
// the inventory history): the Go and the Node server migrate it to the same result, and Go's own migrations (the
// bots become agents) give the same on Node's result as on the old data. Node's result is a fixture
// (testdata/node/migrated, recorded by running Node on the same old data while it was in the repository).
func TestOldDataMigratesAsInNode(t *testing.T) {
	old := filepath.Join(t.TempDir(), "old")
	t.Setenv("DATA_DIR", old)
	config.Load()
	db.EnsureDirs()
	t0 := "2026-01-01T00:00:00.000Z"

	acc := db.OpenSqlite("accounts.db")
	db.RunMigrations(acc, accounts.MIGRATIONS[:14]) // users.kind is there, the bots are still shared
	acc.Exec(`INSERT INTO users (id, username, name, pass, created_at, kind, owner_id) VALUES
		(1, 'fede', 'Fede', 'x', ?, 'person', NULL), (2, 'helper', 'Helper', '', ?, 'bot', 1)`, t0, t0)
	acc.Exec(`INSERT INTO workspaces (id, name, file, created_by, created_at) VALUES (1, 'Lab', 'organizer.db', 1, ?), (2, 'Home', 'ws-2.db', 1, ?)`, t0, t0)
	acc.Exec(`INSERT INTO memberships (workspace_id, user_id, role, created_at) VALUES (1, 1, 'admin', ?), (2, 1, 'admin', ?), (1, 2, 'member', ?), (2, 2, 'member', ?)`, t0, t0, t0, t0)
	acc.Exec(`INSERT INTO api_tokens (user_id, name, token_hash, hint, created_at, workspace_id) VALUES (2, 'lab', 'h1', 'abcd', ?, 1), (2, 'home', 'h2', 'efgh', ?, 2)`, t0, t0)
	acc.Exec(`INSERT INTO notifications (user_id, workspace_id, kind, title, actor_id, created_at) VALUES (2, 2, 'mention', 'hi', 1, ?), (1, 2, 'mention', 'from the bot', 2, ?)`, t0, t0)
	acc.Close()
	for _, f := range []string{"organizer.db", "ws-2.db"} {
		d := db.OpenSqlite(f)
		db.RunMigrations(d, db.MIGRATIONS[:18]) // before the mail threads (v19) and the history (v34)
		d.Exec(`INSERT INTO users (id, username, name, pass, is_admin, created_at) VALUES (1, 'fede', 'Fede', '', 1, ?), (2, 'helper', 'Helper', '', 0, ?)`, t0, t0)
		d.Exec(`INSERT INTO entries (kind, title, mail_subject, created_by, created_at, updated_at) VALUES ('mail', 'board', 'Re: Fwd: SCH-042 board', 2, ?, ?)`, t0, t0)
		d.Exec(`INSERT INTO items (id, code, name, created_by, created_at, updated_at) VALUES (1, 'SCH-042', 'Board', 2, ?, ?), (2, 'FW-7', 'Firmware', 1, ?, ?)`, t0, t0, t0, t0)
		d.Exec(`INSERT INTO item_links (parent_id, child_id) VALUES (1, 2)`)
		d.Exec(`INSERT INTO item_aliases (code, item_id, created_at) VALUES ('SCH-042B', 1, ?)`, t0)
		d.Exec(`INSERT INTO documents (item_id, kind, label, version, filename, created_at) VALUES (1, 'firmware', 'fw', '1.0', 'fw.bin', ?)`, t0)
		d.Close()
	}

	goCopy := filepath.Join(t.TempDir(), "go")
	copyDir(t, old, goCopy)
	// What Node made of this same old data (it migrated accounts.db and, at start-up, every workspace). So the old data
	// above stays as it is: there is no Node any more to migrate a different one.
	nodeCopy, _ := nodeData(t, "migrated")

	// Go opens both: Node's migrated data goes on with Go's own migrations (agents, approved devices), the old data does all of
	// them in Go. Both must end the same.
	for _, dir := range []string{nodeCopy, goCopy} {
		t.Setenv("DATA_DIR", dir)
		config.Load()
		accounts.Open()
		for _, w := range accounts.Acc.All("SELECT file FROM workspaces WHERE deleted_at IS NULL") {
			db.OpenDataDB(w.Str("file"))
		}
		db.CloseAll()
		accounts.Close()
	}

	a, b := dump(t, nodeCopy), dump(t, goCopy)
	if a != b {
		t.Errorf("the migrated data differs\nnode:\n%s\ngo:\n%s", a, b)
	}
	for _, f := range []string{"accounts.db", "organizer.db", "ws-2.db"} {
		if sa, sb := schema(t, filepath.Join(nodeCopy, f)), schema(t, filepath.Join(goCopy, f)); sa != sb {
			t.Errorf("%s: the schemas differ\nnode:\n%s\ngo:\n%s", f, sa, sb)
		}
	}
	for _, want := range []string{`"subject":"SCH-042 board"`, `"username":"helper","kind":"agent","owner_id":1,"workspace_id":2`, `\"aliases\":[\"SCH-042B\"]`,
		`{"agent_id":3,"owner_id":1,"scope":"own"}`} {
		if !strings.Contains(b, want) {
			t.Errorf("not migrated as expected (%s):\n%s", want, b)
		}
	}
}
