package thunderbird

// The extension's side: its stream, the workspaces mail can go to, the queues it reads (mails to open, read marks),
// its package, sent and incoming mails, the first load of the last month.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/events"
	"organizer/internal/mail"
	"organizer/internal/notify"
	"organizer/internal/util"
	"organizer/internal/zip"
)

// "Open in Thunderbird": the extension opens the message in a tab (since 1.7). Read in Organizer = read in
// Thunderbird (since 1.9): the Message-IDs wait here until the extension takes them (at once if it is connected,
// otherwise when it connects; lost if the server restarts). Both queues are kept in memory.
const (
	openExt = "1.7"
	readExt = "1.9"
)

type readMark struct {
	mid  string
	read bool
}

var (
	queues sync.Mutex
	opens  = map[int64][]string{}   // user id → Message-IDs to open
	reads  = map[int64][]readMark{} // user id → Message-IDs read or unread, oldest first
)

func queueReads(userID int64, mids []string, read bool) {
	if len(mids) == 0 {
		return
	}
	queues.Lock()
	q := reads[userID]
	for _, mid := range mids {
		// Map semantics: a Message-ID queued again goes to the end with its new state.
		for i, r := range q {
			if r.mid == mid {
				q = append(q[:i:i], q[i+1:]...)
				break
			}
		}
		q = append(q, readMark{mid, read})
	}
	if len(q) > 500 {
		q = q[len(q)-500:]
	}
	reads[userID] = q
	queues.Unlock()
	if versionAtLeast(events.MailExtVersion(userID), readExt) {
		events.NotifyMailExt(userID, "read")
	}
}

// closeWaits: a received mail closes the conversation's waits for a reply. Given its date (a mail loaded
// afterwards: first load, history, brought in by hand) only those of the mails sent before it: it is their reply,
// even late. A mail already here and passed again closes nothing: a wait reopened by hand stays open.
func closeWaits(w *db.WS, threadID int64, date string) int {
	n := 0
	limit, ok := util.ParseISO(date)
	for _, e := range w.All("SELECT id, done_at FROM entries WHERE thread_id = ? AND awaiting_reply = 1", threadID) {
		if date != "" {
			done, ok2 := util.ParseISO(e.Str("done_at"))
			if !ok || !ok2 || !done.Before(limit) {
				continue
			}
		}
		w.Exec("UPDATE entries SET awaiting_reply = 0, updated_at = ? WHERE id = ?", util.Now(), e.Get("id"))
		n++
	}
	return n
}

// The extension's package, already set up for this server (address and permission to connect here).
func xpi(c *api.Ctx) []byte {
	scheme := "http"
	if util.IsHTTPS(c.R) {
		scheme = "https"
	}
	origin := scheme + "://" + c.R.Host
	dir := filepath.Join(config.AppRoot, "thunderbird")
	read := func(p string) []byte {
		data, err := os.ReadFile(p)
		if err != nil {
			panic(err)
		}
		return data
	}
	v, err := db.ParseJSON(read(filepath.Join(dir, "manifest.json")))
	if err != nil {
		panic(err)
	}
	manifest := v.(*db.Row)
	perms, _ := manifest.Get("permissions").([]any)
	manifest.Set("permissions", append(perms, origin+"/*"))
	// JSON.stringify(manifest, null, 2): the keys in their order, no HTML escaping.
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, []byte(util.JSON(manifest)), "", "  "); err != nil {
		panic(err)
	}
	files := []zip.File{
		{Name: "manifest.json", Data: pretty.Bytes()},
		{Name: "config.json", Data: []byte(util.JSON(db.NewRow("server", origin)))},
		{Name: "icon.png", Data: read(filepath.Join(config.AppRoot, "public/icons/icon-192.png"))},
	}
	for _, name := range []string{"background.js", "options.html", "options.js", "_locales/en/messages.json", "_locales/it/messages.json"} {
		files = append(files, zip.File{Name: name, Data: read(filepath.Join(dir, name))})
	}
	return zip.Zip(files)
}

