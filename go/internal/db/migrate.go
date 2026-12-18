package db

import (
	"fmt"
	"regexp"

	"organizer/internal/util"
)

// Migration is one step of a schema. SQL (and then Step, on the same connection) run in one transaction that also
// sets user_version. Own instead is a migration that runs its own transaction, because it needs pragmas outside one
// (accounts.js botsPerWorkspace): it must set user_version = version itself.
type Migration struct {
	SQL  string
	Step func(q Q)
	Own  func(c *Conn, version int)
}

// SchemaVersion is the version a workspace's database has once migrated (db.js SCHEMA_VERSION).
var SchemaVersion = len(MIGRATIONS)

// UserVersion reads PRAGMA user_version.
func UserVersion(q Q) int { return int(q.Get("PRAGMA user_version").Int("user_version")) }

// Migrate brings a workspace's database (the one in use, or a backup to restore) to the latest schema version.
func Migrate(d *DB) { RunMigrations(d, MIGRATIONS) }

// RunMigrations runs the migrations from the database's user_version on, each in its own transaction, as db.js
// migrate() and the accounts.js loop do (a failure rolls back that migration and panics).
func RunMigrations(d *DB, list []Migration) {
	c := d.Conn()
	defer c.Close()
	for i := UserVersion(c); i < len(list); i++ {
		m := list[i]
		if m.Own != nil {
			m.Own(c, i+1)
			continue
		}
		func() {
			c.Exec("BEGIN")
			ok := false
			defer func() {
				if !ok {
					c.Exec("ROLLBACK")
				}
			}()
			c.Exec(m.SQL)
			if m.Step != nil {
				m.Step(c)
			}
			c.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1))
			c.Exec("COMMIT")
			ok = true
		}()
	}
}

// v19: threads born from earlier mails take the subject without "Re:", "R:", "Fwd:"… (like cleanSubject).
var subjectPrefixRe = regexp.MustCompile(`(?i)^` + util.JSSpace + `*((re|r|fw|fwd|i|aw|sv)` + util.JSSpace + `*(\[\d+\])?` + util.JSSpace + `*:` + util.JSSpace + `*)+`)

func step19(q Q) {
	for _, t := range q.All("SELECT id, subject FROM mail_threads") {
		subject := t.Str("subject")
		s := util.Trim(subjectPrefixRe.ReplaceAllString(subject, ""))
		if s != "" && s != subject {
			q.Exec("UPDATE mail_threads SET subject = ? WHERE id = ?", s, t.Get("id"))
		}
	}
}

// v34: the items there already start their history with their state of now.
func step34(q Q) {
	at := util.Now()
	for _, r := range q.All("SELECT id FROM items") {
		q.Exec("INSERT INTO item_history (item_id, user_id, at, snapshot) VALUES (?, NULL, ?, ?)", r.Get("id"), at, util.JSON(ItemSnapshot(q, r.Int("id"))))
	}
}
