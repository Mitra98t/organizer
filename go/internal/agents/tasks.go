package agents

import (
	"fmt"
	"math"
	"strings"
	"time"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/notify"
	"organizer/internal/parse"
	"organizer/internal/util"
)

// Tasks: how a person orchestrates their agents. Each person has a board (agent_tasks.owner_id: always a person),
// private to them, admins included, like their entries. On it: tasks for their agents (agent_id, or none yet),
// subtasks (parent_id: an agent splits work and delegates pieces to its siblings), a schedule for what repeats, a
// thread of comments, the runs. Who may do what:
//   - the board's owner and their agents see and change every task of the board (an agent: its owner's board);
//   - a task for another person's agent goes on that person's board, through a link (Talk) like a message: its
//     author sees it, comments on it, changes its title and description, cancels it;
//   - nobody else sees it.
// The functions take who acts (*api.User: a person with the session, or an agent through the MCP server).

var STATUSES = []string{"todo", "doing", "blocked", "review", "done", "cancelled"}

// TEXT_MAX: a task's description, a comment, a result.
const TEXT_MAX = 20000

const taskCols = "t.id, t.owner_id, t.agent_id, t.parent_id, t.title, t.description, t.status, t.priority, t.due, t.schedule, t.active, t.auto, t.catch_up, " +
	"t.channel_id, t.result, t.run_now, t.last_run_at, t.last_status, t.created_by, t.created_at, t.updated_at"

// Board is the board a user works on: a person's own, an agent's owner's.
func Board(u *api.User) int64 {
	if u.Agent {
		return u.OwnerID
	}
	return u.ID
}

// taskVis: the tasks the user sees (alias t; binds $uid and $board): of their board, made by them (or by one of
// their agents) on another board, assigned to them.
const taskVis = `(t.owner_id = $board OR t.created_by = $uid OR t.agent_id = $uid
  OR t.created_by IN (SELECT id FROM users WHERE bot = 1 AND bot_owner = $uid))`

func taskP(u *api.User) db.P { return db.P{"uid": u.ID, "board": Board(u)} }

// taskOut: a task as the API gives it (schedule as an object).
func taskOut(t *db.Row) *db.Row {
	if t == nil {
		return nil
	}
	out := t.Clone()
	if sc := ParseSchedule(t.Str("schedule")); sc != nil {
		out.Set("schedule", sc)
	} else {
		out.Set("schedule", nil)
	}
	return out
}

// TasksOf are the tasks the user sees, by id.
func TasksOf(w *db.WS, u *api.User) []*db.Row {
	rows := w.All("SELECT "+taskCols+" FROM agent_tasks t WHERE "+taskVis+" ORDER BY t.id", taskP(u))
	out := make([]*db.Row, 0, len(rows))
	for _, t := range rows {
		out = append(out, taskOut(t))
	}
	return out
}

// TaskFor is a task the user sees (404 otherwise).
func TaskFor(w *db.WS, u *api.User, id any) *db.Row {
	p := taskP(u)
	p["id"] = util.JSNumber(id)
	t := w.Get("SELECT "+taskCols+" FROM agent_tasks t WHERE t.id = $id AND "+taskVis, p)
	if t == nil {
		util.Fail(404, "Task not found")
	}
	return t
}

// TaskView is a task with its thread and its last runs.
func TaskView(w *db.WS, u *api.User, id any) *db.Row {
	t := TaskFor(w, u, id)
	out := taskOut(t)
	out.Set("comments", w.All("SELECT id, task_id, user_id, text, created_at FROM agent_task_comments WHERE task_id = ? ORDER BY id", t.Get("id")))
	out.Set("runs", RunsOf(w, t.Int("id"), 20))
	out.Set("subtasks", db.Ints(w.All("SELECT id FROM agent_tasks WHERE parent_id = ? ORDER BY id", t.Get("id")), "id"))
	return out
}

// OnBoard: the user works on the task's board (its owner, or one of the owner's agents).
func OnBoard(u *api.User, t *db.Row) bool { return t.Int("owner_id") == Board(u) }

