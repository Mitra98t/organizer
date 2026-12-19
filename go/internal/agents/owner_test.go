package agents_test

import (
	"fmt"
	"testing"

	"organizer/internal/apitest"
	_ "organizer/internal/documents"
	_ "organizer/internal/trash"
)

// owned: marco (a member) and his agent helper, which may write in every area and keeps to its own things (scope
// own); anna, another member; fede, the admin.
type owned struct {
	*world
	anna             *apitest.Client
	annaID, helperID int64
	helper           *apitest.Client
}

func newOwned(t *testing.T) *owned {
	t.Helper()
	w := newWorld(t)
	_, inv := w.fede.Obj("POST", "/api/admin/invites", nil)
	o := &owned{world: w, anna: w.s.Register(inv["code"].(string), "anna", "anna-password")}
	o.annaID = idOf(t, o.anna)
	o.helperID, o.helper = w.agent(t, w.marco, "helper", map[string]any{"scope": "own", "approve": []any{},
		"areas": map[string]any{"voci": "write", "progetti": "write", "contatti": "write", "documenti": "write", "mail": "write", "chat": "write"}})
	return o
}

// made: what c's POST answered with an id (fails otherwise).
func made(t *testing.T, c *apitest.Client, path string, body any) float64 {
	t.Helper()
	st, v := c.Obj("POST", path, body)
	if st != 200 || v["id"] == nil {
		t.Fatalf("POST %s: %d %v", path, st, v)
	}
	return v["id"].(float64)
}

// ref: the status of a [[kind:id]] link chip as c sees it (/api/refs).
func ref(t *testing.T, c *apitest.Client, kind string, id any) string {
	t.Helper()
	_, v := c.Obj("POST", "/api/refs", map[string]any{"refs": []any{[]any{kind, id}}})
	return fmt.Sprint(apitest.Path(v, fmt.Sprintf("%s:%v", kind, id), "status"))
}

// synced: the ids under key in c's /api/sync.
func synced(t *testing.T, c *apitest.Client, key string) map[float64]bool {
	t.Helper()
	_, v := c.Obj("GET", "/api/sync", nil)
	out := map[float64]bool{}
	list, _ := v[key].([]any)
	for _, x := range list {
		out[x.(map[string]any)["id"].(float64)] = true
	}
	return out
}

func TestOwnerManagesTheAgentsEntries(t *testing.T) {
	o := newOwned(t)
	todo := made(t, o.helper, "/api/entries", map[string]any{"text": "order the spare relays"})
	note := made(t, o.helper, "/api/entries", map[string]any{"text": "the bench supply drifts", "kind": "note"})
	for _, id := range []float64{todo, note} {
		if !synced(t, o.marco, "entries")[id] || ref(t, o.marco, "voce", id) != "ok" {
			t.Errorf("entry %v: its owner does not see it", id)
		}
		if synced(t, o.anna, "entries")[id] || ref(t, o.anna, "voce", id) != "hidden" {
			t.Errorf("entry %v: anna sees it", id)
		}
	}
	expect(t, "the owner edits it", status(t, o.marco, "PATCH", fmt.Sprintf("/api/entries/%v", todo), map[string]any{"title": "order 20 spare relays"}), 204)
	expect(t, "anna edits it", status(t, o.anna, "PATCH", fmt.Sprintf("/api/entries/%v", todo), map[string]any{"title": "x"}), 404)
	expect(t, "anna shares it", status(t, o.anna, "PUT", fmt.Sprintf("/api/shares/entry/%v", todo), map[string]any{"users": []any{o.annaID}}), 403)
	// Only the creator decides who sees it: the owner of the agent too, from the panel and from the bar.
	expect(t, "the owner shares it", status(t, o.marco, "PUT", fmt.Sprintf("/api/shares/entry/%v", todo), map[string]any{"users": []any{o.annaID, o.helperID}}), 204)
	if !synced(t, o.anna, "entries")[todo] {
		t.Error("shared by the owner: anna does not see it")
	}
	if n := ws(t).Get("SELECT COUNT(*) AS n FROM shares WHERE kind = 'entry' AND obj_id = ? AND user_id = ?", todo, o.helperID).Int("n"); n != 0 {
		t.Error("shared with its own creator")
	}
	expect(t, "the owner shares it from the bar", status(t, o.marco, "PATCH", fmt.Sprintf("/api/entries/%v", note), map[string]any{"text": "the bench supply drifts +fede"}), 204)
	if !synced(t, o.fede, "entries")[note] {
		t.Error("+fede by the owner: fede does not see it")
	}
	// Its updates: the owner deletes them, anna (who sees the entry now) does not.
	expect(t, "the agent writes an update", status(t, o.helper, "POST", fmt.Sprintf("/api/entries/%v/log", todo), map[string]any{"text": "asked for a quote"}), 204)
	logID := ws(t).Get("SELECT id FROM entry_log WHERE entry_id = ? AND user_id = ?", todo, o.helperID).Int("id")
	expect(t, "anna deletes the agent's update", status(t, o.anna, "DELETE", fmt.Sprintf("/api/logs/%d", logID), nil), 403)
	expect(t, "the owner deletes the agent's update", status(t, o.marco, "DELETE", fmt.Sprintf("/api/logs/%d", logID), nil), 204)
	// Trash: the owner deletes it and empties it for good (as its creator would).
	expect(t, "the owner deletes it", status(t, o.marco, "DELETE", fmt.Sprintf("/api/entries/%v", todo), nil), 204)
	expect(t, "anna purges it", status(t, o.anna, "DELETE", fmt.Sprintf("/api/trash/entry/%v", todo), nil), 403)
	expect(t, "the owner purges it", status(t, o.marco, "DELETE", fmt.Sprintf("/api/trash/entry/%v", todo), nil), 204)

	// What anna shares with the agent, or assigns to it, stays between them.
	secret := made(t, o.anna, "/api/entries", map[string]any{"text": "anna's draft budget"})
	ws(t).Exec("INSERT INTO shares (kind, obj_id, user_id) VALUES ('entry', ?, ?)", secret, o.helperID)
	if !synced(t, o.helper, "entries")[secret] {
		t.Fatal("the agent does not see what anna shared with it")
	}
	if synced(t, o.marco, "entries")[secret] || ref(t, o.marco, "voce", secret) != "hidden" {
		t.Error("the owner sees what anna shared with his agent")
	}
	// The agent sees what it saw before, and no more.
	mine := made(t, o.marco, "/api/entries", map[string]any{"text": "marco's own todo"})
	if synced(t, o.helper, "entries")[mine] {
		t.Error("scope own: the agent sees its owner's todo")
	}
}

