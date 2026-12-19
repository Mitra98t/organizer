package mcp

import (
	"regexp"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/agents"
	"organizer/internal/api"
	"organizer/internal/chat"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/notify"
	"organizer/internal/util"
)

// LINKS explains the links written in texts (whoami, and the descriptions that point to it).
const LINKS = "In every text (entries, notes, task descriptions, chat) Organizer links things with tokens the app shows as links: " +
	"[[voce:ID]] an entry (todo, mail or journal note), [[doc:ID]] a document, [[progetto:ID]] a project, [[contatto:ID]] a contact, " +
	"[[nota:ID]] a note on a document, [[mail:ID]] a mail conversation, #CODE an inventory item (e.g. #SCH-042). " +
	"+username shares an entry with that person (or mentions them in chat), ++username also assigns it to them. " +
	"Tool results give \"link\" fields ready to paste."

// HOW is how an agent works here, in a few lines (whoami, the server's instructions).
const HOW = "How to work: call inbox(wait=60) in a loop and pass back the cursor it returns as since; act on what arrives " +
	"(task_get, then task_update status=doing, task_comment with progress, task_update status=review or done with a result). " +
	"Delegate to your siblings with task_create (agent_id). A change your owner wants to approve comes back as " +
	"status=pending with an approval id: do not retry at once; approval_get (or inbox) tells when it is decided, then call " +
	"the same tool again with the same arguments. You never send mail: mail_draft_create writes a draft your owner sends."

func instructions(c *api.Ctx) string {
	return "Organizer: tasks, inventory (items with codes like SCH-042, their documents, versions and releases), projects, " +
		"todos and notes, contacts, mail conversations and chat of one workspace. Start with whoami. " + HOW + " " + LINKS
}

func init() {
	register(&Tool{
		Name: "whoami", Title: "Who am I", Always: true,
		Description: joinLines(
			"Who you are in Organizer and what you may do: your account, your owner (for an agent), the workspace, your permissions per area,",
			"what waits for your owner's approval, your requests per hour and how many you used, your sibling agents (same owner) with",
			"what each is for, and how links are written in texts. Call it first, and again if a tool says you may not do something."),
		Run: whoami,
	}, &Tool{
		Name: "inbox", Title: "Inbox",
		Description: joinLines(
			"What is new for you since a cursor: chat messages to you (private chats, mentions, channels you take part in), notifications",
			"(mentions, shares, assignments), updates of others on the entries assigned to you, tasks assigned to you or on your board that",
			"changed, comments on them, and for an agent the approvals its owner decided. Returns {messages, notifications, updates, tasks,",
			"comments, approvals, cursor}: pass cursor back as since next time. Without since: the last 24 hours. until (a cursor, as the",
			"app gives it when it starts you for what is new) stops there. wait (seconds, up to 60) waits for something new before",
			"answering when there is nothing yet: a loop of inbox(since=cursor, wait=60) costs nothing against your requests per hour.",
			`Example: {"since": "eyJtIjo0Mn0", "wait": 60}`),
		Props: map[string]any{"since": sProp("The cursor from the previous inbox call."), "until": sProp("Read only up to this cursor (optional)."),
			"wait": iProp("Seconds to wait for something new (0-60, default 0)."), "limit": limitProp(30, 100)},
		Run: inbox,
	}, &Tool{
		Name: "peers", Title: "Peers", AgentOnly: true,
		Description: joinLines(
			"Whom you may talk to (message_send, task_create for them, mentions): your owner, your sibling agents, and the people, other",
			"agents and channels your owner linked you with (direction: out = you write to them, in = they write to you, both)."),
		Run: peers,
	}, &Tool{
		Name: "approval_get", Title: "Approval status", AgentOnly: true,
		Description: joinLines(
			"The state of a request waiting for your owner's approval (the id a tool gave with status=pending): pending, allow (call the",
			"same tool again with the same arguments: it goes through once), always (allowed from now on for that action), deny.",
			`Example: {"id": 12}`),
		Props: map[string]any{"id": iProp("The approval id.")}, Required: []string{"id"},
		Run: approvalGet,
	}, &Tool{
		Name: "notification_list", Title: "Notifications",
		Description: "Your latest notifications in this workspace (mentions, shares, assignments, messages, tasks), newest first, with link when they point to something. unread_only for those not read yet.",
		Props:       map[string]any{"unread_only": bProp("Only the unread ones."), "limit": limitProp(30, 100)},
		Run:         notificationList,
	})
}