// agentFor is an agent of the workspace given by id (400 otherwise).
func agentFor(w *db.WS, id any) *principal {
	p := principalOf(w, int64(util.JSNumber(id)))
	if p == nil || !p.Agent || w.Get("SELECT 1 FROM users WHERE id = ? AND member = 1", p.ID) == nil {
		util.Fail(400, "Not an agent of this workspace")
	}
	return p
}

func cleanText(v any, max int) string {
	if v == nil {
		return ""
	}
	s := strings.ReplaceAll(strings.ReplaceAll(util.JSString(v), "\r\n", "\n"), "\x00", "")
	s = util.CanonRefs(util.Trim(s))
	if util.Len16(s) > max {
		util.Fail(400, "The text can be at most {max} characters", map[string]any{"max": max})
	}
	return s
}

func checkStatus(v any) string {
	s, _ := v.(string)
	for _, x := range STATUSES {
		if s == x {
			return s
		}
	}
	util.Fail(400, "The status is one of todo, doing, blocked, review, done, cancelled")
	return ""
}

func checkPriority(v any) int64 {
	n := util.JSNumber(v)
	if n != math.Trunc(n) || n < 0 || n > 3 {
		util.Fail(400, "The priority goes from 0 to 3")
	}
	return int64(n)
}

// checkDue: a date (YYYY-MM-DD or the quick bar's: fri, 3d…) or null.
func checkDue(v any, today string) any {
	if v == nil || v == "" {
		return nil
	}
	s := util.JSString(v)
	if parse.IsYmd(s) {
		return s
	}
	if d, ok := parse.ParseDate(strings.TrimPrefix(s, "!"), today, false); ok && d != "" {
		return d
	}
	util.Fail(400, "Invalid date")
	return nil
}

func checkChannel(w *db.WS, v any) any {
	if v == nil || v == "" {
		return nil
	}
	c := w.Get("SELECT id FROM chat_channels WHERE id = ? AND deleted_at IS NULL", util.JSNumber(v))
	if c == nil {
		util.Fail(400, "Channel not found")
	}
	return c.Get("id")
}

func scheduleJSON(sc *Schedule) any {
	if sc == nil {
		return nil
	}
	return util.JSON(sc)
}

