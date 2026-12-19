package main

import (
	"io"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
)

// A workspace's backup, with every module loaded: downloaded, restored over later changes, downloaded again.
func TestBackupRoundTrip(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	download := func() []byte {
		t.Helper()
		res := fede.Do("GET", "/api/admin/backup", nil)
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("backup: %d %s", res.StatusCode, data)
		}
		return data
	}
	if st, v := fede.Obj("POST", "/api/entries", map[string]any{"text": "calibrate the scale #SCH-042"}); st != 200 {
		t.Fatalf("entry: %d %v", st, v)
	}
	backup := download()
	fede.Obj("POST", "/api/entries", map[string]any{"text": "after the backup"})

	st, v := fede.Obj("POST", "/api/admin/restore", backup, map[string]string{"Content-Type": "application/octet-stream"})
	if st != 200 {
		t.Fatalf("restore: %d %v", st, v)
	}
	ws := accounts.Scope(accounts.WorkspaceByID(1))
	if ws.Get("SELECT 1 FROM entries WHERE title LIKE 'calibrate the scale%'") == nil || ws.Get("SELECT 1 FROM items WHERE code = 'SCH-042'") == nil {
		t.Fatal("the backup's entry and item are not there")
	}
	if ws.Get("SELECT 1 FROM entries WHERE title = 'after the backup'") != nil {
		t.Error("the later entry is still there")
	}
	// The restore's inserts into items marked them in item_dirty (triggers); the history empties it at the end of the
	// request, so the next backup has no rows there (restoring one that has would fail on the triggers).
	if ws.Get("SELECT 1 FROM item_dirty") != nil {
		t.Fatal("item_dirty is not empty after the restore")
	}
	download()
}
