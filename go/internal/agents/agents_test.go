package agents_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/agents"
	"organizer/internal/api"
	"organizer/internal/apitest"
	_ "organizer/internal/chat"
	_ "organizer/internal/contacts"
	_ "organizer/internal/core"
	"organizer/internal/db"
	_ "organizer/internal/entries"
	_ "organizer/internal/mail"
	_ "organizer/internal/thunderbird"
	_ "organizer/internal/tokens"
	_ "organizer/internal/transfer"
	"organizer/internal/util"
	_ "organizer/internal/workspaces"
)

// world: fede (admin of workspace 1) and marco (a member), each signed in.
type world struct {
	s               *apitest.Server
	fede, marco     *apitest.Client
	fedeID, marcoID int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	marco := s.Register(inv["code"].(string), "marco", "marco-password")
	w := &world{s: s, fede: fede, marco: marco}
	w.fedeID = idOf(t, fede)
	w.marcoID = idOf(t, marco)
	return w
}

func idOf(t *testing.T, c *apitest.Client) int64 {
	t.Helper()
	_, me := c.Obj("GET", "/api/me", nil)
	return int64(apitest.Path(me, "user", "id").(float64))
}

// agent makes an agent of c's (policy over the defaults, nil = the defaults): its id and a client with its token.
func (w *world) agent(t *testing.T, c *apitest.Client, username string, policy map[string]any) (int64, *apitest.Client) {
	t.Helper()
	body := map[string]any{"username": username, "name": strings.ToUpper(username[:1]) + username[1:], "description": "helps with " + username, "vendor": "claude"}
	if policy != nil {
		body["policy"] = policy
	}
	st, v := c.Obj("POST", "/api/agents", body)
	if st != 200 {
		t.Fatalf("new agent %s: %d %v", username, st, v)
	}
	return int64(apitest.Path(v, "agent", "id").(float64)), w.s.WithToken(v["token"].(string))
}

func status(t *testing.T, c *apitest.Client, method, path string, body any) int {
	t.Helper()
	res := c.Do(method, path, body)
	res.Body.Close()
	return res.StatusCode
}

func expect(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %d, want %d", what, got, want)
	}
}

func ws(t *testing.T) *db.WS {
	t.Helper()
	return accounts.Scope(accounts.WorkspaceByID(1))
}

// asAgent is how the MCP server calls this package's functions for an agent: its api.User as the router makes it.
func asAgent(id, owner int64) *api.User {
	return &api.User{ID: id, Agent: true, OwnerID: owner, WorkspaceID: 1}
}

func asPerson(id int64) *api.User { return &api.User{ID: id, WorkspaceID: 1} }

// fails runs fn and gives the status it failed with (0 = it did not).
func fails(fn func()) (status int) {
	defer func() {
		if e := recover(); e != nil {
			if he, ok := e.(*util.HttpError); ok {
				status = he.Status
				return
			}
			panic(e)
		}
	}()
	fn()
	return 0
}

func titles(t *testing.T, c *apitest.Client) []string {
	t.Helper()
	st, v := c.Obj("GET", "/api/sync", nil)
	if st != 200 {
		t.Fatalf("sync: %d %v", st, v)
	}
	var out []string
	for _, e := range v["entries"].([]any) {
		out = append(out, e.(map[string]any)["title"].(string))
	}
	return out
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestAgentsBelongToTheirOwner(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", nil)

	// Its token: an agent of workspace 1, bound to it, marked (bot = 1) in the members' copy.
	_, me := bot.Obj("GET", "/api/me", nil)
	if apitest.Path(me, "user", "kind") != "agent" || apitest.Path(me, "bound") != 1.0 || apitest.Path(me, "user", "owner_id") != float64(w.fedeID) {
		t.Errorf("the agent's /api/me: %v", me)
	}
	_, s := w.fede.Obj("GET", "/api/sync", nil)
	found := false
	for _, u := range s["users"].([]any) {
		m := u.(map[string]any)
		if m["id"] == float64(botID) {
			found = m["bot"] == 1.0 && m["bot_owner"] == float64(w.fedeID)
		}
	}
	if !found {
		t.Error("the agent is not in the members' copy with its owner")
	}
	// The owner sees it in full, the others brief.
	for _, c := range []struct {
		who  *apitest.Client
		full bool
	}{{w.fede, true}, {w.marco, false}} {
		_, list := c.who.JSON("GET", "/api/agents", nil)
		a := list.([]any)[0].(map[string]any)
		if (a["policy"] != nil) != c.full || (a["tokens"] != nil) != c.full || a["description"] != "helps with fedebot" {
			t.Errorf("GET /api/agents (full %v): %v", c.full, a)
		}
	}
	// Only its owner manages it: not another member; an admin only pauses, revokes and deletes (admin_test.go).
	marcoBot, _ := w.agent(t, w.marco, "marcobot", nil)
	for _, r := range []struct {
		c      *apitest.Client
		method string
		path   string
	}{
		{w.marco, "PATCH", fmt.Sprintf("/api/agents/%d", botID)}, {w.marco, "DELETE", fmt.Sprintf("/api/agents/%d", botID)},
		{w.marco, "POST", fmt.Sprintf("/api/agents/%d/token", botID)}, {w.marco, "GET", fmt.Sprintf("/api/agents/%d/log", botID)},
		{w.fede, "PATCH", fmt.Sprintf("/api/agents/%d", marcoBot)}, {w.fede, "POST", fmt.Sprintf("/api/agents/%d/token", marcoBot)},
	} {
		expect(t, r.method+" "+r.path, status(t, r.c, r.method, r.path, map[string]any{"name": "x"}), 403)
	}
	// Agents are managed from the app: not with a token, the agent's nor a person's.
	expect(t, "an agent makes an agent", status(t, bot, "POST", "/api/agents", map[string]any{"username": "child"}), 403)
	_, tok := w.fede.Obj("POST", "/api/tokens", map[string]any{"name": "script"})
	script := w.s.WithToken(tok["token"].(string))
	expect(t, "a person's token makes an agent", status(t, script, "POST", "/api/agents", map[string]any{"username": "child"}), 403)
	expect(t, "a person's token lists agents", status(t, script, "GET", "/api/agents", nil), 403)

	// The same username: refused in the workspace, or when a person has it.
	expect(t, "same agent twice", status(t, w.fede, "POST", "/api/agents", map[string]any{"username": "fedebot"}), 409)
	expect(t, "a person's username", status(t, w.fede, "POST", "/api/agents", map[string]any{"username": "marco"}), 409)
	// Agents have no password.
	if _, st := w.s.Login("fedebot", "!"); st != 401 {
		t.Errorf("an agent logs in: %d", st)
	}

	// A new token: the old one stops working.
	_, nt := w.fede.Obj("POST", fmt.Sprintf("/api/agents/%d/token", botID), nil)
	expect(t, "old token", status(t, bot, "GET", "/api/sync", nil), 401)
	bot2 := w.s.WithToken(nt["token"].(string))
	expect(t, "new token", status(t, bot2, "GET", "/api/sync", nil), 200)

	// The ceiling's agents per person.
	expect(t, "rules by a member", status(t, w.marco, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"maxAgentsPerPerson": 1}), 403)
	expect(t, "rules by the admin", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"maxAgentsPerPerson": 1}), 200)
	expect(t, "over the agents per person", status(t, w.fede, "POST", "/api/agents", map[string]any{"username": "second"}), 403)
	expect(t, "rules by an agent", status(t, bot2, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"maxAgentsPerPerson": 9}), 403)

	// Its owner removes it: its token goes, its tasks stay unassigned.
	var task int64
	agents.CreateTask(ws(t), asPerson(w.fedeID), util.Obj{"title": "check the bracket drawings", "agent_id": float64(botID)})
	task = ws(t).Get("SELECT id FROM agent_tasks").Int("id")
	expect(t, "delete", status(t, w.fede, "DELETE", fmt.Sprintf("/api/agents/%d", botID), nil), 204)
	expect(t, "token of a deleted agent", status(t, bot2, "GET", "/api/sync", nil), 401)
	if !ws(t).Get("SELECT agent_id FROM agent_tasks WHERE id = ?", task).IsNull("agent_id") {
		t.Error("the task keeps the deleted agent")
	}
}

