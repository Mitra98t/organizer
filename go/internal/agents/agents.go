// Package agents: personal agents (docs/design/AGENTS.md). An agent is an account of kind 'agent' in one workspace,
// with exactly one owner (a person); it has no password, only tokens bound to its workspace, and it works through
// the API (and the MCP server, which calls the functions of this package). Organizer does not run agents: it is
// where they meet the work.
//
// Everything an agent may do is decided here, in one place:
//   - its policy (package agents/policy, users.policy): areas, scope, projects, tools, what waits for its owner's
//     approval, requests per hour;
//   - its owner's permissions and the workspace's ceiling (workspaces.agent_rules, set by its admins): an agent never
//     does more than its owner could nor more than the ceiling allows (Perms);
//   - who it talks to (links.go): its owner and its owner's other agents always, anybody else only through a link
//     the other side consented to;
//   - the router's guard (guard.go) applies all this to every request made with an agent's token, so that the
//     handlers of the other modules need not know about agents; the visibility SQL (package vis) reads the scope
//     kept in agent_scope.
//
// The app manages agents with the session only (routes.go): an agent never manages accounts, tokens, agents, links or
// workspace settings, never becomes admin and never sends mail.
package agents

import (
	"organizer/internal/accounts"
	"organizer/internal/agents/policy"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/perms"
	"organizer/internal/util"
)

// Agent is an agent as this package works with it.
type Agent struct {
	ID          int64
	OwnerID     int64
	WorkspaceID int64
	Username    string
	Name        string
	Description string
	Vendor      string
	Paused      bool
	CreatedAt   string
	Policy      policy.Policy
}

const agentCols = "id, username, name, owner_id, workspace_id, description, vendor, policy, paused, created_at"

func agentOf(r *db.Row) *Agent {
	if r == nil {
		return nil
	}
	return &Agent{
		ID: r.Int("id"), OwnerID: r.Int("owner_id"), WorkspaceID: r.Int("workspace_id"), Username: r.Str("username"), Name: r.Str("name"),
		Description: r.Str("description"), Vendor: r.Str("vendor"), Paused: r.Truthy("paused"), CreatedAt: r.Str("created_at"),
		Policy: policy.Parse(r.Str("policy")),
	}
}

// Load is the agent with this id (nil when it is not an agent).
func Load(id any) *Agent {
	return agentOf(accounts.Acc.Get("SELECT "+agentCols+" FROM users WHERE id = ? AND kind = 'agent'", util.JSNumber(id)))
}

// InWorkspace is the agent with this id in the workspace (nil otherwise).
func InWorkspace(wsID int64, id any) *Agent {
	a := Load(id)
	if a == nil || a.WorkspaceID != wsID {
		return nil
	}
	return a
}

// OfOwner are the person's agents in the workspace, by name.
func OfOwner(wsID, ownerID int64) []*Agent {
	var out []*Agent
	for _, r := range accounts.Acc.All("SELECT "+agentCols+" FROM users WHERE kind = 'agent' AND workspace_id = ? AND owner_id = ? ORDER BY name COLLATE NOCASE, id", wsID, ownerID) {
		out = append(out, agentOf(r))
	}
	return out
}

// OfWorkspace are every agent of the workspace, by name.
func OfWorkspace(wsID int64) []*Agent {
	var out []*Agent
	for _, r := range accounts.Acc.All("SELECT "+agentCols+" FROM users WHERE kind = 'agent' AND workspace_id = ? ORDER BY name COLLATE NOCASE, id", wsID) {
		out = append(out, agentOf(r))
	}
	return out
}

// RulesOf is the workspace's ceiling for agents.
func RulesOf(wsID int64) policy.Rules {
	return policy.ParseRules(accounts.Acc.Get("SELECT agent_rules FROM workspaces WHERE id = ?", wsID).Str("agent_rules"))
}

// SetRules stores the workspace's ceiling.
func SetRules(wsID int64, r policy.Rules) {
	accounts.Acc.Exec("UPDATE workspaces SET agent_rules = ? WHERE id = ?", r.JSON(), wsID)
}

