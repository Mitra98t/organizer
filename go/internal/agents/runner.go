package agents

import (
	"time"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/util"
)

// The runner of the desktop app (or the headless `organizer runner`), on its owner's computer, with the owner's
// session: it looks for runs due of the owner's agents (scheduled tasks, Run now, tasks marked auto), claims one so
// that two computers never run the same, starts the agent's command there, sends its steps (what the app shows
// turning around the agent) and ends the run. The agent itself works through its own token (MCP); the runner only
// starts it.

func init() {
	// Runs due now (?tz=Europe/Rome: the computer's time zone, for the daily schedules; the server's otherwise).
	api.Route("GET", "/api/agents/runner/work", func(c *api.Ctx) any {
		fromApp(c)
		return DueWork(c.WS, c.User.ID, time.Now().In(location(c.Query["tz"])))
	}, api.Quiet)

	// Claims a run of a task ({task_id, runner: the computer's name}): {run_id, task_id, agent_id, reason}; 409 when
	// it is already running (another computer took it).
	api.Route("POST", "/api/agents/runner/claim", func(c *api.Ctx) any {
		fromApp(c)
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
		fromApp(c)
		b := c.Body()
		RunStep(c.WS, c.User, b.Get("run_id"), b.Str("kind", 10), b.Str("text", 400))
		return nil
	})

	// The end of a run ({run_id, status: ok|error|skipped, summary}).
	api.Route("POST", "/api/agents/runner/end", func(c *api.Ctx) any {
		fromApp(c)
		b := c.Body()
		var summary string
		if b.Truthy("summary") {
			summary = cleanText(b.Get("summary"), TEXT_MAX)
		}
		EndRun(c.WS, c.User, b.Get("run_id"), b.Str("status", 10), summary)
		return nil
	})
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
