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

// v37: the bots of 0.34 become agents, with what this file knows (its copy of the members: bot, bot_owner). Their
// access to their owner's things (bot_access) becomes their scope: everything the owner sees (sees anywhere),
// what the owner created (created), else only their own. Their access to other people's things becomes a link with
// that person, consented already (who gave it decided then; reading their things is no longer part of it). Their
// scheduled tasks (bot_tasks) become tasks with a schedule on the owner's board, the last run a run. A bot without
// owner gets the first admin here; accounts.db, which migrates first and opens this file (accounts
// agentsFrom034), then sets the owner it chose for good, the policy and the links of whom it answered (callers).
func step37(q Q) {
	first := q.Get("SELECT id FROM users WHERE is_admin = 1 AND member = 1 AND bot = 0 ORDER BY id LIMIT 1").Int("id")
	for _, b := range q.All("SELECT id, bot_owner FROM users WHERE bot = 1 ORDER BY id") {
		id, owner := b.Int("id"), b.Int("bot_owner")
		if owner == 0 {
			owner = first
		}
		if owner == 0 {
			continue
		}
		scope := "own"
		for _, g := range q.All("SELECT person_id, area, scope, granted_by, granted_at FROM bot_access WHERE bot_id = ? ORDER BY person_id, area", id) {
			person := g.Int("person_id")
			if person == owner {
				if g.Str("scope") == "sees" {
					scope = "owner"
				} else if scope == "own" {
					scope = "owner-own"
				}
				continue
			}
			q.Exec(`INSERT OR IGNORE INTO agent_links (agent_id, peer_kind, peer_id, direction, status, created_by, created_at, consent_by, consent_at)
        VALUES (?, 'person', ?, 'both', 'active', ?, ?, ?, ?)`, id, person, g.Get("granted_by"), g.Get("granted_at"), person, g.Get("granted_at"))
		}
		q.Exec("INSERT OR REPLACE INTO agent_scope (agent_id, owner_id, scope, limited) VALUES (?, ?, ?, 0)", id, owner, scope)
		for _, t := range q.All("SELECT * FROM bot_tasks WHERE bot_id = ? ORDER BY id", id) {
			var schedule string // in the order package agents writes it (Schedule: kind, every, at, days)
			if t.Str("kind") == "every" {
				schedule = util.JSON(NewRow("kind", "every", "every", t.Int("every")))
			} else {
				schedule = util.JSON(NewRow("kind", "daily", "at", t.Str("at"), "days", t.Str("days")))
			}
			tid := q.Exec(`INSERT INTO agent_tasks (owner_id, agent_id, title, description, schedule, active, channel_id, run_now, last_run_at, last_status,
          created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				owner, id, t.Get("title"), t.Get("prompt"), schedule, t.Get("active"), t.Get("channel_id"), t.Get("run_now"), t.Get("last_run_at"),
				t.Get("last_status"), t.Get("created_by"), t.Get("created_at"), t.Get("updated_at")).LastInsertID
			if t.Truthy("last_run_at") {
				// A run of 0.34 left "running" is over: its agent no longer runs.
				status := t.Str("last_status")
				if status != "ok" && status != "error" && status != "skipped" {
					status = "error"
				}
				q.Exec("INSERT INTO agent_task_runs (task_id, agent_id, status, reason, started_at, ended_at) VALUES (?, ?, ?, 'schedule', ?, ?)",
					tid, id, status, t.Get("last_run_at"), t.Get("last_run_at"))
			}
		}
	}
}
