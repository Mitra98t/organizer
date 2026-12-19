package agents

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/chat"
	"organizer/internal/db"
	"organizer/internal/notify"
	"organizer/internal/perms"
	"organizer/internal/util"
)

// Answering by itself: what is new for an agent and addressed to it starts it on its owner's computer (the runner's
// work with reason "messages", a run without a task). Addressed to it: a message of a private chat, a mention (+name)
// in a channel, an entry assigned or shared with it (its notifications), an update on an entry assigned to it, a
// comment on one of its tasks, its owner's answer to one of its requests. Only from someone it talks with (Talk,
// Reaches): anything else never starts it, and the inbox does not show it either. They are what the MCP server's
// inbox tool reads: a Cursor says how far a reader got, and agent_inbox keeps per agent how far its runs handled
// them (handled). A run claims what is pending up to a cursor (agent_task_runs.inbox); ending it ok or skipped moves
// handled there, an error leaves it (tried again at the next look, MAX_ERRORS times in a row at most).
//
// Two agents could answer each other forever: an agent's item starts it only while it has written fewer than
// BOT_TURNS times in that conversation since a person last did (a chat, an entry's updates, a task's comments);
// beyond that it waits there (held) until a person writes, or until something else starts the agent.

// FRESH: older items start nothing (the computer was off for days, the agent was turned on here only now).
const FRESH = 24 * time.Hour

// BOT_TURNS: an agent's answers in a row to agents in one conversation, before a person writes there.
const BOT_TURNS = 3

// MAX_ERRORS: runs ended with an error in a row on the same items; then they are given up (its owner is told).
const MAX_ERRORS = 3

// Cursor is where an inbox got to: the last chat message (M), notification (N), task comment (C), entry update (L)
// seen, the last change of a task (T) and of an approval (A, its decision for an agent; P, the last waiting one for
// a person).
type Cursor struct {
	M int64  `json:"m,omitempty"`
	N int64  `json:"n,omitempty"`
	C int64  `json:"c,omitempty"`
	L int64  `json:"l,omitempty"`
	P int64  `json:"p,omitempty"`
	T string `json:"t,omitempty"`
	A string `json:"a,omitempty"`
}

func (c Cursor) String() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ParseCursor reads a cursor as String writes it ("" is the zero cursor).
func ParseCursor(s string) (Cursor, error) {
	var c Cursor
	if s == "" {
		return c, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		return c, errors.New("not a cursor")
	}
	return c, nil
}

// Max is the furthest of two cursors, field by field.
func (c Cursor) Max(o Cursor) Cursor {
	return Cursor{M: max(c.M, o.M), N: max(c.N, o.N), C: max(c.C, o.C), L: max(c.L, o.L), P: max(c.P, o.P), T: max(c.T, o.T), A: max(c.A, o.A)}
}

// Ends is the cursor of everything there is now in the workspace.
func Ends(w *db.WS) Cursor {
	return Cursor{
		M: w.Get("SELECT IFNULL(MAX(id), 0) AS n FROM chat_messages").Int("n"),
		N: accounts.Acc.Get("SELECT IFNULL(MAX(id), 0) AS n FROM notifications").Int("n"),
		C: w.Get("SELECT IFNULL(MAX(id), 0) AS n FROM agent_task_comments").Int("n"),
		L: w.Get("SELECT IFNULL(MAX(id), 0) AS n FROM entry_log").Int("n"),
		P: w.Get("SELECT IFNULL(MAX(id), 0) AS n FROM agent_approvals").Int("n"),
		T: util.Now(), A: util.Now(),
	}
}

// Handled is how far the agent's runs handled what was addressed to it (the zero cursor at first: FRESH limits it).
func Handled(w *db.WS, agentID int64) (Cursor, int64) {
	r := w.Get("SELECT handled, errors FROM agent_inbox WHERE agent_id = ?", agentID)
	if r == nil {
		return Cursor{}, 0
	}
	c, _ := ParseCursor(r.Str("handled"))
	return c, r.Int("errors")
}

func setHandled(w *db.WS, agentID int64, c Cursor, errors int64) {
	w.Exec(`INSERT INTO agent_inbox (agent_id, handled, errors, updated_at) VALUES (?, ?, ?, ?)
    ON CONFLICT (agent_id) DO UPDATE SET handled = excluded.handled, errors = excluded.errors, updated_at = excluded.updated_at`,
		agentID, c.String(), errors, util.Now())
}

