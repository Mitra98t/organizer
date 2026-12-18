// Package core: the account and session routes of server/api.js (setup, login, register, invites, logout, me,
// events), the administration of the active workspace (invites, members, backup) and the core of GET /api/sync.
package core

import (
	"net/http"
	"strings"
	"sync"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/auth"
	"organizer/internal/db"
	"organizer/internal/devices"
	"organizer/internal/events"
	"organizer/internal/util"
)

// ---------- authentication ----------
// At most 10 wrong attempts per address and account every 15 minutes; then the block (written in the access log).

type attempt struct {
	n int
	t int64
}

var (
	attemptsMu sync.Mutex
	attempts   = map[string]*attempt{}
)

// Throttle stops the request (429) when key has had 10 failures in the last 15 minutes; onBlocked runs first.
func Throttle(key string, onBlocked func()) {
	attemptsMu.Lock()
	a := attempts[key]
	blocked := a != nil && a.n >= 10 && util.NowMs()-a.t < 15*60e3
	attemptsMu.Unlock()
	if blocked {
		if onBlocked != nil {
			onBlocked()
		}
		util.Fail(429, "Too many attempts, try again in a few minutes")
	}
}

// ClearFailures forgets key's failures.
func ClearFailures(key string) {
	attemptsMu.Lock()
	delete(attempts, key)
	attemptsMu.Unlock()
}

// NoteFailure counts a failure: true when this one is the one that blocks.
func NoteFailure(key string) bool {
	attemptsMu.Lock()
	defer attemptsMu.Unlock()
	a := attempts[key]
	if a == nil || util.NowMs()-a.t > 15*60e3 {
		a = &attempt{t: util.NowMs()}
	}
	a.n++
	attempts[key] = a
	return a.n == 10
}

// jsString is String(o[k]), undefined included.
func jsString(o util.Obj, k string) string {
	if !o.Has(k) {
		return "undefined"
	}
	return util.JSString(o.Get(k))
}

// CheckLogin is a password login (app or CLI): limits, access log, alert when an account gets blocked. Returns the
// account (id, pass, kind).
func CheckLogin(r *http.Request, b util.Obj) *db.Row {
	key := util.ClientIP(r) + "|" + strings.ToLower(jsString(b, "username"))
	Throttle(key, func() { access.LogOnce(r, "login_blocked", key, access.Who{Username: b.Get("username")}) })
	u := accounts.Acc.Get("SELECT id, pass, kind FROM users WHERE username = ? AND kind NOT IN ('bot', 'agent')", b.Str("username", 32))
	// Agents (bots) have no password: they use only their tokens.
	pw := ""
	if b.Truthy("password") {
		pw = util.JSString(b.Get("password"))
	}
	if u == nil || accounts.IsAgentKind(u.Str("kind")) || !auth.VerifyPassword(pw, u.Str("pass")) {
		access.Log(r, "login_failed", access.Who{UserID: u.Int("id"), Username: b.Get("username")})
		if NoteFailure(key) {
			access.AlertBlocked(r, b.Get("username"))
		}
		util.Fail(401, "Wrong credentials")
	}
	ClearFailures(key)
	return u
}

// login opens a new session: the active workspace is the last one used (or the one given, e.g. after an invite;
// -1 = the default). deviceID: the device the session is bound to (0 = none, see devices).
func login(c *api.Ctx, userID, wsID, deviceID int64) any {
	if wsID < 0 {
		wsID = accounts.DefaultWorkspace(userID)
	}
	c.W.Header().Add("Set-Cookie", auth.SessionCookie(c.R, accounts.CreateSessionOn(userID, wsID, deviceID)))
	if wsID != 0 {
		accounts.Acc.Exec("UPDATE users SET last_workspace_id = ? WHERE id = ?", wsID, userID)
	}
	return map[string]any{"user": accounts.GetAccount(userID)}
}

type newAcc struct{ username, name, pass string }

func newAccount(b util.Obj) newAcc {
	username := b.Str("username", 32)
	if !auth.ValidUsername(username) {
		util.Fail(400, `Username: 2-32 characters among letters, digits, . _ - (not "all" nor "tutti")`)
	}
	if !auth.ValidPassword(b.Get("password")) {
		util.Fail(400, "The password needs at least 8 characters")
	}
	if accounts.Acc.Get("SELECT 1 FROM users WHERE username = ?", username) != nil {
		util.Fail(409, "Username already taken")
	}
	name := b.Str("name", 60)
	if name == "" {
		name = username
	}
	return newAcc{username, name, auth.HashPassword(b.Get("password").(string))}
}

