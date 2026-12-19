package scripts

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	. "organizer/contract"
)

func (x *env) thunderbird(t *testing.T) {
	token := x.cfg.token
	tb := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Token(token)) }
	sync := func() Res { t.Helper(); return tb("GET", "/sync", nil) }
	thread := func(s Res, id any) map[string]any { return Find(s.Get("mailThreads"), "id", id) }

	id := tb("POST", "/entries", map[string]any{"text": "relay offer", "kind": "mail"}).Num("id")
	tb("PATCH", fmt.Sprintf("/entries/%v", id), map[string]any{"contact": "mario@supplier.example", "mail_subject": "Relay offer"})
	Equal(t, tb("POST", fmt.Sprintf("/entries/%v/compose", id), nil).Status, 409) // no extension connected
	tid := tb("GET", fmt.Sprintf("/entries/%v", id), nil).Num("thread_id")
	True(t, tid != 0, "every mail written in Organizer is in a thread")

	// The extension keeps the stream open: the server knows it is there and tells it about the mails to open.
	st := x.open(t, "/api/mail/stream", map[string]string{"Authorization": "Bearer " + token})
	st.next(t, `event: hello`)
	s := sync()
	Equal(t, s.Get("mailExt"), true)
	ws := s.Get("workspace", "id")

	Equal(t, tb("POST", fmt.Sprintf("/entries/%v/compose", id), nil).Status, 204)
	st.next(t, `event: outbox`)
	req := tb("GET", "/mail/outbox", nil).Obj(0)
	Equal(t, []any{req["to"], req["subject"], req["reply_to"]}, []any{"mario@supplier.example", "Relay offer", nil})
	Equal(t, tb("POST", fmt.Sprintf("/mail/outbox/%v/%v/claim", ws, req["id"]), nil).Status, 204)
	Equal(t, tb("POST", fmt.Sprintf("/mail/outbox/%v/%v/claim", ws, req["id"]), nil).Status, 409) // only one Thunderbird opens it

	tb("POST", "/mail/sent", map[string]any{"ws": ws, "outbox_id": req["id"], "message_id": "<abc@organizer.test>", "to": "mario@supplier.example", "subject": "Relay offer"})
	e := tb("GET", fmt.Sprintf("/entries/%v", id), nil)
	Equal(t, []any{e.Get("done_at") != nil, e.Get("awaiting_reply")}, []any{true, 1})
	Equal(t, tb("GET", "/mail/watch", nil).Body, []any{"abc@organizer.test"})

	// Replies only: any mail does not get in; the reply does and closes the wait. It quotes an old mail that
	// Organizer does not have: the server asks for it (missing) and the extension sends it as history.
	Equal(t, tb("POST", "/mail/incoming", map[string]any{"message_id": "altro@x", "in_reply_to": "<nessuno@x>"}).Body, map[string]any{"matched": false, "missing": []any{}})
	reply := map[string]any{"message_id": "<r1@supplier.example>", "in_reply_to": "<abc@organizer.test>", "references": []any{"<old@supplier.example>", "<abc@organizer.test>"},
		"from": "Mario Rossi <mario@supplier.example>", "subject": "Re: Relay offer", "body": "Fine, I am sending the quote for SCH-042.\n\nOn 28/10 Fede wrote:\n> Offer"}
	r1 := tb("POST", "/mail/incoming", reply)
	Equal(t, []any{r1.Get("thread"), r1.Get("missing")}, []any{tid, []any{"old@supplier.example"}})
	Equal(t, tb("POST", "/mail/incoming", reply).Get("thread"), tid) // already seen: no duplicate
	tb("POST", "/mail/incoming", map[string]any{"message_id": "<old@supplier.example>", "from": "Mario Rossi <mario@supplier.example>", "subject": "Price list",
		"body": "old price list", "date": "2026-09-01T10:00:00.000Z", "history": true, "thread": r1.Get("thread")})
	e = tb("GET", fmt.Sprintf("/entries/%v", id), nil)
	Equal(t, e.Get("awaiting_reply"), 0)
	th := tb("GET", fmt.Sprintf("/mail/threads/%v", tid), nil)
	var msgs [][]any
	for _, m := range th.List("messages") {
		mm := m.(map[string]any)
		msgs = append(msgs, []any{mm["direction"], mm["message_id"], mm["read_at"] != nil})
	}
	Equal(t, msgs, [][]any{{"in", "old@supplier.example", true}, {"out", "abc@organizer.test", true}, {"in", "r1@supplier.example", false}})

	// The inventory code written in the reply links the thread to the item; links are added by hand.
	s = sync()
	sch := Find(s.Get("items"), "code", "SCH-042")
	schID := num(sch["id"])
	linkOf := func(s Res, thread float64, kind string, target float64) bool {
		return some(s.Get("threadLinks"), func(l map[string]any) bool {
			return is(l["thread_id"], thread) && l["kind"] == kind && is(l["target_id"], target)
		})
	}
	True(t, linkOf(s, tid, "articolo", schID), "the code links the thread to the item")
	contact := tb("POST", "/contacts", map[string]any{"name": "Mario", "email": "mario@supplier.example"})
	tb("POST", fmt.Sprintf("/mail/threads/%v/links", tid), map[string]any{"kind": "contatto", "id": contact.Get("id")})
	s = sync()
	True(t, some(s.Get("threadLinks"), func(l map[string]any) bool {
		return is(l["thread_id"], tid) && l["kind"] == "contatto" && truthy(l["manual"])
	}), "manual link")

	// Reading does not archive; archiving does (and marks read). A new reply brings the thread back among the active ones.
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", tid), map[string]any{"read": true})
	s = sync()
	unread := filter(s.Get("mailMsgs"), func(m map[string]any) bool { return is(m["thread_id"], tid) && m["read_at"] == nil })
	Equal(t, []any{thread(s, tid)["archived_at"], len(unread)}, []any{nil, 0})
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", tid), map[string]any{"archived": true})
	True(t, thread(sync(), tid)["archived_at"] != nil, "archived")
	tb("POST", "/mail/incoming", map[string]any{"message_id": "<r2@supplier.example>", "in_reply_to": "<r1@supplier.example>", "from": "mario@supplier.example", "subject": "Re: Relay offer", "body": "me again"})
	Equal(t, thread(sync(), tid)["archived_at"], nil)

	// Reply: a new mail in the thread, which Thunderbird will open as a reply to the message.
	rid := tb("POST", fmt.Sprintf("/mail/messages/%v/reply", th.Get("messages", 2, "id")), nil).Num("id")
	r := tb("GET", fmt.Sprintf("/entries/%v", rid), nil)
	Equal(t, []any{r.Get("kind"), r.Get("contact"), r.Get("mail_subject"), r.Get("thread_id")}, []any{"mail", "mario@supplier.example", "Re: Relay offer", tid})
	tb("POST", fmt.Sprintf("/entries/%v/compose", rid), nil)
	outbox := tb("GET", "/mail/outbox", nil).List()
	Equal(t, outbox[len(outbox)-1].(map[string]any)["reply_to"], "r1@supplier.example")

	// All incoming mail: a new mail opens a thread; Reply all without our own addresses.
	tb("POST", "/mail/identities", map[string]any{"addresses": []any{"Fede <fede@organizer.test>"}})
	news := map[string]any{"message_id": "<n1@customer.example>", "from": "Anna Bianchi <anna@customer.example>", "to": "fede@organizer.test, luca@customer.example",
		"cc": "Office <office@customer.example>", "subject": "Samples request", "body": "We need 5 samples @ 12V !urgent", "inbox": true,
		"attachments": []any{map[string]any{"name": "relay.pdf", "part": "1.2", "size": 1234, "type": "application/pdf"}, map[string]any{"name": "photo.png", "part": "1.3", "size": 10, "type": "image/png"}}}
	n1 := tb("POST", "/mail/incoming", news).Num("thread")
	True(t, n1 != 0 && n1 != tid, "a new thread")
	nt := tb("GET", fmt.Sprintf("/mail/threads/%v", n1), nil)
	Equal(t, []any{nt.Get("subject"), len(nt.List("messages"))}, []any{"Samples request", 1})
	aid := tb("POST", fmt.Sprintf("/mail/messages/%v/reply", nt.Get("messages", 0, "id")), map[string]any{"all": true}).Num("id")
	a := tb("GET", fmt.Sprintf("/entries/%v", aid), nil)
	Equal(t, []any{a.Get("contact"), a.Get("mail_cc"), a.Get("mail_subject"), a.Get("thread_id")}, []any{"anna@customer.example", "luca@customer.example, office@customer.example", "Re: Samples request", n1})

	// Received attachment → document: Organizer asks the extension for it, which uploads it to the item.
	msg := nt.Get("messages", 0, "id")
	Equal(t, tb("POST", "/mail/attachments/save", map[string]any{"id": msg, "n": 0, "item_id": schID, "kind": "datasheet"}).Status, 200)
	f := tb("GET", "/mail/fetches", nil).Obj(0)
	Equal(t, []any{f["part"], f["name"], f["kind"], f["message_id"], f["item_id"]}, []any{"1.2", "relay.pdf", "datasheet", "n1@customer.example", schID})
	Equal(t, tb("POST", fmt.Sprintf("/mail/fetches/%v/claim", f["id"]), nil).Status, 204)
	q := url.Values{"name": {str(f["name"])}, "kind": {str(f["kind"])}}
	upd := x.srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs?%s", f["item_id"], q.Encode()), nil, Token(token), WS(f["ws"]), Raw("%PDF-1.4 test", "application/pdf"))
	Equal(t, upd.Status, 200)
	tb("POST", fmt.Sprintf("/mail/fetches/%v/done", f["id"]), nil)
	Equal(t, tb("GET", "/mail/fetches", nil).Body, []any{})

	// Preview of a received attachment: needs extension 1.6. The server asks for the file, waits for it and keeps it.
	meta := tb("GET", fmt.Sprintf("/mail/messages/%v", msg), nil)
	Equal(t, []any{meta.Get("thread_id"), Pluck(meta.Get("attachments"), "name")}, []any{n1, []any{"relay.pdf", "photo.png"}})
	old15 := tb("GET", fmt.Sprintf("/mail/messages/%v/attachments/0", msg), nil)
	Equal(t, []any{old15.Status, strings.Contains(old15.Str("error"), "1.6")}, []any{409, true})
	ext := map[string]string{"Authorization": "Bearer " + token, "X-Organizer-Ext": "1.6"}
	st16 := x.open(t, "/api/mail/stream", ext)
	st16.next(t, "")
	extCall := func(method, p string, body any) rawRes {
		h := map[string]string{}
		for k, v := range ext {
			h[k] = v
		}
		if _, isBytes := body.([]byte); body != nil && !isBytes {
			h["Content-Type"] = "application/json"
		}
		return must(t, x.do(method, p, h, body))
	}
	firstFetch := func() map[string]any {
		for i := 0; i < 50; i++ {
			time.Sleep(20 * time.Millisecond)
			if l, _ := extCall("GET", "/mail/fetches", nil).json().([]any); len(l) > 0 {
				return l[0].(map[string]any)
			}
		}
		t.Fatal("no fetch for the extension")
		return nil
	}
	pdf := []byte("%PDF-1.4 preview")
	waiting := x.async("GET", fmt.Sprintf("/mail/messages/%v/attachments/0", msg), map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json"})
	pf := firstFetch()
	Equal(t, []any{pf["preview"], pf["part"], pf["message_id"]}, []any{true, "1.2", "n1@customer.example"})
	Equal(t, tb("GET", "/mail/fetches", nil).Body, []any{}) // old extensions do not see it
	Equal(t, extCall("POST", fmt.Sprintf("/mail/fetches/%v/claim", pf["id"]), nil).status, 204)
	Equal(t, extCall("POST", fmt.Sprintf("/mail/fetches/%v/file", pf["id"]), pdf).status, 204)
	got := await(t, waiting)
	Equal(t, []any{got.status, bytes.Equal(got.body, pdf)}, []any{200, true})
	// Reopened: from memory, without asking Thunderbird again; "→ inventory" saves it right away.
	Equal(t, tb("GET", fmt.Sprintf("/mail/messages/%v/attachments/0", msg), nil).Status, 200)
	Equal(t, extCall("GET", "/mail/fetches", nil).json(), []any{})
	Equal(t, tb("POST", "/mail/attachments/save", map[string]any{"id": msg, "n": 0, "item_id": schID, "kind": "datasheet"}).Body, map[string]any{"code": "SCH-042", "saved": true})
	var sizes []float64
	for _, d := range filter(sync().Get("docs"), func(d map[string]any) bool { return is(d["item_id"], schID) && d["filename"] == "relay.pdf" }) {
		sizes = append(sizes, num(d["size"]))
	}
	sort.Float64s(sizes)
	Equal(t, sizes, []float64{float64(len("%PDF-1.4 test")), float64(len(pdf))})
	// Thunderbird does not find the file: the preview says so.
	missingPng := x.async("GET", fmt.Sprintf("/mail/messages/%v/attachments/1", msg), map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json"})
	pf2 := firstFetch()
	extCall("POST", fmt.Sprintf("/mail/fetches/%v/claim", pf2["id"]), nil)
	extCall("POST", fmt.Sprintf("/mail/fetches/%v/done", pf2["id"]), map[string]any{"error": "mail not found in Thunderbird"})
	miss := await(t, missingPng)
	Equal(t, []any{miss.status, Path(miss.json(), "error")}, []any{409, "Thunderbird: mail not found in Thunderbird"})
	Equal(t, tb("GET", fmt.Sprintf("/mail/messages/%v/attachments/5", msg), nil).Status, 404)
	st16.close()

	// The conversation as one .eml, each message attached as a mail: without extension 1.10 rebuilt from the copy here
	// (headers and text, the attachments named); with it, the original that Thunderbird sends.
	eml0 := tb("GET", fmt.Sprintf("/mail/threads/%v/eml", n1), nil)
	text0 := string(eml0.Bytes)
	Equal(t, []any{eml0.Status, eml0.Header.Get("Content-Type"), eml0.Header.Get("X-Organizer-Rebuilt")}, []any{200, "message/rfc822", "1"})
	Match(t, eml0.Header.Get("Content-Disposition"), `Samples request\.eml`)
	Match(t, text0, `Content-Type: message/rfc822; name="01 Samples request\.eml"`)
	Match(t, text0, `Message-ID: <n1@customer\.example>\r\n`)
	var inner []string
	for _, p := range strings.Split(text0, "\r\n\r\n") {
		inner = append(inner, b64Lead(p))
	}
	inner0 := strings.Join(inner, "\n")
	Match(t, inner0, `We need 5 samples`)
	Match(t, inner0, `relay\.pdf, photo\.png`) // the attachments it does not carry, by name
	ext110 := map[string]string{"Authorization": "Bearer " + token, "X-Organizer-Ext": "1.10"}
	st110 := x.open(t, "/api/mail/stream", ext110)
	st110.next(t, "")
	wanted := x.async("GET", fmt.Sprintf("/mail/threads/%v/eml", n1), map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json"})
	var rf map[string]any
	for i := 0; i < 50 && rf == nil; i++ {
		time.Sleep(20 * time.Millisecond)
		if l, _ := must(t, x.do("GET", "/mail/fetches", ext110, nil)).json().([]any); len(l) > 0 {
			rf = l[0].(map[string]any)
		}
	}
	if rf == nil {
		t.Fatal("no fetch of the original")
	}
	Equal(t, []any{rf["raw"], rf["preview"], rf["message_id"]}, []any{true, true, "n1@customer.example"})
	original := []byte("From: anna@customer.example\nSubject: Samples request\nContent-Type: text/html\n\n<p>Original with its HTML</p>\n")
	Equal(t, must(t, x.do("POST", fmt.Sprintf("/mail/fetches/%v/claim", rf["id"]), ext110, nil)).status, 204)
	Equal(t, must(t, x.do("POST", fmt.Sprintf("/mail/fetches/%v/file", rf["id"]), ext110, original)).status, 204)
	eml1 := await(t, wanted)
	text1 := string(eml1.body)
	Equal(t, []any{eml1.status, eml1.header.Get("X-Organizer-Rebuilt")}, []any{200, "0"})
	Match(t, text1, `Content-Type: text/html\r\n\r\n<p>Original with its HTML</p>\r\n`) // as it is, with CRLF
	True(t, !regexp.MustCompile(`X-Organizer: `).MatchString(text1), "no X-Organizer header in the original")
	st110.close()

	// Thread brought by hand from Thunderbird (old ones too, even without "all mail"): from the oldest, all in the
	// same thread, already read but among the active ones; an archived thread with a message already seen becomes active.
	old := func(extra map[string]any) map[string]any {
		m := map[string]any{"from": "Giulia <giulia@studio.example>", "to": "fede@organizer.test", "subject": "Bracket drawings", "date": "2025-03-01T10:00:00Z"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	i1 := tb("POST", "/mail/incoming", old(map[string]any{"message_id": "<s1@studio.example>", "body": "here is the DXF", "import": true})).Num("thread")
	i2 := tb("POST", "/mail/incoming", old(map[string]any{"message_id": "<s2@studio.example>", "in_reply_to": "<s1@studio.example>", "references": []any{"<s1@studio.example>"},
		"subject": "Re: Bracket drawings", "date": "2025-03-02T10:00:00Z", "import": true, "thread": i1})).Num("thread")
	Equal(t, i2, i1)
	it := sync()
	Equal(t, []any{thread(it, i1)["archived_at"], len(filter(it.Get("mailMsgs"), func(m map[string]any) bool { return is(m["thread_id"], i1) && m["read_at"] == nil }))}, []any{nil, 0})
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", i1), map[string]any{"archived": true})
	tb("POST", "/mail/incoming", old(map[string]any{"message_id": "<s1@studio.example>", "import": true}))
	Equal(t, thread(sync(), i1)["archived_at"], nil)

	// Without references: same subject and a person in common → same conversation; different person → new one.
	s3 := tb("POST", "/mail/incoming", old(map[string]any{"message_id": "<s3@studio.example>", "subject": "R: Bracket drawings", "date": "2025-03-03T10:00:00Z", "import": true})).Num("thread")
	Equal(t, s3, i1)
	s4 := tb("POST", "/mail/incoming", old(map[string]any{"from": "altri@ditta.example", "message_id": "<s4@ditta.example>", "date": "2025-03-03T11:00:00Z", "import": true})).Num("thread")
	True(t, s4 != i1, "another person: another conversation")
	var tree [][]any
	for _, m := range tb("GET", fmt.Sprintf("/mail/threads/%v", i1), nil).List("messages") {
		mm := m.(map[string]any)
		tree = append(tree, []any{mm["message_id"], mm["in_reply_to"]})
	}
	Equal(t, tree, [][]any{{"s1@studio.example", ""}, {"s2@studio.example", "s1@studio.example"}, {"s3@studio.example", ""}})

	// Topics: each conversation in its own; moving it to another merges them (the empty topic disappears), "new" splits it.
	it = sync()
	topicOf := func(d Res, th float64) float64 { return num(thread(d, th)["topic_id"]) }
	hasTopic := func(d Res, id float64) bool { return Find(d.Get("mailTopics"), "id", id) != nil }
	ta, tb4 := topicOf(it, i1), topicOf(it, s4)
	True(t, ta != tb4, "each in its own topic")
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"topic": ta, "starred": true, "hue": 200})
	it = sync()
	Equal(t, []any{topicOf(it, s4), hasTopic(it, tb4)}, []any{ta, false})
	Equal(t, []any{thread(it, s4)["starred"], thread(it, s4)["hue"]}, []any{1, 200})
	var ids []float64
	for _, v := range tb("GET", fmt.Sprintf("/mail/topics/%v", ta), nil).List("threads") {
		ids = append(ids, num(v.(map[string]any)["id"]))
	}
	sort.Float64s(ids)
	want := []float64{i1, s4}
	sort.Float64s(want)
	Equal(t, ids, want)
	alone := tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"topic": "new"}).Num("topic")
	True(t, alone != ta, "a new topic")
	tb("POST", fmt.Sprintf("/mail/topics/%v/merge", alone), map[string]any{"into": ta})
	tb("PATCH", fmt.Sprintf("/mail/topics/%v", ta), map[string]any{"title": "Motor bracket", "starred": true})
	it = sync()
	Equal(t, []any{topicOf(it, s4), Find(it.Get("mailTopics"), "id", ta)["title"], hasTopic(it, alone)}, []any{ta, "Motor bracket", false})

	// The whole topic can be linked too (e.g. to its project); merging topics the links move over.
	proj := tb("POST", "/projects", map[string]any{"name": "Brackets", "tag": "brackets"}).Num("id")
	tb("POST", fmt.Sprintf("/mail/topics/%v/links", ta), map[string]any{"kind": "progetto", "id": proj})
	t2 := tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"topic": "new"}).Num("topic")
	tb("POST", fmt.Sprintf("/mail/topics/%v/merge", ta), map[string]any{"into": t2})
	it = sync()
	var tl [][]any
	for _, l := range filter(it.Get("topicLinks"), func(l map[string]any) bool { return is(l["topic_id"], t2) }) {
		tl = append(tl, []any{l["kind"], l["target_id"]})
	}
	Equal(t, tl, [][]any{{"progetto", proj}})
	tb("DELETE", fmt.Sprintf("/mail/topics/%v/links/progetto/%v", t2, proj), nil)
	Equal(t, len(sync().List("topicLinks")), 0)

	// A topic with only one conversation follows it into its projects; with more, each conversation keeps its own.
	topicProjects := func(d Res) [][]any {
		out := [][]any{}
		for _, l := range filter(d.Get("topicLinks"), func(l map[string]any) bool { return l["kind"] == "progetto" }) {
			out = append(out, []any{l["topic_id"], l["target_id"]})
		}
		return out
	}
	tb("POST", fmt.Sprintf("/mail/threads/%v/links", s4), map[string]any{"kind": "progetto", "id": proj})
	Equal(t, topicProjects(sync()), [][]any{}, "two conversations: only the one linked")
	t3 := tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"topic": "new"}).Num("topic")
	Equal(t, topicProjects(sync()), [][]any{{t3, proj}}, "alone in its new topic: the topic follows")
	tb("DELETE", fmt.Sprintf("/mail/topics/%v/links/progetto/%v", t3, proj), nil)
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"starred": false})
	Equal(t, topicProjects(sync()), [][]any{}, "taken away by hand: it does not come back by itself")
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"topic": t2})
	tb("DELETE", fmt.Sprintf("/mail/threads/%v/links/progetto/%v", s4, proj), nil)
	tb("POST", fmt.Sprintf("/mail/threads/%v/links", i1), map[string]any{"kind": "progetto", "id": proj})
	t4 := tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"topic": "new"}).Num("topic")
	Equal(t, topicProjects(sync()), [][]any{{t2, proj}}, "the one left alone in the old topic: that topic follows")
	tb("DELETE", fmt.Sprintf("/mail/topics/%v/links/progetto/%v", t2, proj), nil)
	tb("DELETE", fmt.Sprintf("/mail/threads/%v/links/progetto/%v", i1, proj), nil)
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", s4), map[string]any{"topic": t2})
	Equal(t, hasTopic(sync(), t4), false)

	// "New mail" from the topic page: a new conversation in the topic with an empty draft, which, while it is alone,
	// gives the conversation its subject.
	nm := tb("POST", fmt.Sprintf("/mail/topics/%v/draft", t2), nil).Num("id")
	it = sync()
	draft := Find(it.Get("entries"), "id", nm)
	nth := thread(it, num(draft["thread_id"]))
	Equal(t, []any{draft["kind"], draft["done_at"], nth["topic_id"], nth["subject"]}, []any{"mail", nil, t2, "New mail"})
	tb("PATCH", fmt.Sprintf("/entries/%v", nm), map[string]any{"mail_subject": "Brackets quote"})
	Equal(t, thread(sync(), num(nth["id"]))["subject"], "Brackets quote")
	Equal(t, tb("POST", "/mail/topics/999999/draft", nil).Status, 404)

	// Automatic link removed by hand: it does not come back, not even with another mail quoting the code.
	tb("DELETE", fmt.Sprintf("/mail/threads/%v/links/articolo/%v", tid, schID), nil)
	tb("POST", "/mail/incoming", map[string]any{"message_id": "<r3@supplier.example>", "in_reply_to": "<r2@supplier.example>", "from": "mario@supplier.example", "subject": "Re: Relay offer", "body": "SCH-042 again"})
	True(t, !linkOf(sync(), tid, "articolo", schID), "the link removed by hand does not come back")

	// Full-text search (for "[["): each word in subject, text, addresses or address-book name.
	tb("POST", "/mail/incoming", map[string]any{"message_id": "<p1@customer.example>", "from": "mb@customer.example", "to": "fede@organizer.test", "subject": "Bench power supply",
		"body": "The regulator only handles 500mA, a bigger PSU is needed.", "inbox": true})
	tb("POST", "/contacts", map[string]any{"name": "Marco Bianchi", "email": "mb@customer.example"})
	found := tb("GET", "/mail/search?"+url.Values{"q": {"marco 500mA"}}.Encode(), nil).List()
	Equal(t, len(found), 1)
	Equal(t, tb("GET", "/mail/search?"+url.Values{"q": {"marco 800mA"}}.Encode(), nil).Body, []any{})
	// [[mail:ID]] in an entry: the conversation is quoted (backlink); for the others it stays "not accessible".
	cite := tb("POST", "/entries", map[string]any{"text": fmt.Sprintf("ask Marco [[mail:%v]]", found[0])}).Num("id")
	Equal(t, Pluck(tb("GET", fmt.Sprintf("/backlinks/mail/%v", found[0]), nil).Body, "id"), []any{cite})
	Equal(t, tb("POST", "/refs", map[string]any{"refs": []any{[]any{"mail", found[0]}}}).Get(fmt.Sprintf("mail:%v", found[0]), "status"), "ok")

	// Codes written loosely in mails (without the dash, with or without leading zeros): they link all the same.
	s44 := tb("POST", "/items", map[string]any{"code": "SCH-44", "name": "Test board"}).Num("id")
	loose := tb("POST", "/mail/incoming", map[string]any{"message_id": "<l1@supplier.example>", "from": "mario@supplier.example", "subject": "Availability",
		"body": "We have the sch44 and some sch042 too, but not the sch4.", "inbox": true}).Num("thread")
	linksOf := func(th float64) []float64 {
		out := []float64{}
		for _, l := range filter(sync().Get("threadLinks"), func(l map[string]any) bool { return is(l["thread_id"], th) && l["kind"] == "articolo" }) {
			out = append(out, num(l["target_id"]))
		}
		return out
	}
	sorted := func(l []float64) []float64 { l = append([]float64{}, l...); sort.Float64s(l); return l }
	Equal(t, sorted(linksOf(loose)), sorted([]float64{s44, schID}))

	// 2-character codes (a letter and a digit): they link as a word of their own, not inside "Q55".
	q5 := tb("POST", "/items", map[string]any{"code": "Q5"}).Num("id")
	short := tb("POST", "/mail/incoming", map[string]any{"message_id": "<g1@supplier.example>", "from": "g@supplier.example", "subject": "Thermal test",
		"body": "The Q5 gets a bit hot under load.", "inbox": true}).Num("thread")
	notShort := tb("POST", "/mail/incoming", map[string]any{"message_id": "<g2@supplier.example>", "from": "h@supplier.example", "subject": "Other",
		"body": "The Q55 model does not.", "inbox": true}).Num("thread")
	Equal(t, []any{linkOf(sync(), short, "articolo", q5), linkOf(sync(), notShort, "articolo", q5)}, []any{true, false})

	// New codes in the inventory (item created, code changed, alternative added): the active conversations that
	// quote them link up; the archived ones do not, until they become active again.
	mk := func(n int, body string) float64 {
		return tb("POST", "/mail/incoming", map[string]any{"message_id": fmt.Sprintf("<rl%d@supplier.example>", n), "from": fmt.Sprintf("p%d@supplier.example", n),
			"subject": fmt.Sprintf("Relay %d", n), "body": body, "inbox": true}).Num("thread")
	}
	ra := mk(1, "We need RLY-77 and module G5V1, then the new RLY-88.")
	rb := mk(2, "RLY-77 here too.")
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", rb), map[string]any{"archived": true})
	rly := tb("POST", "/items", map[string]any{"code": "RLY-77"}).Num("id")
	Equal(t, []any{linksOf(ra), linksOf(rb)}, []any{[]any{rly}, []any{}})
	abc := tb("POST", "/items", map[string]any{"code": "ABC-100"}).Num("id")
	tb("POST", fmt.Sprintf("/items/%v/aliases", abc), map[string]any{"code": "G5V-1"})
	Equal(t, sorted(linksOf(ra)), sorted([]float64{rly, abc}))
	third := tb("POST", "/items", map[string]any{"code": "XYZ-1"}).Num("id")
	tb("PATCH", fmt.Sprintf("/items/%v", third), map[string]any{"code": "RLY-88"})
	True(t, contains(linksOf(ra), third), "the code changed links up")
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", rb), map[string]any{"archived": false})
	Equal(t, linksOf(rb), []float64{rly})
	// The code changes (or an alternative is removed): the automatic links that no longer apply disappear,
	// the manual ones stay.
	tb("POST", fmt.Sprintf("/mail/threads/%v/links", rb), map[string]any{"kind": "articolo", "id": rly})
	tb("PATCH", fmt.Sprintf("/items/%v", rly), map[string]any{"code": "RLY-99"})
	Equal(t, []any{contains(linksOf(ra), rly), contains(linksOf(rb), rly)}, []any{false, true})
	tb("DELETE", fmt.Sprintf("/items/%v/aliases/G5V-1", abc), nil)
	True(t, !contains(linksOf(ra), abc), "the alternative removed: its link goes")

	// Contacts not to suggest: the account's rules (lowercase, without duplicates).
	tb("PATCH", "/me", map[string]any{"mailIgnore": []any{"NoReply", "noreply", "@amazon.example"}})
	Equal(t, sync().Get("mailIgnore"), []any{"noreply", "@amazon.example"})

	// First connection: the extension loads the last month, then marks it done.
	True(t, tb("GET", "/mail/backfill", nil).Get("since") != nil, "since")
	tb("POST", "/mail/backfill/done", nil)
	Equal(t, tb("GET", "/mail/backfill", nil).Get("since"), nil)

	// Rename; Delete takes the thread to the trash with its draft (a single row), Restore brings them back.
	tb("PATCH", fmt.Sprintf("/mail/threads/%v", tid), map[string]any{"subject": "Relays for the bench"})
	Equal(t, thread(sync(), tid)["subject"], "Relays for the bench")
	trashBefore := sync().Num("trashCount")
	Equal(t, tb("DELETE", fmt.Sprintf("/mail/threads/%v", n1), nil).Status, 204)
	d := sync()
	True(t, thread(d, n1) == nil && Find(d.Get("entries"), "id", aid) == nil, "the thread and its draft are gone")
	Equal(t, d.Num("trashCount"), trashBefore+1)
	bin := tb("GET", "/trash", nil)
	var binThreads [][]any
	for _, v := range bin.List("threads") {
		m := v.(map[string]any)
		binThreads = append(binThreads, []any{m["subject"], m["messages"]})
	}
	Equal(t, binThreads, [][]any{{"Samples request", 1}})
	True(t, Find(bin.Get("entries"), "id", aid) == nil, "the draft is not a row of its own")
	Equal(t, tb("GET", fmt.Sprintf("/mail/threads/%v", n1), nil).Status, 404)
	// Thunderbird passes it again (e.g. on restart): already seen, it reopens nothing.
	Equal(t, tb("POST", "/mail/incoming", news).Body, map[string]any{"matched": true, "thread": nil, "missing": []any{}})
	Equal(t, len(sync().List("mailThreads")), len(d.List("mailThreads")))
	tb("POST", fmt.Sprintf("/trash/thread/%v/restore", n1), nil)
	d = sync()
	True(t, thread(d, n1) != nil && is(Find(d.Get("entries"), "id", aid)["thread_id"], n1), "restored with its draft")
	// Deleted for good: the draft goes too.
	tb("DELETE", fmt.Sprintf("/mail/threads/%v", n1), nil)
	Equal(t, tb("DELETE", fmt.Sprintf("/trash/thread/%v", n1), nil).Status, 204)
	bin = tb("GET", "/trash", nil)
	Equal(t, []any{len(bin.List("threads")), Find(bin.Get("entries"), "id", aid) != nil}, []any{0, false})
	Equal(t, tb("GET", fmt.Sprintf("/entries/%v", aid), nil).Status, 404)

	// Mail is personal: another member of the workspace sees neither mails nor threads, not even as admin.
	code := tb("POST", "/admin/invites", nil).Str("code")
	reg := x.srv.Call(t, "POST", "/register", map[string]any{"code": code, "username": "luca", "password": "luca-password"}, NoCookie, Header("Content-Type", "application/json"))
	reg.Body.Close()
	cookie := CookieOf(reg)
	other := x.call(t, "GET", "/sync", nil, Cookie(cookie))
	Equal(t, []any{len(other.List("entries")), len(other.List("mailThreads")), len(other.List("mailMsgs"))}, []any{0, 0, 0})
	Equal(t, x.call(t, "GET", fmt.Sprintf("/mail/threads/%v", tid), nil, Cookie(cookie)).Status, 404)
	Equal(t, x.call(t, "POST", "/refs", map[string]any{"refs": []any{[]any{"mail", tid}}}, Cookie(cookie)).Get(fmt.Sprintf("mail:%v", tid), "status"), "hidden")
	Equal(t, x.call(t, "GET", "/mail/search?q=offerta", nil, Cookie(cookie)).Body, []any{})

	// The extension downloads already set up for this server.
	xpi := tb("GET", "/mail/thunderbird.xpi", nil).Bytes
	Equal(t, string(xpi[:2]), "PK")
	True(t, bytes.Contains(xpi, []byte("_locales/en/messages.json")) && bytes.Contains(xpi, []byte("_locales/it/messages.json")), "the locales in the .xpi")
	st.close()
}

func contains(l []float64, v float64) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// truthy: a JSON value that is not null, false, 0 or "".
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	}
	return true
}
