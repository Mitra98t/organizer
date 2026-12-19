package mail

// Contract: mail. The app's side (mails written in Organizer, their attachments, the .eml, the package for the local
// helper, conversations and topics) and the Thunderbird extension's side (thunderbird/background.js: the event
// stream, the outbox, sent and incoming mails, the queues it reads). The payloads below are those the extension
// sends. (test/contract-mail.test.js)

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"testing"

	. "organizer/contract"
)

var (
	threadKeys = []string{"archived_at", "created_at", "deleted_at", "deleted_by", "hue", "id", "last_at", "owner_id", "shared_all", "starred",
		"subject", "topic_id"}
	messageKeys = []string{"attachments", "cc", "created_at", "date", "direction", "entry_id", "from_addr", "id", "in_reply_to", "message_id",
		"read_at", "refs", "subject", "thread_id", "to_addr", "body"}
	topicKeys = []string{"created_at", "hue", "id", "owner_id", "shared_all", "starred", "title"}
)

func TestMail(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	anna := srv.AddUser(t, "anna")
	tb := srv.Token(t, "thunderbird", "", nil) // fede's token in the extension
	req := func(t *testing.T, method, p string, body any, opts ...Opt) Res {
		t.Helper()
		return srv.JSON(t, method, p, body, opts...)
	}
	sync := func(t *testing.T, cookie ...string) Res {
		t.Helper()
		c := srv.Cookie
		if len(cookie) > 0 {
			c = cookie[0]
		}
		return req(t, "GET", "/sync", nil, Cookie(c))
	}
	ext := []Opt{Token(tb), Header("X-Organizer-Ext", "1.9")}
	// What the extension sends for a mail (thunderbird/background.js, pass()).
	incoming := func(t *testing.T, m map[string]any) Res {
		t.Helper()
		b := map[string]any{"in_reply_to": nil, "references": []any{}, "to": "fede@example.com", "cc": "", "date": nowISO(), "body": "",
			"inbox": true, "direction": "in", "ws": nil, "attachments": []any{}}
		for k, v := range m {
			b[k] = v
		}
		return req(t, "POST", "/mail/incoming", b, ext...)
	}
	// The extension's event stream (it uses fetch with the token, the header says its version).
	extStream := func(t *testing.T) *stream {
		t.Helper()
		res := srv.Call(t, "GET", "/api/mail/stream", nil, ext...)
		Equal(t, res.StatusCode, 200, "stream status")
		Match(t, res.Header.Get("Content-Type"), `^text/event-stream`, "stream content-type")
		return readStream(res)
	}
	body := func(t *testing.T, method, p string, opts ...Opt) string {
		t.Helper()
		res := srv.Call(t, method, p, nil, opts...)
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return string(data)
	}
	itemID := func(t *testing.T) float64 {
		t.Helper()
		n, _ := Find(sync(t).Get("items"), "code", "SCH-042")["id"].(float64)
		return n
	}

	ws := sync(t).Num("workspace", "id") // fede's workspace
	req(t, "POST", "/items", map[string]any{"code": "SCH-042", "name": "Motor board"})

	t.Run("a mail written in the app: attachments, .eml, the package for the local helper", func(t *testing.T) {
		id := req(t, "POST", "/entries", map[string]any{"text": "m: quote for SCH-042 >buyer@example.com"}).Num("id")
		req(t, "PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"notes": "Hello,\nthe quote is attached.", "mail_cc": "boss@example.com"})
		item := itemID(t)
		doc := req(t, "POST", fmt.Sprintf("/items/%v/docs?name=sch042.pdf&kind=datasheet", item), nil, Raw("%PDF-1.4 sheet", "application/pdf")).Num("id")

		file := req(t, "POST", fmt.Sprintf("/entries/%v/attachments?name=quote.txt", id), nil, Raw("the quote", "text/plain"))
		HasKeys(t, file.Body, []string{"id"})
		fromDoc := req(t, "POST", fmt.Sprintf("/entries/%v/attachments", id), map[string]any{"doc_id": doc})
		HasKeys(t, fromDoc.Body, []string{"id"})
		IsError(t, req(t, "POST", fmt.Sprintf("/entries/%v/attachments", id), map[string]any{"doc_id": 999999}), 404,
			"Document not found (external links cannot be attached)")
		atts := filter(sync(t).Get("attachments"), func(a map[string]any) bool { return a["entry_id"] == id })
		Equal(t, pick(toList(atts), "id", "doc_id", "filename", "mime", "size"),
			[]any{[]any{file.Num("id"), nil, "quote.txt", "text/plain", 9}, []any{fromDoc.Num("id"), doc, "sch042.pdf", "application/pdf", 14}})
		e := req(t, "GET", fmt.Sprintf("/entries/%v", id), nil)
		for _, a := range e.List("attachments") {
			HasKeys(t, a, []string{"doc_id", "filename", "id", "mime", "size"}, "attachments[]")
		}

		r := srv.Call(t, "GET", fmt.Sprintf("/attachments/%v/file", file.Num("id")), nil)
		data, _ := io.ReadAll(r.Body)
		r.Body.Close()
		Equal(t, r.Header.Get("Content-Type"), "application/octet-stream")
		Match(t, r.Header.Get("Content-Disposition"), `^attachment; filename="quote\.txt"`)
		Equal(t, string(data), "the quote")
		Equal(t, body(t, "GET", fmt.Sprintf("/attachments/%v/file", fromDoc.Num("id"))), "%PDF-1.4 sheet")

		// The .eml: recipients, subject, unsent.
		r = srv.Call(t, "GET", fmt.Sprintf("/entries/%v/eml", id), nil)
		data, _ = io.ReadAll(r.Body)
		r.Body.Close()
		Equal(t, r.Header.Get("Content-Type"), "message/rfc822")
		Match(t, r.Header.Get("Content-Disposition"), `^attachment; filename=".+\.eml"`)
		eml := string(data)
		Match(t, eml, `^To: buyer@example\.com\r\nCc: boss@example\.com\r\nSubject: quote for SCH-042\r\nX-Unsent: 1\r\n`)
		Match(t, eml, `filename="quote\.txt"`)

		// "Send" with the local helper: a token (workspace x random), the package read without a session.
		send := req(t, "POST", fmt.Sprintf("/entries/%v/send", id), nil)
		HasKeys(t, send.Body, []string{"token"})
		token := send.Str("token")
		Match(t, token, fmt.Sprintf(`^%vx[\w-]+$`, ws))
		pkg := func(p string) (string, string) {
			res := srv.Call(t, "GET", fmt.Sprintf("/mailpkg/%s/%s", token, p), nil, NoCookie)
			defer res.Body.Close()
			d, _ := io.ReadAll(res.Body)
			return res.Header.Get("Content-Type"), string(d)
		}
		ct, text := pkg("manifest")
		Match(t, ct, `^text/plain`)
		Equal(t, text, "TO\tbuyer@example.com\nCC\tboss@example.com\nSUBJECT\tquote for SCH-042\nATTACH\t1\tquote.txt\nATTACH\t2\tsch042.pdf\n")
		ct, text = pkg("body")
		Match(t, ct, `^text/html`)
		Match(t, text, `<body>Hello,<br>\nthe quote is attached\.</body>`)
		_, text = pkg("file/1")
		Equal(t, text, "the quote")
		_, text = pkg("file/2")
		Equal(t, text, "%PDF-1.4 sheet")
		IsError(t, req(t, "GET", fmt.Sprintf("/mailpkg/%s/file/3", token), nil, NoCookie), 404, "No such attachment")
		IsError(t, req(t, "GET", fmt.Sprintf("/mailpkg/%vxnot-a-token/manifest", ws), nil, NoCookie), 404, `Link expired: press "Send" again`)

		// Removed: gone from the mail.
		Equal(t, req(t, "DELETE", fmt.Sprintf("/attachments/%v", file.Num("id")), nil).Status, 204)
		Equal(t, ids(toList(filter(sync(t).Get("attachments"), func(a map[string]any) bool { return a["entry_id"] == id }))), []any{fromDoc.Num("id")})
		IsError(t, req(t, "GET", fmt.Sprintf("/attachments/%v/file", file.Num("id")), nil), 404, "Attachment not found")
		IsError(t, req(t, "DELETE", fmt.Sprintf("/attachments/%v", fromDoc.Num("id")), nil, Cookie(anna.Cookie)), 404, "Entry not found") // not hers
	})

	t.Run("Thunderbird: connected, a mail to open (outbox), claimed once, its attachment, sent, the reply closes the wait", func(t *testing.T) {
		id := req(t, "POST", "/entries", map[string]any{"text": "m: delivery date for the boards >buyer@example.com"}).Num("id")
		req(t, "POST", fmt.Sprintf("/entries/%v/attachments?name=order.csv", id), nil, Raw("code,qty\nSCH-042,10\n", "text/csv"))
		IsError(t, req(t, "POST", fmt.Sprintf("/entries/%v/compose", id), nil), 409, "Thunderbird is not connected: open it and check the Organizer extension")

		func() {
			st := extStream(t)
			defer st.close()
			Until(t, func() bool { return sync(t).Get("mailExt") == true }, "extension connected")
			s := sync(t)
			Equal(t, []any{s.Get("mailExt"), s.Get("mailExtVersion")}, []any{true, "1.9"})
			Equal(t, st.events(), []string{"hello"})

			Equal(t, req(t, "POST", fmt.Sprintf("/entries/%v/compose", id), nil).Status, 204)
			Until(t, func() bool { return st.has("outbox") }, "outbox event")
			outbox := req(t, "GET", "/mail/outbox", nil, Token(tb)).List()
			Equal(t, len(outbox), 1)
			if len(outbox) != 1 {
				return
			}
			o := outbox[0].(map[string]any)
			HasKeys(t, o, []string{"body", "cc", "files", "id", "reply_to", "subject", "to", "ws"}, "outbox[]")
			Equal(t, []any{o["ws"], o["to"], o["cc"], o["subject"], o["body"], o["reply_to"]},
				[]any{ws, "buyer@example.com", "", "delivery date for the boards", "", nil})
			Equal(t, o["files"], []any{map[string]any{"n": 1, "name": "order.csv", "mime": "text/csv"}})
			Equal(t, body(t, "GET", fmt.Sprintf("/mail/outbox/%v/%v/file/1", o["ws"], o["id"]), Token(tb)), "code,qty\nSCH-042,10\n")
			IsError(t, req(t, "GET", fmt.Sprintf("/mail/outbox/%v/%v/file/2", o["ws"], o["id"]), nil, Token(tb)), 404, "No such attachment")
			IsError(t, req(t, "GET", fmt.Sprintf("/mail/outbox/999/%v/file/1", o["id"]), nil, Token(tb)), 404, "Workspace not found")

			Equal(t, req(t, "POST", fmt.Sprintf("/mail/outbox/%v/%v/claim", o["ws"], o["id"]), nil, Token(tb)).Status, 204)
			IsError(t, req(t, "POST", fmt.Sprintf("/mail/outbox/%v/%v/claim", o["ws"], o["id"]), nil, Token(tb)), 409, "Already opened elsewhere")

			// Sent (what the extension posts after onAfterSend).
			sent := req(t, "POST", "/mail/sent", map[string]any{
				"ws": o["ws"], "outbox_id": o["id"], "message_id": "<sent-1@example.com>", "from": "Fede <fede@example.com>", "to": "buyer@example.com",
				"cc": "", "subject": "delivery date for the boards", "date": nowISO(),
			}, Token(tb))
			Equal(t, sent.Status, 204)
			e := req(t, "GET", fmt.Sprintf("/entries/%v", id), nil)
			True(t, IsISO(e.Get("done_at")), "done_at")
			Equal(t, e.Get("awaiting_reply"), 1)
			Equal(t, pick(e.Get("logs"), "text", "system"), []any{[]any{"sent by Thunderbird", 1}})
			out := Find(sync(t).Get("mailMsgs"), "message_id", "sent-1@example.com")
			Equal(t, []any{out["direction"], out["entry_id"], out["thread_id"]}, []any{"out", id, e.Get("thread_id")})
			Equal(t, req(t, "GET", "/mail/outbox", nil, Token(tb)).Body, []any{})
			watched := false
			for _, x := range req(t, "GET", "/mail/watch", nil, Token(tb)).List() {
				watched = watched || x == "sent-1@example.com"
			}
			True(t, watched, "sent-1 is watched")

			// The reply arrives: into the same conversation, the wait is over, fede is told.
			reply := incoming(t, map[string]any{"message_id": "<reply-1@example.com>", "in_reply_to": "<sent-1@example.com>",
				"references": []any{"<sent-1@example.com>"}, "from": "Buyer <buyer@example.com>", "subject": "Re: delivery date for the boards",
				"body": "Next Friday."})
			Equal(t, reply.Body, map[string]any{"matched": true, "thread": e.Get("thread_id"), "missing": []any{}})
			Equal(t, req(t, "GET", fmt.Sprintf("/entries/%v", id), nil).Get("awaiting_reply"), 0)
			n := req(t, "GET", "/notifications?unread=1", nil).Obj(0)
			Equal(t, []any{n["kind"], n["title"], n["body"]}, []any{"mail", "Mail from Buyer", "Re: delivery date for the boards"})
		}()
		Until(t, func() bool { return sync(t).Get("mailExt") != true }, "extension disconnected")
	})

	t.Run("incoming mail: a new conversation in a topic of its own; what is missing; not followed without inbox", func(t *testing.T) {
		r := incoming(t, map[string]any{"message_id": "<new-1@example.com>", "from": "Lab <lab@example.com>", "subject": "Calibration of SCH-042",
			"body": "Results attached.", "references": []any{"<older-1@example.com>"},
			"attachments": []any{map[string]any{"name": "results.pdf", "part": "1.2", "size": 1234, "type": "application/pdf"}}})
		HasKeys(t, r.Body, []string{"matched", "missing", "thread"})
		Equal(t, r.Get("matched"), true)
		Equal(t, r.Get("missing"), []any{"older-1@example.com"}) // the extension sends it again with history: true
		thread := r.Num("thread")
		old := incoming(t, map[string]any{"message_id": "<older-1@example.com>", "from": "Fede <fede@example.com>", "subject": "Calibration of SCH-042",
			"direction": "out", "history": true, "thread": thread, "inbox": false, "date": "2026-10-01T10:00:00.000Z"})
		Equal(t, old.Body, map[string]any{"matched": true, "thread": thread, "missing": []any{}})
		// Without inbox and replying to nothing known: not taken.
		Equal(t, incoming(t, map[string]any{"message_id": "<spam-1@example.com>", "from": "x@example.com", "subject": "Offer", "inbox": false}).Body,
			map[string]any{"matched": false, "missing": []any{}})
		IsError(t, incoming(t, map[string]any{"message_id": ""}), 400, "Missing Message-ID")

		th := req(t, "GET", fmt.Sprintf("/mail/threads/%v", thread), nil)
		HasKeys(t, th.Body, append(append([]string{}, threadKeys...), "entries", "messages"), "thread")
		Equal(t, []any{th.Get("subject"), th.Get("owner_id"), th.Get("archived_at"), th.Get("starred")},
			[]any{"Calibration of SCH-042", srv.User["id"], nil, 0})
		for _, m := range th.List("messages") {
			HasKeys(t, m, messageKeys, "messages[]")
		}
		Equal(t, pick(th.Get("messages"), "message_id", "direction"), []any{[]any{"older-1@example.com", "out"}, []any{"new-1@example.com", "in"}})
		msg := th.Obj("messages", 1)
		Equal(t, msg["attachments"], []any{map[string]any{"name": "results.pdf", "part": "1.2", "size": 1234, "type": "application/pdf"}})
		var refs any
		refsText, _ := msg["refs"].(string)
		if err := json.Unmarshal([]byte(refsText), &refs); err != nil {
			t.Errorf("refs is not JSON: %q", refsText)
		}
		Equal(t, refs, []any{"older-1@example.com"})
		Equal(t, msg["read_at"], nil)
		// The code in the mail links the item.
		item := itemID(t)
		True(t, some(sync(t).Get("threadLinks"), func(l map[string]any) bool {
			return l["thread_id"] == thread && l["kind"] == "articolo" && l["target_id"] == item && l["auto"] == 1.0
		}), "the item is linked")

		topic := req(t, "GET", fmt.Sprintf("/mail/topics/%v", th.Get("topic_id")), nil)
		HasKeys(t, topic.Body, append(append([]string{}, topicKeys...), "threads"), "topic")
		Equal(t, ids(topic.Get("threads")), []any{thread})
		one := req(t, "GET", fmt.Sprintf("/mail/messages/%v", msg["id"]), nil)
		Equal(t, one.Body, map[string]any{"id": msg["id"], "thread_id": thread, "topic_id": th.Get("topic_id"), "subject": "Calibration of SCH-042",
			"from_addr": "Lab <lab@example.com>", "date": msg["date"], "attachments": msg["attachments"]})
		Equal(t, req(t, "GET", "/mail/search?q=calibration%20results", nil).Body, []any{thread})
		Equal(t, req(t, "GET", "/mail/search?q=nothing-here", nil).Body, []any{})
		// Private: anna does not see it.
		IsError(t, req(t, "GET", fmt.Sprintf("/mail/threads/%v", thread), nil, Cookie(anna.Cookie)), 404, "Thread not found")
		True(t, !some(sync(t, anna.Cookie).Get("mailThreads"), func(x map[string]any) bool { return x["id"] == thread }), "anna does not see it")
	})

	t.Run("conversations and topics: read, starred, renamed, coloured, archived, linked, drafts and replies, deleted with their topic", func(t *testing.T) {
		thread := incoming(t, map[string]any{"message_id": "<q-1@example.com>", "from": "Paolo <paolo@example.com>",
			"to": "fede@example.com, anna@example.com", "subject": "Questions on the rover", "body": "A few questions."}).Num("thread")
		msg := req(t, "GET", fmt.Sprintf("/mail/threads/%v", thread), nil).Obj("messages", 0)
		msgID := msg["id"]
		threadOf := func(s Res, id any) map[string]any { return Find(s.Get("mailThreads"), "id", id) }

		r := req(t, "PATCH", fmt.Sprintf("/mail/threads/%v", thread), map[string]any{"read": true, "starred": true, "hue": 200, "subject": "Rover questions"})
		HasKeys(t, r.Body, []string{"topic"})
		th := threadOf(sync(t), thread)
		Equal(t, []any{th["starred"], th["hue"], th["subject"]}, []any{1, 200, "Rover questions"})
		True(t, Find(sync(t).Get("mailMsgs"), "id", msgID)["read_at"] != nil, "read")
		Equal(t, req(t, "PATCH", fmt.Sprintf("/mail/messages/%v", msgID), map[string]any{"read": false}).Status, 204)
		Equal(t, Find(sync(t).Get("mailMsgs"), "id", msgID)["read_at"], nil)
		// Read in Organizer = read in Thunderbird: the extension takes the queue once.
		req(t, "PATCH", fmt.Sprintf("/mail/messages/%v", msgID), map[string]any{"read": true})
		reads := req(t, "GET", "/mail/reads", nil, Token(tb)).List()
		var last any
		if len(reads) > 0 {
			last = reads[len(reads)-1]
		}
		Equal(t, last, []any{"q-1@example.com", true})
		Equal(t, req(t, "GET", "/mail/reads", nil, Token(tb)).Body, []any{})
		req(t, "PATCH", fmt.Sprintf("/mail/threads/%v", thread), map[string]any{"archived": true})
		True(t, IsISO(threadOf(sync(t), thread)["archived_at"]), "archived_at")
		req(t, "PATCH", fmt.Sprintf("/mail/threads/%v", thread), map[string]any{"archived": false})

		topic := r.Get("topic")
		Equal(t, req(t, "PATCH", fmt.Sprintf("/mail/topics/%v", topic), map[string]any{"title": "Rover", "starred": true, "hue": 30}).Status, 204)
		tp := Find(sync(t).Get("mailTopics"), "id", topic)
		Equal(t, []any{tp["title"], tp["starred"], tp["hue"], tp["created_by"]}, []any{"Rover", 1, 30, srv.User["id"]})

		// Links by hand: added, taken away (and not coming back).
		proj := req(t, "POST", "/projects", map[string]any{"name": "Rover", "tag": "rover"}).Num("id")
		Equal(t, req(t, "POST", fmt.Sprintf("/mail/threads/%v/links", thread), map[string]any{"kind": "progetto", "id": proj}).Status, 204)
		True(t, some(sync(t).Get("threadLinks"), func(l map[string]any) bool {
			return l["thread_id"] == thread && l["kind"] == "progetto" && l["target_id"] == proj
		}), "thread linked to the project")
		Equal(t, req(t, "DELETE", fmt.Sprintf("/mail/threads/%v/links/progetto/%v", thread, proj), nil).Status, 204)
		True(t, !some(sync(t).Get("threadLinks"), func(l map[string]any) bool { return l["thread_id"] == thread && l["kind"] == "progetto" }),
			"thread link removed")
		Equal(t, req(t, "POST", fmt.Sprintf("/mail/topics/%v/links", topic), map[string]any{"kind": "progetto", "id": proj}).Status, 204)
		True(t, some(sync(t).Get("topicLinks"), func(l map[string]any) bool {
			return l["topic_id"] == topic && l["kind"] == "progetto" && l["target_id"] == proj
		}), "topic linked to the project")
		Equal(t, req(t, "DELETE", fmt.Sprintf("/mail/topics/%v/links/progetto/%v", topic, proj), nil).Status, 204)

		// A reply to the message (to all but one's own addresses), a new mail in the conversation, one in a new conversation.
		req(t, "POST", "/mail/identities", map[string]any{"addresses": []any{"Fede <fede@example.com>"}}, Token(tb))
		Equal(t, sync(t).Get("myAddresses"), []any{"fede@example.com"})
		reply := req(t, "POST", fmt.Sprintf("/mail/messages/%v/reply", msgID), map[string]any{"all": true})
		HasKeys(t, reply.Body, []string{"id"})
		re := req(t, "GET", fmt.Sprintf("/entries/%v", reply.Get("id")), nil)
		Equal(t, []any{re.Get("kind"), re.Get("contact"), re.Get("mail_cc"), re.Get("mail_subject"), re.Get("thread_id"), re.Get("reply_to")},
			[]any{"mail", "paolo@example.com", "anna@example.com", "Re: Questions on the rover", thread, msgID})
		draft := req(t, "POST", fmt.Sprintf("/mail/threads/%v/draft", thread), nil).Get("id")
		Equal(t, req(t, "GET", fmt.Sprintf("/entries/%v", draft), nil).Get("thread_id"), thread)
		fresh := req(t, "POST", fmt.Sprintf("/mail/topics/%v/draft", topic), nil).Get("id")
		freshThread := req(t, "GET", fmt.Sprintf("/entries/%v", fresh), nil).Get("thread_id")
		Equal(t, threadOf(sync(t), freshThread)["topic_id"], topic)
		Equal(t, sortedNums(req(t, "GET", fmt.Sprintf("/mail/threads/%v", thread), nil).List("entries")...), sortedNums(reply.Get("id"), draft))

		// The topic to the trash: each of its conversations goes there (with the mails written in it) and comes back on its own.
		Equal(t, req(t, "DELETE", fmt.Sprintf("/mail/topics/%v", topic), nil).Status, 204)
		s := sync(t)
		True(t, !some(s.Get("mailThreads"), func(x map[string]any) bool { return x["id"] == thread || x["id"] == freshThread }), "threads in the trash")
		True(t, Find(s.Get("entries"), "id", reply.Get("id")) == nil, "the reply in the trash")
		trash := req(t, "GET", "/trash", nil).List("threads")
		for _, x := range trash {
			HasKeys(t, x, []string{"created_by", "deleted_at", "deleted_by", "id", "messages", "subject"}, "trash.threads[]")
		}
		Equal(t, Find(trash, "id", thread)["messages"], 1)
		Equal(t, req(t, "POST", fmt.Sprintf("/trash/thread/%v/restore", thread), nil).Status, 204)
		s = sync(t)
		True(t, threadOf(s, thread) != nil, "thread restored")
		True(t, Find(s.Get("entries"), "id", reply.Get("id")) != nil, "reply restored")
		// The emptied topic went away: the conversation is back in a new topic of its own, named after it.
		back := threadOf(s, thread)["topic_id"]
		Equal(t, Find(s.Get("mailTopics"), "id", back)["title"], "Rover questions")
		IsError(t, req(t, "DELETE", "/mail/topics/999999", nil), 404, "Topic not found")
		// A single conversation to the trash.
		Equal(t, req(t, "DELETE", fmt.Sprintf("/mail/threads/%v", thread), nil).Status, 204)
		IsError(t, req(t, "GET", fmt.Sprintf("/mail/threads/%v", thread), nil), 404, "Thread not found")
		// Its messages, passed again, do not reopen it.
		Equal(t, incoming(t, map[string]any{"message_id": "<q-1@example.com>", "from": "paolo@example.com", "subject": "Questions on the rover"}).Body,
			map[string]any{"matched": true, "thread": nil, "missing": []any{}})
	})

	t.Run("the extension: workspaces, first load (backfill), opens, its package", func(t *testing.T) {
		Equal(t, req(t, "GET", "/mail/workspaces", nil, Token(tb)).Body, []any{map[string]any{"id": ws, "name": "Main", "default": true}})
		b := req(t, "GET", "/mail/backfill", nil, Token(tb))
		HasKeys(t, b.Body, []string{"since"})
		True(t, IsISO(b.Get("since")), "since")
		Equal(t, req(t, "POST", "/mail/backfill/done", nil, Token(tb)).Status, 204)
		Equal(t, req(t, "GET", "/mail/backfill", nil, Token(tb)).Body, map[string]any{"since": nil})
		Equal(t, req(t, "GET", "/mail/opens", nil, Token(tb)).Body, []any{})
		// "Open in Thunderbird" needs the extension connected.
		thread := incoming(t, map[string]any{"message_id": "<o-1@example.com>", "from": "x@example.com", "subject": "Open me"}).Num("thread")
		msg := req(t, "GET", fmt.Sprintf("/mail/threads/%v", thread), nil).Get("messages", 0, "id")
		IsError(t, req(t, "POST", fmt.Sprintf("/mail/messages/%v/open", msg), nil), 409, "Thunderbird is not connected: open it and try again")

		r := srv.Call(t, "GET", "/mail/thunderbird.xpi", nil)
		data, _ := io.ReadAll(r.Body)
		r.Body.Close()
		Equal(t, r.Header.Get("Content-Type"), "application/x-xpinstall")
		Match(t, r.Header.Get("Content-Disposition"), regexp.QuoteMeta(`filename="organizer-thunderbird.xpi"`))
		True(t, len(data) >= 2 && string(data[:2]) == "PK", "a zip")
	})
}

// toList turns filtered objects back into a list of decoded JSON.
func toList(l []map[string]any) []any {
	out := make([]any, len(l))
	for i, m := range l {
		out[i] = m
	}
	return out
}
