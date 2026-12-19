package accounts

import (
	"path/filepath"
	"testing"

	"organizer/internal/db"
	"organizer/internal/db/dbtest"
)

// The schema of a new accounts.db, frozen in testdata/schema.txt: changing it takes a new migration
// (UPDATE_SCHEMA=1 go test writes the file again).
func TestSchema(t *testing.T) {
	d := db.OpenSqlite(filepath.Join(t.TempDir(), "accounts.db"))
	defer d.Close()
	db.RunMigrations(d, MIGRATIONS)
	dbtest.CheckSchema(t, d, "testdata/schema.txt")
}
