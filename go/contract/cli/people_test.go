package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	. "organizer/contract"
)

func titles(d Res) []string {
	var out []string
	for _, e := range d.List("entries") {
		out = append(out, str(e.(map[string]any)["title"]))
	}
	sort.Strings(out)
	return out
}

func (x *env) private(t *testing.T) {
	token := x.cfg.token
	me := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Token(token)) }
	cookie := x.cookieOf(t, "luca", "luca-password")
	luca := func() Res { t.Helper(); return x.call(t, "GET", "/sync", nil, Cookie(cookie)) }
	lucaID := luca().Num("me", "id")

	mine := me("POST", "/entries", map[string]any{"text": "just mine"}).Num("id")
	shared := me("POST", "/entries", map[string]any{"text": "to see +luca"}).Num("id")
	assigned := me("POST", "/entries", map[string]any{"text": "to do ++luca"}).Num("id")
	me("POST", "/entries", map[string]any{"text": "for everyone +all"})
	me("POST", "/entries", map[string]any{"text": "for whom? +nobody"})
	d := luca()
	Equal(t, titles(d), []string{"for everyone", "to do", "to see"})
	Equal(t, Find(d.Get("entries"), "id", assigned)["assignee_id"], lucaID)
	Equal(t, Find(d.Get("entries"), "id", shared)["assignee_id"], nil)
	True(t, some(d.Get("shares"), func(s map[string]any) bool {
		return s["kind"] == "entry" && is(s["obj_id"], shared) && is(s["user_id"], lucaID)
	}), "the share of the entry")
	Equal(t, x.call(t, "GET", fmt.Sprintf("/entries/%v", mine), nil, Cookie(cookie)).Status, 404)
	whom := filter(me("GET", "/sync", nil).Get("entries"), func(e map[string]any) bool { return strings.HasPrefix(str(e["title"]), "for whom?") })
	Equal(t, me("GET", fmt.Sprintf("/entries/%v", whom[0]["id"]), nil).Get("title"), "for whom? +nobody")

	// Only its creator decides who to share it with; the sharing can be removed too.
	Equal(t, x.call(t, "PUT", fmt.Sprintf("/shares/entry/%v", shared), map[string]any{"users": []any{}}, Cookie(cookie)).Status, 403)
	me("PUT", fmt.Sprintf("/shares/entry/%v", shared), map[string]any{"users": []any{}, "all": false})
	Equal(t, titles(luca()), []string{"for everyone", "to do"})
	me("PUT", fmt.Sprintf("/shares/entry/%v", mine), map[string]any{"users": []any{lucaID}})
	True(t, containsStr(titles(luca()), "just mine"), "shared afterwards")

	// Private projects and contacts, shared from the bar or the panel; notes on documents with +person in the text.
	pid := me("POST", "/projects", map[string]any{"name": "Secret"}).Num("id")
	me("POST", "/projects", map[string]any{"name": "Shared", "share": []any{"luca"}})
	cid := me("POST", "/contacts", map[string]any{"name": "Supplier", "email": "f@x.example"}).Num("id")
	doc := me("GET", "/sync", nil).Obj("docs", 0)
	me("POST", fmt.Sprintf("/docs/%v/notes", doc["id"]), map[string]any{"text": "my note"})
	me("POST", fmt.Sprintf("/docs/%v/notes", doc["id"]), map[string]any{"text": "look here +luca"})
	d = luca()
	Equal(t, Pluck(d.Get("projects"), "name"), []any{"Shared"})
	Equal(t, len(d.List("contacts")), 0)
	Equal(t, Pluck(d.Get("docNotes"), "text"), []any{"look here"})
	True(t, Find(d.Get("docs"), "id", doc["id"]) != nil, "inventory and documents stay everyone's")
	me("PUT", fmt.Sprintf("/shares/project/%v", pid), map[string]any{"all": true})
	me("PUT", fmt.Sprintf("/shares/contact/%v", cid), map[string]any{"users": []any{lucaID}})
	d = luca()
	Equal(t, []any{len(d.List("projects")), Pluck(d.Get("contacts"), "name")}, []any{2, []any{"Supplier"}})

	// "all" is not a username.
	code := me("POST", "/admin/invites", nil).Str("code")
	Equal(t, x.call(t, "POST", "/register", map[string]any{"code": code, "username": "all", "password": "all-password"}).Status, 400)
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (x *env) quotedLinks(t *testing.T) {
	token := x.cfg.token
	me := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Token(token)) }
	cookie := x.cookieOf(t, "luca", "luca-password")
	priv := me("POST", "/entries", map[string]any{"text": "segreta"}).Num("id")
	open := me("POST", "/entries", map[string]any{"text": "for luca +luca"}).Num("id")
	gone := me("POST", "/entries", map[string]any{"text": "to delete +luca"}).Num("id")
	me("DELETE", fmt.Sprintf("/entries/%v", gone), nil)
	pid := me("POST", "/projects", map[string]any{"name": "Reserved"}).Num("id")
	r := x.call(t, "POST", "/refs", map[string]any{"refs": []any{[]any{"voce", priv}, []any{"voce", open}, []any{"voce", gone}, []any{"progetto", pid}, []any{"voce", 999999}}}, Cookie(cookie))
	Equal(t, r.Get(fmt.Sprintf("voce:%v", priv)), map[string]any{"status": "hidden"})
	Equal(t, []any{r.Get(fmt.Sprintf("voce:%v", open), "status"), r.Get(fmt.Sprintf("voce:%v", open), "title")}, []any{"ok", "for luca"})
	Equal(t, r.Get(fmt.Sprintf("voce:%v", gone), "status"), "gone")
	Equal(t, r.Get(fmt.Sprintf("progetto:%v", pid), "status"), "hidden")
	Equal(t, r.Get("voce:999999", "status"), "gone")
}