func TestOwnerManagesTheAgentsMail(t *testing.T) {
	o := newOwned(t)
	// The agent writes a new mail: its draft lives in a conversation of its own, which it does not share.
	draft := made(t, o.helper, "/api/entries", map[string]any{"kind": "mail", "text": "Quote for 20 relay boards"})
	tr := ws(t).Get("SELECT t.id, t.topic_id, t.owner_id FROM mail_threads t JOIN entries e ON e.thread_id = t.id WHERE e.id = ?", draft)
	thread, topic := tr.Int("id"), tr.Int("topic_id")
	if tr.Int("owner_id") != o.helperID {
		t.Fatalf("the draft's conversation is %d's", tr.Int("owner_id"))
	}
	// Its owner sees the conversation and the topic: in /api/sync, by id, as a link.
	if !synced(t, o.marco, "mailThreads")[float64(thread)] || !synced(t, o.marco, "mailTopics")[float64(topic)] {
		t.Error("the agent's conversation is not in its owner's /api/sync")
	}
	expect(t, "the owner reads the conversation", status(t, o.marco, "GET", fmt.Sprintf("/api/mail/threads/%d", thread), nil), 200)
	expect(t, "the owner reads the topic", status(t, o.marco, "GET", fmt.Sprintf("/api/mail/topics/%d", topic), nil), 200)
	if ref(t, o.marco, "mail", thread) != "ok" || ref(t, o.marco, "topic", topic) != "ok" {
		t.Error("the owner's link chips: not ok")
	}
	// Nobody else: neither anna nor the admin.
	for _, c := range []*apitest.Client{o.anna, o.fede} {
		if synced(t, c, "mailThreads")[float64(thread)] || ref(t, c, "mail", thread) != "hidden" {
			t.Error("someone else sees the agent's conversation")
		}
		expect(t, "someone else reads it", status(t, c, "GET", fmt.Sprintf("/api/mail/threads/%d", thread), nil), 404)
		expect(t, "someone else stars it", status(t, c, "PATCH", fmt.Sprintf("/api/mail/threads/%d", thread), map[string]any{"starred": true}), 404)
		expect(t, "someone else shares it", status(t, c, "PUT", fmt.Sprintf("/api/shares/mail/%d", thread), map[string]any{"users": []any{}}), 403)
	}
	// The owner changes it as his own: star, topic title, a draft in it, sharing.
	expect(t, "the owner stars it", status(t, o.marco, "PATCH", fmt.Sprintf("/api/mail/threads/%d", thread), map[string]any{"starred": true}), 200)
	expect(t, "the owner renames the topic", status(t, o.marco, "PATCH", fmt.Sprintf("/api/mail/topics/%d", topic), map[string]any{"title": "Relay boards"}), 204)
	reply := made(t, o.marco, fmt.Sprintf("/api/mail/threads/%d/draft", thread), map[string]any{})
	if ws(t).Get("SELECT 1 FROM shares WHERE kind = 'entry' AND obj_id = ?", reply) != nil {
		t.Error("the owner's draft in his agent's conversation is shared as if for someone else to send")
	}
	expect(t, "the owner shares the conversation", status(t, o.marco, "PUT", fmt.Sprintf("/api/shares/mail/%d", thread), map[string]any{"users": []any{o.annaID}}), 204)
	expect(t, "anna reads it, shared", status(t, o.anna, "GET", fmt.Sprintf("/api/mail/threads/%d", thread), nil), 200)
	expect(t, "anna stars it (not hers)", status(t, o.anna, "PATCH", fmt.Sprintf("/api/mail/threads/%d", thread), map[string]any{"starred": false}), 404)
	// A person's topic and the agent's stay apart.
	own := made(t, o.marco, "/api/entries", map[string]any{"kind": "mail", "text": "Marco's own mail"})
	ownTopic := ws(t).Get("SELECT t.topic_id FROM mail_threads t JOIN entries e ON e.thread_id = t.id WHERE e.id = ?", own).Int("topic_id")
	expect(t, "the agent's conversation into the owner's topic", status(t, o.marco, "PATCH", fmt.Sprintf("/api/mail/threads/%d", thread), map[string]any{"topic": ownTopic}), 400)
	expect(t, "the agent's topic to another workspace", status(t, o.marco, "POST", fmt.Sprintf("/api/mail/topics/%d/move", topic), map[string]any{"ws": 2}), 400)
	// He sends the draft (a new mail: whoever it is handed to sends it).
	expect(t, "the owner sends the agent's draft", status(t, o.marco, "POST", fmt.Sprintf("/api/entries/%v/send", draft), nil), 200)

	// Trash: the owner deletes it, finds it in his trash, restores it.
	expect(t, "the owner deletes it", status(t, o.marco, "DELETE", fmt.Sprintf("/api/mail/threads/%d", thread), nil), 204)
	_, trash := o.marco.Obj("GET", "/api/trash", nil)
	if list, _ := trash["threads"].([]any); len(list) != 1 {
		t.Errorf("the owner's trash: %v", trash["threads"])
	}
	expect(t, "anna restores it", status(t, o.anna, "POST", fmt.Sprintf("/api/trash/thread/%d/restore", thread), nil), 404)
	expect(t, "the owner restores it", status(t, o.marco, "POST", fmt.Sprintf("/api/trash/thread/%d/restore", thread), nil), 204)

	// anna's conversation shared with the agent: the agent reads it, its owner does not.
	hers := made(t, o.anna, "/api/entries", map[string]any{"kind": "mail", "text": "Anna's offer"})
	ht := ws(t).Get("SELECT thread_id FROM entries WHERE id = ?", hers).Int("thread_id")
	ws(t).Exec("INSERT INTO shares (kind, obj_id, user_id) VALUES ('mail', ?, ?)", ht, o.helperID)
	expect(t, "the agent reads anna's shared conversation", status(t, o.helper, "GET", fmt.Sprintf("/api/mail/threads/%d", ht), nil), 200)
	expect(t, "the owner reads anna's conversation shared with his agent", status(t, o.marco, "GET", fmt.Sprintf("/api/mail/threads/%d", ht), nil), 404)
	if synced(t, o.marco, "mailThreads")[float64(ht)] || ref(t, o.marco, "mail", ht) != "hidden" {
		t.Error("the owner sees anna's conversation shared with his agent")
	}

	// The agent deleted: what it owned stays, and its owner keeps seeing it.
	expect(t, "delete the agent", status(t, o.marco, "DELETE", fmt.Sprintf("/api/agents/%d", o.helperID), nil), 204)
	expect(t, "the owner reads it after", status(t, o.marco, "GET", fmt.Sprintf("/api/mail/threads/%d", thread), nil), 200)
	if !synced(t, o.marco, "entries")[draft] {
		t.Error("the deleted agent's draft: its owner does not see it")
	}
}