// Item is something new addressed to an agent: kind message, notification, update, comment or approval; from whom;
// conv the conversation it is in (c<channel>, e<entry>, t<task>; "" none).
type Item struct {
	Kind string
	ID   int64
	From int64
	Conv string
}

// Pending is what waits for an agent: the items that start it, those held by the loop guard, and the cursors its
// inbox reads them between (since: past what was handled and what is not for it; until: the ends now).
type Pending struct {
	Items        []Item
	Held         int
	Since, Until Cursor
}

// PendingOf is what is new for the agent and addressed to it, from whom it talks with, in the last FRESH.
func PendingOf(w *db.WS, a *Agent, now time.Time) *Pending {
	h, _ := Handled(w, a.ID)
	until := Ends(w)
	cut := util.ISO(now.Add(-FRESH))
	p := &Pending{Until: until, Since: until}
	p.Since.T, p.Since.A = max(h.T, cut), max(h.A, cut)
	ps := a.Perms()
	who := map[int64]*principal{}
	isAgent := func(id int64) bool {
		if _, ok := who[id]; !ok {
			who[id] = principalOf(w, id)
		}
		return who[id] != nil && who[id].Agent
	}
	streaks := map[string]int{}
	add := func(it Item, since *int64) {
		*since = min(*since, it.ID-1)
		if it.Conv != "" && isAgent(it.From) {
			n, ok := streaks[it.Conv]
			if !ok {
				n = streak(w, a.ID, it.Conv, isAgent)
				streaks[it.Conv] = n
			}
			if n >= BOT_TURNS {
				p.Held++
				return
			}
		}
		p.Items = append(p.Items, it)
	}

	// Chat: a private chat's messages, and mentions in the channels it is in.
	if perms.Allows(ps, "chat") {
		me := w.Get("SELECT id, username, name FROM users WHERE id = ?", a.ID)
		chans := map[int64]*db.Row{}
		var ids, direct []int64
		for _, ch := range chat.MyChannels(w, a.ID) {
			chans[ch.Int("id")] = ch
			ids = append(ids, ch.Int("id"))
			if ch.Truthy("direct") {
				direct = append(direct, ch.Int("id"))
			}
		}
		if len(ids) > 0 {
			for _, m := range w.All(`SELECT id, channel_id, user_id, text FROM chat_messages WHERE id > ? AND id <= ? AND created_at > ?
        AND deleted_at IS NULL AND user_id != ? AND channel_id IN (SELECT value FROM json_each(?))
        AND (channel_id IN (SELECT value FROM json_each(?)) OR text LIKE '%+%') ORDER BY id`,
				h.M, until.M, cut, a.ID, util.JSON(ids), util.JSON(append([]int64{}, direct...))) {
				ch := chans[m.Int("channel_id")]
				if !ch.Truthy("direct") && !mentionOf(m.Str("text"), me) {
					continue
				}
				if !Reaches(w, m.Int("user_id"), a.ID, ch.Int("id"), true) {
					continue
				}
				add(Item{"message", m.Int("id"), m.Int("user_id"), "c" + ch.Str("id")}, &p.Since.M)
			}
		}
	}

	// Notifications (assigned, shared, mentioned), but not the chat's (above) and not those of nobody.
	for _, n := range accounts.Acc.All(`SELECT id, url, actor_id FROM notifications WHERE user_id = ? AND workspace_id = ? AND id > ? AND id <= ?
    AND created_at > ? AND url NOT LIKE '#/chat%' AND actor_id IS NOT NULL AND actor_id != ? ORDER BY id`, a.ID, w.ID, h.N, until.N, cut, a.ID) {
		if !Talk(w, n.Int("actor_id"), a.ID) {
			continue
		}
		add(Item{"notification", n.Int("id"), n.Int("actor_id"), convOf(n.Str("url"))}, &p.Since.N)
	}

	// Updates of others on the entries assigned to it.
	if perms.Allows(ps, "voci") {
		for _, l := range w.All(`SELECT l.id, l.entry_id, l.user_id FROM entry_log l JOIN entries e ON e.id = l.entry_id
      WHERE e.assignee_id = ? AND e.deleted_at IS NULL AND l.system = 0 AND l.user_id IS NOT NULL AND l.user_id != ?
      AND l.id > ? AND l.id <= ? AND l.created_at > ? ORDER BY l.id`, a.ID, a.ID, h.L, until.L, cut) {
			if Talk(w, l.Int("user_id"), a.ID) {
				add(Item{"update", l.Int("id"), l.Int("user_id"), "e" + l.Str("entry_id")}, &p.Since.L)
			}
		}
	}

	// Comments of others on its tasks.
	for _, cm := range w.All(`SELECT c.id, c.task_id, c.user_id FROM agent_task_comments c JOIN agent_tasks t ON t.id = c.task_id
    WHERE t.agent_id = ? AND c.user_id IS NOT NULL AND c.user_id != ? AND c.id > ? AND c.id <= ? AND c.created_at > ? ORDER BY c.id`,
		a.ID, a.ID, h.C, until.C, cut) {
		if Talk(w, cm.Int("user_id"), a.ID) {
			add(Item{"comment", cm.Int("id"), cm.Int("user_id"), "t" + cm.Str("task_id")}, &p.Since.C)
		}
	}

	// Its owner's answers to its requests.
	var none int64
	for _, r := range w.All("SELECT id FROM agent_approvals WHERE agent_id = ? AND decided_at > ? AND decided_at <= ? ORDER BY decided_at",
		a.ID, p.Since.A, until.A) {
		add(Item{"approval", r.Int("id"), a.OwnerID, ""}, &none)
	}
	return p
}

