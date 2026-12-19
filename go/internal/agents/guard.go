package agents

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/chat"
	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/notify"
	"organizer/internal/parse"
	"organizer/internal/util"
)

// The router's side (api.Guard, api.Before): the policy applied to the existing routes when the caller is an agent,
// and the links applied to what reaches an agent or comes from one, so that the handlers of the other modules stay as
// they were.

func init() {
	api.Guard(guard)
	api.Before(before)
	// Private chats follow the links (chat.go asks here who may open one with whom).
	chat.MayDirect = func(w *db.WS, me, other int64) bool { return Talk(w, me, other) }
	// And whom a message reaches: an agent mentioned without a link is not told (checkChat let the person write).
	chat.Reaches = Reaches
}

// forbidden: what an agent never does, whatever its policy: tokens, accounts and admin pages, agents, links, tasks'
// and rules' management (the app's, with the session), importing data, the mail client's side (it would send mail),
// push devices, choosing a computer's folder.
var forbidden = []string{
	"/api/tokens", "/api/auth/token", "/api/admin/", "/api/agents", "/api/agent-links", "/api/agent-tasks", "/api/agent-approvals",
	"/api/import", "/api/push/", "/api/folders/pick", "/api/mail/identities", "/api/mail/stream", "/api/mail/outbox", "/api/mail/sent",
	"/api/mail/incoming", "/api/mail/backfill", "/api/mail/watch",
}

func isForbidden(method string, route *api.RouteDef) bool {
	for _, p := range forbidden {
		if strings.HasPrefix(route.Pattern, p) {
			return true
		}
	}
	if strings.Contains(route.Pattern, "/agent-rules") {
		return true
	}
	// The workspaces: an agent lists its own, it changes none.
	return method != "GET" && strings.HasPrefix(route.Pattern, "/api/workspaces")
}

// MCP_PATH is the MCP server's endpoint (package mcp), which the guard leaves to it.
const MCP_PATH = api.MCP_PATH

// guard: a request with an agent's token. Its permissions become what its policy, its owner and the ceiling allow
// (the routes' area checks and the visibility then work as for anybody), what agents never do is refused, a paused
// agent or one over its requests per hour waits; every request goes to the agent's log.
func guard(rw http.ResponseWriter, r *http.Request, route *api.RouteDef, u *api.User) func(status int) {
	if !u.Agent {
		return nil
	}
	// The MCP server (package mcp) is one route for every tool: it applies the policy, the rate limit, the approvals
	// and the log per tool call, not per request. Here only what concerns the agent as a whole: its workspace, its
	// owner, its permissions (paused, it still answers: its tools say so).
	mcp := route.Pattern == MCP_PATH
	started := time.Now()
	var w *db.WS
	tool := r.Method + " " + route.Pattern
	logIt := func(status int) {
		if w != nil {
			Log(w, u.ID, tool, r.URL.RequestURI(), status, time.Since(started).Milliseconds())
		}
	}
	// A refusal here is logged too (the router's answer comes after: its status is the error's).
	defer func() {
		if e := recover(); e != nil {
			if he, ok := e.(*util.HttpError); ok {
				logIt(he.Status)
			}
			panic(e)
		}
	}()
	a := InWorkspace(u.WorkspaceID, u.ID)
	if a == nil || u.WorkspaceID == 0 {
		util.Fail(403, "This agent works only in its own workspace")
	}
	if ws := accounts.WorkspaceByID(u.WorkspaceID); ws != nil {
		w = accounts.Scope(ws)
	}
	u.IsAdmin = false
	u.OwnerID = a.OwnerID
	u.Perms = a.Perms()
	if !a.OwnerIn() {
		util.Fail(403, "The owner of this agent is no longer in the workspace")
	}
	if isForbidden(r.Method, route) {
		util.Fail(403, "An agent cannot do this: it is for people, from the app")
	}
	if mcp {
		return nil
	}
	if a.Paused && !(r.Method == "GET" && route.Pattern == "/api/me") {
		util.Fail(403, "This agent is paused by its owner")
	}
	if w != nil && !Free(tool) {
		if wait := Spend(w, a); wait > 0 {
			rw.Header().Set("Retry-After", strconv.Itoa(wait))
			util.Fail(429, "Too many requests for this agent: try again in {minutes} minutes", map[string]any{"minutes": (wait + 59) / 60})
		}
	}
	return logIt
}

