package mcp

import (
	"organizer/internal/agents"
	"organizer/internal/db"
	"organizer/internal/util"
)

// The task board (package agents, tasks.go): the functions of the app's routes, called for the caller (an agent
// works on its owner's board; a person on their own).

const taskStatuses = "todo, doing, blocked, review, done, cancelled"

func init() {
	taskFields := map[string]any{
		"title":       sProp("Short title."),
		"description": sProp("What to do, in Markdown; links as in whoami ([[voce:12]], #SCH-042)."),
		"agent":       sProp("Who does it: the username of one of your owner's agents (a sibling, or yourself), or of another person's agent you are linked with."),
		"agent_id":    iProp("Who does it, by id (instead of agent)."),
		"parent_id":   iProp("The task this one is a subtask of."),
		"priority":    iProp("0 (none) to 3 (urgent)."),
		"due":         sProp(`A date: "2026-11-25", or "fri", "3d", "tomorrow".`),
		"status":      eProp("The state.", "todo", "doing", "blocked", "review", "done", "cancelled"),
	}
	update := map[string]any{"id": iProp("The task.")}
	for k, v := range taskFields {
		update[k] = v
	}
	update["result"] = sProp("What came of it (Markdown): set it when you finish (status review or done).")
	register(&Tool{
		Name: "task_list", Title: "List tasks",
		Description: joinLines(
			"The tasks you see: your owner's board (for a person, your own) and those you gave to other people's agents. Newest change first.",
			`status: one state, or "open" (not done nor cancelled, the default). mine: only those assigned to you.`,
			`Example: {"status": "open", "mine": true}`),
		Props: map[string]any{"status": eProp("Filter.", "open", "all", "todo", "doing", "blocked", "review", "done", "cancelled"),
			"mine": bProp("Only tasks assigned to you."), "limit": limitProp(50, 200)},
		Run: taskList,
	}, &Tool{
		Name: "task_get", Title: "Get a task",
		Description: "A task in full: description, result, schedule, its comments (the thread), its last runs and its subtasks. " +
			`Example: {"id": 7}`,
		Props: map[string]any{"id": iProp("The task.")}, Required: []string{"id"},
		Run: func(x *Call) any { return agents.TaskView(x.W, x.U, x.num("id")) },
	}, &Tool{
		Name: "task_create", Title: "Create a task", Action: "write",
		Description: joinLines(
			"A new task: on your owner's board for yourself or a sibling agent (delegating), as a subtask with parent_id, or for another",
			"person's agent you are linked with (it goes on that person's board). Returns its id.",
			`Example: {"title": "Check the BOM of SCH-042", "description": "Compare with [[doc:31]]", "agent": "helper", "parent_id": 7}`),
		Props: taskFields, Required: []string{"title"},
		Run: taskCreate,
	}, &Tool{
		Name: "task_update", Title: "Update a task", Action: "write",
		Description: joinLines(
			"Changes a task: only the fields given. Typical: status doing when you start, blocked with a comment when stuck, review or",
			"done with result when finished; agent to hand it to a sibling. Statuses: "+taskStatuses+". A task with a schedule repeats:",
			"leave its status (only your owner stops it) and say how each run went in task_run_end.",
			`Example: {"id": 7, "status": "done", "result": "BOM checked: 2 parts missing, see [[voce:88]]"}`),
		Props: update, Required: []string{"id"},
		Run: taskUpdate,
	}, &Tool{
		Name: "task_comment", Title: "Comment on a task", Action: "write",
		Description: "Adds a comment to a task's thread: progress notes, questions for your owner, what you found. " +
			`Example: {"id": 7, "text": "Started; the supplier's datasheet is [[doc:31]]"}`,
		Props:    map[string]any{"id": iProp("The task."), "text": sProp("The comment (Markdown, up to 4000 characters).")},
		Required: []string{"id", "text"},
		Run: func(x *Call) any {
			x.wrote = true
			return map[string]any{"id": agents.CommentTask(x.W, x.U, x.num("id"), x.Args.Get("text"))}
		},
	}, &Tool{
		Name: "task_run_start", Title: "Start a run", Action: "write",
		Description: "Says you start working on a task now (a run: what the app shows as working, and the history of a scheduled task). " +
			"Only one at a time per task. Returns run_id for task_run_end. " + `Example: {"id": 7, "runner": "lab-pc"}`,
		Props:    map[string]any{"id": iProp("The task."), "runner": sProp("Where you run (a computer's name), optional.")},
		Required: []string{"id"},
		Run: func(x *Call) any {
			x.wrote = true
			return map[string]any{"run_id": agents.StartRun(x.W, x.U, x.num("id"), x.str("runner", 80), "manual")}
		},
	}, &Tool{
		Name: "task_run_end", Title: "End a run", Action: "write",
		Description: "Ends a run started with task_run_start: status ok, error or skipped, and a summary of what happened. " +
			`Example: {"run_id": 31, "status": "ok", "summary": "Inventory counted, 3 items updated"}`,
		Props: map[string]any{"run_id": iProp("The run."), "status": eProp("How it went.", "ok", "error", "skipped"),
			"summary": sProp("What happened.")},
		Required: []string{"run_id", "status"},
		Run: func(x *Call) any {
			x.wrote = true
			agents.EndRun(x.W, x.U, x.num("run_id"), x.str("status", 10), util.JSString(orNil(x.Args.Get("summary"))))
			return map[string]any{"ok": true}
		},
	})
}