// mentionOf: the text names the member (+username or ++username).
func mentionOf(text string, me *db.Row) bool {
	return me != nil && len(notify.MentionedIn(text, []*db.Row{me})) > 0
}

// convOf is the conversation a notification's address points to (an entry, a task), "" for anything else.
func convOf(url string) string {
	for prefix, c := range map[string]string{"#/v/": "e", "#/agenti/task/": "t"} {
		if rest, ok := strings.CutPrefix(url, prefix); ok {
			end := 0
			for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
				end++
			}
			if end > 0 {
				return c + rest[:end]
			}
		}
	}
	return ""
}

// streak: how many times the agent wrote in the conversation since a person last did (the newest back, agents
// only).
func streak(w *db.WS, me int64, conv string, isAgent func(int64) bool) int {
	id, _ := strconv.ParseInt(conv[1:], 10, 64)
	var rows []*db.Row
	switch conv[0] {
	case 'c':
		rows = w.All("SELECT user_id FROM chat_messages WHERE channel_id = ? AND deleted_at IS NULL ORDER BY id DESC LIMIT 100", id)
	case 'e':
		rows = w.All("SELECT user_id FROM entry_log WHERE entry_id = ? AND system = 0 ORDER BY id DESC LIMIT 100", id)
	case 't':
		rows = w.All("SELECT user_id FROM agent_task_comments WHERE task_id = ? ORDER BY id DESC LIMIT 100", id)
	}
	n := 0
	for _, r := range rows {
		uid := r.Int("user_id")
		if !isAgent(uid) {
			break
		}
		if uid == me {
			n++
		}
	}
	return n
}

// answering: the agent may be started for what is addressed to it now: not paused, its owner still in the
// workspace, under its requests per hour, no run of its in progress.
func answering(w *db.WS, a *Agent, now time.Time) bool {
	if a.Paused || !a.OwnerIn() || Spend(w, a) > 0 {
		return false
	}
	return w.Get("SELECT id FROM agent_task_runs WHERE agent_id = ? AND status = 'running' AND started_at > ? LIMIT 1",
		a.ID, util.ISO(now.Add(-STUCK))) == nil
}

// MessageWork is the runner's work of answering: for each of the owner's agents among ids (those turned on on that
// computer) that may be started now, with something pending, one item (reason "messages", no task). What it found
// past the handled cursor and not for the agent is passed over for good (handled moves to since).
func MessageWork(w *db.WS, ownerID int64, ids []int64, now time.Time) []*db.Row {
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := []*db.Row{}
	for _, a := range OfOwner(w.ID, ownerID) {
		if !want[a.ID] || !answering(w, a, now) {
			continue
		}
		p := PendingOf(w, a, now)
		// Written only when an id moves (the times follow the cut, which moves at every look).
		h, errs := Handled(w, a.ID)
		if up := h.Max(p.Since); up.M != h.M || up.N != h.N || up.C != h.C || up.L != h.L || up.P != h.P {
			setHandled(w, a.ID, up, errs)
		}
		if len(p.Items) == 0 {
			continue
		}
		out = append(out, db.NewRow("agent_id", a.ID, "agent", a.Username, "vendor", a.Vendor, "reason", "messages",
			"since", p.Since.String(), "until", p.Until.String(), "pending", len(p.Items), "held", p.Held))
	}
	return out
}