func (x *env) notifications(t *testing.T) {
	token := x.cfg.token
	me := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Token(token)) }
	cookie := x.cookieOf(t, "luca", "luca-password")
	luca := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Cookie(cookie)) }
	luca("POST", "/notifications/read", map[string]any{"all": true})
	fresh := func() [][]any {
		out := [][]any{}
		for _, n := range filter(luca("GET", "/sync", nil).Get("notifications"), func(n map[string]any) bool { return n["read_at"] == nil }) {
			out = append(out, []any{n["kind"], n["title"], n["body"]})
		}
		return out
	}
	titlesOf := func(n [][]any) []string {
		out := []string{}
		for _, x := range n {
			out = append(out, str(x[1]))
		}
		return out
	}

	a := me("POST", "/entries", map[string]any{"text": "solder the connector ++luca"}).Num("id")
	me("POST", "/entries", map[string]any{"text": "read the manual +luca"})
	me("POST", "/entries", map[string]any{"text": "just mine too"})
	n := fresh()
	ts := titlesOf(n)
	sort.Strings(ts)
	Equal(t, ts, []string{"fede assigned you a todo", "fede shared a todo with you"})
	True(t, anyRow(n, func(r []any) bool { return r[2] == "solder the connector" }), "the todo's text")
	me("POST", fmt.Sprintf("/entries/%v/log", a), map[string]any{"text": "half done, your turn +luca"})
	True(t, anyRow(fresh(), func(r []any) bool { return r[1] == "fede mentioned you in an update" }), "mentioned in an update")

	// Chat: every message to whoever has not muted; muted, only mentions. Reading the channel clears them.
	luca("POST", "/notifications/read", map[string]any{"all": true})
	me("POST", "/chat", map[string]any{"text": "coffee break", "channel": "general"})
	Equal(t, titlesOf(fresh()), []string{"#general · fede"})
	gen := Find(luca("GET", "/sync", nil).Get("chatChannels"), "name", "general")
	luca("POST", fmt.Sprintf("/chat/channels/%v/mute", gen["id"]), map[string]any{"muted": true})
	luca("POST", "/notifications/read", map[string]any{"all": true})
	me("POST", "/chat", map[string]any{"text": "another message", "channel": "general"})
	Equal(t, fresh(), [][]any{})
	mid := me("POST", "/chat", map[string]any{"text": "need a hand +luca", "channel": "general"}).Num("id")
	Equal(t, titlesOf(fresh()), []string{"fede mentioned you in #general"})
	Equal(t, Find(luca("GET", "/sync", nil).Get("chatChannels"), "name", "general")["muted"], 1)
	luca("POST", "/chat/read", map[string]any{"id": mid, "channel": gen["id"]})
	Equal(t, fresh(), [][]any{})
	luca("POST", fmt.Sprintf("/chat/channels/%v/mute", gen["id"]), map[string]any{"muted": false})

	// Note on a document with +luca; a system notification leads to the right address.
	doc := me("GET", "/sync", nil).Obj("docs", 0)
	me("POST", fmt.Sprintf("/docs/%v/notes", doc["id"]), map[string]any{"text": "check the dimension +luca"})
	note := luca("GET", "/sync", nil).Obj("notifications", 0)
	Match(t, str(note["title"]), `mentioned you in a note on`)
	opened := luca("GET", fmt.Sprintf("/notifications/%v", note["id"]), nil)
	Equal(t, []any{strings.SplitN(opened.Str("url"), "?", 2)[0], truthy(opened.Get("workspace_id"))}, []any{fmt.Sprintf("#/d/%v", doc["id"]), true})
	Equal(t, luca("GET", "/sync", nil).Get("notifications", 0, "read_at") != nil, true)
	Equal(t, luca("POST", "/push/subscribe", map[string]any{"endpoint": "http://non-https", "keys": map[string]any{}}).Status, 400)
}

