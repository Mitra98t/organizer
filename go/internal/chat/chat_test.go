package chat

import (
	"net/http"
	"sort"
	"strconv"
	"testing"

	"organizer/internal/apitest"
	_ "organizer/internal/core"
	_ "organizer/internal/notifications"
)

func num(v any) int64 { f, _ := v.(float64); return int64(f) }

func channel(t *testing.T, sync map[string]any, id int64) map[string]any {
	t.Helper()
	for _, c := range sync["chatChannels"].([]any) {
		if m := c.(map[string]any); num(m["id"]) == id {
			return m
		}
	}
	return nil
}

// Unread counts and read markers: someone else's messages count, one's own and deleted ones do not; the marker
// never goes back; it is part of the sync ETag; whoever is added to a channel finds its earlier messages read.
func TestUnreadAndRead(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	anna := s.Register(inv["code"].(string), "anna", "anna-password")
	_, me := anna.Obj("GET", "/api/me", nil)
	annaID := num(apitest.Path(me, "user", "id"))
	_, me = fede.Obj("GET", "/api/me", nil)
	fedeID := num(apitest.Path(me, "user", "id"))

	_, sy := anna.Obj("GET", "/api/sync", nil)
	keys := []string{}
	for _, k := range []string{"chatChannels", "chat", "chatUnread", "canManageChannels"} {
		if _, ok := sy[k]; ok {
			keys = append(keys, k)
		}
	}
	if len(keys) != 4 || sy["canManageChannels"] != false {
		t.Fatalf("sync keys %v, canManageChannels %v", keys, sy["canManageChannels"])
	}
	general := num(apitest.Path(sy, "chatChannels", 0, "id"))
	c := apitest.Path(sy, "chatChannels", 0).(map[string]any)
	var ck []string
	for k := range c {
		ck = append(ck, k)
	}
	sort.Strings(ck)
	want := []string{"can_write", "direct", "everyone", "id", "member", "members", "muted", "name", "read_id", "unread"}
	if len(ck) != len(want) {
		t.Fatalf("channel keys %v", ck)
	}

	say := func(who *apitest.Client, text string) int64 {
		st, v := who.Obj("POST", "/api/chat", map[string]any{"text": text, "channel": general})
		if st != 200 {
			t.Fatalf("say %d %v", st, v)
		}
		return num(v["id"])
	}
	say(fede, "first")
	second := say(fede, "second")
	third := say(fede, "third")
	say(anna, "anna's own") // whoever writes has read up to there
	_, sy = anna.Obj("GET", "/api/sync", nil)
	if u := channel(t, sy, general)["unread"]; num(u) != 0 || num(sy["chatUnread"]) != 0 {
		t.Fatalf("after writing, unread %v / %v", u, sy["chatUnread"])
	}
	fourth := say(fede, "fourth")
	fede.JSON("DELETE", "/api/chat/"+itoa(third), nil)
	// Read back to before the last one: only "fourth" is unread (deleted ones never count).
	st, _ := anna.JSON("POST", "/api/chat/read", map[string]any{"id": second, "channel": general})
	if st != 204 {
		t.Fatalf("read %d", st)
	}
	_, sy = anna.Obj("GET", "/api/sync", nil)
	ch := channel(t, sy, general)
	if num(ch["unread"]) != 1 || num(sy["chatUnread"]) != 1 || num(ch["read_id"]) <= second {
		t.Fatalf("unread %v, read_id %v (the marker never goes back)", ch["unread"], ch["read_id"])
	}

	// The read marker is in the ETag: reading changes it without any notification to the others.
	res := anna.Do("GET", "/api/sync", nil)
	res.Body.Close()
	etag := res.Header.Get("ETag")
	res = anna.Do("GET", "/api/sync", nil, map[string]string{"If-None-Match": etag})
	res.Body.Close()
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("same ETag: %d", res.StatusCode)
	}
	anna.JSON("POST", "/api/chat/read", map[string]any{"id": fourth}) // channel from the message
	res = anna.Do("GET", "/api/sync", nil, map[string]string{"If-None-Match": etag})
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("after reading the ETag must change: %d", res.StatusCode)
	}
	_, sy = anna.Obj("GET", "/api/sync", nil)
	if num(sy["chatUnread"]) != 0 || num(channel(t, sy, general)["read_id"]) != fourth {
		t.Fatalf("after reading all: %v", channel(t, sy, general))
	}

	// A new channel: anna, added later, finds the earlier messages read; fede (who made it) writes in it.
	_, lab := fede.Obj("POST", "/api/chat/channels", map[string]any{"name": "lab"})
	labID := num(lab["id"])
	say2 := func(text string) {
		if st, v := fede.Obj("POST", "/api/chat", map[string]any{"text": text, "channel": "#LAB"}); st != 200 {
			t.Fatalf("say in lab %d %v", st, v)
		}
	}
	say2("before anna")
	fede.JSON("PATCH", "/api/chat/channels/"+itoa(labID), map[string]any{"members": []any{
		map[string]any{"user_id": annaID, "can_write": false}, map[string]any{"user_id": fedeID}}})
	_, sy = anna.Obj("GET", "/api/sync", nil)
	if l := channel(t, sy, labID); l == nil || num(l["unread"]) != 0 || num(l["can_write"]) != 0 {
		t.Fatalf("lab for anna %v", l)
	}
	say2("after anna")
	_, sy = anna.Obj("GET", "/api/sync", nil)
	if num(channel(t, sy, labID)["unread"]) != 1 || num(sy["chatUnread"]) != 1 {
		t.Fatalf("lab unread %v", channel(t, sy, labID))
	}
	// fede takes himself out of the list: as a manager he still sees the channel, without its messages.
	fede.JSON("PATCH", "/api/chat/channels/"+itoa(labID), map[string]any{"members": []any{map[string]any{"user_id": annaID, "can_write": false}}})
	_, sy = fede.Obj("GET", "/api/sync", nil)
	if l := channel(t, sy, labID); l == nil || l["member"] != false || num(l["unread"]) != 0 {
		t.Fatalf("lab for fede %v", l)
	}
	if st, v := anna.Obj("POST", "/api/chat", map[string]any{"text": "hi", "channel": labID}); st != 403 || v["error"] != "In #lab you can only read" {
		t.Fatalf("anna writes in lab: %d %v", st, v)
	}
}