func TestWhatAnAgentNeverDoes(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{"areas": map[string]any{"mail": "write", "contatti": "write"}})
	for _, r := range [][2]string{
		{"GET", "/api/admin/invites"}, {"POST", "/api/admin/invites"}, {"PATCH", "/api/admin/users/1"}, {"GET", "/api/admin/backup"},
		{"GET", "/api/tokens"}, {"POST", "/api/tokens"}, {"POST", "/api/workspaces"}, {"PATCH", "/api/workspaces/1"},
		{"GET", "/api/agents"}, {"POST", "/api/agent-links"}, {"GET", "/api/agent-tasks"}, {"PUT", "/api/workspaces/1/agent-rules"},
		{"POST", "/api/agent-approvals/1"}, {"POST", "/api/chat/channels"}, {"POST", "/api/import"}, {"POST", "/api/mail/sent"},
		{"PATCH", "/api/me"},
	} {
		if st := status(t, bot, r[0], r[1], map[string]any{"name": "x"}); st != 403 {
			t.Errorf("an agent: %s %s → %d", r[0], r[1], st)
		}
	}
	// It is never admin, and its permissions have no capability.
	_, s := bot.Obj("GET", "/api/sync", nil)
	if apitest.Path(s, "me", "is_admin") != 0.0 || apitest.Path(s, "perms", "canali") != "none" || apitest.Path(s, "perms", "agenti") != "none" {
		t.Errorf("the agent's sync: me %v perms %v", s["me"], s["perms"])
	}
	expect(t, "an agent made admin", status(t, w.fede, "PATCH", fmt.Sprintf("/api/admin/users/%d", int64(apitest.Path(s, "me", "id").(float64))), map[string]any{"is_admin": true}), 400)
	// It never sends mail, whatever its policy: Allowed says no to send.
	a := agents.Load(apitest.Path(s, "me", "id"))
	if agents.Allowed(a, "mail", "send") || !agents.Allowed(a, "mail", "write") {
		t.Error("an agent may send mail")
	}
}

func TestPolicyOwnerAndCeiling(t *testing.T) {
	w := newWorld(t)
	_, fbot := w.agent(t, w.fede, "fedebot", nil) // the defaults: todos write, contacts and mail none
	expect(t, "entry (todos write)", status(t, fbot, "POST", "/api/entries", map[string]any{"text": "order the enclosure screws"}), 200)
	expect(t, "contact (none)", status(t, fbot, "POST", "/api/contacts", map[string]any{"name": "Buyer"}), 403)
	expect(t, "an item (inventory read)", status(t, fbot, "POST", "/api/items", map[string]any{"code": "SCH-042"}), 403)

	// Never more than its owner: marco may only read todos, his agent too.
	expect(t, "perms", status(t, w.fede, "PATCH", fmt.Sprintf("/api/admin/users/%d", w.marcoID), map[string]any{"perms": map[string]any{"voci": "read"}}), 200)
	mid, mbot := w.agent(t, w.marco, "marcobot", map[string]any{"areas": map[string]any{"voci": "write"}})
	expect(t, "entry by an agent of an owner who only reads", status(t, mbot, "POST", "/api/entries", map[string]any{"text": "a todo"}), 403)
	if a := agents.Load(mid); agents.Allowed(a, "voci", "write") || !agents.Allowed(a, "voci", "read") {
		t.Error("Allowed: the owner's permissions")
	}

	// The ceiling lowers everybody's agents (and raising it gives back what the policy has).
	expect(t, "rules", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"areasMax": map[string]any{"voci": "read"}}), 200)
	expect(t, "entry over the ceiling", status(t, fbot, "POST", "/api/entries", map[string]any{"text": "another todo"}), 403)
	expect(t, "rules", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"areasMax": map[string]any{"voci": "write"}}), 200)
	expect(t, "entry under the ceiling again", status(t, fbot, "POST", "/api/entries", map[string]any{"text": "another todo"}), 200)
	expect(t, "invalid rules", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"crossOwner": "everybody"}), 400)

	// Its owner changes the policy: contacts read now.
	_, list := w.fede.JSON("GET", "/api/agents", nil)
	fid := int64(list.([]any)[0].(map[string]any)["id"].(float64))
	expect(t, "invalid policy", status(t, w.fede, "PATCH", fmt.Sprintf("/api/agents/%d", fid), map[string]any{"policy": map[string]any{"scope": "everything"}}), 400)
	st, v := w.fede.Obj("PATCH", fmt.Sprintf("/api/agents/%d", fid), map[string]any{"policy": map[string]any{"areas": map[string]any{"contatti": "read"}}})
	if st != 200 || apitest.Path(v, "perms", "contatti") != "read" || apitest.Path(v, "policy", "areas", "voci") != "write" {
		t.Errorf("policy changed: %d %v", st, v)
	}
	expect(t, "contact (read only)", status(t, fbot, "POST", "/api/contacts", map[string]any{"name": "Buyer"}), 403)
	if a := agents.Load(fid); !agents.Allowed(a, "contatti", "read") || agents.Allowed(a, "contatti", "write") {
		t.Error("Allowed: contacts read")
	}

	// Paused: nothing but /api/me.
	expect(t, "pause", status(t, w.fede, "PATCH", fmt.Sprintf("/api/agents/%d", fid), map[string]any{"paused": true}), 200)
	expect(t, "paused agent writes", status(t, fbot, "POST", "/api/entries", map[string]any{"text": "while paused"}), 403)
	expect(t, "paused agent reads", status(t, fbot, "GET", "/api/sync", nil), 403)
	expect(t, "paused agent's me", status(t, fbot, "GET", "/api/me", nil), 200)
}