func TestOwnerManagesTheAgentsProjectsContactsNotes(t *testing.T) {
	o := newOwned(t)
	project := made(t, o.helper, "/api/projects", map[string]any{"name": "Relay tester", "tag": "relaytester"})
	contact := made(t, o.helper, "/api/contacts", map[string]any{"name": "Example Supplier", "email": "sales@example.com"})
	item := made(t, o.marco, "/api/items", map[string]any{"code": "RLY-001", "name": "relay board"})
	doc := made(t, o.marco, fmt.Sprintf("/api/items/%v/docs", item), map[string]any{"url": "https://example.com/rly-001.pdf", "label": "Datasheet"})
	note := made(t, o.helper, fmt.Sprintf("/api/docs/%v/notes", doc), map[string]any{"text": "pin 3 is not GND"})

	for _, c := range []struct {
		kind, key, refKind, share string
		id                        float64
	}{
		{"project", "projects", "progetto", "project", project},
		{"contact", "contacts", "contatto", "contact", contact},
		{"note", "docNotes", "nota", "docnote", note},
	} {
		if !synced(t, o.marco, c.key)[c.id] || ref(t, o.marco, c.refKind, c.id) != "ok" {
			t.Errorf("%s: its owner does not see it", c.kind)
		}
		if synced(t, o.anna, c.key)[c.id] || ref(t, o.anna, c.refKind, c.id) != "hidden" {
			t.Errorf("%s: anna sees it", c.kind)
		}
		expect(t, c.kind+": anna shares it", status(t, o.anna, "PUT", fmt.Sprintf("/api/shares/%s/%v", c.share, c.id), map[string]any{"users": []any{o.annaID}}), 403)
		expect(t, c.kind+": the owner shares it", status(t, o.marco, "PUT", fmt.Sprintf("/api/shares/%s/%v", c.share, c.id), map[string]any{"users": []any{o.annaID}}), 204)
		if !synced(t, o.anna, c.key)[c.id] {
			t.Errorf("%s: shared by the owner, anna does not see it", c.kind)
		}
	}
	// A project is deleted by its creator (or an admin): its creator's owner too, not anna who sees it now.
	expect(t, "anna deletes the agent's project", status(t, o.anna, "DELETE", fmt.Sprintf("/api/projects/%v", project), nil), 403)
	expect(t, "the owner deletes the agent's project", status(t, o.marco, "DELETE", fmt.Sprintf("/api/projects/%v", project), nil), 204)
	// A note's sharing from its text: its author's, its author's owner's.
	expect(t, "the owner shares the note from its text", status(t, o.marco, "PATCH", fmt.Sprintf("/api/doc-notes/%v", note), map[string]any{"text": "pin 3 is not GND +fede"}), 204)
	expect(t, "anna shares the note from its text", status(t, o.anna, "PATCH", fmt.Sprintf("/api/doc-notes/%v", note), map[string]any{"text": "pin 3 +anna"}), 403)

	// anna's contact shared with the agent: not its owner's.
	hers := made(t, o.anna, "/api/contacts", map[string]any{"name": "Anna's Contact"})
	ws(t).Exec("INSERT INTO shares (kind, obj_id, user_id) VALUES ('contact', ?, ?)", hers, o.helperID)
	if !synced(t, o.helper, "contacts")[hers] || synced(t, o.marco, "contacts")[hers] {
		t.Error("anna's contact shared with the agent: seen by the agent only")
	}
}

