package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/util"
)

// The runner of the desktop app, on its owner's computer: it looks for runs due of the owner's agents (scheduled
// tasks, Run now, tasks marked auto), claims one so that two computers never run the same, starts the agent's
// command there, sends its steps (what the app shows turning around the agent) and ends the run. The agent itself
// works through its own token (MCP); the runner only starts it.
//
// The runner works in the app's Rust side, not in its page: it authenticates with a token of the owner's (made by
// the page with its session and kept in the system's keychain, like the connected folders' one), so these routes
// take the session or a person's own token. Never an agent's: an agent does not start itself.

// fromRunner: the owner, with the app's session or a token of their own.
func fromRunner(c *api.Ctx) {
	if c.User.Agent {
		util.Fail(403, "Agents are started by their owner's app")
	}
}

func init() {
	// Runs due now (?tz=Europe/Rome: the computer's time zone, for the daily schedules; the server's otherwise;
	// ?runner=lab-pc: the computer's name). That the owner's runner looks is what says their app runs again: the
	// scheduled times that went by meanwhile are recorded as skipped first (they are not made up).
	api.Route("GET", "/api/agents/runner/work", func(c *api.Ctx) any {
		fromRunner(c)
		now := time.Now().In(location(c.Query["tz"]))
		var skipped int
		c.WS.Tx(func() { skipped = SkipMissed(c.WS, c.User.ID, now, c.Query["runner"]) })
		if skipped > 0 {
			events.Bump(events.Omit, c.WS.ID) // the board shows the skipped runs
		}
		return DueWork(c.WS, c.User.ID, now)
	}, api.Quiet)

	// Claims a run of a task ({task_id, runner: the computer's name, tz}): {run_id, task_id, agent_id, reason}; 409
	// when it is already running (another computer took it).
	api.Route("POST", "/api/agents/runner/claim", func(c *api.Ctx) any {
		fromRunner(c)
		b := c.Body()
		var out *db.Row
		c.WS.Tx(func() {
			t := TaskFor(c.WS, c.User, b.Get("task_id"))
			reason := DueReason(t, time.Now().In(location(b.Str("tz", 60))))
			if reason == "" {
				reason = "manual"
			}
			id := StartRun(c.WS, c.User, t.Get("id"), b.Str("runner", 80), reason)
			out = db.NewRow("run_id", id, "task_id", t.Get("id"), "agent_id", t.Get("agent_id"), "reason", reason)
		})
		return out
	})

	// A step of a run in progress ({run_id, kind: run|say|error|ask, text}).
	api.Route("POST", "/api/agents/runner/steps", func(c *api.Ctx) any {
		fromRunner(c)
		b := c.Body()
		RunStep(c.WS, c.User, b.Get("run_id"), b.Str("kind", 10), b.Str("text", 400))
		return nil
	})

	// The end of a run ({run_id, status: ok|error|skipped, summary}).
	api.Route("POST", "/api/agents/runner/end", func(c *api.Ctx) any {
		fromRunner(c)
		b := c.Body()
		var summary string
		if b.Truthy("summary") {
			summary = cleanText(b.Get("summary"), TEXT_MAX)
		}
		EndRun(c.WS, c.User, b.Get("run_id"), b.Str("status", 10), summary)
		return nil
	})

	// The settings of the caller's agents of this workspace that 0.34 kept for the computer that ran them as bots
	// (folders, programs, engine, model…), from the file the migration wrote (accounts.RunnerImport): the desktop
	// app's runner imports them. Only the caller's own agents, still theirs and still here; {agents: []} when there
	// is nothing.
	api.Route("GET", "/api/agents/runner/import", func(c *api.Ctx) any {
		fromRunner(c)
		return map[string]any{"agents": RunnerImportOf(c.WS.ID, c.User.ID)}
	}, api.Quiet)
}

// RunnerImportOf is the part of DATA_DIR/agents-runner-import.json about the owner's agents in the workspace (agents
// deleted or given to someone else since are left out).
func RunnerImportOf(wsID, ownerID int64) []map[string]any {
	out := []map[string]any{}
	data, err := os.ReadFile(filepath.Join(config.DataDir, accounts.RunnerImport))
	if err != nil {
		return out
	}
	var file struct {
		Agents []map[string]any `json:"agents"`
	}
	if json.Unmarshal(data, &file) != nil {
		return out
	}
	mine := map[int64]bool{}
	for _, a := range OfOwner(wsID, ownerID) {
		mine[a.ID] = true
	}
	for _, a := range file.Agents {
		if mine[int64(util.JSNumber(a["id"]))] && int64(util.JSNumber(a["workspace_id"])) == wsID {
			out = append(out, a)
		}
	}
	return out
}

// location is a time zone by its IANA name (the server's own when empty or unknown).
func location(name string) *time.Location {
	if name == "" {
		return time.Local
	}
	if l, err := time.LoadLocation(util.Str(name, 60)); err == nil {
		return l
	}
	return time.Local
}