func TestScopeAndProjects(t *testing.T) {
	w := newWorld(t)
	// fede's own todo, one marco shares with fede, one marco keeps to himself; a project with a subproject.
	_, rover := w.fede.Obj("POST", "/api/projects", map[string]any{"name": "Rover", "tag": "rover"})
	_, arm := w.fede.Obj("POST", "/api/projects", map[string]any{"name": "Arm", "tag": "arm", "parent_id": rover["id"]})
	w.fede.JSON("POST", "/api/projects", map[string]any{"name": "Bench", "tag": "bench"})
	w.fede.JSON("POST", "/api/entries", map[string]any{"text": "fede's own todo"})
	w.fede.JSON("POST", "/api/entries", map[string]any{"text": "calibrate the arm @arm"})
	w.fede.JSON("POST", "/api/entries", map[string]any{"text": "clean the bench @bench"})
	w.marco.JSON("POST", "/api/entries", map[string]any{"text": "shared with fede +fede"})
	w.marco.JSON("POST", "/api/entries", map[string]any{"text": "marco's private todo"})
	_ = arm

	id, bot := w.agent(t, w.fede, "fedebot", nil) // scope owner
	got := titles(t, bot)
	for _, want := range []string{"fede's own todo", "shared with fede", "calibrate the arm", "clean the bench"} {
		if !has(got, want) {
			t.Errorf("scope owner: %q missing in %v", want, got)
		}
	}
	if has(got, "marco's private todo") {
		t.Error("scope owner: an agent sees what its owner does not")
	}
	// Its own entry: seen by the agent and by its owner (and not by marco).
	bot.JSON("POST", "/api/entries", map[string]any{"text": "written by the agent"})
	if !has(titles(t, bot), "written by the agent") || !has(titles(t, w.fede), "written by the agent") || has(titles(t, w.marco), "written by the agent") {
		t.Error("an agent's entry: seen by it and its owner only")
	}

	patch := func(p map[string]any) {
		t.Helper()
		expect(t, "policy", status(t, w.fede, "PATCH", fmt.Sprintf("/api/agents/%d", id), map[string]any{"policy": p}), 200)
	}
	// owner-own: what fede (or his agents) made, not what marco shared with him.
	patch(map[string]any{"scope": "owner-own"})
	got = titles(t, bot)
	if !has(got, "fede's own todo") || has(got, "shared with fede") || !has(got, "written by the agent") {
		t.Errorf("scope owner-own: %v", got)
	}
	// own: only its own (and what is shared with it).
	patch(map[string]any{"scope": "own"})
	got = titles(t, bot)
	if has(got, "fede's own todo") || has(got, "shared with fede") || !has(got, "written by the agent") {
		t.Errorf("scope own: %v", got)
	}
	// Reading one by id what the scope excludes: 404.
	fedeTodo := ws(t).Get("SELECT id FROM entries WHERE title = ?", "fede's own todo").Int("id")
	expect(t, "an excluded entry by id", status(t, bot, "GET", fmt.Sprintf("/api/entries/%d", fedeTodo), nil), 404)
	w.marco.JSON("POST", "/api/entries", map[string]any{"text": "for the agent +fedebot"}) // marco shares with the agent: needs a link
	if has(titles(t, bot), "for the agent") {
		t.Error("shared with an agent without a link")
	}

	// A list of projects: its owner's things only in those trees (the subproject's too).
	patch(map[string]any{"scope": "owner", "projects": []any{rover["id"]}})
	got = titles(t, bot)
	if !has(got, "calibrate the arm") || has(got, "clean the bench") || has(got, "fede's own todo") || !has(got, "written by the agent") {
		t.Errorf("projects [rover]: %v", got)
	}
	_, s := bot.Obj("GET", "/api/sync", nil)
	var names []string
	for _, p := range s["projects"].([]any) {
		names = append(names, p.(map[string]any)["name"].(string))
	}
	if !has(names, "Rover") || !has(names, "Arm") || has(names, "Bench") {
		t.Errorf("projects [rover]: projects %v", names)
	}
	patch(map[string]any{"projects": nil})
	if !has(titles(t, bot), "clean the bench") {
		t.Error("projects null: all again")
	}
}