func anyRow(rows [][]any, fn func([]any) bool) bool {
	for _, r := range rows {
		if fn(r) {
			return true
		}
	}
	return false
}

func (x *env) tour(t *testing.T) {
	cookie := x.cookieOf(t, "fede", PASSWORD)
	me := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Cookie(cookie)) }
	Equal(t, me("GET", "/sync", nil).Get("onboarded"), false) // new account: it gets the tour invitation
	// In Italian: the tour's content is created in the language of the request.
	start := x.call(t, "POST", "/tour/start", nil, Cookie(cookie), Header("X-Lang", "it"))
	ids := start.Obj("ids")
	True(t, truthy(ids["pdf"]) && truthy(ids["model"]) && truthy(ids["entry"]) && truthy(ids["thread"]), "the tour's ids")
	Equal(t, me("GET", "/sync", nil).Get("onboarded"), true)
	wsID := start.Get("workspace_id")
	Equal(t, me("POST", "/tour/start", nil).Get("workspace_id"), wsID) // the same one is resumed
	me("POST", fmt.Sprintf("/workspaces/%v/switch", wsID), nil)
	d := me("GET", "/sync", nil)
	Equal(t, d.Get("tourWs"), wsID)
	True(t, truthy(Find(d.Get("workspaces"), "id", wsID)["tour"]), "the tour's workspace")
	var members []string
	for _, u := range filter(d.Get("users"), func(u map[string]any) bool { return truthy(u["member"]) }) {
		members = append(members, str(u["username"]))
	}
	sort.Strings(members)
	Equal(t, members, []string{"anna", "fede", "luca"})
	myID := d.Num("me", "id")
	True(t, some(d.Get("entries"), func(e map[string]any) bool {
		return strings.HasPrefix(str(e["title"]), "calibrare sensori") && is(e["assignee_id"], myID)
	}), "by Anna, assigned to you")
	True(t, some(d.Get("entries"), func(e map[string]any) bool {
		return e["kind"] == "mail" && is(e["awaiting_reply"], 0) && truthy(e["done_at"])
	}), "a sent mail")
	Equal(t, []any{len(d.List("mailThreads")), len(d.List("mailMsgs"))}, []any{3, 3}) // quote (draft), delivery (2 messages), power supplies
	Equal(t, Pluck(d.Get("chatChannels"), "name"), []any{"generale", "officina"})
	True(t, some(d.Get("docNotes"), func(n map[string]any) bool { return n["z"] != nil }), "a note on the model")
	Equal(t, x.call(t, "GET", fmt.Sprintf("/docs/%v/file", ids["pdf"]), nil, Cookie(cookie)).Header.Get("Content-Type"), "application/pdf")
	// With the app open in the test workspace (live updates): deleting it closes the connection and the server
	// must not write to it any more.
	live := x.open(t, "/api/events", map[string]string{"Cookie": cookie, "X-Requested-With": "organizer", "Content-Type": "application/json"})
	live.next(t, "")
	me("POST", "/tour/end", map[string]any{"delete": true})
	live.close()
	after := me("GET", "/sync", nil)
	Equal(t, after.Get("tourWs"), nil)
	True(t, Find(after.Get("workspaces"), "id", wsID) == nil, "the tour's workspace is gone")
	True(t, !is(after.Get("workspace", "id"), num(wsID)), "another workspace is active")
}

