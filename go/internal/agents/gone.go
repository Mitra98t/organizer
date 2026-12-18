package agents

import (
	"organizer/internal/api"
	"organizer/internal/util"
)

// The bots' endpoints of 0.34 (server/bots.js) are gone: 410 with where it is now. The agent's computer (heartbeat,
// working, control, its scheduled tasks) is the runner's (/api/agents/runner/…), the rest the agents' API.
var gone = [][3]string{
	{"GET", "/api/admin/bots", "/api/agents"},
	{"POST", "/api/admin/bots", "/api/agents"},
	{"POST", "/api/admin/bots/:id/token", "/api/agents/:id/token"},
	{"PATCH", "/api/admin/bots/:id", "/api/agents/:id"},
	{"DELETE", "/api/admin/bots/:id", "/api/agents/:id"},
	{"POST", "/api/bots/heartbeat", "/api/agents/runner/work"},
	{"POST", "/api/bots/working", "/api/agents/runner/steps"},
	{"POST", "/api/bots/approvals", "/api/agent-approvals"},
	{"GET", "/api/bots/control", "/api/agent-approvals"},
	{"DELETE", "/api/bots/approvals/:id", "/api/agent-approvals/:id"},
	{"POST", "/api/bots/approvals/:id", "/api/agent-approvals/:id"},
	{"POST", "/api/bots/:id/stop", "/api/agents/runner/end"},
	{"PUT", "/api/bots/:id/access/:person", "/api/agents/:id (policy.scope) and /api/agent-links"},
	{"POST", "/api/admin/bots/:id/tasks", "/api/agent-tasks"},
	{"PATCH", "/api/admin/bot-tasks/:id", "/api/agent-tasks/:id"},
	{"DELETE", "/api/admin/bot-tasks/:id", "/api/agent-tasks/:id"},
	{"POST", "/api/admin/bot-tasks/:id/run", "/api/agent-tasks/:id/run"},
	{"GET", "/api/bots/tasks", "/api/agent-tasks"},
	{"POST", "/api/bots/tasks/:id/ran", "/api/agents/runner/end"},
}

func init() {
	for _, g := range gone {
		to := g[2]
		api.Route(g[0], g[1], func(c *api.Ctx) any {
			util.Fail(410, "Bots are now agents: this endpoint is gone, use {path}", map[string]any{"path": to})
			return nil
		}, api.NoWS, api.Bound, api.Quiet)
	}
}