func TestLinksForMessages(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", nil)
	sibID, _ := w.agent(t, w.fede, "fedehelper", nil)
	_, general := w.fede.Obj("GET", "/api/sync", nil)
	generalID := apitest.Path(general, "chatChannels", 0, "id")

	// With its owner and its siblings always.
	st, dm := bot.Obj("POST", "/api/chat/direct", map[string]any{"user_id": w.fedeID})
	expect(t, "agent ↔ owner", st, 200)
	expect(t, "agent writes to its owner", status(t, bot, "POST", "/api/chat", map[string]any{"channel": dm["id"], "text": "done"}), 200)
	expect(t, "agent ↔ sibling", status(t, bot, "POST", "/api/chat/direct", map[string]any{"user_id": sibID}), 200)

	// A channel without a link: it reads, it does not write.
	expect(t, "agent writes in #general", status(t, bot, "POST", "/api/chat", map[string]any{"channel": generalID, "text": "hello"}), 403)
	expect(t, "agent reads #general", status(t, bot, "GET", fmt.Sprintf("/api/chat?channel=%v", generalID), nil), 200)
	// A link with the channel: fede manages the channels (admin), so he consents at once.
	st, l := w.fede.Obj("POST", "/api/agent-links", map[string]any{"agent_id": botID, "peer_kind": "channel", "peer_id": generalID})
	if st != 200 || l["status"] != "active" {
		t.Fatalf("channel link: %d %v", st, l)
	}
	expect(t, "agent writes in #general with a link", status(t, bot, "POST", "/api/chat", map[string]any{"channel": generalID, "text": "hello"}), 200)

	// marco and fede's agent: nothing without a link.
	expect(t, "marco opens a chat with fede's agent", status(t, w.marco, "POST", "/api/chat/direct", map[string]any{"user_id": botID}), 403)
	expect(t, "fede's agent opens a chat with marco", status(t, bot, "POST", "/api/chat/direct", map[string]any{"user_id": w.marcoID}), 403)
	// A person naming someone else's agent without a link: the message goes, the agent is not told (below).
	st, sent := w.marco.Obj("POST", "/api/chat", map[string]any{"channel": generalID, "text": "+fedehelper can you check?"})
	if st != 200 || fmt.Sprint(sent["unreached"]) != "[fedehelper]" {
		t.Errorf("marco mentions fede's helper: %d %v", st, sent)
	}
	if n := accounts.Acc.Get("SELECT COUNT(*) AS n FROM notifications WHERE user_id = ?", sibID).Int("n"); n != 0 {
		t.Errorf("fede's helper was told %d times", n)
	}
	expect(t, "fede's agent mentions marco in #general (no link with marco, a link with the channel)",
		status(t, bot, "POST", "/api/chat", map[string]any{"channel": generalID, "text": "+marco the drawings"}), 200)
	w.agent(t, w.marco, "marcobot", nil)
	expect(t, "fede's agent mentions marco's agent in #general: an agent still needs a link",
		status(t, bot, "POST", "/api/chat", map[string]any{"channel": generalID, "text": "+marcobot the drawings"}), 403)
	expect(t, "marco mentions fede's agent, linked with #general", status(t, w.marco, "POST", "/api/chat", map[string]any{"channel": generalID, "text": "+fedebot thanks"}), 200)
	expect(t, "marco mentions fede", status(t, w.marco, "POST", "/api/chat", map[string]any{"channel": generalID, "text": "+fede ok"}), 200)
	expect(t, "marco assigns to fede's helper", status(t, w.marco, "POST", "/api/entries", map[string]any{"text": "check the PSU ++fedehelper"}), 403)
	expect(t, "marco assigns by id", status(t, w.marco, "POST", "/api/entries", map[string]any{"text": "check the PSU", "assignee_id": sibID}), 403)
	expect(t, "fede assigns to his helper", status(t, w.fede, "POST", "/api/entries", map[string]any{"text": "check the PSU ++fedehelper"}), 200)

	// Only the owner opens a link; it works once marco consents; marco cannot consent to someone else's.
	expect(t, "marco opens a link for fede's agent", status(t, w.marco, "POST", "/api/agent-links", map[string]any{"agent_id": botID, "peer_kind": "person", "peer_id": w.marcoID}), 403)
	st, link := w.fede.Obj("POST", "/api/agent-links", map[string]any{"agent_id": botID, "peer_kind": "person", "peer_id": w.marcoID})
	if st != 200 || link["status"] != "pending" {
		t.Fatalf("person link: %d %v", st, link)
	}
	linkID := link["id"]
	expect(t, "pending: marco still cannot", status(t, w.marco, "POST", "/api/chat/direct", map[string]any{"user_id": botID}), 403)
	expect(t, "fede consents for marco", status(t, w.fede, "POST", fmt.Sprintf("/api/agent-links/%v/consent", linkID), nil), 403)
	_, ls := w.marco.JSON("GET", "/api/agent-links", nil)
	if len(ls.([]any)) != 1 {
		t.Errorf("marco's links: %v", ls)
	}
	expect(t, "marco consents", status(t, w.marco, "POST", fmt.Sprintf("/api/agent-links/%v/consent", linkID), nil), 204)
	st, dm2 := w.marco.Obj("POST", "/api/chat/direct", map[string]any{"user_id": botID})
	expect(t, "marco ↔ fede's agent with a link", st, 200)
	expect(t, "the agent writes to marco", status(t, bot, "POST", "/api/chat", map[string]any{"channel": dm2["id"], "text": "the drawings are ready"}), 200)
	expect(t, "marco assigns to fede's agent", status(t, w.marco, "POST", "/api/entries", map[string]any{"text": "check the motor", "assignee_id": botID}), 200)

	// The ceiling lowered: the link is suspended (not deleted); raised again it works.
	expect(t, "crossOwner off", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"crossOwner": "off"}), 200)
	expect(t, "suspended", status(t, w.marco, "POST", "/api/chat", map[string]any{"channel": dm2["id"], "text": "still there?"}), 403)
	_, ls = w.fede.JSON("GET", "/api/agent-links", nil)
	for _, x := range ls.([]any) {
		if x.(map[string]any)["peer_kind"] == "person" && x.(map[string]any)["status"] != "suspended" {
			t.Errorf("link under a lower ceiling: %v", x)
		}
	}
	expect(t, "crossOwner people", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"crossOwner": "people"}), 200)
	expect(t, "back", status(t, w.marco, "POST", "/api/chat", map[string]any{"channel": dm2["id"], "text": "still there?"}), 200)
	// Channels off: the channel link is suspended too.
	expect(t, "channels off", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"channels": false}), 200)
	expect(t, "agent in #general, channels off", status(t, bot, "POST", "/api/chat", map[string]any{"channel": generalID, "text": "hello"}), 403)

	// Either side ends it.
	expect(t, "marco revokes", status(t, w.marco, "POST", fmt.Sprintf("/api/agent-links/%v/revoke", linkID), nil), 204)
	expect(t, "after the revoke", status(t, bot, "POST", "/api/chat", map[string]any{"channel": dm2["id"], "text": "hello?"}), 403)
}

func TestLinksBetweenOwners(t *testing.T) {
	w := newWorld(t)
	fbID, fbot := w.agent(t, w.fede, "fedebot", nil)
	mbID, mbot := w.agent(t, w.marco, "marcobot", nil)
	_ = fbot
	// Another person's agent: only with crossOwner all.
	expect(t, "agent link with crossOwner people", status(t, w.marco, "POST", "/api/agent-links", map[string]any{"agent_id": mbID, "peer_kind": "agent", "peer_id": fbID}), 403)
	expect(t, "crossOwner all", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"crossOwner": "all"}), 200)
	st, l := w.marco.Obj("POST", "/api/agent-links", map[string]any{"agent_id": mbID, "peer_kind": "agent", "peer_id": fbID})
	if st != 200 || l["status"] != "pending" {
		t.Fatalf("agent link: %d %v", st, l)
	}
	expect(t, "the same link twice", status(t, w.marco, "POST", "/api/agent-links", map[string]any{"agent_id": mbID, "peer_kind": "agent", "peer_id": fbID}), 409)
	expect(t, "pending: marco's agent to fede's", status(t, mbot, "POST", "/api/chat/direct", map[string]any{"user_id": fbID}), 403)
	expect(t, "marco consents for fede", status(t, w.marco, "POST", fmt.Sprintf("/api/agent-links/%v/consent", l["id"]), nil), 403)
	expect(t, "fede consents (owner of the other agent)", status(t, w.fede, "POST", fmt.Sprintf("/api/agent-links/%v/consent", l["id"]), nil), 204)
	expect(t, "marco's agent to fede's", status(t, mbot, "POST", "/api/chat/direct", map[string]any{"user_id": fbID}), 200)

	// Tasks for another owner's agent go through the link, onto its owner's board.
	mb := asAgent(mbID, w.marcoID)
	var task int64
	if st := fails(func() {
		task = agents.CreateTask(ws(t), mb, util.Obj{"title": "review the PSU schematic", "agent_id": float64(fbID)})
	}); st != 0 {
		t.Fatalf("task for a linked agent: %d", st)
	}
	tr := ws(t).Get("SELECT owner_id, created_by FROM agent_tasks WHERE id = ?", task)
	if tr.Int("owner_id") != w.fedeID || tr.Int("created_by") != mbID {
		t.Errorf("the task's board: %v", tr)
	}
	// Its author sees it and comments; it does not run it nor close it; fede's board stays private otherwise.
	if fails(func() { agents.CommentTask(ws(t), mb, task, "the datasheet is in the docs") }) != 0 {
		t.Error("the author comments")
	}
	expect(t, "the author marks it done", fails(func() { agents.UpdateTask(ws(t), mb, task, util.Obj{"status": "done"}) }), 403)
	expect(t, "the author runs it", fails(func() { agents.StartRun(ws(t), mb, task, "", "manual") }), 403)
	other := agents.CreateTask(ws(t), asPerson(w.fedeID), util.Obj{"title": "fede's private task"})
	expect(t, "fede's other task, from marco's agent", fails(func() { agents.TaskFor(ws(t), mb, other) }), 404)
	// crossOwner people again: suspended, no new task.
	expect(t, "crossOwner people", status(t, w.fede, "PUT", "/api/workspaces/1/agent-rules", map[string]any{"crossOwner": "people"}), 200)
	expect(t, "task through a suspended link", fails(func() { agents.CreateTask(ws(t), mb, util.Obj{"title": "one more", "agent_id": float64(fbID)}) }), 403)
	expect(t, "comment through a suspended link", fails(func() { agents.CommentTask(ws(t), mb, task, "still there?") }), 403)
}