func TestOwnerDeletesTheAgentsMessages(t *testing.T) {
	o := newOwned(t)
	_, general := o.marco.Obj("GET", "/api/sync", nil)
	generalID := apitest.Path(general, "chatChannels", 0, "id")
	// The agent writes in #general through a link: its owner opens it, fede (who manages the channels) consents.
	st, l := o.marco.Obj("POST", "/api/agent-links", map[string]any{"agent_id": o.helperID, "peer_kind": "channel", "peer_id": generalID})
	if st != 200 {
		t.Fatalf("channel link: %d %v", st, l)
	}
	if l["status"] != "active" {
		expect(t, "fede consents", status(t, o.fede, "POST", fmt.Sprintf("/api/agent-links/%v/consent", l["id"]), nil), 204)
	}
	msg := made(t, o.helper, "/api/chat", map[string]any{"channel": generalID, "text": "the build is green"})
	expect(t, "anna deletes the agent's message", status(t, o.anna, "DELETE", fmt.Sprintf("/api/chat/%v", msg), nil), 403)
	expect(t, "the owner edits it (it is the agent's word)", status(t, o.marco, "PATCH", fmt.Sprintf("/api/chat/%v", msg), map[string]any{"text": "x"}), 403)
	expect(t, "the owner deletes it", status(t, o.marco, "DELETE", fmt.Sprintf("/api/chat/%v", msg), nil), 204)
}