// Notifications of a message: a mention reaches a muted reader, the others in a muted channel get nothing; reading
// the channel reads its notifications.
func TestNotifications(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	anna := s.Register(inv["code"].(string), "anna", "anna-password")
	_, sy := fede.Obj("GET", "/api/sync", nil)
	general := num(apitest.Path(sy, "chatChannels", 0, "id"))

	unread := func() []any {
		_, v := anna.JSON("GET", "/api/notifications?unread=1", nil)
		return v.([]any)
	}
	fede.JSON("POST", "/api/chat", map[string]any{"text": "the rover is ready"})
	n := unread()
	if len(n) != 1 || apitest.Path(n, 0, "kind") != "chat" || apitest.Path(n, 0, "title") != "#general · fede" {
		t.Fatalf("chat notification %v", n)
	}
	anna.JSON("POST", "/api/chat/channels/"+itoa(general)+"/mute", map[string]any{"muted": true})
	fede.JSON("POST", "/api/chat", map[string]any{"text": "nothing for anna"})
	if len(unread()) != 1 {
		t.Fatal("a muted channel notified")
	}
	_, msg := fede.Obj("POST", "/api/chat", map[string]any{"text": "check [[voce:12]] +anna"})
	n = unread()
	if len(n) != 2 || apitest.Path(n, 0, "kind") != "mention" || apitest.Path(n, 0, "body") != "check … +anna" {
		t.Fatalf("mention %v", n)
	}
	anna.JSON("POST", "/api/chat/read", map[string]any{"id": num(msg["id"]), "channel": "general"})
	if len(unread()) != 0 {
		t.Fatal("reading the channel leaves its notifications unread")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
