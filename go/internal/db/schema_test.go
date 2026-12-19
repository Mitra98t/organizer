package db_test

import (
	"path/filepath"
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