func TestTasksBoards(t *testing.T) {
	w := newWorld(t)
	fbID, _ := w.agent(t, w.fede, "fedebot", nil)
	sibID, _ := w.agent(t, w.fede, "fedehelper", nil)
	mbID, _ := w.agent(t, w.marco, "marcobot", nil)
	fb := asAgent(fbID, w.fedeID)

	st, v := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "prepare the release notes", "agent_id": fbID, "priority": 2, "due": "2026-12-24"})
	if st != 200 {
		t.Fatalf("task: %d %v", st, v)
	}
	task := v["id"]
	// Private: marco does not see it, and fede (admin) does not see marco's.
	expect(t, "marco reads fede's task", status(t, w.marco, "GET", fmt.Sprintf("/api/agent-tasks/%v", task), nil), 404)
	_, mt := w.marco.Obj("POST", "/api/agent-tasks", map[string]any{"title": "marco's task", "agent_id": mbID})
	expect(t, "the admin reads marco's task", status(t, w.fede, "GET", fmt.Sprintf("/api/agent-tasks/%v", mt["id"]), nil), 404)
	expect(t, "the admin changes marco's task", status(t, w.fede, "PATCH", fmt.Sprintf("/api/agent-tasks/%v", mt["id"]), map[string]any{"status": "done"}), 404)
	_, s := w.marco.Obj("GET", "/api/sync", nil)
	if n := len(s["agentTasks"].([]any)); n != 1 {
		t.Errorf("marco's agentTasks: %d", n)
	}
	// A person gives no task to someone else's agent without a link, nor an unassigned one on another board.
	expect(t, "marco's task for fede's agent", status(t, w.marco, "POST", "/api/agent-tasks", map[string]any{"title": "x", "agent_id": fbID}), 403)

	// The agent splits it and delegates a piece to its sibling; to marco's agent it cannot.
	var sub int64
	if st := fails(func() {
		sub = agents.CreateTask(ws(t), fb, util.Obj{"title": "collect the changes", "parent_id": task, "agent_id": float64(sibID)})
	}); st != 0 {
		t.Fatalf("subtask for a sibling: %d", st)
	}
	expect(t, "subtask for another owner's agent", fails(func() {
		agents.CreateTask(ws(t), fb, util.Obj{"title": "x", "parent_id": task, "agent_id": float64(mbID)})
	}), 400)
	expect(t, "moving a task to another owner's agent", fails(func() { agents.UpdateTask(ws(t), fb, sub, util.Obj{"agent_id": float64(mbID)}) }), 400)
	expect(t, "a task under its own subtask", fails(func() { agents.UpdateTask(ws(t), fb, task, util.Obj{"parent_id": float64(sub)}) }), 400)
	// The sibling works on it: status, result, a comment.
	sib := asAgent(sibID, w.fedeID)
	if fails(func() {
		agents.UpdateTask(ws(t), sib, sub, util.Obj{"status": "done", "result": "12 changes since v1.2"})
		agents.CommentTask(ws(t), sib, sub, "listed in the description")
	}) != 0 {
		t.Error("the sibling works on its task")
	}
	_, view := w.fede.Obj("GET", fmt.Sprintf("/api/agent-tasks/%v", sub), nil)
	if view["status"] != "done" || len(view["comments"].([]any)) != 1 || view["parent_id"] != task {
		t.Errorf("the subtask: %v", view)
	}
	// A task that repeats: its agent does not close it, its owner may, and done it still runs at its times.
	_, rep := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "morning summary", "agent_id": fbID,
		"schedule": map[string]any{"kind": "every", "every": 60}, "catch_up": true})
	expect(t, "its agent closes a task that repeats", fails(func() { agents.UpdateTask(ws(t), fb, rep["id"], util.Obj{"status": "done"}) }), 400)
	if fails(func() {
		agents.UpdateTask(ws(t), fb, rep["id"], util.Obj{"status": "review", "result": "3 mails to answer"})
	}) != 0 {
		t.Error("its agent moves it to review")
	}
	expect(t, "its owner closes it", status(t, w.fede, "PATCH", fmt.Sprintf("/api/agent-tasks/%v", rep["id"]), map[string]any{"status": "done"}), 204)
	_, rv := w.fede.Obj("GET", fmt.Sprintf("/api/agent-tasks/%v", rep["id"]), nil)
	if rv["catch_up"] != float64(1) {
		t.Errorf("catch_up: %v", rv["catch_up"])
	}
	due := false
	for _, x := range agents.DueWork(ws(t), w.fedeID, time.Now().Add(2*time.Hour)) {
		due = due || fmt.Sprint(x.Get("task_id")) == fmt.Sprint(rep["id"]) && x.Get("repeats") == true
	}
	if !due {
		t.Error("a task that repeats, done, still runs at its times")
	}
	// Invalid values.
	expect(t, "bad status", status(t, w.fede, "PATCH", fmt.Sprintf("/api/agent-tasks/%v", task), map[string]any{"status": "later"}), 400)
	expect(t, "bad schedule", status(t, w.fede, "PATCH", fmt.Sprintf("/api/agent-tasks/%v", task), map[string]any{"schedule": map[string]any{"kind": "every", "every": 1}}), 400)
	expect(t, "no title", status(t, w.fede, "POST", "/api/agent-tasks", map[string]any{"title": ""}), 400)
	// Comments from the app; delete from the board only.
	expect(t, "comment", status(t, w.fede, "POST", fmt.Sprintf("/api/agent-tasks/%v/comments", task), map[string]any{"text": "add the screenshots"}), 200)
	expect(t, "marco deletes fede's task", status(t, w.marco, "DELETE", fmt.Sprintf("/api/agent-tasks/%v", task), nil), 404)
	expect(t, "fede deletes it", status(t, w.fede, "DELETE", fmt.Sprintf("/api/agent-tasks/%v", task), nil), 204)
	if ws(t).Get("SELECT 1 FROM agent_tasks WHERE id = ?", sub) != nil {
		t.Error("the subtask stays without its task")
	}
}