// before: in the request's workspace, before the handler. Messages, mentions, assignments and shares follow the
// links (for anybody: a person writing to someone else's agent needs a link too); an agent's changes wait for its
// owner's approval when its policy says so.
func before(c *api.Ctx) bool {
	// The MCP endpoint: its tools ask per call, and the routes they run come through here.
	if c.R.Method == "GET" || c.User == nil || c.WS == nil || c.Route.Pattern == MCP_PATH {
		return false
	}
	sharing := false // the request shares or assigns something to someone (+name, ++name, assignee, shares)
	switch c.Route.Method + " " + c.Route.Pattern {
	case "POST /api/chat":
		checkChat(c, channelRef(c, c.Body().Get("channel")), c.Body().Str("text", 4000))
	case "PATCH /api/chat/:id":
		if m := c.WS.Get("SELECT channel_id FROM chat_messages WHERE id = ? AND deleted_at IS NULL", util.Num(c.Params["id"])); m != nil {
			checkChat(c, m.Int("channel_id"), c.Body().Str("text", 4000))
		}
	case "POST /api/entries", "PATCH /api/entries/:id", "POST /api/entries/:id/log", "POST /api/projects", "PATCH /api/projects/:id",
		"POST /api/contacts", "PATCH /api/contacts/:id":
		b := c.Body()
		var ids []int64
		if b.Truthy("assignee_id") {
			ids = append(ids, int64(b.Num("assignee_id")))
		}
		for _, f := range []string{"text", "title", "name"} {
			if s, ok := b.Get(f).(string); ok {
				ids = append(ids, entries.ShareTargets(c.WS, parse.ParseShares(s).Names).IDs...)
			}
		}
		checkTargets(c, ids)
		sharing = len(ids) > 0
	case "PUT /api/shares/:kind/:id":
		var ids []int64
		for _, v := range c.Body().Array("users") {
			ids = append(ids, int64(util.JSNumber(v)))
		}
		checkTargets(c, ids)
		sharing = len(ids) > 0
	}
	if c.User.Agent && c.R.Context().Value(preApproved{}) == nil {
		return approve(c, sharing)
	}
	return false
}

type preApproved struct{}

// PreApproved marks a request whose approval was already asked for as a whole (the MCP server asks for the tool
// call, then runs the routes it needs): the routes do not ask again with a request the owner never saw. The links
// still apply.
func PreApproved(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), preApproved{}, true))
}

// channelRef is the channel a message goes to, as chat.go's channelFor finds it (0 = none found: the handler
// answers).
func channelRef(c *api.Ctx, ref any) int64 {
	list := chat.MyChannels(c.WS, c.User.ID)
	if ref == nil || ref == "" {
		for _, x := range list {
			if x.Truthy("can_write") {
				return x.Int("id")
			}
		}
		return 0
	}
	n := util.JSNumber(ref)
	name := strings.ToLower(strings.TrimLeft(util.JSString(ref), "#"))
	for _, x := range list {
		if float64(x.Int("id")) == n || strings.ToLower(x.Str("name")) == name {
			return x.Int("id")
		}
	}
	return 0
}

func memberName(w *db.WS, id int64) string {
	u := w.Get("SELECT username, name FROM users WHERE id = ?", id)
	if u.Str("name") != "" {
		return u.Str("name")
	}
	return u.Str("username")
}

