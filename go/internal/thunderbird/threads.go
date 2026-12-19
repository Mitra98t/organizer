package thunderbird

// The conversations and topics from the app: reading them, changing them, links, drafts and replies, the trash,
// moving a topic to another workspace, search.

import (
	"os"
	"regexp"
	"strings"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/events"
	"organizer/internal/mail"
	"organizer/internal/notify"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// parseMsg: a message with its attachments as a list (they are kept as JSON).
func parseMsg(m *db.Row) *db.Row {
	s := m.Str("attachments")
	if s == "" {
		s = "[]"
	}
	v, err := db.ParseJSON([]byte(s))
	if err != nil {
		panic(err)
	}
	return m.Set("attachments", v)
}

// getThread: one's own conversation, or one of one's agents' (to change it); seeThread: also one shared with them (to
// read it, to prepare a reply).
func getThread(w *db.WS, id any, user *api.User) *db.Row {
	t := w.Get("SELECT t.* FROM mail_threads t WHERE t.id = $id AND t.deleted_at IS NULL AND "+vis.Mine("t.owner_id"), db.P{"id": util.JSNumber(id), "uid": user.ID})
	if t == nil {
		util.Fail(404, "Thread not found")
	}
	return t
}

func seeThread(w *db.WS, id any, user *api.User) *db.Row {
	t := w.Get("SELECT t.* FROM mail_threads t WHERE t.id = $id AND t.deleted_at IS NULL AND "+vis.TVIS_ANY, db.P{"id": util.JSNumber(id), "uid": user.ID})
	if t == nil {
		util.Fail(404, "Thread not found")
	}
	return t
}

// fullThread: the messages in full; read or not is the owner's (for the others, as in /api/sync, everything is
// read); the mails written in Organizer that belong to it.
func fullThread(w *db.WS, t *db.Row, user *api.User) *db.Row {
	msgs := []*db.Row{}
	for _, m := range w.All("SELECT * FROM mail_messages WHERE thread_id = ? ORDER BY date, id", t.Get("id")) {
		m = parseMsg(m)
		if !vis.Owns(w, user.ID, t.Int("owner_id")) && !m.Truthy("read_at") {
			m.Set("read_at", m.Get("date"))
		}
		msgs = append(msgs, m)
	}
	ids := db.Ints(w.All("SELECT e.id FROM entries e WHERE e.thread_id = $t AND "+vis.VIS+" ORDER BY e.id", db.P{"t": t.Get("id"), "uid": user.ID}), "id")
	return t.Clone().Set("messages", msgs).Set("entries", ids)
}

// getTopic: one's own topic, or one of one's agents' (to change it).
func getTopic(w *db.WS, id any, user *api.User) *db.Row {
	t := w.Get("SELECT tp.* FROM mail_topics tp WHERE tp.id = $id AND "+vis.Mine("tp.owner_id"), db.P{"id": util.JSNumber(id), "uid": user.ID})
	if t == nil {
		util.Fail(404, "Topic not found")
	}
	return t
}

// sameOwner: a conversation goes only into a topic of its own owner's (a person's and their agent's stay apart).
func sameOwner(a, b *db.Row) {
	if a.Int("owner_id") != b.Int("owner_id") {
		util.Fail(400, "The topic belongs to someone else")
	}
}

// readNotifications: a conversation's notifications lead to its topic (#/t/topic?th=thread): those are read too.
func readNotifications(user *api.User, t *db.Row, at string) {
	id := t.Str("id")
	accounts.Acc.Exec(`UPDATE notifications SET read_at = ? WHERE user_id = ? AND read_at IS NULL
  AND (url = ? OR url LIKE ?)`, at, user.ID, "#/t/"+id, "#/t/%th="+id)
}

func trashThread(w *db.WS, t *db.Row, user *api.User, at string) {
	w.Exec("UPDATE mail_threads SET deleted_at = ?, deleted_by = ? WHERE id = ?", at, user.ID, t.Get("id"))
	w.Exec("UPDATE entries SET deleted_at = ?, deleted_by = ? WHERE thread_id = ? AND deleted_at IS NULL", at, user.ID, t.Get("id"))
	mail.DropEmptyTopics(w, t.Int("owner_id"))
}

// threadLink: what a link picked by hand points to (items, documents, projects, contacts, entries, conversations).
var threadLink = map[string]string{"articolo": "items", "doc": "documents", "progetto": "projects", "contatto": "contacts", "voce": "entries", "mail": "mail_threads"}

func seeTopic(w *db.WS, id any, user *api.User) *db.Row {
	t := w.Get(`SELECT tp.* FROM mail_topics tp WHERE tp.id = $id AND (`+vis.Mine("tp.owner_id")+`
  OR EXISTS (SELECT 1 FROM mail_threads t WHERE t.topic_id = tp.id AND t.deleted_at IS NULL AND `+vis.TVIS_ANY+`))`, db.P{"id": util.JSNumber(id), "uid": user.ID})
	if t == nil {
		util.Fail(404, "Topic not found")
	}
	return t
}

// actsFor: the owner (or the person whose agent owns it), or one of the owner's agents that sees their things
// (agent_scope, its policy: see agents).
func actsFor(w *db.WS, user *api.User, ownerID int64) bool {
	return vis.Owns(w, user.ID, ownerID) ||
		(user.Agent && w.Get("SELECT 1 FROM agent_scope WHERE agent_id = ? AND owner_id = ? AND scope != 'own'", user.ID, ownerID) != nil)
}

func mayUnlink(w *db.WS, user *api.User, ownerID int64) {
	if !actsFor(w, user, ownerID) {
		util.Fail(403, "Only its owner (or an agent acting for them) takes a link away")
	}
}

// linkTarget: the table of a link's kind (400 for another kind) and a check that the element is there.
func linkTarget(w *db.WS, b util.Obj) (string, float64) {
	kind := jsText(b.Get("kind"))
	table, ok := threadLink[kind]
	if !ok {
		util.Fail(400, "Invalid link kind")
	}
	id := util.JSNumber(b.Get("id"))
	if w.Get("SELECT 1 FROM "+table+" WHERE id = ? AND deleted_at IS NULL", id) == nil {
		util.Fail(404, "Element not found")
	}
	return kind, id
}

// ---------- replies ----------

// replyAddresses: the recipients of a reply: whoever wrote (or, to a message we sent, whoever it went to); "all"
// adds the other recipients in Cc, except our addresses (those of the Thunderbird identities).
func replyAddresses(m *db.Row, all bool, userID int64) (contact, cc any) {
	seen := map[string]bool{}
	for _, a := range accounts.MailAddressesOf(userID) {
		seen[mail.JSLower(util.JSString(a))] = true
	}
	to := emailsOf(m.Str("from_addr"))
	if m.Str("direction") == "out" {
		to = emailsOf(m.Str("to_addr"))
	}
	for _, a := range to {
		seen[mail.JSLower(a)] = true
	}
	var ccs []string
	if all {
		for _, a := range append(emailsOf(m.Str("to_addr")), emailsOf(m.Str("cc"))...) {
			if k := mail.JSLower(a); !seen[k] {
				seen[k] = true
				ccs = append(ccs, a)
			}
		}
	}
	orNull := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	return orNull(strings.Join(to, ", ")), orNull(strings.Join(ccs, ", "))
}

type reply struct {
	contact, cc any
	subject     string
	replyTo     any
}

// insertReply: the reply mail in Organizer, in the conversation (written there, then "Send" opens it in
// Thunderbird as a reply). Without going through the quick bar: a subject with "@" or "!" must not become a
// project or a due date. The projects are those of the conversation's other mails (those the writer sees).
// In a conversation shared with them it is a draft for its owner: shared with them, who is told and sends it.
func insertReply(w *db.WS, user *api.User, t *db.Row, f reply) int64 {
	at := util.Now()
	last := w.Get("SELECT e.id, e.title, e.project_id FROM entries e WHERE e.thread_id = $t AND "+vis.VIS+" ORDER BY e.id DESC", db.P{"t": t.Get("id"), "uid": user.ID})
	var subject any
	if s := util.Str(f.subject, 300); s != "" {
		subject = s
	}
	var project any
	if last != nil {
		project = last.Get("project_id")
	}
	id := w.Exec(`INSERT INTO entries (kind, title, contact, mail_cc, mail_subject, project_id, thread_id, reply_to, created_by, created_at, updated_at)
    VALUES ('mail', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, util.Str(re(orStr(last.Str("title"), t.Str("subject"))), 1000), f.contact, f.cc, subject,
		project, t.Get("id"), f.replyTo, user.ID, at, at).LastInsertID
	if last != nil {
		w.Exec("INSERT OR IGNORE INTO entry_projects (entry_id, project_id) SELECT ?, project_id FROM entry_projects WHERE entry_id = ?", id, last.Get("id"))
	}
	entries.SyncEntryItems(w, id, user)
	if !vis.Owns(w, user.ID, t.Int("owner_id")) {
		entries.AddShares(w, "entry", id, []int64{t.Int("owner_id")}, false)
		// Their conversation does not come back among the active ones: they decide, when they send it.
		w.Exec("UPDATE mail_threads SET last_at = MAX(last_at, ?) WHERE id = ?", at, t.Get("id"))
	} else {
		mail.TouchThread(w, t.Int("id"), at, true, user.Lang)
	}
	return id
}

// draftReady: the owner learns that a reply is ready to be sent (after the transaction: notify writes elsewhere).
func draftReady(w *db.WS, user *api.User, t *db.Row, id int64) map[string]any {
	if !vis.Owns(w, user.ID, t.Int("owner_id")) {
		notify.Notify([]int64{t.Int("owner_id")}, notify.Note{WS: user.WorkspaceID, Kind: "mention",
			Title: notify.T("{actor} prepared a reply for you to send", map[string]any{"actor": orStr(user.Name, user.Username)}),
			Body:  notify.Plain(t.Str("subject")), URL: "#/t/" + t.Str("topic_id") + "?th=" + t.Str("id"), Actor: user.ID})
	}
	return map[string]any{"id": id}
}

// ---------- moving a topic to another workspace ----------

func omit(row *db.Row, keys ...string) *db.Row {
	r := row.Clone()
	for _, k := range keys {
		r.Delete(k)
	}
	return r
}

func insertRow(w *db.WS, table string, row *db.Row) int64 {
	cols := row.Keys()
	args := make([]any, len(cols))
	for i, c := range cols {
		args[i] = row.Get(c)
	}
	return w.Exec("INSERT INTO "+table+" ("+strings.Join(cols, ", ")+") VALUES ("+strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ")+")", args...).LastInsertID
}

func inIds(ids []int64) string {
	if len(ids) == 0 {
		return "(NULL)"
	}
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = util.JSString(id)
	}
	return "(" + strings.Join(s, ", ") + ")"
}

func init() {
	// "Send" when the extension is connected: the mail goes into the queue and Thunderbird opens it.
	api.Route("POST", "/api/entries/:id/compose", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		e := entries.EntryFor(w, c.Params["id"], user, "read")
		if e.Str("kind") != "mail" {
			util.Fail(400, "Not a mail")
		}
		mail.OwnerSends(w, e, user)
		if !events.MailExtOn(user.ID) {
			util.Fail(409, "Thunderbird is not connected: open it and check the Organizer extension")
		}
		w.Tx(func() {
			w.Exec("DELETE FROM mail_outbox WHERE entry_id = ? AND user_id = ? AND claimed_at IS NULL", e.Get("id"), user.ID)
			w.Exec("INSERT INTO mail_outbox (entry_id, user_id, created_at) VALUES (?, ?, ?)", e.Get("id"), user.ID, util.Now())
		})
		events.NotifyMailExt(user.ID, "outbox")
		return nil
	}, api.Area("mail"), api.Level("read"), api.Quiet)

	// The conversation with the full messages (oldest first) and the mails written in Organizer that belong to it.
	api.Route("GET", "/api/mail/threads/:id", func(c *api.Ctx) any {
		return fullThread(c.WS, seeThread(c.WS, c.Params["id"], c.User), c.User)
	}, api.Area("mail"))

	// The topic with all its conversations (archived ones included), full messages. Someone else's topic: only the
	// conversations shared with them.
	api.Route("GET", "/api/mail/topics/:id", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		id := util.Num(c.Params["id"])
		threads := w.All("SELECT t.* FROM mail_threads t WHERE t.topic_id = $topic AND t.deleted_at IS NULL AND "+vis.TVIS_ANY+" ORDER BY t.created_at",
			db.P{"topic": id, "uid": user.ID})
		topic := w.Get("SELECT * FROM mail_topics WHERE id = ?", id)
		if topic == nil || (!vis.Owns(w, user.ID, topic.Int("owner_id")) && len(threads) == 0) {
			util.Fail(404, "Topic not found")
		}
		full := make([]*db.Row, len(threads))
		for i, t := range threads {
			full[i] = fullThread(w, t, user)
		}
		return topic.Set("threads", full)
	}, api.Area("mail"))

	// A conversation: read (the received messages), archived or active again (archiving marks it read), renamed,
	// with star and colour (hue null = automatic), moved to another topic (topic: id, or "new").
	api.Route("PATCH", "/api/mail/threads/:id", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		b := c.Body()
		t := getThread(w, c.Params["id"], user)
		at := util.Now()
		readFalse := b.Has("read") && b.Get("read") == false
		touchRead := b.Has("read") || b.Truthy("archived")
		// What changes in Organizer changes in Thunderbird too (read, or unread again).
		if touchRead {
			cond := "NULL"
			if readFalse {
				cond = "NOT NULL"
			}
			queueReads(user.ID, db.Strs(w.All("SELECT message_id FROM mail_messages WHERE thread_id = ? AND direction = 'in' AND read_at IS "+cond, t.Get("id")), "message_id"), !readFalse)
		}
		w.Tx(func() {
			if touchRead {
				if readFalse {
					w.Exec("UPDATE mail_messages SET read_at = NULL WHERE thread_id = ? AND direction = 'in'", t.Get("id"))
				} else {
					w.Exec("UPDATE mail_messages SET read_at = COALESCE(read_at, ?) WHERE thread_id = ? AND direction = 'in'", at, t.Get("id"))
				}
			}
			if b.Has("archived") {
				var v any
				if b.Truthy("archived") {
					v = at
				}
				w.Exec("UPDATE mail_threads SET archived_at = ? WHERE id = ?", v, t.Get("id"))
			}
			if b.Has("archived") && b.Get("archived") == false && t.Truthy("archived_at") {
				mail.RelinkThread(w, t.Int("id")) // active again: checked again with today's codes
			}
			if b.Has("subject") {
				w.Exec("UPDATE mail_threads SET subject = ? WHERE id = ?", orStr(b.Str("subject", 300), t.Str("subject")), t.Get("id"))
			}
			if b.Has("starred") {
				w.Exec("UPDATE mail_threads SET starred = ? WHERE id = ?", util.Bool(b.Get("starred")), t.Get("id"))
			}
			if b.Has("hue") {
				w.Exec("UPDATE mail_threads SET hue = ? WHERE id = ?", hueOf(b.Get("hue")), t.Get("id"))
			}
			if b.Has("topic") {
				var to any
				if b.Get("topic") != "new" {
					tp := getTopic(w, b.Get("topic"), user)
					sameOwner(t, tp)
					to = tp.Get("id")
				}
				w.Exec("UPDATE mail_threads SET topic_id = ? WHERE id = ?", to, t.Get("id"))
				mail.EnsureTopic(w, t.Int("id"), user.Lang)
				mail.DropEmptyTopics(w, t.Int("owner_id"))
				// Alone in its new topic, or the one left alone in the old: that topic goes into the conversation's projects.
				mail.TopicFollows(w, t.Int("id"), 0)
				if t.Truthy("topic_id") {
					if left := w.All("SELECT id FROM mail_threads WHERE topic_id = ? AND deleted_at IS NULL", t.Get("topic_id")); len(left) == 1 {
						mail.TopicFollows(w, left[0].Int("id"), 0)
					}
				}
			}
		})
		if b.Truthy("read") || b.Truthy("archived") {
			readNotifications(user, t, at)
		}
		return map[string]any{"topic": w.Get("SELECT topic_id FROM mail_threads WHERE id = ?", t.Get("id")).Get("topic_id")}
	}, api.Area("mail"))

	// A topic: title, star, colour.
	api.Route("PATCH", "/api/mail/topics/:id", func(c *api.Ctx) any {
		w := c.WS
		b := c.Body()
		t := getTopic(w, c.Params["id"], c.User)
		if b.Has("title") {
			w.Exec("UPDATE mail_topics SET title = ? WHERE id = ?", orStr(b.Str("title", 300), t.Str("title")), t.Get("id"))
		}
		if b.Has("starred") {
			w.Exec("UPDATE mail_topics SET starred = ? WHERE id = ?", util.Bool(b.Get("starred")), t.Get("id"))
		}
		if b.Has("hue") {
			w.Exec("UPDATE mail_topics SET hue = ? WHERE id = ?", hueOf(b.Get("hue")), t.Get("id"))
		}
		return nil
	}, api.Area("mail"))

	// Merging: all the topic's conversations move to another one (this one disappears).
	api.Route("POST", "/api/mail/topics/:id/merge", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		from := getTopic(w, c.Params["id"], user)
		into := getTopic(w, c.Body().Get("into"), user)
		if from.Int("id") == into.Int("id") {
			return nil
		}
		sameOwner(from, into)
		w.Tx(func() {
			w.Exec("UPDATE mail_threads SET topic_id = ? WHERE topic_id = ?", into.Get("id"), from.Get("id"))
			w.Exec("INSERT OR IGNORE INTO mail_topic_links (topic_id, kind, target_id) SELECT ?, kind, target_id FROM mail_topic_links WHERE topic_id = ?", into.Get("id"), from.Get("id"))
			mail.DropEmptyTopics(w, from.Int("owner_id"))
		})
		return nil
	}, api.Area("mail"))

	// Moving a topic to another workspace of the user (where they can write mail): conversations, messages and
	// mails written in Organizer, with attachments and log. Each workspace has its own database: the rows are
	// copied there (new ids) and then removed here. The links (items, projects, contacts…) belonged to this
	// workspace: they are dropped and the automatic ones are computed again with the inventory there. An
	// attachment taken from the inventory becomes a file of its own. Conversations in the trash stay here.
	api.Route("POST", "/api/mail/topics/:id/move", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		b := c.Body()
		topic := getTopic(w, c.Params["id"], user)
		// An agent belongs to this workspace only: its topics stay here.
		if topic.Int("owner_id") != user.ID {
			util.Fail(400, "An agent's topic stays in its workspace")
		}
		if util.JSNumber(b.Get("ws")) == float64(user.WorkspaceID) {
			util.Fail(400, "The topic is already in this workspace")
		}
		dest, ok := findMember(mailWorkspaces(user, "write"), b.Get("ws"))
		if !ok {
			util.Fail(404, "Workspace not found, or you cannot write mail there")
		}
		threads := w.All("SELECT * FROM mail_threads WHERE topic_id = ? AND deleted_at IS NULL ORDER BY id", topic.Get("id"))
		tids := db.Ints(threads, "id")
		msgs := w.All("SELECT * FROM mail_messages WHERE thread_id IN " + inIds(tids) + " ORDER BY id")
		ents := w.All("SELECT * FROM entries WHERE thread_id IN " + inIds(tids) + " ORDER BY id")
		eids := db.Ints(ents, "id")
		atts := w.All(`SELECT a.*, d.stored AS doc_stored FROM mail_attachments a LEFT JOIN documents d ON d.id = a.doc_id
    WHERE a.entry_id IN ` + inIds(eids) + " ORDER BY a.id")
		logs := w.All("SELECT * FROM entry_log WHERE entry_id IN " + inIds(eids) + " ORDER BY id")

		dw := dest.scope()
		var moved int64
		dw.Tx(func() {
			// The people there (whoever wrote a log line or uploaded an attachment and is not in that workspace: nobody).
			known := func(v any) any {
				if v != nil && dw.Get("SELECT 1 FROM users WHERE id = ?", v) != nil {
					return v
				}
				return nil
			}
			mapped := func(m map[int64]int64, v any) any {
				if id, ok := m[toID(v)]; ok && v != nil {
					return id
				}
				return nil
			}
			moved = insertRow(dw, "mail_topics", omit(topic, "id").Set("id", dw.FreshID("mail_topics")).Set("shared_all", 0))
			// Shared with people of this workspace: not with those over there (the shares here go with the threads).
			tmap := map[int64]int64{}
			for _, t := range threads {
				tmap[t.Int("id")] = insertRow(dw, "mail_threads", omit(t, "id").Set("id", dw.FreshID("mail_threads")).Set("topic_id", moved).Set("shared_all", 0))
			}
			emap := map[int64]int64{}
			for _, e := range ents {
				emap[e.Int("id")] = insertRow(dw, "entries", omit(e, "id", "project_id", "parent_id", "assignee_id", "mail_thread", "reply_to").
					Set("thread_id", tmap[e.Int("thread_id")]).Set("created_by", known(e.Get("created_by"))).Set("deleted_by", known(e.Get("deleted_by"))))
			}
			mmap := map[int64]int64{}
			for _, m := range msgs {
				mmap[m.Int("id")] = insertRow(dw, "mail_messages", omit(m, "id").Set("thread_id", tmap[m.Int("thread_id")]).Set("entry_id", mapped(emap, m.Get("entry_id"))))
			}
			for _, e := range ents {
				if e.Truthy("reply_to") {
					dw.Exec("UPDATE entries SET reply_to = ? WHERE id = ?", mapped(mmap, e.Get("reply_to")), emap[e.Int("id")])
				}
			}
			for _, a := range atts {
				stored := a.Get("stored")
				if a.Truthy("doc_id") && a.Truthy("doc_stored") {
					if data, err := os.ReadFile(documents.FileOf(a.Str("doc_stored"))); err == nil {
						name := documents.RandomName()
						if err := os.WriteFile(documents.FileOf(name), data, 0o644); err != nil {
							panic(err)
						}
						stored = name
					}
				}
				if util.Truthy(stored) {
					insertRow(dw, "mail_attachments", omit(a, "id", "doc_id", "doc_stored").Set("entry_id", emap[a.Int("entry_id")]).
						Set("stored", stored).Set("created_by", known(a.Get("created_by"))))
				}
			}
			for _, l := range logs {
				insertRow(dw, "entry_log", omit(l, "id").Set("entry_id", emap[l.Int("entry_id")]).Set("user_id", known(l.Get("user_id"))))
			}
			for _, t := range threads {
				mail.RelinkThread(dw, tmap[t.Int("id")])
			}
			for _, e := range ents {
				entries.SyncEntryItems(dw, emap[e.Int("id")], dest.u)
			}
		})

		w.Tx(func() {
			w.Exec("DELETE FROM mail_outbox WHERE entry_id IN " + inIds(eids))
			w.Exec("DELETE FROM entries WHERE id IN " + inIds(eids))
			w.Exec("DELETE FROM mail_threads WHERE id IN " + inIds(tids))
			mail.DropEmptyTopics(w, user.ID)
		})
		events.Bump(user.ID, dest.id())
		return map[string]any{"ws": dest.id(), "name": dest.ws.Get("name"), "topic": moved}
	}, api.Area("mail"))

	// Search in the person's mail (for "[[" and the filter): the conversations where every word is found in a
	// message (subject, full text, addresses and names), in the conversation's subject or in its topic's title. A
	// word that is the name of an address-book contact also searches their addresses.
	api.Route("GET", "/api/mail/search", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		var words []string
		for _, s := range spacesRe.Split(mail.JSLower(c.Query["q"]), -1) {
			if util.Len16(s) >= 2 {
				words = append(words, s)
			}
		}
		if len(words) > 8 {
			words = words[:8]
		}
		if len(words) == 0 {
			return []any{}
		}
		like := func(s string) string { return "%" + likeEscape.Replace(s) + "%" }
		var ids []int64
		for i, word := range words {
			emails := db.Strs(w.All(`SELECT lower(c.email) AS e FROM contacts c WHERE c.deleted_at IS NULL AND c.email != '' AND `+vis.CVIS_ANY+`
      AND lower(c.name) LIKE $w ESCAPE '\'`, db.P{"uid": user.ID, "w": like(word)}), "e")
			p := db.P{"uid": user.ID, "w": like(word)}
			var extra strings.Builder
			for k, e := range emails {
				name := "e" + util.JSString(k)
				extra.WriteString(" OR lower(from_addr || ' ' || to_addr || ' ' || cc) LIKE $" + name)
				p[name] = "%" + e + "%"
			}
			found := db.Ints(w.All(`SELECT t.id FROM mail_threads t LEFT JOIN mail_topics p ON p.id = t.topic_id
      WHERE `+vis.TVIS_ANY+` AND t.deleted_at IS NULL AND (lower(t.subject) LIKE $w ESCAPE '\' OR lower(p.title) LIKE $w ESCAPE '\'
        OR t.id IN (SELECT thread_id FROM mail_messages WHERE lower(subject || ' ' || from_addr || ' ' || to_addr || ' ' || cc || ' ' || body) LIKE $w ESCAPE '\'
          `+extra.String()+`))`, p), "id")
			if i == 0 {
				ids = uniq(found)
			} else {
				has := map[int64]bool{}
				for _, id := range found {
					has[id] = true
				}
				var keep []int64
				for _, id := range ids {
					if has[id] {
						keep = append(keep, id)
					}
				}
				ids = keep
			}
			if len(ids) == 0 {
				return []any{}
			}
		}
		return db.Ints(w.All("SELECT id FROM mail_threads WHERE id IN (SELECT value FROM json_each(?)) ORDER BY last_at DESC LIMIT 30", util.JSON(ids)), "id")
	}, api.Area("mail"), api.Quiet)

	// A single message, for the preview of one of its attachments (page title and way back to the conversation).
	api.Route("GET", "/api/mail/messages/:id", func(c *api.Ctx) any {
		m := getMessage(c)
		t := seeThread(c.WS, m.Get("thread_id"), c.User)
		return db.NewRow("id", m.Get("id"), "thread_id", t.Get("id"), "topic_id", t.Get("topic_id"), "subject", m.Get("subject"),
			"from_addr", m.Get("from_addr"), "date", m.Get("date"), "attachments", parseMsg(m.Clone()).Get("attachments"))
	}, api.Area("mail"))

	// A message read or unread (opening it in the tree reads it). In a conversation shared with them nothing
	// changes: read or not is the owner's.
	api.Route("PATCH", "/api/mail/messages/:id", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		b := c.Body()
		m := getMessage(c)
		t := seeThread(w, m.Get("thread_id"), user)
		if t.Int("owner_id") != user.ID {
			return nil
		}
		if b.Has("read") {
			var v any
			if b.Truthy("read") {
				v = orStr(m.Str("read_at"), util.Now())
			}
			w.Exec("UPDATE mail_messages SET read_at = ? WHERE id = ?", v, m.Get("id"))
			if m.Str("direction") == "in" && b.Truthy("read") != m.Truthy("read_at") {
				queueReads(user.ID, []string{m.Str("message_id")}, b.Truthy("read"))
			}
		}
		if b.Truthy("read") && w.Get("SELECT 1 FROM mail_messages WHERE thread_id = ? AND direction = 'in' AND read_at IS NULL", t.Get("id")) == nil {
			readNotifications(user, t, util.Now())
		}
		return nil
	}, api.Area("mail"))

	// To the trash, with the mails written in Organizer that belong to it (they come back together with Restore).
	// In Thunderbird the mails stay; if it passes them again, the messages already seen do not reopen it.
	api.Route("DELETE", "/api/mail/threads/:id", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		t := getThread(w, c.Params["id"], user)
		at := util.Now()
		w.Tx(func() { trashThread(w, t, user, at) })
		readNotifications(user, t, at)
		return nil
	}, api.Area("mail"))

	// A topic to the trash: each of its conversations goes there (and is restored on its own, in a new topic).
	api.Route("DELETE", "/api/mail/topics/:id", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		topic := getTopic(w, c.Params["id"], user)
		at := util.Now()
		threads := w.All("SELECT * FROM mail_threads WHERE topic_id = ? AND deleted_at IS NULL", topic.Get("id"))
		w.Tx(func() {
			for _, t := range threads {
				trashThread(w, t, user, at)
			}
		})
		for _, t := range threads {
			readNotifications(user, t, at)
		}
		return nil
	}, api.Area("mail"))

	// Links picked by hand: items, documents, projects, contacts, entries (like the [[…]] and the #codes).
	// Adding one: whoever sees the conversation (or the topic) and may write in the mail area — its owner, and
	// those it is shared with, agents included. Taking one away hides it for the owner too: only the
	// owner, or one of the owner's agents that sees their things (actsFor).
	api.Route("POST", "/api/mail/threads/:id/links", func(c *api.Ctx) any {
		w := c.WS
		b := c.Body()
		t := seeThread(w, c.Params["id"], c.User)
		kind, id := linkTarget(w, b)
		w.Exec("INSERT INTO mail_thread_links (thread_id, kind, target_id) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET auto = 0, hidden = 0", t.Get("id"), kind, id)
		if kind == "progetto" {
			mail.TopicFollows(w, t.Int("id"), int64(id))
		}
		return nil
	}, api.Area("mail"))

	// Links of the whole topic (e.g. to its project), besides those of the conversations.
	api.Route("POST", "/api/mail/topics/:id/links", func(c *api.Ctx) any {
		w := c.WS
		b := c.Body()
		t := seeTopic(w, c.Params["id"], c.User)
		kind, id := linkTarget(w, b)
		w.Exec("INSERT OR IGNORE INTO mail_topic_links (topic_id, kind, target_id) VALUES (?, ?, ?)", t.Get("id"), kind, id)
		return nil
	}, api.Area("mail"))

	api.Route("DELETE", "/api/mail/topics/:id/links/:kind/:target", func(c *api.Ctx) any {
		w := c.WS
		t := seeTopic(w, c.Params["id"], c.User)
		mayUnlink(w, c.User, t.Int("owner_id"))
		w.Exec("DELETE FROM mail_topic_links WHERE topic_id = ? AND kind = ? AND target_id = ?", t.Get("id"), c.Params["kind"], util.Num(c.Params["target"]))
		return nil
	}, api.Area("mail"))

	// Removing a link, even automatic or mentioned in a mail written here: it stays hidden and does not come back.
	api.Route("DELETE", "/api/mail/threads/:id/links/:kind/:target", func(c *api.Ctx) any {
		w := c.WS
		t := seeThread(w, c.Params["id"], c.User)
		mayUnlink(w, c.User, t.Int("owner_id"))
		if _, ok := threadLink[c.Params["kind"]]; !ok {
			util.Fail(400, "Invalid link kind")
		}
		w.Exec(`INSERT INTO mail_thread_links (thread_id, kind, target_id, auto, hidden) VALUES (?, ?, ?, 1, 1)
    ON CONFLICT DO UPDATE SET hidden = 1`, t.Get("id"), c.Params["kind"], util.Num(c.Params["target"]))
		return nil
	}, api.Area("mail"))

	// "Reply" (or "all") on a message of the conversation.
	api.Route("POST", "/api/mail/messages/:id/reply", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		b := c.Body()
		m := getMessage(c)
		t := seeThread(w, m.Get("thread_id"), user)
		var id int64
		w.Tx(func() {
			// The addresses to leave out are the owner's: the mail leaves from them.
			to, cc := replyAddresses(m, b.Truthy("all"), t.Int("owner_id"))
			id = insertReply(w, user, t, reply{contact: to, cc: cc, subject: re(orStr(m.Str("subject"), t.Str("subject"))), replyTo: m.Get("id")})
		})
		return draftReady(w, user, t, id)
	}, api.Area("mail"))

	// A new mail in the conversation, to whoever was in it (without replying to a specific message).
	api.Route("POST", "/api/mail/threads/:id/draft", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		t := seeThread(w, c.Params["id"], user)
		last := w.Get("SELECT * FROM mail_messages WHERE thread_id = ? ORDER BY date DESC", t.Get("id"))
		var id int64
		w.Tx(func() {
			f := reply{subject: re(t.Str("subject"))}
			if last != nil {
				f.contact, f.cc = replyAddresses(last, true, t.Int("owner_id"))
			}
			id = insertReply(w, user, t, f)
		})
		return draftReady(w, user, t, id)
	}, api.Area("mail"))

	// "New mail" on a topic's page: a new conversation in the topic, with an empty draft.
	api.Route("POST", "/api/mail/topics/:id/draft", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		topic := getTopic(w, c.Params["id"], user)
		var id int64
		w.Tx(func() {
			at := util.Now()
			title := c.Tr("New mail")
			tid := mail.NewThread(w, topic.Int("owner_id"), title, at, topic.Int("id"), user.Lang)
			id = w.Exec("INSERT INTO entries (kind, title, thread_id, created_by, created_at, updated_at) VALUES ('mail', ?, ?, ?, ?, ?)",
				title, tid, user.ID, at, at).LastInsertID
		})
		return map[string]any{"id": id}
	}, api.Area("mail"))
}

func getMessage(c *api.Ctx) *db.Row {
	m := c.WS.Get("SELECT * FROM mail_messages WHERE id = ?", util.Num(c.Params["id"]))
	if m == nil {
		util.Fail(404, "Message not found")
	}
	return m
}

var (
	spacesRe   = regexp.MustCompile(util.JSSpace + "+")
	likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
)

// toID is a row's id value (int64, or the float64 of a JSON body) as an int64.
func toID(v any) int64 {
	if n, ok := v.(int64); ok {
		return n
	}
	return int64(util.JSNumber(v))
}

func uniq(ids []int64) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