func userBrief(w *db.WS, id int64) map[string]any {
	u := w.Get("SELECT id, username, name, bot FROM users WHERE id = ?", id)
	if u == nil {
		return map[string]any{"id": id}
	}
	out := map[string]any{"id": id, "username": u.Get("username"), "name": u.Get("name")}
	if u.Truthy("bot") {
		out["agent"] = true
	}
	return out
}

func whoami(x *Call) any {
	ws := accounts.WorkspaceByID(x.W.ID)
	out := map[string]any{"workspace": map[string]any{"id": x.W.ID, "name": ws.Get("name")}, "links": LINKS}
	if x.A == nil {
		me := userBrief(x.W, x.U.ID)
		me["kind"] = "person"
		out["you"] = me
		var p any = "everything (admin or full access)"
		if x.U.Perms != nil {
			p = x.U.Perms
		}
		out["may"] = map[string]any{"areas": p, "note": "You act with your own permissions; nothing waits for approval and there is no rate limit."}
		out["agents"] = agentsBrief(agents.OfOwner(x.W.ID, x.U.ID))
		out["how"] = "inbox(wait=60) brings what is new for you; your agents' tasks are on your board (task_list)."
		return out
	}
	a := x.A
	me := userBrief(x.W, a.ID)
	me["kind"] = "agent"
	me["description"], me["vendor"] = a.Description, a.Vendor
	if a.Paused {
		me["paused"] = true
		out["note"] = "Your owner paused you: no tool works until they resume you."
	}
	out["you"] = me
	out["owner"] = userBrief(x.W, a.OwnerID)
	used := x.W.Get("SELECT COUNT(*) AS n FROM agent_log WHERE agent_id = ? AND at > ? AND status != 429 AND tool NOT IN ('"+strings.Join(agents.FREE, "', '")+"')",
		a.ID, util.ISO(time.Now().Add(-time.Hour))).Int("n")
	scope := map[string]string{"owner": "everything your owner sees", "owner-own": "what your owner (or their agents) created",
		"own": "only what you created or what is shared with you"}[a.Policy.Scope]
	may := map[string]any{"areas": a.Perms(), "scope": a.Policy.Scope, "scope_means": scope, "approve": a.Policy.Approve,
		"max_per_hour": a.Policy.MaxPerHour, "used_this_hour": used}
	if a.Policy.Projects != nil {
		may["projects"] = a.Policy.Projects
	}
	if a.Policy.Tools != nil {
		may["tools"] = a.Policy.Tools
	}
	out["may"] = may
	out["siblings"] = agentsBrief(agents.Siblings(a))
	out["how"] = HOW
	return out
}

func agentsBrief(list []*agents.Agent) []any {
	out := []any{}
	for _, s := range list {
		out = append(out, map[string]any{"id": s.ID, "username": s.Username, "name": s.Name, "description": s.Description, "paused": s.Paused})
	}
	return out
}

func peers(x *Call) any {
	out := []any{}
	for _, p := range agents.Peers(x.W, x.A) {
		row := map[string]any{"kind": p.Get("kind"), "id": p.Get("id"), "how": p.Get("how"), "direction": p.Get("direction")}
		if p.Str("kind") == "channel" {
			row["name"] = "#" + x.W.Get("SELECT name FROM chat_channels WHERE id = ?", p.Get("id")).Str("name")
		} else {
			for k, v := range userBrief(x.W, p.Int("id")) {
				row[k] = v
			}
			if p.Str("kind") == "agent" {
				if a := agents.Load(p.Get("id")); a != nil {
					row["description"] = a.Description
				}
			}
		}
		out = append(out, row)
	}
	return map[string]any{"peers": out}
}