func TestRunner(t *testing.T) {
	w := newWorld(t)
	fbID, _ := w.agent(t, w.fede, "fedebot", nil)
	_, v := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "nightly check of the stock", "agent_id": fbID,
		"schedule": map[string]any{"kind": "every", "every": 10}})
	task := v["id"]
	_, once := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "summarise the week", "agent_id": fbID, "auto": true})
	// Made now: an every-10-minutes task is not due yet; the auto one is.
	_, work := w.fede.JSON("GET", "/api/agents/runner/work?tz=Europe/Rome", nil)
	if l := work.([]any); len(l) != 1 || l[0].(map[string]any)["task_id"] != once["id"] || l[0].(map[string]any)["reason"] != "auto" {
		t.Errorf("work: %v", work)
	}
	// Made 10 and a half minutes ago: due (its time went by 30 s ago).
	ws(t).Exec("UPDATE agent_tasks SET created_at = ? WHERE id = ?", util.ISO(time.Now().Add(-10*time.Minute-30*time.Second)), task)
	_, work = w.fede.JSON("GET", "/api/agents/runner/work", nil)
	if len(work.([]any)) != 2 {
		t.Errorf("work with the scheduled task due: %v", work)
	}
	// marco's runner sees none of it, nor claims it.
	_, mw := w.marco.JSON("GET", "/api/agents/runner/work", nil)
	if len(mw.([]any)) != 0 {
		t.Errorf("marco's work: %v", mw)
	}
	expect(t, "marco claims", status(t, w.marco, "POST", "/api/agents/runner/claim", map[string]any{"task_id": task}), 404)
	// Claimed once: the second computer gets 409.
	st, run := w.fede.Obj("POST", "/api/agents/runner/claim", map[string]any{"task_id": task, "runner": "lab-pc"})
	if st != 200 || run["reason"] != "schedule" {
		t.Fatalf("claim: %d %v", st, run)
	}
	expect(t, "second claim", status(t, w.fede, "POST", "/api/agents/runner/claim", map[string]any{"task_id": task, "runner": "laptop"}), 409)
	expect(t, "step", status(t, w.fede, "POST", "/api/agents/runner/steps", map[string]any{"run_id": run["run_id"], "kind": "run", "text": "inventory --low"}), 204)
	expect(t, "marco's step", status(t, w.marco, "POST", "/api/agents/runner/steps", map[string]any{"run_id": run["run_id"], "text": "x"}), 404)
	expect(t, "end", status(t, w.fede, "POST", "/api/agents/runner/end", map[string]any{"run_id": run["run_id"], "status": "ok", "summary": "3 items low"}), 204)
	expect(t, "end twice", status(t, w.fede, "POST", "/api/agents/runner/end", map[string]any{"run_id": run["run_id"], "status": "ok"}), 409)
	_, view := w.fede.Obj("GET", fmt.Sprintf("/api/agent-tasks/%v", task), nil)
	r0 := apitest.Path(view, "runs", 0).(map[string]any)
	if r0["status"] != "ok" || r0["summary"] != "3 items low" || r0["runner"] != "lab-pc" || len(r0["steps"].([]any)) != 1 || view["last_status"] != "ok" {
		t.Errorf("the run: %v / %v", r0, view)
	}
	// Just run: not due again; Run now makes it due.
	_, work = w.fede.JSON("GET", "/api/agents/runner/work", nil)
	if len(work.([]any)) != 1 {
		t.Errorf("work after the run: %v", work)
	}
	expect(t, "run now", status(t, w.fede, "POST", fmt.Sprintf("/api/agent-tasks/%v/run", task), nil), 204)
	_, work = w.fede.JSON("GET", "/api/agents/runner/work", nil)
	if len(work.([]any)) != 2 {
		t.Errorf("work after run now: %v", work)
	}
	// A paused agent's work waits.
	w.fede.JSON("PATCH", fmt.Sprintf("/api/agents/%d", fbID), map[string]any{"paused": true})
	_, work = w.fede.JSON("GET", "/api/agents/runner/work", nil)
	if len(work.([]any)) != 0 {
		t.Errorf("work of a paused agent: %v", work)
	}
}

// Scheduled times that went by while the owner's app was not running are recorded as skipped when their runner looks
// again, once, and not made up: a task every N minutes runs only its latest time, a daily one missed by more than an
// hour waits for the next day.
func TestRunnerSkipsMissedTimes(t *testing.T) {
	w := newWorld(t)
	fbID, _ := w.agent(t, w.fede, "fedebot", nil)
	_, v := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "count the stock", "agent_id": fbID,
		"schedule": map[string]any{"kind": "every", "every": 10}})
	task := v["id"]
	// Made 25 minutes ago: its times were 15 and 5 minutes ago. The first is skipped, the second runs now.
	ws(t).Exec("UPDATE agent_tasks SET created_at = ? WHERE id = ?", util.ISO(time.Now().Add(-25*time.Minute)), task)
	for i := 0; i < 2; i++ {
		_, work := w.fede.JSON("GET", "/api/agents/runner/work?runner=lab-pc", nil)
		if l := work.([]any); len(l) != 1 || l[0].(map[string]any)["reason"] != "schedule" {
			t.Errorf("look %d: only the latest time: %v", i, work)
		}
	}
	_, view := w.fede.Obj("GET", fmt.Sprintf("/api/agent-tasks/%v", task), nil)
	runs := view["runs"].([]any)
	if len(runs) != 1 || view["last_status"] != "skipped" {
		t.Fatalf("one skipped run, recorded once: %v / %v", runs, view["last_status"])
	}
	r := runs[0].(map[string]any)
	if r["status"] != "skipped" || r["runner"] != "lab-pc" || r["ended_at"] == nil || !strings.Contains(r["summary"].(string), "not running") {
		t.Errorf("the skipped run: %v", r)
	}
	// A daily time two hours ago (UTC): missed, recorded, nothing to run.
	at := time.Now().UTC().Add(-2 * time.Hour).Format("15:04")
	_, d := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "the morning report", "agent_id": fbID,
		"schedule": map[string]any{"kind": "daily", "at": at}})
	ws(t).Exec("UPDATE agent_tasks SET created_at = ? WHERE id = ?", util.ISO(time.Now().Add(-72*time.Hour)), d["id"])
	_, work := w.fede.JSON("GET", "/api/agents/runner/work?tz=UTC", nil)
	for _, x := range work.([]any) {
		if x.(map[string]any)["task_id"] == d["id"] {
			t.Errorf("a daily time missed by two hours is not made up: %v", work)
		}
	}
	_, view = w.fede.Obj("GET", fmt.Sprintf("/api/agent-tasks/%v", d["id"]), nil)
	if runs := view["runs"].([]any); len(runs) != 1 || runs[0].(map[string]any)["status"] != "skipped" {
		t.Errorf("the daily task's skipped run: %v", runs)
	}
	// A paused agent's missed times are not recorded while it is paused.
	ws(t).Exec("UPDATE agent_tasks SET last_run_at = ? WHERE id = ?", util.ISO(time.Now().Add(-25*time.Minute)), task)
	w.fede.JSON("PATCH", fmt.Sprintf("/api/agents/%d", fbID), map[string]any{"paused": true})
	w.fede.JSON("GET", "/api/agents/runner/work", nil)
	_, view = w.fede.Obj("GET", fmt.Sprintf("/api/agent-tasks/%v", task), nil)
	if n := len(view["runs"].([]any)); n != 1 {
		t.Errorf("paused: %d runs", n)
	}
}

