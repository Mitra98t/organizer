package agents

import (
	"regexp"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/agents/policy"
	"organizer/internal/api"
	"organizer/internal/auth"
	"organizer/internal/chat"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/notify"
	"organizer/internal/tokens"
	"organizer/internal/util"
)

// The app's API for agents (session only: a token, an agent's or a person's, manages nothing here): a person's own
// agents, the links, the tasks, the approvals, the workspace's ceiling (its admins), the runner of the desktop app.
// The workspace's admins also see every agent and stop it (All agents): pause, revoke a token, delete, read its log;
// never act as it (no token), change what it may do or see its owner's board.

// fromApp: these routes are the app's (a person with the session).
func fromApp(c *api.Ctx) {
	if c.User.APIToken != 0 || c.User.Agent {
		util.Fail(403, "Agents are managed from the app")
	}
}

// ownAgent is one of the user's agents in the workspace (404 when it is not an agent here, 403 when it is someone
// else's: admins included, see watched).
func ownAgent(c *api.Ctx, id any) *Agent {
	a, other := watched(c, id)
	if other {
		util.Fail(403, "Only its owner manages this agent")
	}
	return a
}

// watched is an agent of the workspace for its owner or, on the routes of All agents, for an admin of the workspace
// (other: the admin's on someone else's agent). 404 when it is not an agent here, 403 for anybody else.
func watched(c *api.Ctx, id any) (a *Agent, other bool) {
	a = InWorkspace(c.WS.ID, id)
	if a == nil {
		util.Fail(404, "Agent not found")
	}
	if a.OwnerID == c.User.ID {
		return a, false
	}
	if !c.User.IsAdmin {
		util.Fail(403, "Only its owner manages this agent")
	}
	return a, true
}

// byAdmin tells the agent's owner (while a member) what an admin did to it; the access log has it with by_id.
func byAdmin(c *api.Ctx, a *Agent, url string, title string, vars map[string]any) {
	if !a.OwnerIn() {
		return
	}
	vars["actor"], vars["agent"] = memberName(c.WS, c.User.ID), nameOf(a)
	notify.Notify([]int64{a.OwnerID}, notify.Note{WS: c.WS.ID, Kind: "security", Actor: c.User.ID, URL: url, Title: notify.T(title, vars),
		Body: notify.T("As an admin of {ws}.", map[string]any{"ws": accounts.WorkspaceByID(c.WS.ID).Str("name")})})
}

// who is the agent in the access log, with the admin when it was one (other).
func who(c *api.Ctx, a *Agent, other bool) access.Who {
	w := access.Who{UserID: a.ID, Username: a.Username}
	if other {
		w.By = c.User.ID
	}
	return w
}

// ownerOf is the agent's owner as All agents shows it: member false when they left the workspace (id null: the account
// is gone).
func ownerOf(wsID int64, a *Agent) map[string]any {
	u := accounts.GetAccount(a.OwnerID)
	if a.OwnerID == 0 || u == nil {
		return map[string]any{"id": nil, "username": "", "name": "", "member": false}
	}
	return map[string]any{"id": a.OwnerID, "username": u.Str("username"), "name": u.Str("name"), "member": accounts.RoleIn(wsID, a.OwnerID) != ""}
}

func savePolicy(a *Agent) {
	accounts.Acc.Exec("UPDATE users SET policy = ? WHERE id = ?", a.Policy.JSON(), a.ID)
}

// MAX_AGENT_TOKENS: an agent's tokens at most (one per place it runs from).
const MAX_AGENT_TOKENS = 10

func tokenName(ws *db.Row) string { return util.Slice16("agent · "+ws.Str("name"), 0, 60) }

var vendorRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

func checkVendor(v string) string {
	if v != "" && !vendorRe.MatchString(v) {
		util.Fail(400, "The vendor is a short label: claude, codex, qwen, gemini, script…")
	}
	return v
}

// policyFrom applies a request's policy (an object, partial) to p.
func policyFrom(p policy.Policy, v any) policy.Policy {
	m, ok := v.(map[string]any)
	if !ok {
		util.Fail(400, "The policy is an object")
	}
	p2, msg := policy.Apply(p, m)
	if msg != "" {
		util.Fail(400, msg)
	}
	return policy.Complete(p2)
}