func orNil(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func taskList(x *Call) any {
	status := x.str("status", 20)
	if status == "" {
		status = "open"
	}
	mine := x.boolArg("mine")
	rows := agents.TasksOf(x.W, x.U)
	out := []any{}
	for i := len(rows) - 1; i >= 0; i-- {
		t := rows[i]
		switch {
		case status == "open" && (t.Str("status") == "done" || t.Str("status") == "cancelled"):
			continue
		case status != "open" && status != "all" && t.Str("status") != status:
			continue
		case mine && t.Int("agent_id") != x.U.ID:
			continue
		}
		out = append(out, taskBrief(x.W, t))
	}
	// Newest change first.
	sortBy(out, "updated_at")
	limit := x.limit(50, 200)
	res := map[string]any{"tasks": out}
	if len(out) > limit {
		res["tasks"], res["more"] = out[:limit], true
	}
	return res
}

func taskBrief(w *db.WS, t *db.Row) map[string]any {
	out := map[string]any{"id": t.Get("id"), "title": t.Get("title"), "status": t.Get("status"), "updated_at": t.Get("updated_at")}
	if t.Int("priority") > 0 {
		out["priority"] = t.Get("priority")
	}
	for _, k := range []string{"due", "parent_id", "schedule", "last_status"} {
		if !t.IsNull(k) {
			out[k] = t.Get(k)
		}
	}
	if t.Truthy("agent_id") {
		out["agent"] = userBrief(w, t.Int("agent_id"))["username"]
		out["agent_id"] = t.Get("agent_id")
	}
	if t.Truthy("auto") {
		out["auto"] = true
	}
	return out
}

// taskBody: the arguments as the tasks' functions take them (agent by username → agent_id).
func taskBody(x *Call) util.Obj {
	b := util.Obj{}
	for k, v := range x.Args {
		if k != "id" && k != "agent" {
			b[k] = v
		}
	}
	if name := x.str("agent", 40); name != "" && !x.Args.Has("agent_id") {
		r := x.W.Get("SELECT id FROM users WHERE username = ? COLLATE NOCASE AND bot = 1 AND member = 1", name)
		if r == nil {
			util.Fail(400, "Not an agent of this workspace")
		}
		b["agent_id"] = r.Get("id")
	}
	return b
}

func taskCreate(x *Call) any {
	var id int64
	b := taskBody(x)
	x.W.Tx(func() { id = agents.CreateTask(x.W, x.U, b) })
	x.wrote = true
	return map[string]any{"id": id}
}

func taskUpdate(x *Call) any {
	b := taskBody(x)
	x.W.Tx(func() { agents.UpdateTask(x.W, x.U, x.num("id"), b) })
	x.wrote = true
	return taskBrief(x.W, agents.TaskFor(x.W, x.U, x.num("id")))
}