// The runner works in the app's Rust side with a token of the owner's: the runner's routes take it, an agent's
// token gets 403.
func TestRunnerWithAPersonToken(t *testing.T) {
	w := newWorld(t)
	fbID, bot := w.agent(t, w.fede, "fedebot", nil)
	_, v := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "say hello", "agent_id": fbID, "auto": true})
	_, tk := w.fede.Obj("POST", "/api/tokens", map[string]any{"name": "Organizer app on lab-pc"})
	app := w.s.WithToken(tk["token"].(string))
	_, work := app.JSON("GET", "/api/agents/runner/work?tz=Europe/Rome&runner=lab-pc", nil, map[string]string{"X-Workspace": "1"})
	if l, _ := work.([]any); len(l) != 1 {
		t.Fatalf("work with the token: %v", work)
	}
	st, run := app.Obj("POST", "/api/agents/runner/claim", map[string]any{"task_id": v["id"], "runner": "lab-pc"})
	if st != 200 || run["reason"] != "auto" {
		t.Fatalf("claim with the token: %d %v", st, run)
	}
	expect(t, "step with the token", status(t, app, "POST", "/api/agents/runner/steps", map[string]any{"run_id": run["run_id"], "kind": "say", "text": "hello"}), 204)
	expect(t, "end with the token", status(t, app, "POST", "/api/agents/runner/end", map[string]any{"run_id": run["run_id"], "status": "ok"}), 204)
	expect(t, "an agent looks for work", status(t, bot, "GET", "/api/agents/runner/work", nil), 403)
	expect(t, "an agent claims", status(t, bot, "POST", "/api/agents/runner/claim", map[string]any{"task_id": v["id"]}), 403)
	// Its agents' tokens are still made from the app only.
	expect(t, "a named token with a token", status(t, app, "POST", fmt.Sprintf("/api/agents/%d/tokens", fbID), map[string]any{"name": "x"}), 403)
}

// An agent's named tokens: one per place it runs from, made without stopping the others, revoked one by one. The old
// "new token" still replaces them all.
func TestAgentNamedTokens(t *testing.T) {
	w := newWorld(t)
	fbID, first := w.agent(t, w.fede, "fedebot", nil)
	path := fmt.Sprintf("/api/agents/%d/tokens", fbID)
	expect(t, "no name", status(t, w.fede, "POST", path, map[string]any{}), 400)
	expect(t, "someone else's agent", status(t, w.marco, "POST", path, map[string]any{"name": "x"}), 403)
	st, named := w.fede.Obj("POST", path, map[string]any{"name": "Organizer app on lab-pc"})
	if st != 200 || named["name"] != "Organizer app on lab-pc" || !strings.HasPrefix(named["token"].(string), "org_") {
		t.Fatalf("named token: %d %v", st, named)
	}
	runner := w.s.WithToken(named["token"].(string))
	expect(t, "the first token still works", status(t, first, "GET", "/api/me", nil), 200)
	expect(t, "the named one works", status(t, runner, "GET", "/api/me", nil), 200)
	_, list := w.fede.JSON("GET", path, nil)
	if l := list.([]any); len(l) != 2 {
		t.Errorf("two tokens: %v", list)
	}
	expect(t, "marco lists", status(t, w.marco, "GET", path, nil), 403)
	expect(t, "revoke an unknown one", status(t, w.fede, "DELETE", path+"/99999", nil), 404)
	expect(t, "revoke the named one", status(t, w.fede, "DELETE", fmt.Sprintf("%s/%v", path, named["id"]), nil), 204)
	expect(t, "the named one is revoked", status(t, runner, "GET", "/api/me", nil), 401)
	expect(t, "the first one still works", status(t, first, "GET", "/api/me", nil), 200)
	// At most MAX_AGENT_TOKENS.
	for i := 1; i < agents.MAX_AGENT_TOKENS; i++ {
		expect(t, "another", status(t, w.fede, "POST", path, map[string]any{"name": fmt.Sprintf("computer %d", i)}), 200)
	}
	expect(t, "one too many", status(t, w.fede, "POST", path, map[string]any{"name": "one too many"}), 409)
	// "New token" (lost or leaked): every previous one stops.
	_, renewed := w.fede.Obj("POST", fmt.Sprintf("/api/agents/%d/token", fbID), nil)
	expect(t, "the first after a new token", status(t, first, "GET", "/api/me", nil), 401)
	expect(t, "the new one", status(t, w.s.WithToken(renewed["token"].(string)), "GET", "/api/me", nil), 200)
	_, list = w.fede.JSON("GET", path, nil)
	if l := list.([]any); len(l) != 1 {
		t.Errorf("one token after a new one: %v", list)
	}
}