func insertAccount(q db.Q, u newAcc) int64 {
	return q.Exec("INSERT INTO users (username, name, pass, created_at) VALUES (?, ?, ?, ?)", u.username, u.name, u.pass, util.Now()).LastInsertID
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// WsInfo is the workspace as /api/me and /api/sync show it: id, name, role.
func WsInfo(wsID, userID int64) map[string]any {
	return map[string]any{"id": wsID, "name": accounts.WorkspaceByID(wsID).Get("name"), "role": orNull(accounts.RoleIn(wsID, userID))}
}

func validInvite(code any) *db.Row {
	s := ""
	if util.Truthy(code) {
		s = util.JSString(code)
	}
	return accounts.Acc.Get(`SELECT i.*, w.name AS workspace_name FROM invites i JOIN workspaces w ON w.id = i.workspace_id
  WHERE i.code = ? AND i.used_at IS NULL AND i.expires_at > ? AND w.deleted_at IS NULL`, strings.ToUpper(util.Trim(s)), util.Now())
}

// acceptInvite uses the invite: the account joins the workspace as a member (if it was not in it already).
func acceptInvite(inv *db.Row, userID int64) *db.Row {
	ws := accounts.WorkspaceByID(inv.Get("workspace_id"))
	wsID := ws.Int("id")
	accounts.Atx(func(q db.Q) {
		if accounts.RoleIn(wsID, userID, q) == "" {
			q.Exec("INSERT INTO memberships (workspace_id, user_id, role, created_at) VALUES (?, ?, 'member', ?)", wsID, userID, util.Now())
		}
		q.Exec("UPDATE invites SET used_by = ?, used_at = ? WHERE code = ?", userID, util.Now(), inv.Get("code"))
	})
	accounts.SyncMirror(ws, userID)
	return ws
}

func boundOf(u *api.User) any {
	if u == nil || u.Bound == 0 {
		return nil
	}
	return u.Bound
}

// MyWorkspaces: the user's workspaces; a token bound to a workspace does not even see the names of the others.
func MyWorkspaces(u *api.User) []*db.Row {
	out := []*db.Row{}
	for _, w := range accounts.WorkspacesOf(u.ID) {
		if u.Bound == 0 || w.Int("id") == u.Bound {
			out = append(out, w)
		}
	}
	return out
}

func init() {
	api.Route("GET", "/api/me", func(c *api.Ctx) any {
		u := c.User
		var user, workspace any
		workspaces := []*db.Row{}
		if u != nil {
			user = accounts.GetAccount(u.ID)
			workspaces = MyWorkspaces(u)
			if u.WorkspaceID != 0 {
				workspace = WsInfo(u.WorkspaceID, u.ID)
			}
		}
		return map[string]any{
			"user":       user,
			"setup":      accounts.UserCount() == 0,
			"workspaces": workspaces,
			"workspace":  workspace,
			"bound":      boundOf(u), // the token works only in this workspace
		}
	}, api.AuthNone)

	api.Route("POST", "/api/setup", func(c *api.Ctx) any {
		b := c.Body()
		if accounts.UserCount() > 0 {
			util.Fail(403, "Setup already done")
		}
		u := newAccount(b)
		var id int64
		accounts.Atx(func(q db.Q) {
			if accounts.UserCount(q) > 0 {
				util.Fail(403, "Setup already done")
			}
			id = insertAccount(q, u)
		})
		name := b.Str("workspace", 80)
		if name == "" {
			name = c.Tr("Main")
		}
		ws := accounts.CreateWorkspace(name, id)
		access.Log(c.R, "setup", access.Who{UserID: id, Username: u.username})
		// The device that creates the first account is approved for it.
		return login(c, id, ws.Int("id"), devices.AtSetup(c, id))
	}, api.AuthNone)

	api.Route("POST", "/api/login", func(c *api.Ctx) any {
		b := c.Body()
		u := CheckLogin(c.R, b)
		// With approved devices: only on a device approved for this account (a password alone is not enough).
		dev := devices.ForLogin(c, u.Int("id"))
		// Logging in with an invite code: whoever already has an account also joins the new workspace.
		var inv *db.Row
		if b.Truthy("code") {
			inv = validInvite(b.Get("code"))
			if inv == nil {
				util.Fail(400, "Invalid or expired invite")
			}
		}
		access.Log(c.R, "login", access.Who{UserID: u.Int("id"), Username: b.Get("username")})
		wsID := int64(-1)
		if inv != nil {
			wsID = acceptInvite(inv, u.Int("id")).Int("id")
		}
		return login(c, u.Int("id"), wsID, dev)
	}, api.AuthNone)

	api.Route("GET", "/api/invites/:code", func(c *api.Ctx) any {
		inv := validInvite(c.Params["code"])
		if inv == nil {
			util.Fail(404, "Invalid or expired invite")
		}
		return map[string]any{"workspace": inv.Get("workspace_name")}
	}, api.AuthNone)

	api.Route("POST", "/api/register", func(c *api.Ctx) any {
		b := c.Body()
		key := util.ClientIP(c.R) + "|invite"
		Throttle(key, func() { access.LogOnce(c.R, "login_blocked", key, access.Who{Username: b.Get("username")}) })
		if validInvite(b.Get("code")) == nil {
			access.Log(c.R, "register_failed", access.Who{Username: b.Get("username")})
			NoteFailure(key)
			util.Fail(400, "Invalid or expired invite")
		}
		devices.CheckRegister(c)
		u := newAccount(b)
		var id int64
		accounts.Atx(func(q db.Q) { id = insertAccount(q, u) })
		inv := validInvite(b.Get("code"))
		if inv == nil {
			util.Fail(400, "Invalid or expired invite")
		}
		access.Log(c.R, "register", access.Who{UserID: id, Username: u.username})
		ws := acceptInvite(inv, id).Int("id")
		// The invite is the trust: the device that registers with it is approved for the new account.
		return login(c, id, ws, devices.AtRegister(c, id, inv.Int("created_by")))
	}, api.AuthNone)

	// Invite opened by someone who is already in the app.
	api.Route("POST", "/api/invites/:code/accept", func(c *api.Ctx) any {
		inv := validInvite(c.Params["code"])
		if inv == nil {
			util.Fail(400, "Invalid or expired invite")
		}
		ws := acceptInvite(inv, c.User.ID)
		accounts.SetSessionWorkspace(c.Token, c.User.ID, ws.Int("id"))
		return map[string]any{"workspace": map[string]any{"id": ws.Get("id"), "name": ws.Get("name")}}
	}, api.NoWS)

	api.Route("POST", "/api/logout", func(c *api.Ctx) any {
		if c.User != nil {
			access.Log(c.R, "logout", access.Who{UserID: c.User.ID, Username: c.User.Username})
		}
		accounts.DestroySession(c.Token)
		c.W.Header().Add("Set-Cookie", auth.SessionCookie(c.R, ""))
		return map[string]any{"ok": true}
	}, api.AuthNone)

	api.Route("PATCH", "/api/me", func(c *api.Ctx) any {
		b := c.Body()
		u := c.User
		if b.Has("name") {
			name := b.Str("name", 60)
			if name == "" {
				name = u.Username
			}
			accounts.Acc.Exec("UPDATE users SET name = ? WHERE id = ?", name, u.ID)
			for _, w := range accounts.WorkspacesOf(u.ID) {
				accounts.SyncMirror(accounts.WorkspaceByID(w.Get("id")), u.ID)
			}
		}
		if list := b.Array("mailIgnore"); list != nil {
			seen := map[string]bool{}
			out := []string{}
			for _, x := range list {
				s := strings.ToLower(util.Trim(util.Str(x, 200)))
				if s != "" && !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
			if len(out) > 1000 {
				out = out[:1000]
			}
			accounts.Acc.Exec("UPDATE users SET mail_ignore = ? WHERE id = ?", util.JSON(out), u.ID)
		}
		if b.Has("password") {
			row := accounts.Acc.Get("SELECT pass FROM users WHERE id = ?", u.ID)
			current := ""
			if b.Truthy("current") {
				current = util.JSString(b.Get("current"))
			}
			if !auth.VerifyPassword(current, row.Str("pass")) {
				access.Log(c.R, "password_failed", access.Who{UserID: u.ID, Username: u.Username})
				util.Fail(400, "Wrong current password")
			}
			if !auth.ValidPassword(b.Get("password")) {
				util.Fail(400, "The password needs at least 8 characters")
			}
			accounts.Acc.Exec("UPDATE users SET pass = ? WHERE id = ?", auth.HashPassword(b.Get("password").(string)), u.ID)
			access.Log(c.R, "password_changed", access.Who{UserID: u.ID, Username: u.Username})
		}
		return map[string]any{"user": accounts.GetAccount(u.ID)}
	}, api.NoWS)

	api.Route("GET", "/api/events", func(c *api.Ctx) any {
		events.OpenStream(c.W, c.R, c.User.ID, c.User.WorkspaceID)
		return nil
	})
}