func (x *env) offline(t *testing.T) {
	token := x.cfg.token
	post := func(body map[string]any) Res { t.Helper(); return x.call(t, "POST", "/entries", body, Token(token)) }
	a := post(map[string]any{"text": "written on the train", "kind": "todo", "client_id": "cid-123"})
	b := post(map[string]any{"text": "written on the train", "kind": "todo", "client_id": "cid-123"})
	Equal(t, a.Get("id"), b.Get("id"))
	done := post(map[string]any{"text": "done offline", "kind": "todo", "client_id": "cid-456", "done": "2026-10-29T08:00:00.000Z"})
	Equal(t, x.call(t, "GET", fmt.Sprintf("/entries/%v", done.Get("id")), nil, Token(token)).Get("done_at"), "2026-10-29T08:00:00.000Z")
	n := post(map[string]any{"text": "offline note", "kind": "note", "client_id": "cid-789", "done": true})
	Equal(t, x.call(t, "GET", fmt.Sprintf("/entries/%v", n.Get("id")), nil, Token(token)).Get("done_at"), nil) // notes are not "done"
}

func (x *env) channels(t *testing.T) {
	token := x.cfg.token
	me := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Token(token)) }
	cookie := x.cookieOf(t, "luca", "luca-password")
	luca := func(method, p string, body any) Res { t.Helper(); return x.call(t, method, p, body, Cookie(cookie)) }
	lucaID := luca("GET", "/sync", nil).Num("me", "id")

	// #general belongs to everyone (the previous chat); new channels only to the chosen people.
	off := me("POST", "/chat/channels", map[string]any{"name": "workshop", "members": []any{map[string]any{"user_id": lucaID, "can_write": false}}}).Num("id")
	secret := me("POST", "/chat/channels", map[string]any{"name": "reserved"}).Num("id")
	me("POST", "/chat", map[string]any{"text": "just for a few", "channel": secret})
	me("POST", "/chat", map[string]any{"text": "in the workshop", "channel": "workshop"})
	d := luca("GET", "/sync", nil)
	var chans [][]any
	for _, c := range d.List("chatChannels") {
		m := c.(map[string]any)
		chans = append(chans, []any{m["name"], m["can_write"]})
	}
	Equal(t, chans, [][]any{{"general", 1}, {"workshop", 0}})
	True(t, !some(d.Get("chat"), func(m map[string]any) bool { return is(m["channel_id"], secret) }), "nothing of the reserved channel")
	Equal(t, Find(d.Get("chatChannels"), "id", off)["unread"], 1)
	Equal(t, luca("POST", "/chat", map[string]any{"text": "may I?", "channel": off}).Status, 403)
	Equal(t, luca("GET", fmt.Sprintf("/chat?channel=%v", secret), nil).Status, 404)
	chat := d.List("chat")
	luca("POST", "/chat/read", map[string]any{"id": chat[len(chat)-1].(map[string]any)["id"], "channel": off})
	Equal(t, Find(luca("GET", "/sync", nil).Get("chatChannels"), "id", off)["unread"], 0)

	// Managing channels: admins, or whoever has the "canali" permission.
	Equal(t, luca("POST", "/chat/channels", map[string]any{"name": "mine"}).Status, 403)
	me("PATCH", fmt.Sprintf("/admin/users/%v", lucaID), map[string]any{"perms": map[string]any{"canali": "write"}})
	Equal(t, luca("POST", "/chat/channels", map[string]any{"name": "mine"}).Status, 200)
	d = luca("GET", "/sync", nil)
	Equal(t, d.Get("canManageChannels"), true)
	True(t, some(d.Get("chatChannels"), func(c map[string]any) bool { return c["name"] == "reserved" && !truthy(c["member"]) }), "sees it to manage it, without messages")
	True(t, !some(d.Get("chat"), func(m map[string]any) bool { return is(m["channel_id"], secret) }), "still no messages of it")
	me("PATCH", fmt.Sprintf("/admin/users/%v", lucaID), map[string]any{"perms": nil})
}

