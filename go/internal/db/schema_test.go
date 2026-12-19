package db_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/db"
	"organizer/internal/db/dbtest"
)

// The schema of a new workspace's database, frozen in testdata/schema.txt: changing it takes a new migration
// (UPDATE_SCHEMA=1 go test writes the file again).
func TestSchema(t *testing.T) {
	d := db.OpenSqlite(filepath.Join(t.TempDir(), "ws.db"))
	defer d.Close()
	db.Migrate(d)
	dbtest.CheckSchema(t, d, "testdata/schema.txt")
}

// A new file gets the baseline, then the migrations; one at the baseline gets only the migrations; one older than the
// baseline is refused.
func TestRunMigrations(t *testing.T) {
	s := db.Schema{Name: "test", Version: 5, Baseline: "CREATE TABLE things (id INTEGER PRIMARY KEY);",
		Migrations: []db.Migration{{SQL: "ALTER TABLE things ADD COLUMN name TEXT;", Step: func(q db.Q) {
			q.Exec("INSERT INTO things (name) VALUES ('made by 6')")
		}}}}
	dir := t.TempDir()
	open := func(name string, version int) *db.DB {
		d := db.OpenSqlite(filepath.Join(dir, name))
		if version > 0 {
			d.Exec("CREATE TABLE things (id INTEGER PRIMARY KEY)")
			d.Exec(fmt.Sprintf("PRAGMA user_version = %d", version))
		}
		return d
	}

	fresh := open("fresh.db", 0)
	db.RunMigrations(fresh, &s)
	if db.UserVersion(fresh) != 6 || fresh.Get("SELECT name FROM things").Str("name") != "made by 6" {
		t.Errorf("fresh: version %d", db.UserVersion(fresh))
	}
	db.RunMigrations(fresh, &s) // nothing to do
	at := open("at.db", 5)
	db.RunMigrations(at, &s)
	if db.UserVersion(at) != 6 || at.Get("SELECT COUNT(*) AS n FROM things").Int("n") != 1 {
		t.Errorf("at the baseline: version %d", db.UserVersion(at))
	}

	old := open("old.db", 4)
	func() {
		defer func() {
			if e := recover(); e == nil || !strings.Contains(fmt.Sprint(e), "from before 1.0 (version 4): open it once with 0.36 first") {
				t.Errorf("old: %v", e)
			}
		}()
		db.RunMigrations(old, &s)
	}()
	if db.UserVersion(old) != 4 {
		t.Error("the old file changed")
	}
	for _, d := range []*db.DB{fresh, at, old} {
		d.Close()
	}
}

// v39 makes agent_task_runs again: the runs there stay, with their task; a run may then have none.
func TestRunsWithoutTask(t *testing.T) {
	d := db.OpenSqlite(filepath.Join(t.TempDir(), "ws.db"))
	defer d.Close()
	v38 := db.WorkspaceSchema
	v38.Migrations = v38.Migrations[:1]
	db.RunMigrations(d, &v38)
	d.Exec("INSERT INTO users (id, username, pass, created_at) VALUES (1, 'anna', '', '2026-01-01T00:00:00.000Z')")
	d.Exec("INSERT INTO agent_tasks (id, owner_id, title, created_at, updated_at) VALUES (7, 1, 'count', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')")
	d.Exec("INSERT INTO agent_task_runs (id, task_id, status, started_at, summary) VALUES (3, 7, 'ok', '2026-01-01T00:00:00.000Z', 'counted')")
	db.Migrate(d)
	if r := d.Get("SELECT task_id, summary, inbox FROM agent_task_runs WHERE id = 3"); r == nil || r.Int("task_id") != 7 || r.Str("summary") != "counted" || !r.IsNull("inbox") {
		t.Errorf("the run after v39: %v", r)
	}
	d.Exec("INSERT INTO agent_task_runs (task_id, status, reason, started_at) VALUES (NULL, 'running', 'messages', '2026-01-01T00:00:00.000Z')")
	d.Exec("DELETE FROM agent_tasks WHERE id = 7")
	if n := d.Get("SELECT COUNT(*) AS n FROM agent_task_runs").Int("n"); n != 1 {
		t.Errorf("runs: %d", n)
	}
}
