package mcp

import (
	"fmt"
	"net/url"
	"strings"

	"organizer/internal/db"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// Mail: conversations read as the app shows them (the person's own, and those shared with them; an agent its owner's
// by its scope), and drafts. Nobody sends mail from here: a draft is a mail entry, shared with whoever sends it from
// their mail client (an agent's with its owner: 0.35.0-rc.3's hand-over, the conversation becomes the sender's).

func init() {
	register(&Tool{
		Name: "mail_thread_list", Title: "List mail conversations", Area: "mail",
		Description: joinLines(
			"Mail conversations you see, the most recent first: subject, last message date, how many messages. q searches the full text",
			"(subject, bodies, addresses, names of address-book contacts) like the app. archived includes the archived ones.",
			`Example: {"q": "relay quote acme"}`),
		Props: map[string]any{"q": sProp("Words to find."), "archived": bProp("Include archived conversations."), "limit": limitProp(30, 200)},
		Run:   mailThreadList,
	}, &Tool{
		Name: "mail_thread_get", Title: "Read a mail conversation", Area: "mail",
		Description: joinLines(
			"A conversation with its messages, oldest first (from, to, cc, date, subject, text, attachments' names) and the mails written",
			"in Organizer for it (drafts, sent). Long bodies are cut at max_body_chars (default 4000) each.",
			`Example: {"id": 15}`),
		Props:    map[string]any{"id": iProp("The conversation."), "max_body_chars": iProp("Per message (default 4000).")},
		Required: []string{"id"},
		Run:      mailThreadGet,
	}, &Tool{
		Name: "mail_draft_create", Title: "Write a mail draft", Area: "mail", Action: "write",
		Description: joinLines(
			"Writes a mail as a draft; it is never sent from here. A new mail (to, subject, body), a reply in a conversation (thread_id: to",
			"whoever wrote last) or to one message (message_id, all for reply-all). An agent's draft is shared with its owner, who is",
			"notified and sends it from their mail client; a person may share it with share_with (a username).",
			`Example: {"to": "anna@example.com", "subject": "Quote for 20 relay boards", "body": "Hello Anna,\n..."}  ·  {"thread_id": 15, "body": "Thanks, confirmed."}`),
		Props: map[string]any{"to": sProp("Recipients (addresses, comma separated; or an address-book name)."), "cc": sProp("Cc."),
			"subject": sProp("Subject (a new mail)."), "body": sProp("The text."), "thread_id": iProp("Reply in this conversation."),
			"message_id": iProp("Reply to this message of a conversation."), "all": bProp("With message_id: reply to all."),
			"share_with": sProp("A username to share the draft with (a person's tool; an agent's goes to its owner).")},
		Required: []string{"body"},
		Run:      mailDraftCreate,
	})
}

func threadBrief(w *db.WS, t *db.Row) map[string]any {
	out := pick(t, "id", "subject", "topic_id", "last_at", "archived_at")
	out["link"] = threadLink(t.Get("id"))
	if t.Truthy("starred") {
		out["starred"] = true
	}
	out["messages"] = w.Get("SELECT COUNT(*) AS n FROM mail_messages WHERE thread_id = ?", t.Get("id")).Int("n")
	out["owner"] = userBrief(w, t.Int("owner_id"))["username"]
	return out
}

func mailThreadList(x *Call) any {
	limit := x.limit(30, 200)
	p := x.uid()
	where := "t.deleted_at IS NULL AND " + vis.TVIS_ANY
	if !x.boolArg("archived") {
		where += " AND t.archived_at IS NULL"
	}
	if q := x.str("q", 200); q != "" {
		ids, _ := x.route("GET", "/api/mail/search?"+url.Values{"q": {q}}.Encode(), nil).([]any)
		if len(ids) == 0 {
			return map[string]any{"threads": []any{}}
		}
		p["ids"] = util.JSON(ids)
		where += " AND t.id IN (SELECT value FROM json_each($ids))"
	}
	p["lim"] = limit
	out := []any{}
	for _, t := range x.W.All("SELECT t.* FROM mail_threads t WHERE "+where+" ORDER BY t.last_at DESC LIMIT $lim", p) {
		out = append(out, threadBrief(x.W, t))
	}
	return map[string]any{"threads": out}
}

func mailThreadGet(x *Call) any {
	t := obj(x.route("GET", fmt.Sprintf("/api/mail/threads/%d", int64(x.num("id"))), nil))
	max := int(x.num("max_body_chars"))
	if x.num("max_body_chars") != x.num("max_body_chars") || max <= 0 {
		max = 4000
	}
	out := pickMap(t, "id", "subject", "topic_id", "last_at", "archived_at")
	out["link"] = threadLink(t["id"])
	msgs := []any{}
	list, _ := t["messages"].([]any)
	for _, v := range list {
		m, _ := v.(map[string]any)
		row := pickMap(m, "id", "direction", "from_addr", "to_addr", "cc", "subject", "date")
		body, _ := m["body"].(string)
		if r := []rune(body); len(r) > max {
			body = string(r[:max]) + "…[cut]"
		}
		row["text"] = body
		if atts, ok := m["attachments"].([]any); ok && len(atts) > 0 {
			var names []string
			for _, a := range atts {
				if am, ok := a.(map[string]any); ok {
					names = append(names, util.JSString(am["name"]))
				}
			}
			row["attachments"] = strings.Join(names, ", ")
		}
		msgs = append(msgs, row)
	}
	out["messages"] = msgs
	if es, ok := t["entries"].([]any); ok && len(es) > 0 {
		drafts := []any{}
		for _, v := range es {
			e, _ := v.(map[string]any)
			d := pickMap(e, "id", "title", "contact", "done_at")
			d["link"] = entryLink(e["id"])
			drafts = append(drafts, d)
		}
		out["organizer_mails"] = drafts
	}
	return out
}

func mailDraftCreate(x *Call) any {
	var id any
	fields := map[string]any{"notes": x.Args.Get("body")}
	switch {
	case x.Args.Truthy("message_id"):
		id = obj(x.route("POST", fmt.Sprintf("/api/mail/messages/%d/reply", int64(x.num("message_id"))), map[string]any{"all": x.boolArg("all")}))["id"]
	case x.Args.Truthy("thread_id"):
		id = obj(x.route("POST", fmt.Sprintf("/api/mail/threads/%d/draft", int64(x.num("thread_id"))), map[string]any{}))["id"]
	default:
		subject := x.str("subject", 300)
		if subject == "" || x.str("to", 1000) == "" {
			util.Fail(400, "A new mail needs to and subject (or reply with thread_id or message_id)")
		}
		id = obj(x.route("POST", "/api/entries", map[string]any{"kind": "mail", "text": subject}))["id"]
		fields["mail_subject"] = subject
	}
	if v := x.str("to", 1000); v != "" {
		fields["contact"] = v
	}
	if v := x.str("cc", 1000); v != "" {
		fields["mail_cc"] = v
	}
	x.route("PATCH", fmt.Sprintf("/api/entries/%v", id), fields)
	out := map[string]any{"id": id, "link": entryLink(id)}
	// Who sends it: an agent's owner; for a person, whoever they name.
	var to int64
	if x.A != nil {
		to = x.A.OwnerID
	} else if who := x.str("share_with", 100); who != "" {
		to = member(x, who).Int("id")
	}
	if to != 0 {
		e := x.W.Get("SELECT created_by FROM entries WHERE id = ?", id)
		if x.W.Get("SELECT 1 FROM shares WHERE kind = 'entry' AND obj_id = ? AND user_id = ?", id, to) == nil && e.Int("created_by") == x.U.ID {
			users := []any{to}
			for _, r := range x.W.All("SELECT user_id FROM shares WHERE kind = 'entry' AND obj_id = ?", id) {
				users = append(users, r.Get("user_id"))
			}
			x.route("PUT", fmt.Sprintf("/api/shares/entry/%v", id), map[string]any{"users": users, "all": false})
		}
		out["shared_with"] = userBrief(x.W, to)["username"]
		out["next"] = "A draft: " + util.JSString(out["shared_with"]) + " sends it from their mail client."
	}
	return out
}