func approvalGet(x *Call) any {
	r := agents.ApprovalOf(x.W, x.A, x.num("id"))
	if r == nil {
		util.Fail(404, "Request not found (or more than a day old)")
	}
	out := map[string]any{"id": r.Get("id"), "action": r.Get("action"), "what": r.Get("what"), "status": r.Get("status"),
		"created_at": r.Get("created_at"), "decided_at": r.Get("decided_at")}
	switch {
	case r.Str("status") == "pending":
		out["next"] = "Still waiting for your owner. Look again later, or wait for it in inbox."
	case r.Str("status") == "deny":
		out["next"] = "Your owner said no: do not do it."
	case !r.IsNull("used_at"):
		out["used"] = true
		out["next"] = "Already used: the call went through."
	default:
		out["next"] = "Allowed: call the same tool again with the same arguments (it goes through once)."
	}
	return out
}

// notifLink turns a notification's address in the app into a link token, when it points to one thing.
var notifURLRe = regexp.MustCompile(`^#/(v|agenti/task|t|doc|progetti|contatti|magazzino)/([0-9A-Za-z_.-]+)`)

func notifLink(url string) string {
	m := notifURLRe.FindStringSubmatch(url)
	if m == nil {
		return ""
	}
	switch m[1] {
	case "v":
		return "[[voce:" + m[2] + "]]"
	case "agenti/task":
		return "task " + m[2]
	case "doc":
		return "[[doc:" + m[2] + "]]"
	}
	return ""
}

func notifRow(r *db.Row) map[string]any {
	out := map[string]any{"id": r.Get("id"), "kind": r.Get("kind"), "title": r.Get("title"), "body": r.Get("body"), "url": r.Get("url"),
		"at": r.Get("created_at")}
	if l := notifLink(r.Str("url")); l != "" {
		out["link"] = l
	}
	if r.Truthy("actor_id") {
		out["from"] = accounts.Acc.Get("SELECT username FROM users WHERE id = ?", r.Get("actor_id")).Get("username")
	}
	if !r.IsNull("read_at") {
		out["read"] = true
	}
	return out
}

func notificationList(x *Call) any {
	cond := ""
	if x.boolArg("unread_only") {
		cond = " AND read_at IS NULL"
	}
	out := []any{}
	for _, r := range accounts.Acc.All(`SELECT id, kind, title, body, url, actor_id, created_at, read_at FROM notifications
    WHERE user_id = ? AND workspace_id = ?`+cond+` ORDER BY id DESC LIMIT ?`, x.U.ID, x.W.ID, x.limit(30, 100)) {
		out = append(out, notifRow(r))
	}
	return map[string]any{"notifications": out}
}

// ---------- inbox ----------

// cursor is where the inbox got to (agents.Cursor: the runner's work gives one too).
type cursor = agents.Cursor

func parseCursor(s string) (cursor, bool) {
	if s == "" {
		return cursor{}, false
	}
	c, err := agents.ParseCursor(s)
	if err != nil {
		util.Fail(400, "This is not a cursor of inbox: pass the cursor it gave, or nothing")
	}
	return c, true
}

// waitTick: how often a waiting inbox looks again by itself and tells the client it is alive.
var waitTick = 10 * time.Second

// waitOf is the inbox call's wait in seconds (0-60).
func waitOf(x *Call) int {
	n := x.num("wait")
	if n != n || n <= 0 {
		return 0
	}
	return min(int(n), 60)
}

