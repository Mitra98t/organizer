package thunderbird

import (
	"bufio"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/util"

	_ "organizer/internal/core"
	_ "organizer/internal/documents"
	_ "organizer/internal/entries"
	_ "organizer/internal/mail"
	_ "organizer/internal/notifications"
)

func num(v any) int64 { f, _ := v.(float64); return int64(f) }

func id(v any) string { return util.JSString(num(v)) }

// stream opens the extension's event stream as c (version: X-Organizer-Ext) and gives its event names as they come.
func stream(t *testing.T, s *apitest.Server, c *apitest.Client, version string) <-chan string {
	t.Helper()
	req, _ := http.NewRequest("GET", s.URL+"/api/mail/stream", nil)
	req.Header.Set("Cookie", c.Cookie)
	if version != "" {
		req.Header.Set("X-Organizer-Ext", version)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	events := make(chan string, 20)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if e, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				events <- e
			}
		}
	}()
	expect(t, events, "hello")
	return events
}

func expect(t *testing.T, events <-chan string, want string) {
	t.Helper()
	for {
		select {
		case e := <-events:
			if e == want {
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no %q event", want)
		}
	}
}

// bot adds a bot account to workspace 1 as bots.js does (that package is not ported yet): its client.
func bot(t *testing.T, s *apitest.Server, owner int64) (*apitest.Client, int64) {
	t.Helper()
	now := util.Now()
	bid := accounts.Acc.Exec(`INSERT INTO users (username, name, pass, created_at, kind, owner_id, onboarded_at, lang, workspace_id, agent_conf)
    VALUES ('scribe', 'Scribe', '!', ?, 'bot', ?, ?, 'en', 1, '{"callers":[]}')`, now, owner, now).LastInsertID
	ws := accounts.WorkspaceByID(1)
	accounts.AddMember(ws, bid, "member")
	b := s.WithToken(accounts.CreateAPIToken(bid, "bot", 1).Str("token"))
	b.Headers["X-Workspace"] = "1"
	return b, bid
}

// 0.35.0-rc.3: a new mail is sent by whoever it was handed to and the conversation becomes theirs; a reply in a
// conversation with mail leaves only from its owner; a bot never sends.
func TestHandOver(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	anna := s.Register(inv["code"].(string), "anna", "anna-password")
	_, me := fede.Obj("GET", "/api/me", nil)
	fedeID := num(me["user"].(map[string]any)["id"])
	scribe, _ := bot(t, s, fedeID)

	st, m := scribe.Obj("POST", "/api/entries", map[string]any{"text": "m: samples of SCH-042 for the bench +fede"})
	if st != 200 {
		t.Fatalf("bot's mail: %d %v", st, m)
	}
	mid := id(m["id"])
	scribe.JSON("PATCH", "/api/entries/"+mid, map[string]any{"contact": "lab@supplier.example", "mail_subject": "Samples"})
	_, e := fede.Obj("GET", "/api/entries/"+mid, nil)
	tid := id(e["thread_id"])
	if st, v := scribe.Obj("POST", "/api/entries/"+mid+"/compose", nil); st != 403 || v["error"] != "A bot does not send mail: it writes the draft and shares it with whoever sends it" {
		t.Fatalf("a bot never sends: %d %v", st, v)
	}

	events := stream(t, s, fede, "1.9")
	if st, v := fede.Obj("POST", "/api/entries/"+mid+"/send", nil); st != 200 || !strings.HasPrefix(v["token"].(string), "1x") {
		t.Fatalf("send: %d %v", st, v)
	}
	if st, _ := fede.JSON("POST", "/api/entries/"+mid+"/compose", nil); st != 204 {
		t.Fatalf("compose: %d", st)
	}
	expect(t, events, "outbox")
	_, out := fede.JSON("GET", "/api/mail/outbox", nil)
	o := out.([]any)[0].(map[string]any)
	if o["subject"] != "Samples" || o["to"] != "lab@supplier.example" {
		t.Fatalf("outbox: %v", o)
	}
	if st, _ := fede.JSON("POST", "/api/mail/outbox/1/"+id(o["id"])+"/claim", nil); st != 204 {
		t.Fatal("claim")
	}
	if st, v := fede.Obj("POST", "/api/mail/outbox/1/"+id(o["id"])+"/claim", nil); st != 409 || v["error"] != "Already opened elsewhere" {
		t.Fatalf("claimed twice: %d %v", st, v)
	}
	if st, _ := fede.JSON("POST", "/api/mail/sent", map[string]any{"ws": 1, "outbox_id": o["id"], "message_id": "<s1@lab.example>", "to": "lab@supplier.example", "subject": "Samples"}); st != 204 {
		t.Fatalf("sent: %d", st)
	}
	expect(t, events, "watch")

	_, sync := fede.Obj("GET", "/api/sync", nil)
	for _, x := range sync["mailThreads"].([]any) {
		th := x.(map[string]any)
		if id(th["id"]) == tid && num(th["created_by"]) != fedeID {
			t.Fatalf("the conversation is the sender's: %v", th)
		}
	}
	_, watch := fede.JSON("GET", "/api/mail/watch", nil)
	if !strings.Contains(util.JSON(watch), "s1@lab.example") {
		t.Fatalf("watch: %v", watch)
	}
	st, seen := scribe.Obj("GET", "/api/mail/threads/"+tid, nil)
	if st != 200 || len(seen["messages"].([]any)) != 1 {
		t.Fatalf("the bot that wrote it still sees it: %d %v", st, seen)
	}
	msg := id(seen["messages"].([]any)[0].(map[string]any)["id"])
	_, d := scribe.Obj("POST", "/api/mail/messages/"+msg+"/reply", map[string]any{"all": false})
	if st, _ := fede.JSON("POST", "/api/entries/"+id(d["id"])+"/send", nil); st != 200 {
		t.Fatalf("the owner sends the reply: %d", st)
	}
	// Shared with anna: her reply is a draft for fede, who is told; she cannot send it.
	_, am := anna.Obj("GET", "/api/me", nil)
	fede.JSON("PUT", "/api/shares/mail/"+tid, map[string]any{"users": []any{am["user"].(map[string]any)["id"]}})
	st, ad := anna.Obj("POST", "/api/mail/messages/"+msg+"/reply", map[string]any{"all": true})
	if st != 200 {
		t.Fatalf("anna's draft: %d %v", st, ad)
	}
	if st, v := anna.Obj("POST", "/api/entries/"+id(ad["id"])+"/send", nil); st != 409 || v["error"] != "The conversation is fede's: they send it, from their Thunderbird" {
		t.Fatalf("anna sends: %d %v", st, v)
	}
	_, n := fede.JSON("GET", "/api/notifications?unread=1", nil)
	if !strings.Contains(util.JSON(n), "anna prepared a reply for you to send") {
		t.Fatalf("fede is told: %v", n)
	}
}

// A received attachment: previewed (the extension sends it, the request waits for it), then to the inventory from
// memory; a conversation as .eml, with the messages Thunderbird does not send rebuilt.
func TestAttachmentsAndEml(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, item := fede.Obj("POST", "/api/items", map[string]any{"code": "SCH-042", "name": "board"})
	_, r := fede.Obj("POST", "/api/mail/incoming", map[string]any{"message_id": "<a1@supplier.example>", "from": "Ada <ada@supplier.example>",
		"subject": "Datasheet", "body": "attached", "inbox": true, "attachments": []any{
			map[string]any{"name": "ds.pdf", "part": "1.2", "size": 7, "type": "application/pdf"}, "old.txt"}})
	tid := id(r["thread"])
	_, th := fede.Obj("GET", "/api/mail/threads/"+tid, nil)
	msg := id(th["messages"].([]any)[0].(map[string]any)["id"])

	if st, v := fede.Obj("GET", "/api/mail/messages/"+msg+"/attachments/0", nil); st != 409 || v["error"] != "Thunderbird is not connected: the file is there, open it and try again" {
		t.Fatalf("offline: %d %v", st, v)
	}
	if st, v := fede.Obj("GET", "/api/mail/messages/"+msg+"/attachments/1", nil); st != 400 {
		t.Fatalf("an old attachment: %d %v", st, v)
	}
	if st, _ := fede.Obj("GET", "/api/mail/messages/"+msg+"/attachments/2", nil); st != 404 {
		t.Fatal("no such attachment")
	}
	events := stream(t, s, fede, "1.10")
	ext := map[string]string{"X-Organizer-Ext": "1.10"}

	got := make(chan *http.Response)
	go func() { got <- fede.Do("GET", "/api/mail/messages/"+msg+"/attachments/0", nil) }()
	expect(t, events, "fetch")
	_, list := fede.JSON("GET", "/api/mail/fetches", nil, ext)
	f := list.([]any)[0].(map[string]any)
	if f["preview"] != true || f["part"] != "1.2" || f["name"] != "ds.pdf" || f["message_id"] != "a1@supplier.example" {
		t.Fatalf("fetch: %v", f)
	}
	if _, has := f["item_id"]; has {
		t.Fatalf("a preview has no item_id: %v", f)
	}
	if _, old := fede.JSON("GET", "/api/mail/fetches", nil); len(old.([]any)) != 0 {
		t.Fatal("previews only to the versions that know them")
	}
	fede.JSON("POST", "/api/mail/fetches/"+id(f["id"])+"/claim", nil)
	if st, _ := fede.JSON("POST", "/api/mail/fetches/"+id(f["id"])+"/claim", nil); st != 409 {
		t.Fatal("claimed twice")
	}
	if st, _ := fede.JSON("POST", "/api/mail/fetches/"+id(f["id"])+"/file", "%PDF-ds", map[string]string{"Content-Type": "application/pdf"}); st != 204 {
		t.Fatal("file")
	}
	res := <-got
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != "%PDF-ds" || res.Header.Get("Content-Type") != "application/pdf" ||
		res.Header.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Fatalf("preview: %d %q %v", res.StatusCode, body, res.Header)
	}
	// To the inventory: from memory, no Thunderbird.
	_, saved := fede.Obj("POST", "/api/mail/attachments/save", map[string]any{"item_id": item["id"], "id": msg, "n": 0, "kind": "datasheet"})
	if saved["code"] != "SCH-042" || saved["saved"] != true {
		t.Fatalf("saved: %v", saved)
	}
	_, sync := fede.Obj("GET", "/api/sync", nil)
	if d := sync["docs"].([]any); len(d) != 1 || d[0].(map[string]any)["filename"] != "ds.pdf" || d[0].(map[string]any)["kind"] != "datasheet" {
		t.Fatalf("docs: %v", d)
	}

	// A second message, then the conversation as .eml: Thunderbird sends the first, fails the second.
	fede.JSON("POST", "/api/mail/incoming", map[string]any{"message_id": "<a2@supplier.example>", "in_reply_to": "<a1@supplier.example>",
		"from": "Ada <ada@supplier.example>", "subject": "Re: Datasheet", "body": "and città", "inbox": true})
	go func() { got <- fede.Do("GET", "/api/mail/threads/"+tid+"/eml", nil) }()
	expect(t, events, "fetch")
	var raws []map[string]any
	for i := 0; i < 50 && len(raws) < 2; i++ {
		_, list = fede.JSON("GET", "/api/mail/fetches", nil, ext)
		raws = nil
		for _, x := range list.([]any) {
			if x.(map[string]any)["raw"] == true {
				raws = append(raws, x.(map[string]any))
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(raws) != 2 {
		t.Fatalf("raw fetches: %v", list)
	}
	fede.JSON("POST", "/api/mail/fetches/"+id(raws[0]["id"])+"/file", "Subject: Datasheet\nFrom: ada\n\nattached\n", map[string]string{"Content-Type": "message/rfc822"})
	fede.JSON("POST", "/api/mail/fetches/"+id(raws[1]["id"])+"/done", map[string]any{"error": "not found"})
	res = <-got
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	eml := string(body)
	if res.StatusCode != 200 || res.Header.Get("X-Organizer-Rebuilt") != "1" || !strings.Contains(eml, "Subject: Datasheet\r\nFrom: ada\r\n\r\nattached\r\n") ||
		!strings.Contains(eml, `name="02 Re_ Datasheet.eml"`) || !strings.Contains(res.Header.Get("Content-Disposition"), `filename="Datasheet.eml"`) {
		t.Fatalf("eml: %d %v\n%s", res.StatusCode, res.Header, eml)
	}
}
