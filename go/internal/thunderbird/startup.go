package thunderbird

import (
	"log"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/mail"
	"organizer/internal/util"
)

// RelinkAllActive: the rules of automatic links may change between versions (e.g. 2-character codes): active
// conversations are checked again at every start. Archived ones when they become active again.
func RelinkAllActive() int {
	n := 0
	for _, r := range accounts.Acc.All("SELECT id FROM workspaces WHERE deleted_at IS NULL") {
		ws := accounts.WorkspaceByID(r.Get("id"))
		if ws == nil {
			continue
		}
		w := accounts.Scope(ws)
		w.Tx(func() {
			for _, t := range w.All("SELECT id FROM mail_threads WHERE archived_at IS NULL AND deleted_at IS NULL") {
				mail.RelinkThread(w, t.Int("id"))
				n++
			}
		})
	}
	return n
}

// MigrateInbox: the inbox from before (up to v0.14) lived in accounts.db (mail_inbox); now every mail is in a
// conversation of the person's default workspace. Moved only once.
func MigrateInbox() {
	for _, u := range accounts.Acc.All("SELECT DISTINCT user_id FROM mail_inbox") {
		uid := u.Int("user_id")
		wsID := accounts.DefaultWorkspace(uid)
		if wsID == 0 {
			continue
		}
		ws := accounts.WorkspaceByID(wsID)
		if ws == nil {
			continue
		}
		rows := accounts.Acc.All("SELECT * FROM mail_inbox WHERE user_id = ? AND archived_at IS NULL ORDER BY date", uid)
		w := accounts.Scope(ws)
		const lang = "en" // no request: Node's tr() falls back to English
		w.Tx(func() {
			for _, m := range rows {
				if w.Get("SELECT 1 FROM mail_messages m JOIN mail_threads t ON t.id = m.thread_id WHERE t.owner_id = ? AND m.message_id = ?", uid, m.Get("message_id")) != nil {
					continue
				}
				// Read = already seen: they go among the archived ones, as they were in the old Archive.
				tid := mail.NewThread(w, uid, m.Str("subject"), m.Str("date"), 0, lang)
				w.Exec(`INSERT INTO mail_messages (thread_id, direction, message_id, from_addr, to_addr, cc, subject, body, attachments, date, read_at, created_at)
          VALUES (?, 'in', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, tid, m.Get("message_id"), m.Get("from_addr"), m.Get("to_addr"), m.Get("cc"), m.Get("subject"),
					m.Get("body"), m.Get("attachments"), m.Get("date"), m.Get("read_at"), util.Now())
				if m.Truthy("read_at") {
					w.Exec("UPDATE mail_threads SET archived_at = ? WHERE id = ?", m.Get("read_at"), tid)
				}
				mail.AutoLink(w, tid, uid, m.Str("subject")+" "+m.Str("body"))
			}
		})
		accounts.Acc.Exec("DELETE FROM mail_inbox WHERE user_id = ?", uid)
	}
}

func init() {
	// Inbox of versions up to 0.14: becomes conversations (only once).
	api.Startup("thunderbird-inbox", func() {
		defer func() {
			if e := recover(); e != nil {
				log.Printf("Moving the inbox into threads failed %v", e)
			}
		}()
		MigrateInbox()
	})
	// Active conversations checked again, a moment after the start (index.js: setTimeout 1500).
	api.Startup("thunderbird-relink", func() {
		time.AfterFunc(1500*time.Millisecond, func() {
			defer func() {
				if e := recover(); e != nil {
					log.Printf("Re-checking the mail links failed %v", e)
				}
			}()
			RelinkAllActive()
		})
	})
}