func inbox(x *Call) any {
	cur, given := parseCursor(x.str("since", 400))
	if !given {
		day := util.ISO(time.Now().Add(-24 * time.Hour))
		cur = cursor{
			M: x.W.Get("SELECT IFNULL(MAX(id), 0) AS n FROM chat_messages WHERE created_at <= ?", day).Int("n"),
			N: accounts.Acc.Get("SELECT IFNULL(MAX(id), 0) AS n FROM notifications WHERE created_at <= ?", day).Int("n"),
			C: x.W.Get("SELECT IFNULL(MAX(id), 0) AS n FROM agent_task_comments WHERE created_at <= ?", day).Int("n"),
			L: x.W.Get("SELECT IFNULL(MAX(id), 0) AS n FROM entry_log WHERE created_at <= ?", day).Int("n"),
			P: x.W.Get("SELECT IFNULL(MAX(id), 0) AS n FROM agent_approvals WHERE created_at <= ?", day).Int("n"),
			T: day, A: day,
		}
	}
	until, bounded := parseCursor(x.str("until", 400))
	wait := waitOf(x)
	if bounded {
		wait = 0 // what was given to read: it is there already
	}
	if x.x != nil && x.x.batch {
		wait = 0 // inside a batch the write lock of the calls before may be held: never wait there
	}
	limit := x.limit(30, 100)
	var changed <-chan struct{}
	if wait > 0 {
		ch, stop := events.Listen(x.W.ID)
		defer stop()
		changed = ch
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	tick := time.NewTicker(waitTick)
	defer tick.Stop()
	for {
		out, next, n := collect(x, cur, limit, until, bounded)
		left := time.Until(deadline)
		if n > 0 || left <= 0 {
			out["cursor"] = next.String()
			return out
		}
		timer := time.NewTimer(left)
		select {
		case <-changed:
		case <-tick.C:
			x.waiting(float64(wait)-left.Seconds(), "waiting for something new")
		case <-timer.C:
		case <-x.ctx.Done():
			timer.Stop()
			out["cursor"] = next.String()
			return out
		}
		timer.Stop()
	}
}

// collect is what is new since cur (up to until, when bounded): the answer, the next cursor and how many things it
// has.
func collect(x *Call, cur cursor, limit int, until cursor, bounded bool) (map[string]any, cursor, int) {
	w, me := x.W, x.U.ID
	// The ends first, so that nothing that arrives while reading falls between two cursors.
	next := agents.Ends(w)
	if bounded {
		next = cursor{M: min(next.M, until.M), N: min(next.N, until.N), C: min(next.C, until.C), L: min(next.L, until.L),
			P: min(next.P, until.P), T: min(next.T, until.T), A: min(next.A, until.A)}
	}
	total := 0
	out := map[string]any{}

	// Chat messages that reach the caller: a private chat, a mention, and for an agent a channel it takes part in.
	msgs := []any{}
	if x.can("chat") {
		names := map[int64]*db.Row{}
		for _, ch := range chat.MyChannels(w, me) {
			names[ch.Int("id")] = ch
		}
		rows := w.All(`SELECT id, channel_id, user_id, text, created_at FROM chat_messages WHERE deleted_at IS NULL AND user_id != ?
      AND id > ? AND id <= ? ORDER BY id LIMIT 500`, me, cur.M, next.M)
		for _, m := range rows {
			ch := names[m.Int("channel_id")]
			if ch == nil {
				continue
			}
			direct := ch.Truthy("direct")
			mentioned := direct || mentions(w, m.Str("text"), me)
			if !(direct || mentioned || x.U.Agent) || !agents.Reaches(w, m.Int("user_id"), me, ch.Int("id"), mentioned) {
				continue
			}
			if len(msgs) == limit {
				next.M = m.Int("id") - 1
				out["more"] = true
				break
			}
			row := map[string]any{"id": m.Get("id"), "channel_id": ch.Get("id"), "from": userBrief(w, m.Int("user_id")),
				"text": m.Get("text"), "at": m.Get("created_at")}
			if direct {
				row["channel"] = "private chat"
			} else {
				row["channel"] = "#" + ch.Str("name")
			}
			if mentioned && !direct {
				row["mentioned"] = true
			}
			msgs = append(msgs, row)
		}
	}
	out["messages"] = msgs
	total += len(msgs)

	// Notifications, but not those of chat messages (above).
	notes := []any{}
	for _, r := range accounts.Acc.All(`SELECT id, kind, title, body, url, actor_id, created_at, read_at FROM notifications
    WHERE user_id = ? AND workspace_id = ? AND id > ? AND id <= ? AND url NOT LIKE '#/chat%' ORDER BY id LIMIT ?`, me, w.ID, cur.N, next.N, limit+1) {
		if len(notes) == limit {
			next.N = r.Int("id") - 1
			out["more"] = true
			break
		}
		notes = append(notes, notifRow(r))
	}
	out["notifications"] = notes
	total += len(notes)

	// Tasks: assigned to the agent (a person: on their board) that changed; comments of others on them.
	board := agents.Board(x.U)
	taskCond := "t.owner_id = ?"
	taskArg := board
	if x.U.Agent {
		taskCond, taskArg = "t.agent_id = ?", me
	}
	tasks := []any{}
	for _, t := range w.All(`SELECT t.id, t.title, t.status, t.priority, t.due, t.agent_id, t.parent_id, t.created_by, t.updated_at FROM agent_tasks t
    WHERE `+taskCond+` AND t.updated_at > ? AND t.updated_at <= ? ORDER BY t.updated_at, t.id LIMIT ?`, taskArg, cur.T, next.T, limit+1) {
		if len(tasks) == limit {
			next.T = tasks[len(tasks)-1].(map[string]any)["updated_at"].(string)
			out["more"] = true
			break
		}
		tasks = append(tasks, t.Map())
	}
	out["tasks"] = tasks
	total += len(tasks)
	comments := []any{}
	for _, cm := range w.All(`SELECT c.id, c.task_id, c.user_id, c.text, c.created_at FROM agent_task_comments c JOIN agent_tasks t ON t.id = c.task_id
    WHERE `+taskCond+` AND c.user_id != ? AND c.id > ? AND c.id <= ? ORDER BY c.id LIMIT ?`, taskArg, me, cur.C, next.C, limit+1) {
		if len(comments) == limit {
			next.C = cm.Int("id") - 1
			out["more"] = true
			break
		}
		comments = append(comments, map[string]any{"id": cm.Get("id"), "task_id": cm.Get("task_id"), "from": userBrief(w, cm.Int("user_id")),
			"text": cm.Get("text"), "at": cm.Get("created_at")})
	}
	out["comments"] = comments
	total += len(comments)

	// Updates of others on the entries assigned to the caller.
	updates := []any{}
	if x.can("voci") {
		for _, l := range w.All(`SELECT l.id, l.entry_id, l.user_id, l.text, l.created_at FROM entry_log l JOIN entries e ON e.id = l.entry_id
      WHERE e.assignee_id = ? AND e.deleted_at IS NULL AND l.system = 0 AND l.user_id IS NOT NULL AND l.user_id != ? AND l.id > ? AND l.id <= ?
      ORDER BY l.id LIMIT ?`, me, me, cur.L, next.L, limit+1) {
			if x.U.Agent && !agents.Talk(w, l.Int("user_id"), me) {
				continue
			}
			if len(updates) == limit {
				next.L = l.Int("id") - 1
				out["more"] = true
				break
			}
			updates = append(updates, map[string]any{"id": l.Get("id"), "entry": "[[voce:" + l.Str("entry_id") + "]]", "entry_id": l.Get("entry_id"),
				"from": userBrief(w, l.Int("user_id")), "text": l.Get("text"), "at": l.Get("created_at")})
		}
	}
	out["updates"] = updates
	total += len(updates)

	// Approvals: an agent's decided ones; a person's waiting for their answer.
	approvals := []any{}
	if x.U.Agent {
		for _, r := range w.All(`SELECT id, action, what, status, decided_at FROM agent_approvals WHERE agent_id = ? AND decided_at > ? AND decided_at <= ?
      ORDER BY decided_at LIMIT ?`, me, cur.A, next.A, limit) {
			approvals = append(approvals, r.Map())
		}
	} else {
		for _, r := range agents.PendingFor(w, me) {
			if r.Int("id") > cur.P && r.Int("id") <= next.P {
				approvals = append(approvals, map[string]any{"id": r.Get("id"), "agent": userBrief(w, r.Int("agent_id")), "action": r.Get("action"),
					"what": r.Get("what"), "created_at": r.Get("created_at")})
			}
		}
	}
	out["approvals"] = approvals
	total += len(approvals)
	return out, next, total
}

// mentions: the text names the user with +username (or ++).
func mentions(w *db.WS, text string, uid int64) bool {
	u := w.Get("SELECT id, username, name FROM users WHERE id = ?", uid)
	if u == nil {
		return false
	}
	for _, id := range notify.MentionedIn(text, []*db.Row{u}) {
		if id == uid {
			return true
		}
	}
	return false
}