// OwnerIn: its owner is still a member of its workspace (otherwise the agent can do nothing).
func (a *Agent) OwnerIn() bool { return accounts.RoleIn(a.WorkspaceID, a.OwnerID) != "" }

// Perms are what the agent may do per area: its policy ∧ its owner's permissions ∧ the workspace's ceiling ∧ its
// own membership's (policy.Effective). Never a capability (channels, agents, bots).
func (a *Agent) Perms() perms.Perms {
	return policy.Effective(a.Policy, accounts.PermsIn(a.WorkspaceID, a.OwnerID), a.OwnerIn(), RulesOf(a.WorkspaceID),
		accounts.PermsIn(a.WorkspaceID, a.ID))
}

// Allowed: the agent may do action (read, write, delete, share, send) in area (a perms area; "" = no area, e.g. its
// tasks): its policy ∧ its owner ∧ the ceiling. A paused agent does nothing; sending mail is never an agent's.
func Allowed(a *Agent, area, action string) bool {
	if a == nil || a.Paused {
		return false
	}
	if action == "send" {
		return false
	}
	if area == "" {
		return a.OwnerIn()
	}
	return perms.Allows(a.Perms(), area, policy.LevelOf(action))
}

// ToolAllowed: Allowed, and the tool is among the policy's (nil = all). For the MCP server's tools/list and calls.
func ToolAllowed(a *Agent, tool, area, action string) bool {
	return Allowed(a, area, action) && a.Policy.ToolAllowed(tool)
}

// Check stops the request (403) when Allowed says no.
func Check(a *Agent, area, action string) {
	if a != nil && a.Paused {
		util.Fail(403, "This agent is paused by its owner")
	}
	if !Allowed(a, area, action) {
		if action == "send" {
			util.Fail(403, "An agent does not send mail: it writes the draft and shares it with whoever sends it")
		}
		util.Fail(403, "This agent may not do this")
	}
}

// OfUser is the agent making a request (nil for a person).
func OfUser(u *api.User) *Agent {
	if u == nil || !u.Agent {
		return nil
	}
	return Load(u.ID)
}

// SyncScope copies the agent's scope and projects to its workspace's database (agent_scope, agent_projects), where
// the visibility SQL (package vis) reads them. Call it whenever its policy or owner change.
func SyncScope(w *db.WS, a *Agent) {
	limited := 0
	if a.Policy.Projects != nil {
		limited = 1
	}
	w.Exec(`INSERT INTO agent_scope (agent_id, owner_id, scope, limited) VALUES (?, ?, ?, ?)
    ON CONFLICT (agent_id) DO UPDATE SET owner_id = excluded.owner_id, scope = excluded.scope, limited = excluded.limited`,
		a.ID, a.OwnerID, a.Policy.Scope, limited)
	w.Exec("DELETE FROM agent_projects WHERE agent_id = ?", a.ID)
	for _, p := range a.Policy.Projects {
		w.Exec("INSERT OR IGNORE INTO agent_projects (agent_id, project_id) SELECT ?, id FROM projects WHERE id = ?", a.ID, p)
	}
}

// View is the agent as its owner sees it (Settings → Agents, /api/sync agents): with its policy and what it may do
// in the end. Brief (others' agents): the same keys, policy and perms null.
func (a *Agent) View(full bool) *db.Row {
	var pol, pm any
	if full {
		pol, pm = a.Policy, a.Perms()
	}
	return db.NewRow("id", a.ID, "username", a.Username, "name", a.Name, "owner_id", a.OwnerID, "description", a.Description,
		"vendor", a.Vendor, "paused", a.Paused, "policy", pol, "perms", pm, "created_at", a.CreatedAt)
}

// Siblings are the other agents of the same owner (whom it delegates to), with their descriptions.
func Siblings(a *Agent) []*Agent {
	var out []*Agent
	for _, s := range OfOwner(a.WorkspaceID, a.OwnerID) {
		if s.ID != a.ID {
			out = append(out, s)
		}
	}
	return out
}