func TestApprovals(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", nil) // approve: delete, share
	_, e := bot.Obj("POST", "/api/entries", map[string]any{"text": "a todo to remove"})
	path := fmt.Sprintf("/api/entries/%v", e["id"])

	st, v := bot.Obj("DELETE", path, nil)
	if st != 403 || v["status"] != "pending" || v["approval"] == nil {
		t.Fatalf("delete waiting: %d %v", st, v)
	}
	approval := v["approval"]
	// Asked again before the answer: the same request.
	_, v2 := bot.Obj("DELETE", path, nil)
	if v2["approval"] != approval {
		t.Errorf("the same request: %v", v2)
	}
	_, s := w.fede.Obj("GET", "/api/sync", nil)
	if l := s["agentApprovals"].([]any); len(l) != 1 || l[0].(map[string]any)["action"] != "delete" {
		t.Errorf("fede's approvals: %v", s["agentApprovals"])
	}
	_, ms := w.marco.Obj("GET", "/api/sync", nil)
	if len(ms["agentApprovals"].([]any)) != 0 {
		t.Error("marco sees fede's agent's approvals")
	}
	expect(t, "marco answers", status(t, w.marco, "POST", fmt.Sprintf("/api/agent-approvals/%v", approval), map[string]any{"decision": "allow"}), 403)
	expect(t, "the agent answers itself", status(t, bot, "POST", fmt.Sprintf("/api/agent-approvals/%v", approval), map[string]any{"decision": "allow"}), 403)
	expect(t, "fede: deny", status(t, w.fede, "POST", fmt.Sprintf("/api/agent-approvals/%v", approval), map[string]any{"decision": "deny"}), 204)
	expect(t, "denied", status(t, bot, "DELETE", path, nil), 403)
	if ws(t).Get("SELECT 1 FROM entries WHERE id = ? AND deleted_at IS NULL", e["id"]) == nil {
		t.Fatal("deleted though denied")
	}
	// Asked again: a new request; allowed once.
	_, v = bot.Obj("DELETE", path, nil)
	expect(t, "fede: allow", status(t, w.fede, "POST", fmt.Sprintf("/api/agent-approvals/%v", v["approval"]), map[string]any{"decision": "allow"}), 204)
	expect(t, "allowed", status(t, bot, "DELETE", path, nil), 204)
	// Another one waits again; always takes delete off the policy.
	_, e2 := bot.Obj("POST", "/api/entries", map[string]any{"text": "another one"})
	_, v = bot.Obj("DELETE", fmt.Sprintf("/api/entries/%v", e2["id"]), nil)
	expect(t, "fede: always", status(t, w.fede, "POST", fmt.Sprintf("/api/agent-approvals/%v", v["approval"]), map[string]any{"decision": "always"}), 204)
	if a := agents.Load(botID); a.Policy.NeedsApproval("delete") || !a.Policy.NeedsApproval("share") {
		t.Errorf("after always: %v", a.Policy.Approve)
	}
	_, e3 := bot.Obj("POST", "/api/entries", map[string]any{"text": "a third one"})
	expect(t, "delete without asking now", status(t, bot, "DELETE", fmt.Sprintf("/api/entries/%v", e3["id"]), nil), 204)
	// Sharing waits too, also written in the text (+fede shares with its owner).
	if st, v := bot.Obj("POST", "/api/entries", map[string]any{"text": "for you +fede"}); st != 403 || v["status"] != "pending" {
		t.Errorf("sharing in the text: %d %v", st, v)
	}
	if st, v := bot.Obj("PUT", fmt.Sprintf("/api/shares/entry/%v", e2["id"]), map[string]any{"users": []any{w.fedeID}}); st != 403 || v["status"] != "pending" {
		t.Errorf("sharing: %d %v", st, v)
	}

	// The MCP server's way: Approve for an action, the decision used once.
	a := agents.Load(botID)
	res := agents.Approve(ws(t), a, "share", "share entry 7 with marco", "share entry 7 with marco")
	if res.Status != "pending" || agents.ApprovalOf(ws(t), a, res.ID) == nil {
		t.Errorf("Approve: %v", res)
	}
	agents.Decide(ws(t), asPerson(w.fedeID), res.ID, "allow")
	if r := agents.Approve(ws(t), a, "share", "share entry 7 with marco", "share entry 7 with marco"); r.Status != "ok" {
		t.Errorf("after allow: %v", r)
	}
	if r := agents.Approve(ws(t), a, "share", "share entry 7 with marco", "share entry 7 with marco"); r.Status != "pending" {
		t.Errorf("an allow is used once: %v", r)
	}
}

func TestRateLimitAndLog(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", map[string]any{"maxPerHour": 3})
	for i := 0; i < 3; i++ {
		expect(t, "within the limit", status(t, bot, "GET", "/api/archive", nil), 200)
	}
	res := bot.Do("GET", "/api/archive", nil)
	res.Body.Close()
	if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" {
		t.Errorf("over the limit: %d %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
	_, log := w.fede.JSON("GET", fmt.Sprintf("/api/agents/%d/log", botID), nil)
	l := log.([]any)
	if len(l) != 4 || l[0].(map[string]any)["status"] != 429.0 || l[1].(map[string]any)["tool"] != "GET /api/archive" {
		t.Errorf("the log: %v", l)
	}
}

// Keeping in touch is not work: the sync, the event stream and /api/me are logged but not counted.
func TestRateLimitCountsWork(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{"maxPerHour": 2})
	for i := 0; i < 5; i++ {
		expect(t, "sync", status(t, bot, "GET", "/api/sync", nil), 200)
		expect(t, "me", status(t, bot, "GET", "/api/me", nil), 200)
	}
	expect(t, "work 1", status(t, bot, "GET", "/api/archive", nil), 200)
	expect(t, "work 2", status(t, bot, "GET", "/api/archive", nil), 200)
	expect(t, "work 3", status(t, bot, "GET", "/api/archive", nil), 429)
	expect(t, "still in touch", status(t, bot, "GET", "/api/sync", nil), 200)
	if agents.Free("GET /api/archive") || !agents.Free("inbox (wait)") {
		t.Error("Free")
	}
}

// An agent deleted and made again with the same username: its old copy among the members (kept for what it wrote)
// gives the name up.
func TestAgentMadeAgainWithItsName(t *testing.T) {
	w := newWorld(t)
	oldID, old := w.agent(t, w.fede, "fedebot", nil)
	expect(t, "the old one writes", status(t, old, "POST", "/api/entries", map[string]any{"text": "count the relays"}), 200)
	expect(t, "deleted", status(t, w.fede, "DELETE", fmt.Sprintf("/api/agents/%d", oldID), nil), 204)
	newID, bot := w.agent(t, w.fede, "fedebot", nil)
	expect(t, "the new one writes", status(t, bot, "POST", "/api/entries", map[string]any{"text": "count the fuses"}), 200)
	if r := ws(t).Get("SELECT username FROM users WHERE id = ?", newID); r.Str("username") != "fedebot" {
		t.Errorf("the new one's copy: %v", r)
	}
	if r := ws(t).Get("SELECT username, member FROM users WHERE id = ?", oldID); r.Str("username") != fmt.Sprintf("fedebot~%d", oldID) || r.Int("member") != 0 {
		t.Errorf("the old one's copy: %v", r)
	}
	// Its id is never given again (it was the last one): what the old one wrote stays the old one's.
	if newID <= oldID {
		t.Errorf("the new one has id %d, the old one had %d", newID, oldID)
	}
	if n := ws(t).Get("SELECT COUNT(*) AS n FROM entries WHERE created_by = ?", newID).Int("n"); n != 1 {
		t.Errorf("the new one's entries: %d", n)
	}
}