// checkChat: an agent writes only where it talks (a private chat with someone it talks to, a channel it is linked
// with) and mentions (+name) only whom it talks to, or the people of a channel it is linked with. A person may name
// anybody: a message in a channel is for everyone there, so naming someone else's agent without a link does not stop
// it; the agent is simply not told (chat.Reaches) and the answer lists it in unreached.
func checkChat(c *api.Ctx, channelID int64, text string) {
	if channelID == 0 {
		return
	}
	w, u := c.WS, c.User
	other := directOther(w, channelID, u.ID)
	// A private chat: whoever writes must still talk to the other (a link may have been suspended or ended since).
	if other != 0 && !Talk(w, u.ID, other) {
		util.Fail(403, "There is no link between you and {name}: its owner can open one", map[string]any{"name": memberName(w, other)})
	}
	if u.Agent && other == 0 && !TalkChannel(w, u.ID, channelID) {
		ch := w.Get("SELECT name FROM chat_channels WHERE id = ?", channelID)
		util.Fail(403, "This agent has no link with #{name}: its owner can ask for one", map[string]any{"name": ch.Get("name")})
	}
	if !u.Agent {
		return
	}
	var members []*db.Row
	for _, r := range chat.ChannelReaders(w, channelID) {
		if m := w.Get("SELECT id, username, name FROM users WHERE id = ?", r.ID); m != nil {
			members = append(members, m)
		}
	}
	for _, id := range notify.MentionedIn(text, members) {
		if id == u.ID || id == other || Talk(w, u.ID, id) {
			continue
		}
		if p := principalOf(w, id); p != nil && p.Agent && HearsIn(w, id, channelID) {
			continue
		}
		if other == 0 && TalkChannel(w, u.ID, channelID) {
			// Linked with the channel: the people there consented through its managers.
			if p := principalOf(w, id); p != nil && !p.Agent {
				continue
			}
		}
		util.Fail(403, "There is no link between you and {name}: its owner can open one", map[string]any{"name": memberName(w, id)})
	}
}

// checkTargets: assigning or sharing to an agent, or an agent assigning or sharing to anyone, needs them to talk.
func checkTargets(c *api.Ctx, ids []int64) {
	for _, id := range ids {
		if id <= 0 || id == c.User.ID {
			continue
		}
		if !Talk(c.WS, c.User.ID, id) {
			util.Fail(403, "There is no link between you and {name}: its owner can open one", map[string]any{"name": memberName(c.WS, id)})
		}
	}
}

// actionOf is what a request of an agent does, for its policy's approvals: delete, share, item.qty, write.
func actionOf(c *api.Ctx) string {
	switch {
	case c.R.Method == "DELETE":
		return "delete"
	case c.Route.Pattern == "/api/shares/:kind/:id":
		return "share"
	case c.Route.Pattern == "/api/items/:id" && isJSON(c) && c.Body().Has("qty"):
		return "item.qty"
	}
	return "write"
}

func isJSON(c *api.Ctx) bool {
	ct := c.Header("Content-Type")
	return strings.HasPrefix(ct, "application/json")
}

// approve: a change of an agent that waits for its owner (policy approve). The request is answered 403 with the
// request's id (approval) until the owner answers; repeated after an allow, it goes through once.
func approve(c *api.Ctx, sharing bool) bool {
	a := Load(c.User.ID)
	if a == nil {
		return false
	}
	action := actionOf(c)
	if sharing && action == "write" {
		action = "share"
	}
	if !a.Policy.NeedsApproval(action) {
		return false
	}
	what := c.R.Method + " " + c.URL.Path
	key := action + " " + what
	if isJSON(c) && c.R.Method != "DELETE" {
		body := util.JSON(c.BodyValue())
		key += " " + Digest(body)
		what += " " + util.Slice16(body, 0, 300)
	}
	res := Approve(c.WS, a, action, key, what)
	switch res.Status {
	case "ok":
		return false
	case "denied":
		util.Fail(403, "Its owner did not allow it")
	}
	msg := c.Tr("Waiting for the owner's approval: repeat the request once they answer (request {id})", map[string]any{"id": res.ID})
	util.SendJSON(c.W, c.R, 403, map[string]any{"error": msg, "approval": res.ID, "status": "pending"})
	return true
}