// CreateTask makes a task (b: title, description, agent_id, parent_id, status, priority, due, schedule, auto,
// channel_id, today). It goes on the board of the agent it is for, else of the task above, else the user's own. On
// someone else's board only for one of their agents, and only if the user talks to it (a link). Returns its id.
func CreateTask(w *db.WS, u *api.User, b util.Obj) int64 {
	title := b.Str("title", 200)
	if title == "" {
		util.Fail(400, "The task needs a title")
	}
	board := Board(u)
	var agentID any
	if b.Truthy("agent_id") {
		ag := agentFor(w, b.Get("agent_id"))
		agentID = ag.ID
		board = ag.Owner
	}
	var parentID any
	if b.Truthy("parent_id") {
		parent := TaskFor(w, u, b.Get("parent_id"))
		parentID = parent.Get("id")
		if agentID == nil {
			board = parent.Int("owner_id")
		} else if parent.Int("owner_id") != board {
			util.Fail(400, "A subtask is on the board of the task above")
		}
	}
	if board != Board(u) {
		// Someone else's board: a task for one of their agents, through a link.
		if agentID == nil {
			util.Fail(403, "On someone else's board a task is for one of their agents")
		}
		if !Talk(w, u.ID, agentID.(int64)) {
			util.Fail(403, "There is no link between you and this agent: its owner must consent first")
		}
	}
	status := "todo"
	if b.Has("status") {
		status = checkStatus(b.Get("status"))
	}
	var priority int64
	if b.Has("priority") {
		priority = checkPriority(b.Get("priority"))
	}
	today := b.Str("today", 10)
	if !parse.IsYmd(today) {
		today = parse.Today()
	}
	due := checkDue(b.Get("due"), today)
	sc := CheckSchedule(b.Get("schedule"))
	channel := checkChannel(w, b.Get("channel_id"))
	t := util.Now()
	id := w.Exec(`INSERT INTO agent_tasks (owner_id, agent_id, parent_id, title, description, status, priority, due, schedule, auto, catch_up, channel_id,
    created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		board, agentID, parentID, title, cleanText(b.Get("description"), TEXT_MAX), status, priority, due, scheduleJSON(sc),
		util.Bool(b.Get("auto")), util.Bool(b.Get("catch_up")), channel, u.ID, t, t).LastInsertID
	// The board's owner is told when someone else (not one of their agents) gives their agent a task.
	if board != Board(u) {
		notify.Notify([]int64{board}, notify.Note{WS: w.ID, Kind: "mention", Actor: u.ID, URL: "#/agenti/task/" + util.JSString(id),
			Title: notify.T("{actor} gave your agent a task", map[string]any{"actor": actorName(w, u.ID)}), Body: notify.Plain(title)})
	}
	return id
}

func actorName(w *db.WS, id int64) string { return memberName(w, id) }

// UpdateTask changes a task (b: title, description, status, priority, due, schedule, active, auto, catch_up, result,
// agent_id, parent_id, channel_id). From its board anything; its author from another board only its title, its
// description and cancelling it. An agent moves a task only among its owner's agents (delegating to a sibling).
func UpdateTask(w *db.WS, u *api.User, id any, b util.Obj) {
	t := TaskFor(w, u, id)
	on := OnBoard(u, t)
	if !on {
		if t.Int("created_by") != u.ID {
			util.Fail(403, "Only its board's owner and their agents change this task")
		}
		for k, v := range b {
			if k == "today" {
				continue
			}
			if k != "title" && k != "description" && !(k == "status" && v == "cancelled") {
				util.Fail(403, "From outside its board you change only the title and the description, or cancel it")
			}
		}
		if t.Truthy("agent_id") && !Talk(w, u.ID, t.Int("agent_id")) {
			util.Fail(403, "There is no link between you and this agent: its owner must consent first")
		}
	}
	f := db.NewRow()
	if b.Has("title") {
		title := b.Str("title", 200)
		if title == "" {
			util.Fail(400, "The task needs a title")
		}
		f.Set("title", title)
	}
	if b.Has("description") {
		f.Set("description", cleanText(b.Get("description"), TEXT_MAX))
	}
	if b.Has("status") {
		st := checkStatus(b.Get("status"))
		// A task that repeats is stopped by its owner (Active, or cancelled), not by its agent at the end of a run.
		if u.Agent && (st == "done" || st == "cancelled") && !t.IsNull("schedule") && !(b.Has("schedule") && b.Get("schedule") == nil) {
			util.Fail(400, "This task repeats: leave its status, write how the run went in task_run_end (its summary); its owner stops it")
		}
		f.Set("status", st)
	}
	if b.Has("priority") {
		f.Set("priority", checkPriority(b.Get("priority")))
	}
	if b.Has("due") {
		today := b.Str("today", 10)
		if !parse.IsYmd(today) {
			today = parse.Today()
		}
		f.Set("due", checkDue(b.Get("due"), today))
	}
	if b.Has("schedule") {
		f.Set("schedule", scheduleJSON(CheckSchedule(b.Get("schedule"))))
	}
	if b.Has("active") {
		f.Set("active", util.Bool(b.Get("active")))
	}
	if b.Has("auto") {
		f.Set("auto", util.Bool(b.Get("auto")))
	}
	if b.Has("catch_up") {
		f.Set("catch_up", util.Bool(b.Get("catch_up")))
	}
	if b.Has("result") {
		f.Set("result", cleanText(b.Get("result"), TEXT_MAX))
	}
	if b.Has("channel_id") {
		f.Set("channel_id", checkChannel(w, b.Get("channel_id")))
	}
	if b.Has("agent_id") {
		var aid any
		if b.Truthy("agent_id") {
			ag := agentFor(w, b.Get("agent_id"))
			if ag.Owner != t.Int("owner_id") {
				util.Fail(400, "A task moves only among the agents of its board's owner: for another person's agent make a new task")
			}
			aid = ag.ID
		}
		f.Set("agent_id", aid)
	}
	if b.Has("parent_id") {
		var pid any
		if b.Truthy("parent_id") {
			p := TaskFor(w, u, b.Get("parent_id"))
			if p.Int("owner_id") != t.Int("owner_id") {
				util.Fail(400, "A subtask is on the board of the task above")
			}
			// Not under itself, nor under one of its own subtasks.
			for x := p; x != nil; {
				if x.Int("id") == t.Int("id") {
					util.Fail(400, "A task cannot be under itself")
				}
				if x.IsNull("parent_id") {
					break
				}
				x = w.Get("SELECT id, parent_id FROM agent_tasks WHERE id = ?", x.Get("parent_id"))
			}
			pid = p.Get("id")
		}
		f.Set("parent_id", pid)
	}
	if len(f.Map()) == 0 {
		return
	}
	f.Set("updated_at", util.Now())
	var sets []string
	var args []any
	for _, k := range f.Keys() {
		sets = append(sets, k+" = ?")
		args = append(args, f.Get(k))
	}
	args = append(args, t.Get("id"))
	w.Exec("UPDATE agent_tasks SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
}

// DeleteTask removes a task, its subtasks, comments and runs: from its board only.
func DeleteTask(w *db.WS, u *api.User, id any) {
	t := TaskFor(w, u, id)
	if !OnBoard(u, t) {
		util.Fail(403, "Only its board's owner and their agents delete this task")
	}
	w.Exec("DELETE FROM agent_tasks WHERE id = ?", t.Get("id"))
}

// CommentTask adds a comment to the task's thread (whoever sees it; from outside its board only while they still
// talk to its agent). The board's owner is told when the comment comes from outside. Returns its id.
func CommentTask(w *db.WS, u *api.User, id any, text any) int64 {
	t := TaskFor(w, u, id)
	s := cleanText(text, 4000)
	if s == "" {
		util.Fail(400, "Write something")
	}
	on := OnBoard(u, t)
	if !on && t.Truthy("agent_id") && !Talk(w, u.ID, t.Int("agent_id")) {
		util.Fail(403, "There is no link between you and this agent: its owner must consent first")
	}
	cid := w.Exec("INSERT INTO agent_task_comments (task_id, user_id, text, created_at) VALUES (?, ?, ?, ?)", t.Get("id"), u.ID, s, util.Now()).LastInsertID
	w.Exec("UPDATE agent_tasks SET updated_at = ? WHERE id = ?", util.Now(), t.Get("id"))
	if !on {
		notify.Notify([]int64{t.Int("owner_id")}, notify.Note{WS: w.ID, Kind: "mention", Actor: u.ID, URL: "#/agenti/task/" + t.Str("id"),
			Title: notify.T("{actor} commented on a task of your agent", map[string]any{"actor": actorName(w, u.ID)}), Body: notify.Plain(s)})
	}
	return cid
}

// ---------- runs ----------

const runCols = "id, task_id, agent_id, status, reason, runner, started_at, ended_at, summary, steps, started_by"

// RunsOf are the task's last runs, newest first (steps as a list).
func RunsOf(w *db.WS, taskID int64, limit int) []*db.Row {
	rows := w.All("SELECT "+runCols+" FROM agent_task_runs WHERE task_id = ? ORDER BY id DESC LIMIT ?", taskID, limit)
	for _, r := range rows {
		if v, err := db.ParseJSON([]byte(r.Str("steps"))); err == nil {
			r.Set("steps", v)
		}
	}
	return rows
}

func running(w *db.WS, taskID int64) *db.Row {
	return w.Get("SELECT id FROM agent_task_runs WHERE task_id = ? AND status = 'running' AND started_at > ? ORDER BY id DESC LIMIT 1",
		taskID, util.ISO(time.Now().Add(-STUCK)))
}

// StartRun starts a run of the task: by its agent (or a sibling: from its board), or by the board's owner's runner
// (claiming it, so that two computers never run the same). Not while another is in progress (409). reason: run_now,
// schedule, auto, manual. Returns the run's id.
func StartRun(w *db.WS, u *api.User, taskID any, runner, reason string) int64 {
	t := TaskFor(w, u, taskID)
	if !OnBoard(u, t) {
		util.Fail(403, "Only its board's owner and their agents run this task")
	}
	if running(w, t.Int("id")) != nil {
		util.Fail(409, "This task is already running")
	}
	agent := t.Get("agent_id")
	if u.Agent {
		agent = u.ID
	}
	now := util.Now()
	id := w.Exec("INSERT INTO agent_task_runs (task_id, agent_id, status, reason, runner, started_at, started_by) VALUES (?, ?, 'running', ?, ?, ?, ?)",
		t.Get("id"), agent, util.Slice16(reason, 0, 20), util.Slice16(runner, 0, 80), now, u.ID).LastInsertID
	w.Exec("UPDATE agent_tasks SET last_run_at = ?, last_status = 'running', run_now = NULL WHERE id = ?", now, t.Get("id"))
	return id
}

// runFor is a run of a task on the user's board, or of answering (no task) of an agent of the board's owner (404
// otherwise).
func runFor(w *db.WS, u *api.User, runID any) *db.Row {
	r := w.Get("SELECT "+runCols+", inbox FROM agent_task_runs WHERE id = ?", util.JSNumber(runID))
	if r == nil {
		util.Fail(404, "Run not found")
	}
	var owner *db.Row
	if r.IsNull("task_id") {
		owner = w.Get("SELECT bot_owner AS owner_id FROM users WHERE id = ? AND bot = 1", r.Get("agent_id"))
	} else {
		owner = w.Get("SELECT owner_id FROM agent_tasks WHERE id = ?", r.Get("task_id"))
	}
	if owner == nil || owner.Int("owner_id") != Board(u) {
		util.Fail(404, "Run not found")
	}
	return r
}

var STEP_KINDS = []string{"run", "say", "error", "ask"}

// MAX_STEPS: the steps a run keeps (the last ones).
const MAX_STEPS = 50

// RunStep adds a step to a run in progress (kind run, say, error, ask; what the app shows turning around the agent).
func RunStep(w *db.WS, u *api.User, runID any, kind, text string) {
	r := runFor(w, u, runID)
	if r.Str("status") != "running" {
		util.Fail(409, "This run is over")
	}
	ok := false
	for _, k := range STEP_KINDS {
		ok = ok || k == kind
	}
	if !ok {
		kind = "say"
	}
	var steps []any
	if v, err := db.ParseJSON([]byte(r.Str("steps"))); err == nil {
		steps, _ = v.([]any)
	}
	steps = append(steps, db.NewRow("kind", kind, "text", util.Slice16(text, 0, 400), "at", util.Now()))
	if len(steps) > MAX_STEPS {
		steps = steps[len(steps)-MAX_STEPS:]
	}
	w.Exec("UPDATE agent_task_runs SET steps = ? WHERE id = ?", util.JSON(steps), r.Get("id"))
}

// EndRun ends a run: ok, error or skipped, with what came of it (summary). A run of answering (no task) moves its
// agent's handled cursor (endMessages).
func EndRun(w *db.WS, u *api.User, runID any, status, summary string) {
	r := runFor(w, u, runID)
	if r.Str("status") != "running" {
		util.Fail(409, "This run is over")
	}
	if status != "ok" && status != "error" && status != "skipped" {
		util.Fail(400, "The outcome is ok, error or skipped")
	}
	if util.Len16(summary) > TEXT_MAX {
		util.Fail(400, "The text can be at most {max} characters", map[string]any{"max": TEXT_MAX})
	}
	w.Exec("UPDATE agent_task_runs SET status = ?, ended_at = ?, summary = ? WHERE id = ?", status, util.Now(), summary, r.Get("id"))
	if r.IsNull("task_id") {
		endMessages(w, r, status)
		return
	}
	w.Exec("UPDATE agent_tasks SET last_status = ? WHERE id = ?", status, r.Get("task_id"))
}

// RunNow asks for a run at once (the runner takes it at its next look), also for a task switched off.
func RunNow(w *db.WS, u *api.User, id any) {
	t := TaskFor(w, u, id)
	if !OnBoard(u, t) {
		util.Fail(403, "Only its board's owner and their agents run this task")
	}
	w.Exec("UPDATE agent_tasks SET run_now = ? WHERE id = ?", util.Now(), t.Get("id"))
}

// SkipMissed records, for the owner's scheduled tasks whose time went by while no runner of theirs was running
// (Missed), one run "skipped" each: started at the missed time, with how many were missed. The task then waits for
// its next time (last_run_at is the missed time). Only for their agents not paused, as DueWork. Called when a runner
// looks for work: that it looks is what says the owner's app runs again. Returns how many it recorded.
func SkipMissed(w *db.WS, ownerID int64, now time.Time, runner string) int {
	agents := map[int64]bool{}
	for _, a := range OfOwner(w.ID, ownerID) {
		if !a.Paused {
			agents[a.ID] = true
		}
	}
	recorded := 0
	for _, t := range w.All("SELECT "+taskCols+" FROM agent_tasks t WHERE t.owner_id = ? AND t.agent_id IS NOT NULL AND t.schedule IS NOT NULL AND t.status != 'cancelled' ORDER BY t.id", ownerID) {
		if !agents[t.Int("agent_id")] {
			continue
		}
		slot, count, ok := Missed(t, now)
		if !ok {
			continue
		}
		summary := "Not run: the owner's app was not running at " + slot.Format("2006-01-02 15:04")
		if count > 1 {
			summary += fmt.Sprintf(" (%d times missed since the last run, in the last week)", count)
		}
		at := util.ISO(slot)
		w.Exec("INSERT INTO agent_task_runs (task_id, agent_id, status, reason, runner, started_at, ended_at, summary, started_by) VALUES (?, ?, 'skipped', 'schedule', ?, ?, ?, ?, ?)",
			t.Get("id"), t.Get("agent_id"), util.Slice16(runner, 0, 80), at, util.Now(), summary, ownerID)
		w.Exec("UPDATE agent_tasks SET last_run_at = ?, last_status = 'skipped' WHERE id = ?", at, t.Get("id"))
		recorded++
	}
	return recorded
}

// DueWork are the runs due on the owner's board for their agents not paused (the runner's work): scheduled, asked
// with Run now, marked auto. loc: the runner's time zone (daily schedules).
func DueWork(w *db.WS, ownerID int64, now time.Time) []*db.Row {
	agents := map[int64]*Agent{}
	for _, a := range OfOwner(w.ID, ownerID) {
		if !a.Paused {
			agents[a.ID] = a
		}
	}
	out := []*db.Row{}
	for _, t := range w.All("SELECT "+taskCols+" FROM agent_tasks t WHERE t.owner_id = ? AND t.agent_id IS NOT NULL AND t.status != 'cancelled' AND (t.status != 'done' OR t.schedule IS NOT NULL) ORDER BY t.id", ownerID) {
		a := agents[t.Int("agent_id")]
		if a == nil {
			continue
		}
		reason := DueReason(t, now)
		if reason == "" {
			continue
		}
		out = append(out, db.NewRow("task_id", t.Get("id"), "agent_id", a.ID, "agent", a.Username, "vendor", a.Vendor, "title", t.Get("title"),
			"description", t.Get("description"), "channel_id", t.Get("channel_id"), "reason", reason, "repeats", !t.IsNull("schedule")))
	}
	return out
}
