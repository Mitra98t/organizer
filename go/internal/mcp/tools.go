package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"organizer/internal/agents"
	"organizer/internal/agents/policy"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/i18n"
	"organizer/internal/perms"
	"organizer/internal/util"
)

// Tool is one MCP tool. Area and Action are what the agents' policy decides on (agents.ToolAllowed): Area is a
// permission area ("" = none: the agent's own work, its tasks, its inbox), Action read, write, delete, share or send
// ("send" is sending mail, which an agent never does: no tool has it; a chat message is a "write" in chat).
type Tool struct {
	Name        string
	Title       string
	Description string // for an LLM: what it does, when to use it, an example
	Area        string
	Action      string
	Props       map[string]any // the JSON schema of each argument
	Required    []string
	// AgentOnly: meaningless for a person (peers, approvals).
	AgentOnly bool
	// Always: listed and callable whatever the policy says, also while paused (whoami: how an agent learns where it
	// stands).
	Always bool
	// ActionOf, when set, is the call's action from its arguments (a text that shares with +name is a "share"; an
	// item's quantity is "item.qty"), for the owner's approvals.
	ActionOf func(x *Call) string
	Run      func(x *Call) any
}

var registry = map[string]*Tool{}

// register adds tools (from the init of each tools_*.go file).
func register(ts ...*Tool) {
	for _, t := range ts {
		if registry[t.Name] != nil {
			panic("mcp: tool registered twice: " + t.Name)
		}
		if t.Action == "" {
			t.Action = "read"
		}
		registry[t.Name] = t
	}
}

