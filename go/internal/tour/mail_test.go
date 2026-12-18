package tour_test

import (
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/tour"
	"organizer/internal/util"
)

// With mail's hooks set (here a stand-in for maildata's newThread: a conversation in a topic of its own), the tour
// has its three conversations, the delivery's two messages and the received mail, and gives the topic to open.
func TestTourWithMail(t *testing.T) {
	newThread := func(w *db.WS, owner int64, subject, at string) int64 {
		topic := w.FreshID("mail_topics")
		w.Exec("INSERT INTO mail_topics (id, owner_id, title, created_at) VALUES (?, ?, ?, ?)", topic, owner, subject, at)
		id := w.FreshID("mail_threads")
		w.Exec("INSERT INTO mail_threads (id, owner_id, topic_id, subject, last_at, created_at) VALUES (?, ?, ?, ?, ?, ?)", id, owner, topic, subject, at, util.Now())
		return id
	}
	saved, savedNew := entries.EnsureEntryThread, tour.NewThread
	t.Cleanup(func() { entries.EnsureEntryThread, tour.NewThread = saved, savedNew })
	entries.EnsureEntryThread = func(w *db.WS, e *db.Row) int64 {
		if e.Str("kind") != "mail" || e.Truthy("thread_id") {
			return e.Int("thread_id")
		}
		id := newThread(w, e.Int("created_by"), e.Str("title"), util.Now())
		w.Exec("UPDATE entries SET thread_id = ? WHERE id = ?", id, e.Get("id"))
		return id
	}
	tour.NewThread = newThread

	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	st, start := fede.Obj("POST", "/api/tour/start", nil)
	if st != 200 {
		t.Fatalf("start: %d %v", st, start)
	}
	ids := start["ids"].(map[string]any)
	if _, ok := ids["thread"].(float64); !ok {
		t.Errorf("ids.thread: %v", ids["thread"])
	}
	ws := accounts.Scope(accounts.WorkspaceByID(start["workspace_id"]))
	if n := ws.Get("SELECT (SELECT COUNT(*) FROM mail_threads) * 10 + (SELECT COUNT(*) FROM mail_messages) AS n").Int("n"); n != 33 {
		t.Errorf("conversations*10 + messages: %d", n)
	}
	if ws.Get("SELECT 1 FROM entries WHERE kind = 'mail' AND awaiting_reply = 0 AND done_at IS NOT NULL") == nil {
		t.Error("the delivery mail, sent and answered, is missing")
	}
	if ws.Get("SELECT 1 FROM mail_thread_links WHERE kind = 'articolo' AND auto = 1") == nil || ws.Get("SELECT 1 FROM mail_thread_links WHERE kind = 'progetto'") == nil {
		t.Error("the conversations' links are missing")
	}
	if n := accounts.Acc.Get("SELECT COUNT(*) AS n FROM notifications WHERE url = '#/t/' || ?", ids["thread"]).Int("n"); n != 1 {
		t.Errorf("the mail notification does not open the topic: %d", n)
	}
}
