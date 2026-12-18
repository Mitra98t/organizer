// Package workspaces: each workspace has its own data and members (port of server/workspaces.js). Anyone can create
// one (and becomes its admin); the others are joined with an invite.
package workspaces

import (
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/core"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/util"
)

func getWs(id string, user *api.User, admin bool) *db.Row {
	ws := accounts.WorkspaceByID(id)
	if ws == nil {
		util.Fail(404, "Workspace not found")
	}
	role := accounts.RoleIn(ws.Get("id"), user.ID)
	if role == "" {
		util.Fail(404, "Workspace not found")
	}
	if admin && role != "admin" {
		util.Fail(403, "Only workspace admins can do that")
	}
	return ws
}

func init() {
	api.Route("GET", "/api/workspaces", func(c *api.Ctx) any { return core.MyWorkspaces(c.User) }, api.NoWS, api.Bound)

	api.Route("POST", "/api/workspaces", func(c *api.Ctx) any {
		b := c.Body()
		name := b.Str("name", 80)
		if name == "" {
			util.Fail(400, "Give the workspace a name")
		}
		ws := accounts.CreateWorkspace(name, c.User.ID)
		accounts.SetSessionWorkspace(c.Token, c.User.ID, ws.Int("id"))
		return map[string]any{"id": ws.Get("id")}
	}, api.NoWS)

	api.Route("POST", "/api/workspaces/:id/switch", func(c *api.Ctx) any {
		ws := getWs(c.Params["id"], c.User, false)
		accounts.SetSessionWorkspace(c.Token, c.User.ID, ws.Int("id"))
		return map[string]any{"id": ws.Get("id")}
	}, api.NoWS)

	api.Route("PATCH", "/api/workspaces/:id", func(c *api.Ctx) any {
		b := c.Body()
		ws := getWs(c.Params["id"], c.User, true)
		name := b.Str("name", 80)
		if name == "" {
			util.Fail(400, "The name cannot be empty")
		}
		accounts.Acc.Exec("UPDATE workspaces SET name = ? WHERE id = ?", name, ws.Get("id"))
		return nil
	}, api.NoWS)

	api.Route("POST", "/api/workspaces/:id/leave", func(c *api.Ctx) any {
		accounts.RemoveMember(getWs(c.Params["id"], c.User, false), c.User.ID)
		return nil
	}, api.NoWS)

	// Deleting: no more members nor invites; the data file stays on the server (it can be recovered by hand).
	api.Route("DELETE", "/api/workspaces/:id", func(c *api.Ctx) any {
		b := c.Body()
		ws := getWs(c.Params["id"], c.User, true)
		if b.Str("confirm", 80) != ws.Str("name") {
			util.Fail(400, "To delete it, type the workspace's name exactly")
		}
		id := ws.Get("id")
		members := db.Ints(accounts.Acc.All("SELECT user_id FROM memberships WHERE workspace_id = ?", id), "user_id")
		accounts.Atx(func(q db.Q) {
			q.Exec("UPDATE workspaces SET deleted_at = ? WHERE id = ?", util.Now(), id)
			q.Exec("DELETE FROM memberships WHERE workspace_id = ?", id)
			q.Exec("DELETE FROM invites WHERE workspace_id = ?", id)
			q.Exec("UPDATE sessions SET workspace_id = NULL WHERE workspace_id = ?", id)
		})
		for _, m := range members {
			events.DropUser(m, ws.Int("id"))
		}
		return nil
	}, api.NoWS)
}