// AgentsFor are the agents of the workspace as the user sees them: their own in full, the others brief (to mention
// them and open links).
func AgentsFor(wsID int64, uid int64) []*db.Row {
	out := []*db.Row{}
	for _, a := range OfWorkspace(wsID) {
		out = append(out, a.View(a.OwnerID == uid || a.ID == uid))
	}
	return out
}

func init() {
	// The agents of the workspace: one's own with their tokens, the others brief. An admin has every agent's tokens
	// and owner (All agents); the others' stay brief (no policy).
	api.Route("GET", "/api/agents", func(c *api.Ctx) any {
		fromApp(c)
		out := []*db.Row{}
		for _, a := range OfWorkspace(c.WS.ID) {
			v := a.View(a.OwnerID == c.User.ID)
			if a.OwnerID == c.User.ID || c.User.IsAdmin {
				v.Set("tokens", accounts.APITokensOf(a.ID, c.WS.ID))
			}
			if c.User.IsAdmin {
				v.Set("owner", ownerOf(c.WS.ID, a))
			}
			out = append(out, v)
		}
		return out
	})

	// A new agent of one's own: username, name, description, vendor, policy (over the defaults). The answer has its
	// token, shown only now.
	api.Route("POST", "/api/agents", func(c *api.Ctx) any {
		fromApp(c)
		b := c.Body()
		ws := accounts.WorkspaceByID(c.WS.ID)
		rules := RulesOf(c.WS.ID)
		if n := len(OfOwner(c.WS.ID, c.User.ID)); n >= rules.MaxAgentsPerPerson {
			util.Fail(403, "You have reached the agents a person may have in this workspace ({n})", map[string]any{"n": rules.MaxAgentsPerPerson})
		}
		username := b.Str("username", 32)
		if !auth.ValidUsername(username) {
			util.Fail(400, `Username: 2-32 characters among letters, digits, . _ - (not "all" nor "tutti")`)
		}
		if accounts.Acc.Get("SELECT 1 FROM users WHERE username = ? AND kind != 'agent'", username) != nil {
			util.Fail(409, "Username already taken")
		}
		if accounts.Acc.Get("SELECT 1 FROM users WHERE username = ? AND kind = 'agent' AND workspace_id = ?", username, c.WS.ID) != nil {
			util.Fail(409, "This agent is already in the workspace")
		}
		p := policy.Default()
		if b.Has("policy") {
			p = policyFrom(p, b.Get("policy"))
		}
		name := b.Str("name", 60)
		if name == "" {
			name = username
		}
		lang := c.User.Lang
		if lang == "" {
			lang = "en"
		}
		// No password ('!' matches none), no Organizer tour (onboarded).
		id := accounts.Acc.Exec(`INSERT INTO users (id, username, name, pass, created_at, kind, owner_id, onboarded_at, lang, workspace_id, description, vendor, policy)
      VALUES (`+accounts.NEXT_USER_ID+`, ?, ?, '!', ?, 'agent', ?, ?, ?, ?, ?, ?, ?)`, username, name, util.Now(), c.User.ID, util.Now(), lang, c.WS.ID,
			cleanText(b.Get("description"), 2000), checkVendor(b.Str("vendor", 40)), p.JSON()).LastInsertID
		accounts.AddMember(ws, id, "member")
		a := Load(id)
		SyncScope(c.WS, a)
		token := accounts.CreateAPIToken(id, tokenName(ws), c.WS.ID)
		access.Log(c.R, "token_created", access.Who{UserID: id, Username: username})
		return map[string]any{"agent": a.View(true), "token": token.Get("token")}
	})

	// Its owner changes it: name, description, vendor, paused, policy (only the fields given; the policy's too). An
	// admin only pauses or resumes someone else's.
	api.Route("PATCH", "/api/agents/:id", func(c *api.Ctx) any {
		fromApp(c)
		a, other := watched(c, c.Params["id"])
		b := c.Body()
		if other {
			for k := range b {
				if k != "paused" {
					util.Fail(403, "Someone else's agent: an admin only pauses, resumes or deletes it")
				}
			}
		}
		if b.Has("name") {
			name := b.Str("name", 60)
			if name == "" {
				name = a.Username
			}
			accounts.Acc.Exec("UPDATE users SET name = ? WHERE id = ?", name, a.ID)
			accounts.SyncMirror(accounts.WorkspaceByID(c.WS.ID), a.ID)
		}
		if b.Has("description") {
			accounts.Acc.Exec("UPDATE users SET description = ? WHERE id = ?", cleanText(b.Get("description"), 2000), a.ID)
		}
		if b.Has("vendor") {
			accounts.Acc.Exec("UPDATE users SET vendor = ? WHERE id = ?", checkVendor(b.Str("vendor", 40)), a.ID)
		}
		if p := util.Truthy(b.Get("paused")); b.Has("paused") && p != a.Paused {
			accounts.Acc.Exec("UPDATE users SET paused = ? WHERE id = ?", util.Bool(p), a.ID)
			event, title := "agent_resumed", "{actor} resumed your agent {agent}"
			if p {
				event, title = "agent_paused", "{actor} paused your agent {agent}"
			}
			access.Log(c.R, event, who(c, a, other))
			if other {
				byAdmin(c, a, "#/agenti/"+util.JSString(a.ID), title, map[string]any{})
			}
		}
		if b.Has("policy") {
			a.Policy = policyFrom(a.Policy, b.Get("policy"))
			savePolicy(a)
			SyncScope(c.WS, a)
		}
		return Load(a.ID).View(!other)
	})

	// Its owner (or an admin) removes it: its account, tokens, links and requests go; what it wrote stays (with its
	// name), its tasks stay on the board, unassigned.
	api.Route("DELETE", "/api/agents/:id", func(c *api.Ctx) any {
		fromApp(c)
		a, other := watched(c, c.Params["id"])
		ws := accounts.WorkspaceByID(c.WS.ID)
		access.Log(c.R, "agent_deleted", who(c, a, other)) // while its account is there (the log's user_id)
		c.WS.Tx(func() {
			c.WS.Exec("DELETE FROM agent_links WHERE agent_id = ? OR (peer_kind = 'agent' AND peer_id = ?)", a.ID, a.ID)
			c.WS.Exec("DELETE FROM agent_scope WHERE agent_id = ?", a.ID)
			c.WS.Exec("DELETE FROM agent_projects WHERE agent_id = ?", a.ID)
			c.WS.Exec("DELETE FROM agent_approvals WHERE agent_id = ?", a.ID)
			c.WS.Exec("UPDATE agent_tasks SET agent_id = NULL WHERE agent_id = ?", a.ID)
			c.WS.Exec("DELETE FROM agent_task_runs WHERE task_id IS NULL AND agent_id = ?", a.ID)
			c.WS.Exec("DELETE FROM agent_inbox WHERE agent_id = ?", a.ID)
		})
		accounts.Acc.Exec("DELETE FROM api_tokens WHERE user_id = ?", a.ID)
		accounts.RemoveMember(ws, a.ID)
		events.DropUser(a.ID, c.WS.ID)
		if other {
			byAdmin(c, a, "#/agenti", "{actor} deleted your agent {agent}", map[string]any{})
		}
		return nil
	})

	// A new token for the agent (its owner only, like every new token: whoever makes it can act as the agent): the previous ones stop working (lost or leaked), all of them, the named ones too.
	// Shown only now.
	api.Route("POST", "/api/agents/:id/token", func(c *api.Ctx) any {
		fromApp(c)
		a := ownAgent(c, c.Params["id"])
		ws := accounts.WorkspaceByID(c.WS.ID)
		accounts.Acc.Exec("DELETE FROM api_tokens WHERE user_id = ?", a.ID)
		events.DropUser(a.ID, c.WS.ID) // its open connections (the event stream) close
		token := accounts.CreateAPIToken(a.ID, tokenName(ws), c.WS.ID)
		access.Log(c.R, "token_created", access.Who{UserID: a.ID, Username: a.Username})
		return map[string]any{"token": token.Get("token")}
	})

	// The agent's tokens, by name: one per place it runs from, so that a new one does not stop the others (the
	// desktop app's runner makes "Organizer app on <host>" next to the token of the owner's own Claude Code setup),
	// and each is revoked by itself. Bound to the workspace like every agent's token; shown only when made. An admin
	// lists and revokes them, never makes one.
	api.Route("GET", "/api/agents/:id/tokens", func(c *api.Ctx) any {
		fromApp(c)
		a, _ := watched(c, c.Params["id"])
		return accounts.APITokensOf(a.ID, c.WS.ID)
	})

	api.Route("POST", "/api/agents/:id/tokens", func(c *api.Ctx) any {
		fromApp(c)
		a := ownAgent(c, c.Params["id"])
		name := c.Body().Str("name", 60)
		if name == "" {
			util.Fail(400, `Give the token a name (e.g. "Organizer app on lab-pc")`)
		}
		if n := len(accounts.APITokensOf(a.ID, c.WS.ID)); n >= MAX_AGENT_TOKENS {
			util.Fail(409, "This agent already has {n} tokens: revoke one first", map[string]any{"n": MAX_AGENT_TOKENS})
		}
		token := accounts.CreateAPIToken(a.ID, name, c.WS.ID)
		access.Log(c.R, "token_created", access.Who{UserID: a.ID, Username: a.Username})
		return map[string]any{"id": token.Get("id"), "name": name, "token": token.Get("token")}
	})

	api.Route("DELETE", "/api/agents/:id/tokens/:tid", func(c *api.Ctx) any {
		fromApp(c)
		a, other := watched(c, c.Params["id"])
		tid := util.Num(c.Params["tid"])
		if tid != float64(int64(tid)) {
			util.Fail(404, "Token not found")
		}
		name := accounts.Acc.Get("SELECT name FROM api_tokens WHERE id = ? AND user_id = ?", int64(tid), a.ID).Str("name")
		if accounts.RevokeAPITokens(a.ID, int64(tid)) == 0 {
			util.Fail(404, "Token not found")
		}
		access.Log(c.R, "token_revoked", who(c, a, other))
		tokens.Revoked(a.ID, int64(tid)) // what was opened with it (its MCP sessions) ends now
		if other {
			byAdmin(c, a, "#/agenti/"+util.JSString(a.ID)+"?tab=connect", `{actor} revoked the token "{name}" of your agent {agent}`, map[string]any{"name": name})
		}
		return nil
	})

	// What the agent did (its log), newest first: ?limit= (default 100, at most 500), ?before= (an id). Its owner's
	// and the admins'.
	api.Route("GET", "/api/agents/:id/log", func(c *api.Ctx) any {
		fromApp(c)
		a, _ := watched(c, c.Params["id"])
		limit := int(util.Num(c.Query["limit"]))
		if limit <= 0 || limit > 500 {
			limit = 100
		}
		return LogOf(c.WS, a.ID, limit, int64(util.Num(c.Query["before"])))
	})

	// Its last runs (of its tasks, and of answering what was addressed to it), with their steps: its owner only
	// (the tasks are on their private board).
	api.Route("GET", "/api/agents/:id/runs", func(c *api.Ctx) any {
		fromApp(c)
		a := ownAgent(c, c.Params["id"])
		return AgentRuns(c.WS, a.ID, 20)
	})

	// ---------- approvals ----------
	// The owner's answer to a request of one of their agents: allow (this once), always (the action leaves its
	// approve list), deny.
	api.Route("POST", "/api/agent-approvals/:id", func(c *api.Ctx) any {
		fromApp(c)
		Decide(c.WS, c.User, c.Params["id"], c.Body().Str("decision", 10))
		return nil
	})

	// ---------- links ----------
	api.Route("GET", "/api/agent-links", func(c *api.Ctx) any {
		fromApp(c)
		return LinksFor(c.WS, c.User.ID, false, chat.CanManageChannels(c.User))
	})

	// The owner opens a link of their agent with a person, another person's agent or a channel ({agent_id,
	// peer_kind, peer_id, direction}). It works once the other side consents (the person, the other agent's owner,
	// a channel's managers: whoever of them opens it consents at once) and only within the ceiling.
	api.Route("POST", "/api/agent-links", func(c *api.Ctx) any {
		fromApp(c)
		b := c.Body()
		a := ownAgent(c, b.Get("agent_id"))
		kind := b.Str("peer_kind", 10)
		peer := int64(b.Num("peer_id"))
		dir := "both"
		if b.Has("direction") {
			dir = b.Str("direction", 10)
			if dir != "in" && dir != "out" && dir != "both" {
				util.Fail(400, "The direction is in, out or both")
			}
		}
		var consenter int64 // who consents (0 = the channels' managers)
		var consented bool
		switch kind {
		case "person":
			p := principalOf(c.WS, peer)
			if p == nil || p.Agent || c.WS.Get("SELECT 1 FROM users WHERE id = ? AND member = 1", peer) == nil {
				util.Fail(404, "Person not found")
			}
			if peer == a.OwnerID {
				util.Fail(400, "An agent always talks to its owner")
			}
			consenter = peer
		case "agent":
			p := principalOf(c.WS, peer)
			if p == nil || !p.Agent || c.WS.Get("SELECT 1 FROM users WHERE id = ? AND member = 1", peer) == nil {
				util.Fail(404, "Agent not found")
			}
			if p.Owner == a.OwnerID {
				util.Fail(400, "The agents of the same owner always talk to each other")
			}
			consenter = p.Owner
		case "channel":
			ch := c.WS.Get("SELECT id, direct FROM chat_channels WHERE id = ? AND deleted_at IS NULL", peer)
			if ch == nil || ch.Truthy("direct") {
				util.Fail(404, "Channel not found")
			}
			consented = chat.CanManageChannels(c.User)
		default:
			util.Fail(400, "The other side is a person, an agent or a channel")
		}
		if Suspended(RulesOf(c.WS.ID), kind) {
			util.Fail(403, "The workspace's rules for agents do not allow this link")
		}
		if c.WS.Get("SELECT 1 FROM agent_links WHERE agent_id = ? AND peer_kind = ? AND peer_id = ?", a.ID, kind, peer) != nil {
			util.Fail(409, "This link is already there")
		}
		t := util.Now()
		status, by, at := "pending", any(nil), any(nil)
		if consented {
			status, by, at = "active", c.User.ID, t
		}
		id := c.WS.Exec(`INSERT INTO agent_links (agent_id, peer_kind, peer_id, direction, status, created_by, created_at, consent_by, consent_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.ID, kind, peer, dir, status, c.User.ID, t, by, at).LastInsertID
		if !consented {
			var to []int64
			if consenter != 0 {
				to = []int64{consenter}
			} else {
				for _, m := range c.WS.All("SELECT id FROM users WHERE member = 1 AND bot = 0") {
					if chat.CanManageChannels(&api.User{ID: m.Int("id"), IsAdmin: accounts.RoleIn(c.WS.ID, m.Int("id")) == "admin",
						Perms: accounts.PermsIn(c.WS.ID, m.Int("id"))}) && m.Int("id") != c.User.ID {
						to = append(to, m.Int("id"))
					}
				}
			}
			notify.Notify(to, notify.Note{WS: c.WS.ID, Kind: "mention", Actor: c.User.ID, URL: "#/impostazioni/agenti",
				Title: notify.T("{actor} asks you to let their agent {agent} talk with you", map[string]any{"actor": memberName(c.WS, c.User.ID), "agent": nameOf(a)})})
		}
		return LinkView(c.WS, RulesOf(c.WS.ID), c.WS.Get("SELECT "+linkCols+" FROM agent_links WHERE id = ?", id))
	})

	// The other side consents: the person, the other agent's owner, a channel's manager.
	api.Route("POST", "/api/agent-links/:id/consent", func(c *api.Ctx) any {
		fromApp(c)
		l := linkFor(c, c.Params["id"])
		if !consents(c, l) {
			util.Fail(403, "Only the other side of the link consents")
		}
		if l.Str("status") == "active" {
			return nil
		}
		c.WS.Exec("UPDATE agent_links SET status = 'active', consent_by = ?, consent_at = ? WHERE id = ?", c.User.ID, util.Now(), l.Get("id"))
		return nil
	})

	// Either side ends it (or declines it): the agent's owner, or whoever consents.
	api.Route("POST", "/api/agent-links/:id/revoke", func(c *api.Ctx) any {
		fromApp(c)
		l := linkFor(c, c.Params["id"])
		owner := c.WS.Get("SELECT bot_owner FROM users WHERE id = ?", l.Get("agent_id")).Int("bot_owner")
		if owner != c.User.ID && !consents(c, l) {
			util.Fail(403, "Only the agent's owner and the other side end a link")
		}
		c.WS.Exec("DELETE FROM agent_links WHERE id = ?", l.Get("id"))
		return nil
	})

	// ---------- the ceiling ----------
	api.Route("GET", "/api/workspaces/:id/agent-rules", func(c *api.Ctx) any {
		fromApp(c)
		ws := rulesWorkspace(c)
		return RulesOf(ws)
	})

	// The workspace's admins set what any agent may at most: talking beyond its owner's agents (crossOwner), joining
	// channels, agents per person, the highest level per area. Lowering it suspends the links above it.
	api.Route("PUT", "/api/workspaces/:id/agent-rules", func(c *api.Ctx) any {
		fromApp(c)
		ws := rulesWorkspace(c)
		if accounts.RoleIn(ws, c.User.ID) != "admin" {
			util.Fail(403, "Workspace admins only")
		}
		r, msg := policy.ApplyRules(RulesOf(ws), c.Body())
		if msg != "" {
			util.Fail(400, msg)
		}
		SetRules(ws, r)
		return r
	})

	// ---------- tasks ----------
	api.Route("GET", "/api/agent-tasks", func(c *api.Ctx) any {
		fromApp(c)
		return TasksOf(c.WS, c.User)
	})
	api.Route("POST", "/api/agent-tasks", func(c *api.Ctx) any {
		fromApp(c)
		var id int64
		c.WS.Tx(func() { id = CreateTask(c.WS, c.User, c.Body()) })
		return map[string]any{"id": id}
	})
	api.Route("GET", "/api/agent-tasks/:id", func(c *api.Ctx) any {
		fromApp(c)
		return TaskView(c.WS, c.User, c.Params["id"])
	})
	api.Route("PATCH", "/api/agent-tasks/:id", func(c *api.Ctx) any {
		fromApp(c)
		c.WS.Tx(func() { UpdateTask(c.WS, c.User, c.Params["id"], c.Body()) })
		return nil
	})
	api.Route("DELETE", "/api/agent-tasks/:id", func(c *api.Ctx) any {
		fromApp(c)
		DeleteTask(c.WS, c.User, c.Params["id"])
		return nil
	})
	api.Route("POST", "/api/agent-tasks/:id/comments", func(c *api.Ctx) any {
		fromApp(c)
		return map[string]any{"id": CommentTask(c.WS, c.User, c.Params["id"], c.Body().Get("text"))}
	})
	// Run now: the runner takes it at its next look (also a task switched off).
	api.Route("POST", "/api/agent-tasks/:id/run", func(c *api.Ctx) any {
		fromApp(c)
		RunNow(c.WS, c.User, c.Params["id"])
		return nil
	})
}

// rulesWorkspace is the workspace of the URL, which must be the active one (its data is the request's).
func rulesWorkspace(c *api.Ctx) int64 {
	id := util.Num(c.Params["id"])
	if id != float64(c.WS.ID) {
		util.Fail(404, "Workspace not found")
	}
	return c.WS.ID
}

// linkFor is a link the user may see (404 otherwise).
func linkFor(c *api.Ctx, id any) *db.Row {
	l := c.WS.Get("SELECT "+linkCols+" FROM agent_links WHERE id = ?", util.JSNumber(id))
	if l == nil {
		util.Fail(404, "Link not found")
	}
	owner := c.WS.Get("SELECT bot_owner FROM users WHERE id = ?", l.Get("agent_id")).Int("bot_owner")
	if owner != c.User.ID && !consents(c, l) {
		util.Fail(404, "Link not found")
	}
	return l
}

// consents: the user is the side of the link that consents.
func consents(c *api.Ctx, l *db.Row) bool {
	switch l.Str("peer_kind") {
	case "person":
		return l.Int("peer_id") == c.User.ID
	case "agent":
		return c.WS.Get("SELECT bot_owner FROM users WHERE id = ?", l.Get("peer_id")).Int("bot_owner") == c.User.ID
	case "channel":
		return chat.CanManageChannels(c.User)
	}
	return false
}