func init() {
	// The addresses of the Thunderbird identities (the extension sends them when it connects).
	api.Route("POST", "/api/mail/identities", func(c *api.Ctx) any {
		b := c.Body()
		list, _ := b.Get("addresses").([]any)
		out := []string{}
		seen := map[string]bool{}
		n := 0
		for _, a := range list {
			e := emailOf(util.Str(a, 300))
			if !strings.Contains(e, "@") {
				continue
			}
			if n++; n > 50 {
				break
			}
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
		accounts.Acc.Exec("UPDATE users SET mail_addresses = ? WHERE id = ?", util.JSON(out), c.User.ID)
		return nil
	}, api.NoWS, api.Quiet)

	api.Route("GET", "/api/mail/stream", func(c *api.Ctx) any {
		events.OpenMailExtStream(c.W, c.R, c.User.ID)
		return nil
	}, api.NoWS)

	// The workspaces mail can go to (extension options: a workspace for each mail account).
	api.Route("GET", "/api/mail/workspaces", func(c *api.Ctx) any {
		def := accounts.DefaultWorkspace(c.User.ID)
		out := []*db.Row{}
		for _, m := range mailWorkspaces(c.User, "write") {
			out = append(out, db.NewRow("id", m.id(), "name", m.ws.Get("name"), "default", m.id() == def))
		}
		return out
	}, api.NoWS)

	api.Route("POST", "/api/mail/messages/:id/open", func(c *api.Ctx) any {
		user := c.User
		m := getMessage(c)
		getThread(c.WS, m.Get("thread_id"), user)
		if !events.MailExtOn(user.ID) {
			util.Fail(409, "Thunderbird is not connected: open it and try again")
		}
		if !versionAtLeast(events.MailExtVersion(user.ID), openExt) {
			util.Fail(409, "Opening mails in Thunderbird needs extension {version}: update it from Settings → Mail", map[string]any{"version": openExt})
		}
		queues.Lock()
		q := append(opens[user.ID], m.Str("message_id"))
		if len(q) > 10 {
			q = q[len(q)-10:]
		}
		opens[user.ID] = q
		queues.Unlock()
		events.NotifyMailExt(user.ID, "open")
		return nil
	}, api.Area("mail"), api.Level("read"), api.Quiet)

	api.Route("GET", "/api/mail/reads", func(c *api.Ctx) any {
		queues.Lock()
		q := reads[c.User.ID]
		delete(reads, c.User.ID)
		queues.Unlock()
		out := make([]any, len(q))
		for i, r := range q {
			out[i] = []any{r.mid, r.read}
		}
		return out
	}, api.NoWS)

	api.Route("GET", "/api/mail/opens", func(c *api.Ctx) any {
		queues.Lock()
		q := opens[c.User.ID]
		delete(opens, c.User.ID)
		queues.Unlock()
		if q == nil {
			q = []string{}
		}
		return q
	}, api.NoWS)

	api.Route("GET", "/api/mail/thunderbird.xpi", func(c *api.Ctx) any {
		data := xpi(c)
		h := c.W.Header()
		h.Set("Content-Type", "application/x-xpinstall")
		h.Set("Content-Length", strconv.Itoa(len(data)))
		h.Set("Content-Disposition", `attachment; filename="organizer-thunderbird.xpi"`)
		h.Set("Cache-Control", "no-store")
		c.W.WriteHeader(200)
		c.W.Write(data)
		return nil
	}, api.NoWS)

	// Mails to open, in all workspaces.
	api.Route("GET", "/api/mail/outbox", func(c *api.Ctx) any {
		since := util.ISO(time.Now().Add(-outboxHours * time.Hour))
		out := []*db.Row{}
		for _, m := range mailWorkspaces(c.User, "read") {
			w := m.scope()
			w.Exec("DELETE FROM mail_outbox WHERE created_at < ?", util.ISO(time.Now().Add(-24*time.Hour)))
			for _, e := range w.All(`SELECT o.id AS outbox_id, e.* FROM mail_outbox o JOIN entries e ON e.id = o.entry_id AND e.deleted_at IS NULL
      WHERE o.user_id = ? AND o.claimed_at IS NULL AND o.created_at > ? ORDER BY o.id`, c.User.ID, since) {
				id := e.Get("outbox_id")
				e.Delete("outbox_id")
				p := mail.MailParts(w, e)
				var replyTo any
				if e.Truthy("reply_to") {
					if mid := w.Get("SELECT message_id FROM mail_messages WHERE id = ?", e.Get("reply_to")).Str("message_id"); mid != "" {
						replyTo = mid
					}
				}
				files := make([]*db.Row, len(p.Files))
				for i, f := range p.Files {
					files[i] = db.NewRow("n", i+1, "name", f.Name, "mime", f.Mime)
				}
				out = append(out, db.NewRow("ws", m.id(), "id", id, "to", p.To, "cc", p.Cc, "subject", p.Subject, "body", p.Body, "reply_to", replyTo, "files", files))
			}
		}
		return out
	}, api.NoWS)

	outboxRow := func(w *db.WS, id any, user *api.User) *db.Row {
		o := w.Get("SELECT * FROM mail_outbox WHERE id = ? AND user_id = ?", util.JSNumber(id), user.ID)
		if o == nil {
			util.Fail(404, "Request not found")
		}
		return o
	}

	// Only one extension opens the mail, even if two are connected (two computers).
	api.Route("POST", "/api/mail/outbox/:ws/:id/claim", func(c *api.Ctx) any {
		_, w := inWorkspace(c.User, c.Params["ws"], "read")
		outboxRow(w, c.Params["id"], c.User)
		if w.Exec("UPDATE mail_outbox SET claimed_at = ? WHERE id = ? AND claimed_at IS NULL", util.Now(), util.Num(c.Params["id"])).Changes == 0 {
			util.Fail(409, "Already opened elsewhere")
		}
		return nil
	}, api.NoWS, api.Quiet)

	api.Route("GET", "/api/mail/outbox/:ws/:id/file/:n", func(c *api.Ctx) any {
		_, w := inWorkspace(c.User, c.Params["ws"], "read")
		o := outboxRow(w, c.Params["id"], c.User)
		files := mail.MailParts(w, w.Get("SELECT * FROM entries WHERE id = ?", o.Get("entry_id"))).Files
		i := util.Num(c.Params["n"]) - 1
		if i != float64(int(i)) || i < 0 || int(i) >= len(files) {
			util.Fail(404, "No such attachment")
		}
		f := files[int(i)]
		mail.SendFile(c.W, f.File, f.Name, f.Mime)
		return nil
	}, api.NoWS)

	// Mail sent by Thunderbird: it is "sent", awaiting reply, and its Message-ID joins the conversation.
	api.Route("POST", "/api/mail/sent", func(c *api.Ctx) any {
		b := c.Body()
		serial.Lock()
		defer serial.Unlock()
		m, w := inWorkspace(c.User, b.Get("ws"), "write")
		u := m.u
		o := outboxRow(w, b.Get("outbox_id"), u)
		e := entries.EntryFor(w, o.Get("entry_id"), u, "write")
		w.Tx(func() {
			// A new mail written by someone else and sent from here: the conversation becomes this person's.
			if e.Truthy("thread_id") {
				mail.HandOverThread(w, e.Int("thread_id"), u.ID, u.Lang)
			}
			entries.UpdateEntry(w, e, util.Obj{"done": true, "awaiting": true}, u)
			tid := mail.EnsureEntryThread(w, e, u.Lang)
			mid := cleanId(b.Get("message_id"))
			date := orStr(b.Str("date", 40), util.Now())
			if mid != "" {
				// In the tree it sits under the message it replies to.
				parent := ""
				if e.Truthy("reply_to") {
					parent = w.Get("SELECT message_id FROM mail_messages WHERE id = ?", e.Get("reply_to")).Str("message_id")
				}
				refs := []string{}
				if parent != "" {
					refs = append(refs, parent)
				}
				w.Exec(`INSERT OR IGNORE INTO mail_messages (thread_id, entry_id, direction, message_id, in_reply_to, refs, from_addr, to_addr, cc, subject, body, date, read_at, created_at)
          VALUES (?, ?, 'out', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, tid, e.Get("id"), mid, parent, util.JSON(refs), b.Str("from", 300),
					orStr(b.Str("to", 1000), e.Str("contact")), orStr(b.Str("cc", 1000), e.Str("mail_cc")), b.Str("subject", 300),
					mail.MailParts(w, e).Body, date, util.Now(), util.Now())
			}
			mail.TouchThread(w, tid, date, true, u.Lang)
			w.Exec("DELETE FROM mail_outbox WHERE id = ?", o.Get("id"))
			entries.AddLog(w, e.Int("id"), u.ID, c.Tr("sent by Thunderbird"), true)
		})
		events.Bump(c.User.ID, m.id())
		events.NotifyMailExt(c.User.ID, "watch")
		return nil
	}, api.NoWS, api.Quiet)

	// Message-IDs of the followed conversations: the extension checks whether an incoming mail replies to one of them.
	api.Route("GET", "/api/mail/watch", func(c *api.Ctx) any {
		since := util.ISO(time.Now().Add(-watchDays * 24 * time.Hour))
		out := []string{}
		for _, m := range mailWorkspaces(c.User, "read") {
			out = append(out, db.Strs(m.scope().All(`SELECT m.message_id FROM mail_messages m JOIN mail_threads t ON t.id = m.thread_id
      WHERE t.owner_id = ? AND t.deleted_at IS NULL AND m.date > ?`, c.User.ID, since), "message_id")...)
		}
		return out
	}, api.NoWS)

	api.Route("POST", "/api/mail/incoming", incoming, api.NoWS, api.Quiet)

	// A person's first connection (or after the switch to topics): the extension loads the last month from all the
	// folders and then says so. since null = already done.
	api.Route("GET", "/api/mail/backfill", func(c *api.Ctx) any {
		var since any
		if !accounts.Acc.Get("SELECT mail_backfill_at FROM users WHERE id = ?", c.User.ID).Truthy("mail_backfill_at") {
			since = util.ISO(time.Now().Add(-31 * 24 * time.Hour))
		}
		return map[string]any{"since": since}
	}, api.NoWS)

	api.Route("POST", "/api/mail/backfill/done", func(c *api.Ctx) any {
		accounts.Acc.Exec("UPDATE users SET mail_backfill_at = ? WHERE id = ?", util.Now(), c.User.ID)
		return nil
	}, api.NoWS, api.Quiet)
}

// serial: the mails the extension passes (incoming, sent) are taken one at a time, as Node took every request:
// each looks in all the workspaces for the message and its conversation before writing it (in one of them, maybe
// in a new conversation), so two of them at once could both find nothing and put the same mail in twice.
var serial sync.Mutex

type hit struct {
	m      member
	thread int64
	seen   *db.Row
}

// incoming: a mail from Thunderbird: received, sent without going through Organizer, an old one requested to
// complete a conversation (history), a conversation brought in by hand (import) or the first load of the last
// month (backfill). It goes into the right conversation, in any workspace (see FindThread: references, then the
// conversation given by the extension, then subject and people); if there is none it opens a new one (in its own
// topic) in the mail account's workspace (ws, from the extension's options) or in the default one, but only with
// inbox (all the mail), import, backfill or history. Old ones, brought in by hand and loaded ones arrive already
// read and without notifications; import brings the conversation back among the active ones. It answers with the
// quoted Message-IDs Organizer does not have: the extension looks for them in Thunderbird and sends them with
// history: true.
func incoming(c *api.Ctx) any {
	user := c.User
	b := c.Body()
	serial.Lock()
	defer serial.Unlock()
	mid := cleanId(b.Get("message_id"))
	if mid == "" {
		util.Fail(400, "Missing Message-ID")
	}
	inReplyTo := cleanId(b.Get("in_reply_to"))
	var refs []string
	seenRef := map[string]bool{}
	list, _ := b.Get("references").([]any)
	for _, r := range append(list, b.Get("in_reply_to")) {
		if id := cleanId(r); id != "" && !seenRef[id] {
			seenRef[id] = true
			refs = append(refs, id)
		}
	}
	if len(refs) > 50 {
		refs = refs[len(refs)-50:]
	}
	if refs == nil {
		refs = []string{}
	}
	direction := "in"
	if b.Get("direction") == "out" {
		direction = "out"
	}
	imported := b.Truthy("import") // picked by hand in Thunderbird ("Bring the thread into Organizer")
	quiet := b.Truthy("history") || imported || b.Truthy("backfill")
	date := orStr(b.Str("date", 40), util.Now())
	spaces := mailWorkspaces(user, "write")
	mine := map[string]bool{}
	for _, a := range accounts.MailAddressesOf(user.ID) {
		mine[mail.JSLower(util.JSString(a))] = true
	}
	people := []string{}
	seenP := map[string]bool{}
	for _, k := range []string{"from", "to", "cc"} {
		for _, a := range emailsOf(b.Get(k)) {
			if a = mail.JSLower(a); !seenP[a] {
				seenP[a] = true
				if !mine[a] {
					people = append(people, a)
				}
			}
		}
	}
	each := func(fn func(m member, w *db.WS) *hit) *hit {
		for _, m := range spaces {
			if r := fn(m, m.scope()); r != nil {
				return r
			}
		}
		return nil
	}
	// A message of a conversation in the trash is already seen: it does not reopen it nor create another (by hand
	// it does).
	if !imported && each(func(m member, w *db.WS) *hit {
		if w.Get(`SELECT 1 FROM mail_messages m JOIN mail_threads t ON t.id = m.thread_id
    WHERE m.message_id = ? AND t.owner_id = ? AND t.deleted_at IS NOT NULL`, mid, user.ID) != nil {
			return &hit{m: m}
		}
		return nil
	}) != nil {
		return db.NewRow("matched", true, "thread", nil, "missing", []string{})
	}
	const live = "SELECT 1 FROM mail_threads t WHERE t.id = m.thread_id AND t.owner_id = ? AND t.deleted_at IS NULL"
	h := each(func(m member, w *db.WS) *hit {
		if seen := w.Get("SELECT m.id, m.thread_id FROM mail_messages m WHERE m.message_id = ? AND EXISTS ("+live+")", mid, user.ID); seen != nil {
			return &hit{m: m, thread: seen.Int("thread_id"), seen: seen}
		}
		return nil
	})
	found := func(f mail.Find) *hit {
		return each(func(m member, w *db.WS) *hit {
			if t := mail.FindThread(w, user.ID, f); t != 0 {
				return &hit{m: m, thread: t}
			}
			return nil
		})
	}
	if h == nil {
		h = found(mail.Find{Refs: refs, Date: util.Now()})
	}
	if h == nil && b.Truthy("thread") {
		t := util.JSNumber(b.Get("thread"))
		h = each(func(m member, w *db.WS) *hit {
			if w.Get("SELECT 1 FROM mail_threads WHERE id = ? AND owner_id = ? AND deleted_at IS NULL", t, user.ID) != nil {
				return &hit{m: m, thread: int64(t)}
			}
			return nil
		})
	}
	if h == nil {
		h = found(mail.Find{Subject: jsText(b.Get("subject")), People: people, Date: date})
	}
	if h == nil && !b.Truthy("inbox") && !quiet {
		return db.NewRow("matched", false, "missing", []string{})
	}
	if h == nil {
		// The mail account's workspace (chosen in the extension's options), otherwise the default one.
		m, ok := findMember(spaces, b.Get("ws"))
		if !ok {
			m, ok = findMember(spaces, accounts.DefaultWorkspace(user.ID))
		}
		if !ok && len(spaces) > 0 {
			m, ok = spaces[0], true
		}
		if !ok {
			util.Fail(409, "No workspace to put the mail in")
		}
		h = &hit{m: m, thread: mail.NewThread(m.scope(), user.ID, jsText(b.Get("subject")), date, 0, user.Lang)}
	}
	fromName := util.Trim(strings.ReplaceAll(angleOnce(jsText(b.Get("from"))), `"`, ""))
	fromName = orStr(orStr(fromName, emailOf(b.Get("from"))), "qualcuno")

	w := h.m.scope()
	w.Tx(func() {
		if h.seen != nil {
			// Already here (e.g. from an old version of the extension): the references for the tree are completed.
			w.Exec("UPDATE mail_messages SET in_reply_to = ?, refs = ? WHERE id = ? AND refs = '[]'", inReplyTo, util.JSON(refs), h.seen.Get("id"))
			if imported {
				mail.TouchThread(w, h.thread, date, true, user.Lang)
			}
			return
		}
		var readAt any
		if direction == "out" || quiet {
			readAt = util.Now()
		}
		w.Exec(`INSERT OR IGNORE INTO mail_messages (thread_id, direction, message_id, in_reply_to, refs, from_addr, to_addr, cc, subject, body,
      attachments, date, read_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, h.thread, direction, mid, inReplyTo, util.JSON(refs),
			b.Str("from", 300), b.Str("to", 1000), b.Str("cc", 1000), b.Str("subject", 300), b.Str("body", 100000), cleanAttachments(b.Get("attachments")), date,
			readAt, util.Now())
		// A new reply (or a conversation brought in by hand) goes back among the active ones and closes the waits.
		mail.TouchThread(w, h.thread, date, imported || !quiet, user.Lang)
		if direction == "in" {
			upTo := ""
			if quiet {
				upTo = date
			}
			closeWaits(w, h.thread, upTo)
		}
		mail.AutoLink(w, h.thread, user.ID, jsText(b.Get("subject"))+" "+jsText(b.Get("body")))
	})
	have := map[string]bool{}
	for _, r := range w.All("SELECT message_id FROM mail_messages WHERE thread_id = ?", h.thread) {
		have[r.Str("message_id")] = true
	}
	missing := []string{}
	for _, r := range refs {
		if !have[r] {
			missing = append(missing, r)
		}
	}
	topic := w.Get("SELECT topic_id FROM mail_threads WHERE id = ?", h.thread).Str("topic_id")
	// Notification for mails that just arrived (not for history, loads, those recovered when connecting).
	when, ok := util.ParseISO(date)
	fresh := ok && time.Since(when) < 15*time.Minute
	if h.seen == nil && direction == "in" && !quiet && fresh {
		body := notify.T("(no subject)", nil)
		if s := b.Str("subject", 300); s != "" {
			body = notify.Plain(s)
		}
		thread := strconv.FormatInt(h.thread, 10)
		notify.Notify([]int64{user.ID}, notify.Note{WS: h.m.id(), Kind: "mail", Title: notify.T("Mail from {name}", map[string]any{"name": fromName}),
			Body: body, URL: "#/t/" + topic + "?th=" + thread, Tag: "mail-" + thread})
	}
	events.Bump(user.ID, h.m.id())
	events.NotifyMailExt(user.ID, "watch")
	return db.NewRow("matched", true, "thread", h.thread, "missing", missing)
}

var angleAnyRe = regexp.MustCompile(`<[^>]*>`)

// angleOnce is .replace(/<[^>]*>/, ”): the first <address> out of a "Name <address>".
func angleOnce(s string) string {
	if loc := angleAnyRe.FindStringIndex(s); loc != nil {
		return s[:loc[0]] + s[loc[1]:]
	}
	return s
}
