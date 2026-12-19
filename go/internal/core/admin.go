package core

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/auth"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/util"
)

// ---------- administration of the active workspace ----------

func activeWs(c *api.Ctx) *db.Row {
	ws := accounts.WorkspaceByID(c.WS.ID)
	if ws == nil {
		util.Fail(404, "Workspace not found")
	}
	return ws
}

func init() {
	api.Route("GET", "/api/admin/invites", func(c *api.Ctx) any {
		return accounts.Acc.All("SELECT code, created_at, expires_at FROM invites WHERE workspace_id = ? AND used_at IS NULL AND expires_at > ? ORDER BY created_at DESC",
			c.WS.ID, util.Now())
	}, api.AuthAdmin)

	api.Route("POST", "/api/admin/invites", func(c *api.Ctx) any {
		code := auth.RandomCode(10)
		expires := util.ISO(time.Now().Add(7 * 24 * time.Hour))
		accounts.Acc.Exec("INSERT INTO invites (code, workspace_id, created_by, created_at, expires_at) VALUES (?, ?, ?, ?, ?)",
			code, c.WS.ID, c.User.ID, util.Now(), expires)
		return map[string]any{"code": code, "expires_at": expires}
	}, api.AuthAdmin)

	api.Route("DELETE", "/api/admin/invites/:code", func(c *api.Ctx) any {
		accounts.Acc.Exec("DELETE FROM invites WHERE code = ? AND workspace_id = ? AND used_at IS NULL", c.Params["code"], c.WS.ID)
		return nil
	}, api.AuthAdmin)

	api.Route("PATCH", "/api/admin/users/:id", func(c *api.Ctx) any {
		b := c.Body()
		ws := activeWs(c)
		wsID := ws.Int("id")
		target := util.Num(c.Params["id"])
		if accounts.RoleIn(wsID, target) == "" {
			util.Fail(404, "Not a member of this workspace")
		}
		targetID := int64(target)
		isAgent := accounts.GetAccount(targetID).Str("kind") == "agent"
		if isAgent && b.Truthy("is_admin") {
			util.Fail(400, "An agent cannot be admin")
		}
		if isAgent && b.Truthy("reset_password") {
			util.Fail(400, "Agents have no password: give them a new token")
		}
		if b.Has("is_admin") {
			if targetID == c.User.ID && !b.Truthy("is_admin") && accounts.AdminCount(wsID) == 1 {
				util.Fail(400, "You are the only admin: make someone else admin first")
			}
			role := "member"
			if b.Truthy("is_admin") {
				role = "admin"
			}
			accounts.Acc.Exec("UPDATE memberships SET role = ? WHERE workspace_id = ? AND user_id = ?", role, wsID, targetID)
			accounts.SyncMirror(ws, targetID)
		}
		// Permissions per area (see perms); null = full access. Admins always have everything.
		if b.Has("perms") {
			if accounts.RoleIn(wsID, targetID) == "admin" {
				util.Fail(400, "Admins always have access to everything: remove the admin role first")
			}
			p := b.Get("perms")
			switch p.(type) {
			case nil, map[string]any, []any:
			default:
				util.Fail(400, "Invalid permissions")
			}
			// An agent never manages the agents (not even its own).
			if m, ok := p.(map[string]any); ok && isAgent {
				cp := map[string]any{}
				for k, v := range m {
					cp[k] = v
				}
				cp["agenti"] = "none"
				p = cp
			} else if _, ok := p.([]any); ok && isAgent {
				p = map[string]any{"agenti": "none"}
			}
			accounts.SetPerms(wsID, targetID, p)
			return map[string]any{"perms": accounts.PermsIn(wsID, targetID)}
		}
		if b.Truthy("reset_password") {
			// The password applies to all the person's workspaces: only someone who is admin in each of them can
			// reset it.
			for _, w := range accounts.WorkspacesOf(targetID) {
				if accounts.RoleIn(w.Get("id"), c.User.ID) != "admin" {
					util.Fail(403, "This person is also in workspaces where you are not admin: only they can change their password (or the make reset-password command)")
				}
			}
			password := auth.RandomCode(12)
			accounts.Acc.Exec("UPDATE users SET pass = ? WHERE id = ?", auth.HashPassword(password), targetID)
			accounts.Acc.Exec("DELETE FROM sessions WHERE user_id = ?", targetID)
			accounts.RevokeAPITokens(targetID, nil)
			events.DropUser(targetID, 0)
			return map[string]any{"password": password}
		}
		return nil
	}, api.AuthAdmin)

	// Removes the person from the workspace (their account and other workspaces stay); an agent is deleted with it.
	api.Route("DELETE", "/api/admin/users/:id", func(c *api.Ctx) any {
		ws := activeWs(c)
		target := util.Num(c.Params["id"])
		if target == float64(c.User.ID) {
			util.Fail(400, `To leave, use "Leave the workspace"`)
		}
		if accounts.RoleIn(ws.Get("id"), target) == "" {
			util.Fail(404, "Not a member of this workspace")
		}
		accounts.RemoveMember(ws, int64(target))
		events.DropUser(int64(target), ws.Int("id"))
		return nil
	}, api.AuthAdmin)

	// A copy of the workspace's database (VACUUM INTO: consistent while the app keeps running).
	api.Route("GET", "/api/admin/backup", func(c *api.Ctx) any {
		file := filepath.Join(config.DataDir, fmt.Sprintf("backup-%d.db", util.NowMs()))
		c.WS.Exec("VACUUM INTO '" + strings.ReplaceAll(file, "'", "''") + "'")
		defer os.Remove(file)
		stamp := strings.NewReplacer(":", "-", "T", "-").Replace(util.Now()[:16])
		f, err := os.Open(file)
		if err != nil {
			panic(err)
		}
		defer f.Close()
		st, _ := f.Stat()
		h := c.W.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
		h.Set("Content-Disposition", `attachment; filename="organizer-`+stamp+`.db"`)
		c.W.WriteHeader(200)
		io.Copy(c.W, f)
		return nil
	}, api.AuthAdmin)
}
