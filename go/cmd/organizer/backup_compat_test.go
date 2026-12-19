package main

// A workspace's backup made by the Node server (0.35) is restored by the Go server, which then makes its own. Node's
// backup is a fixture recorded while Node was in the repository (testdata/node/backup, see fixtures_test.go).

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/util"
)

func TestBackupsBetweenNodeAndGo(t *testing.T) {
	// ---------- Node: fede's workspace with the entry "calibrate the scale #SCH-042", downloaded ----------
	fixture, _ := nodeData(t, "backup")
	fromNode, err := os.ReadFile(filepath.Join(fixture, "backup.bin"))
	if err != nil {
		t.Fatal(err)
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
}