// Tools are the registered tools, by name (for the docs and the tests).
func Tools() []*Tool {
	out := make([]*Tool, 0, len(registry))
	for _, t := range registry {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// visible: the caller may see and use the tool. An agent: its policy (areas, tools, owner, ceiling); a person: their
// permissions.
func visible(t *Tool, u *api.User, a *agents.Agent) bool {
	if u.Agent {
		if a == nil {
			return false
		}
		return t.Always || agents.ToolAllowed(a, t.Name, t.Area, t.Action)
	}
	if t.AgentOnly {
		return false
	}
	return t.Area == "" || perms.Allows(u.Perms, t.Area, policy.LevelOf(t.Action))
}

func agentOf(c *api.Ctx) *agents.Agent {
	if !c.User.Agent {
		return nil
	}
	return agents.InWorkspace(c.WS.ID, c.User.ID)
}

// listTools is tools/list for the caller: only what it may call.
func listTools(c *api.Ctx) []any {
	a := agentOf(c)
	out := []any{}
	for _, t := range Tools() {
		if !visible(t, c.User, a) {
			continue
		}
		schema := map[string]any{"type": "object", "properties": t.Props}
		if t.Props == nil {
			schema["properties"] = map[string]any{}
		}
		if len(t.Required) > 0 {
			schema["required"] = t.Required
		}
		read := t.Action == "read"
		out = append(out, map[string]any{"name": t.Name, "title": t.Title, "description": t.Description, "inputSchema": schema,
			"annotations": map[string]any{"title": t.Title, "readOnlyHint": read, "destructiveHint": t.Action == "delete",
				"idempotentHint": read, "openWorldHint": false}})
	}
	return out
}

// Call is one tool call: who (U, and A for an agent), where (W, the request's workspace), with what (Args).
type Call struct {
	C    *api.Ctx
	W    *db.WS
	U    *api.User
	A    *agents.Agent
	Tool *Tool
	Args util.Obj
	ctx  context.Context
	x    *exchange
	// progressToken: the client's, for the notifications sent while waiting.
	progressToken any
	// wrote: a route that changes data ran: the other clients are told at the end (events.Bump).
	wrote bool
	// free / logAs: set by a tool that only waits (the inbox's long-poll): not counted against maxPerHour, logged
	// under that name.
	free  bool
	logAs string
}

// Lang is the language of texts written for the caller.
func (x *Call) Lang() string { return x.C.Lang }

// waiting is called by a tool that waits, every few seconds: the client hears that it is still alive.
func (x *Call) waiting(progress float64, msg string) {
	if x.x != nil {
		x.x.keepAlive(x.progressToken, progress, msg)
	}
}

// toolText is a tool's result: its JSON as text (what every client shows the model) and, being an object, as
// structuredContent.
func toolText(v any, isError bool) map[string]any {
	v = compact(v)
	text := util.JSON(v)
	out := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
	if m, ok := v.(map[string]any); ok && !isError {
		out["structuredContent"] = m
	}
	if isError {
		out["isError"] = true
	}
	return out
}

func toolError(msg string, extra ...map[string]any) map[string]any {
	v := map[string]any{"error": msg}
	for _, e := range extra {
		for k, x := range e {
			v[k] = x
		}
	}
	return toolText(v, true)
}

// callTool is tools/call: the policy, the requests per hour, the owner's approval, the tool, the log. What goes
// wrong in the tool (a refusal, a missing thing, bad arguments) is a tool result with isError, so that the model
// reads it and can do something about it; only an unknown tool is a protocol error.
func (x *exchange) callTool(p util.Obj) map[string]any {
	c := x.c
	name, _ := p["name"].(string)
	t := registry[name]
	if t == nil {
		util.Fail(400, "Unknown tool: {name}", map[string]any{"name": name})
	}
	args, _ := p["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	a := agentOf(c)
	call := &Call{C: c, W: c.WS, U: c.User, A: a, Tool: t, Args: util.Obj(args), ctx: c.R.Context(), x: x, logAs: t.Name,
		progressToken: meta(p)["progressToken"]}
	started := time.Now()
	argsJSON := canonical(args)
	status := 200
	logIt := func() {
		if a != nil {
			agents.Log(c.WS, a.ID, call.logAs, argsJSON, status, time.Since(started).Milliseconds())
		}
	}
	tr := func(s string, vars ...map[string]any) string {
		var v map[string]any
		if len(vars) > 0 {
			v = vars[0]
		}
		return i18n.TrIn(c.Lang, s, v)
	}

	if !visible(t, c.User, a) {
		status = 403
		logIt()
		if a != nil && a.Paused {
			return toolError(tr("This agent is paused by its owner"))
		}
		return toolError(tr("You may not use the tool {name}: it is outside your permissions (whoami tells what you may do)", map[string]any{"name": name}))
	}
	if a != nil && a.Paused && !t.Always {
		status = 403
		logIt()
		return toolError(tr("This agent is paused by its owner"))
	}
	// The inbox's long-poll is free (keeping in touch is not work); it says so before running.
	if t.Name == "inbox" && waitOf(call) > 0 {
		call.free, call.logAs = true, "inbox (wait)"
	}
	if a != nil && !call.free && !t.Always {
		if wait := agents.Spend(c.WS, a); wait > 0 {
			status = 429
			logIt()
			return toolError(tr("Too many requests for this agent: try again in {minutes} minutes", map[string]any{"minutes": (wait + 59) / 60}),
				map[string]any{"retry_after_seconds": wait})
		}
	}
	// The owner's approval, for the whole call: the routes it runs do not ask again (agents.PreApproved).
	if a != nil && t.Action != "read" {
		action := t.Action
		if t.ActionOf != nil {
			action = t.ActionOf(call)
		}
		if a.Policy.NeedsApproval(action) {
			res := agents.Approve(c.WS, a, action, "mcp "+t.Name+" "+agents.Digest(argsJSON), t.Name+" "+util.Slice16(argsJSON, 0, 300))
			switch res.Status {
			case "pending":
				status = 202
				logIt()
				return toolText(map[string]any{"status": "pending", "approval": res.ID, "action": action,
					"next": tr("Nothing was done yet: your owner must approve it in the app. Call approval_get with this id (or wait for it in inbox), then call this tool again with the same arguments: an allow works once.")}, false)
			case "denied":
				status = 403
				logIt()
				return toolError(tr("Its owner did not allow it"), map[string]any{"approval": res.ID})
			}
		}
	}

	out, err := call.run()
	if err != nil {
		status = err.Status
		logIt()
		return toolError(i18n.TrIn(c.Lang, err.Message, err.Vars))
	}
	logIt()
	if call.wrote {
		events.Bump(c.User.ID, c.WS.ID)
	}
	return toolText(out, false)
}

// run runs the tool: its result, or the error it stopped with (a panic other than an HttpError is a 500, logged).
func (x *Call) run() (out any, err *util.HttpError) {
	defer func() {
		if e := recover(); e != nil {
			if e == http.ErrAbortHandler {
				panic(e)
			}
			if he, ok := e.(*util.HttpError); ok {
				out, err = nil, he
				return
			}
			log.Printf("MCP tool %s: %v\n%s", x.Tool.Name, e, debug.Stack())
			out, err = nil, &util.HttpError{Status: 500, Message: "Internal server error"}
		}
	}()
	for _, k := range x.Tool.Required {
		if v, ok := x.Args[k]; !ok || v == nil || v == "" {
			util.Fail(400, "The argument {name} is required", map[string]any{"name": k})
		}
	}
	return x.Tool.Run(x), nil
}

// canonical is the arguments as JSON with sorted keys: the same call gives the same text (approvals, log).
func canonical(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// compact drops what says nothing (null, "") from objects, so that answers stay short; it turns rows into maps.
func compact(v any) any {
	switch x := v.(type) {
	case *db.Row:
		if x == nil {
			return nil
		}
		return compact(x.Map())
	case []*db.Row:
		out := make([]any, 0, len(x))
		for _, r := range x {
			out = append(out, compact(r))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if val == nil || val == "" {
				continue
			}
			out[k] = compact(val)
		}
		return out
	case util.Obj:
		return compact(map[string]any(x))
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			out = append(out, compact(e))
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			out = append(out, compact(e))
		}
		return out
	}
	return v
}

// ---------- arguments ----------

// str is a string argument, trimmed and cut to max (UTF-16 units, as everywhere).
func (x *Call) str(k string, max int) string { return x.Args.Str(k, max) }

// num is a number argument (NaN when missing or not a number).
func (x *Call) num(k string) float64 { return x.Args.Num(k) }

// limit is the limit argument: def when missing, at most max.
func (x *Call) limit(def, max int) int {
	n := x.Args.Num("limit")
	if n != n || n <= 0 {
		return def
	}
	return min(int(n), max)
}

// boolArg is a boolean argument (false when missing).
func (x *Call) boolArg(k string) bool { return util.Truthy(x.Args.Get(k)) }

// need fails unless the caller can read (or write) the area: for tools that serve more than one.
func (x *Call) need(area, level string) {
	perms.AssertCan(x.U.Perms, area, level)
}

// can: the caller can read the area.
func (x *Call) can(area string) bool { return perms.Allows(x.U.Perms, area) }

// uid binds $uid for the visibility SQL.
func (x *Call) uid() db.P { return db.P{"uid": x.U.ID} }

// ---------- schema helpers ----------

func sProp(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func iProp(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
func bProp(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
func eProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": desc}
}
func limitProp(def, max int) map[string]any {
	return iProp(fmt.Sprintf("How many at most (default %d, at most %d).", def, max))
}

// joinLines builds a description from lines.
func joinLines(lines ...string) string { return strings.Join(lines, "\n") }