func (x *env) feedback(t *testing.T) {
	token := x.cfg.token
	cookie := x.cookieOf(t, "luca", "luca-password")
	id := x.call(t, "POST", "/feedback", map[string]any{"text": "the Send button does not respond", "page": "#/mail", "version": "0.13.0"}, Cookie(cookie)).Num("id")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")
	Equal(t, x.srv.JSON(t, "POST", fmt.Sprintf("/feedback/%v/files?name=screen.png", id), nil, Cookie(cookie), Raw(png, "image/png")).Status, 200)
	Equal(t, x.srv.JSON(t, "POST", fmt.Sprintf("/feedback/%v/files?name=x.txt", id), nil, Cookie(cookie), Raw("no", "text/plain")).Status, 400)
	Equal(t, x.call(t, "GET", "/feedback", nil, Cookie(cookie)).Status, 403) // luca does not run the instance
	Equal(t, x.call(t, "GET", "/sync", nil, Token(token)).Get("feedbackOpen"), 1)
	f := x.call(t, "GET", "/feedback", nil, Token(token)).Obj(0)
	Equal(t, []any{f["text"], f["username"], f["page"], Pluck(f["files"], "name")}, []any{"the Send button does not respond", "luca", "#/mail", []any{"screen.png"}})
	img := must(t, x.do("GET", fmt.Sprintf("/feedback/files/%v", Path(f, "files", 0, "id")), map[string]string{"Authorization": "Bearer " + token}, nil))
	Equal(t, string(img.body), string(png))

	// The export (make feedback): with the Go server, its `organizer feedback-export` command on the data folder (the
	// JS ran the Node tool server/feedback-export.js, only with the Node server).
	out := x.feedbackExport(t)
	subs, _ := os.ReadDir(out)
	if len(subs) != 1 {
		t.Fatalf("feedback-export: %v", subs)
	}
	md, _ := os.ReadFile(filepath.Join(out, subs[0].Name(), "feedback.md"))
	True(t, regexp.MustCompile(`the Send button does not respond[\s\S]*1-screen\.png`).Match(md), "feedback.md:\n", string(md))
	x.call(t, "PATCH", fmt.Sprintf("/feedback/%v", id), map[string]any{"status": "done"}, Token(token))
	Equal(t, x.call(t, "GET", "/feedback", nil, Token(token)).Body, []any{})
}

func (x *env) tokens(t *testing.T) {
	token := x.cfg.token
	// Without a token and without the app's header changes stay blocked.
	Equal(t, x.srv.JSON(t, "POST", "/entries", nil, NoCookie, NoCSRF, Raw("{}", "text/plain;charset=UTF-8")).Status, 403)
	Equal(t, x.call(t, "POST", "/entries", map[string]any{"text": "from the bot"}, Token(token)).Status, 200)
	Equal(t, must(t, x.do("GET", "/me", map[string]string{"Authorization": "Bearer " + token, "X-Workspace": "99"}, nil)).status, 403)
	Equal(t, x.call(t, "POST", "/tokens", map[string]any{"name": "another"}, Token(token)).Status, 403)

	// org logout: the CLI's token revoked (then it forgets the server).
	x.apiOK(t, "DELETE", fmt.Sprintf("/tokens/%v", x.cfg.tokenID), nil)
	x.cfg = cliConfig{}
	Equal(t, x.call(t, "GET", "/me", nil, Token(token)).Status, 401)
	// (org ls then says "not signed in": the CLI's own check, no request.)
}

func (x *env) chat(t *testing.T) {
	// A second person in the workspace, who joined with an invite.
	cookie := x.cookieOf(t, "fede", PASSWORD)
	code := x.call(t, "POST", "/admin/invites", nil, Cookie(cookie)).Str("code")
	reg := x.srv.Call(t, "POST", "/register", map[string]any{"code": code, "username": "marco", "password": PASSWORD}, NoCookie, Header("Content-Type", "application/json"))
	reg.Body.Close()
	marco := CookieOf(reg)
	sync := func(c string) Res { t.Helper(); return x.call(t, "GET", "/sync", nil, Cookie(c)) }
	Equal(t, sync(marco).Get("chatUnread"), 0) // the chat before joining does not count

	id := x.call(t, "POST", "/chat", map[string]any{"text": "look at [[doc:1]] of #SCH-042"}, Cookie(cookie)).Num("id")
	Equal(t, sync(marco).Get("chatUnread"), 1)
	Equal(t, sync(cookie).Get("chatUnread"), 0) // one's own messages are not "unread"
	Equal(t, x.call(t, "PATCH", fmt.Sprintf("/chat/%v", id), map[string]any{"text": "no"}, Cookie(marco)).Status, 403)

	x.call(t, "POST", "/chat/read", map[string]any{"id": id}, Cookie(marco))
	s := sync(marco)
	Equal(t, s.Get("chatUnread"), 0)
	chat := s.List("chat")
	Equal(t, chat[len(chat)-1].(map[string]any)["text"], "look at [[doc:1]] of #SCH-042")
	Equal(t, Pluck(x.call(t, "GET", fmt.Sprintf("/chat?after=%v", id-1), nil, Cookie(marco)).Body, "id"), []any{id})
}
