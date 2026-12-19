package db

import "fmt"

// Schema is how a kind of database is made and kept up to date. Its version is PRAGMA user_version: a new file (0)
// gets Baseline, which makes the schema of version Version (and its first rows); Migrations[i] then brings version
// Version+i to Version+i+1.
type Schema struct {
	Name       string // in the errors
	Version    int
	Baseline   string
	Migrations []Migration
}

// Migration is one step of a schema: SQL, then Step (Go, on the same connection), in one transaction that also sets
// user_version.
type Migration struct {
	SQL  string
	Step func(q Q)
}

// Latest is the version a database has once migrated.
func (s *Schema) Latest() int { return s.Version + len(s.Migrations) }

// SchemaVersion is the version a workspace's database has once migrated.
var SchemaVersion = WorkspaceSchema.Latest()

// UserVersion reads PRAGMA user_version.
func UserVersion(q Q) int { return int(q.Get("PRAGMA user_version").Int("user_version")) }

// Migrate brings a workspace's database (the one in use, or a backup to restore) to the latest schema version.
func Migrate(d *DB) { RunMigrations(d, &WorkspaceSchema) }

// TooOld: a database whose version comes before the baseline, which this server cannot bring up to date.
func TooOld(s *Schema, v int) bool { return v > 0 && v < s.Version }

// RunMigrations makes a new database with the baseline, or runs the migrations from its user_version on, each in its
// own transaction (a failure rolls it back and panics). A database older than the baseline is refused: 0.36 brings it
// to the baseline.
func RunMigrations(d *DB, s *Schema) {
	c := d.Conn()
	defer c.Close()
	v := UserVersion(c)
	if TooOld(s, v) {
		panic(fmt.Errorf("%s: %s database from before 1.0 (version %d): open it once with 0.36 first", d.File, s.Name, v))
	}
	step := func(next int, sql string, fn func(q Q)) {
		c.Exec("BEGIN")
		ok := false
		defer func() {
			if !ok {
				c.Exec("ROLLBACK")
			}
		}()
		c.Exec(sql)
		if fn != nil {
			fn(c)
		}
		c.Exec(fmt.Sprintf("PRAGMA user_version = %d", next))
		c.Exec("COMMIT")
		ok = true
	}
	if v == 0 {
		step(s.Version, s.Baseline, nil)
		v = s.Version
	}
	for ; v < s.Latest(); v++ {
		m := s.Migrations[v-s.Version]
		step(v+1, m.SQL, m.Step)
	}
}