// ClaimMessages starts a run of the agent for what is pending (its owner's runner): 409 when it may not be started
// now or nothing is pending (another computer took it). The run keeps the cursor it reads up to.
func ClaimMessages(w *db.WS, u *api.User, agentID any, runner string, now time.Time) *db.Row {
	a := InWorkspace(w.ID, agentID)
	if a == nil || a.OwnerID != u.ID {
		util.Fail(404, "Agent not found")
	}
	if !answering(w, a, now) {
		util.Fail(409, "This agent cannot start now (paused, over its requests per hour or already running)")
	}
	p := PendingOf(w, a, now)
	if len(p.Items) == 0 {
		util.Fail(409, "Nothing new for this agent")
	}
	id := w.Exec("INSERT INTO agent_task_runs (task_id, agent_id, status, reason, runner, started_at, started_by, inbox) VALUES (NULL, ?, 'running', 'messages', ?, ?, ?, ?)",
		a.ID, util.Slice16(runner, 0, 80), util.Now(), u.ID, p.Until.String()).LastInsertID
	return db.NewRow("run_id", id, "task_id", nil, "agent_id", a.ID, "reason", "messages", "since", p.Since.String(), "until", p.Until.String(),
		"pending", len(p.Items))
}

// RUNS_KEPT: an agent's runs without a task kept (the last ones).
const RUNS_KEPT = 100

// endMessages: a run of answering ended. ok or skipped: what it claimed is handled. error: tried again at the next
// look; after MAX_ERRORS in a row it is given up all the same, and the agent's owner told.
func endMessages(w *db.WS, r *db.Row, status string) {
	a := Load(r.Get("agent_id"))
	if a == nil {
		return
	}
	h, errs := Handled(w, a.ID)
	upto, _ := ParseCursor(r.Str("inbox"))
	switch {
	case status != "error":
		setHandled(w, a.ID, h.Max(upto), 0)
	case errs+1 >= MAX_ERRORS:
		setHandled(w, a.ID, h.Max(upto), 0)
		notify.Notify([]int64{a.OwnerID}, notify.Note{WS: w.ID, Kind: "mention", Actor: a.ID, URL: "#/agenti/" + util.JSString(a.ID),
			Title: notify.T("{agent} could not answer what was new for it", map[string]any{"agent": nameOf(a)}),
			Body:  notify.T("{n} runs in a row ended with an error: it is not started again for those messages (they stay in its inbox).", map[string]any{"n": MAX_ERRORS})})
	default:
		setHandled(w, a.ID, h, errs+1)
	}
	// The last RUNS_KEPT; those of agents deleted go.
	w.Exec(`DELETE FROM agent_task_runs WHERE task_id IS NULL AND (agent_id IS NULL OR (agent_id = ? AND id <= IFNULL((SELECT id FROM agent_task_runs
    WHERE task_id IS NULL AND agent_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?), 0)))`, a.ID, a.ID, RUNS_KEPT)
}

// AgentRuns are the agent's last runs, of its tasks and of answering, newest first (steps as a list; title: the
// task's).
func AgentRuns(w *db.WS, agentID int64, limit int) []*db.Row {
	rows := w.All(`SELECT r.id, r.task_id, r.agent_id, r.status, r.reason, r.runner, r.started_at, r.ended_at, r.summary, r.steps, r.started_by, t.title
    FROM agent_task_runs r LEFT JOIN agent_tasks t ON t.id = r.task_id WHERE r.agent_id = ? ORDER BY r.id DESC LIMIT ?`, agentID, limit)
	for _, r := range rows {
		if v, err := db.ParseJSON([]byte(r.Str("steps"))); err == nil {
			r.Set("steps", v)
		}
	}
	return rows
}
