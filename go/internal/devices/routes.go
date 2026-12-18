package devices

import (
	"time"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/auth"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/notify"
	"organizer/internal/util"
)

// Where the security notifications lead: Settings → Devices.
const settingsURL = "#/impostazioni/dispositivi"

// ---------- who may do what ----------

// canManage: adminID may see, approve and revoke targetID's devices. The instance owner for everyone, a workspace
// admin for the people of their workspaces (and so for themselves).
func canManage(adminID, targetID int64) bool {
	if accounts.IsOwner(adminID) {
		return true
	}
	return accounts.Acc.Get(`SELECT 1 FROM memberships a JOIN memberships m ON m.workspace_id = a.workspace_id
    JOIN workspaces w ON w.id = a.workspace_id AND w.deleted_at IS NULL
    WHERE a.user_id = ? AND a.role = 'admin' AND m.user_id = ?`, adminID, targetID) != nil
}

// managersOf: who can give the OK for uid's devices (the admins of uid's workspaces and the instance owners).
func managersOf(uid int64) []int64 {
	return db.Ints(accounts.Acc.All(`SELECT a.user_id FROM memberships m JOIN memberships a ON a.workspace_id = m.workspace_id AND a.role = 'admin'
    JOIN workspaces w ON w.id = m.workspace_id AND w.deleted_at IS NULL WHERE m.user_id = ?
    UNION SELECT user_id FROM memberships WHERE role = 'admin' AND workspace_id = (SELECT id FROM workspaces ORDER BY id LIMIT 1)`, uid), "user_id")
}

// recentLogin: the session was opened (with the password) in the last 10 minutes.
func recentLogin(token string) bool {
	if token == "" {
		return false
	}
	s := accounts.Acc.Get("SELECT created_at FROM sessions WHERE token_hash = ?", accounts.Sha(token))
	t, ok := util.ParseISO(s.Str("created_at"))
	return ok && time.Since(t) < RecentLogin
}

// confirmed: a recent login, or the password given again (body.password). Without either it answers 403 {error,
// password: "required"} (the app asks for it and sends the request again) and gives false. A wrong password counts
// against keys like a wrong code.
func confirmed(c *api.Ctx, b util.Obj, keys []string) bool {
	if recentLogin(c.Token) {
		return true
	}
	if !b.Truthy("password") {
		util.SendJSON(c.W, c.R, 403, map[string]any{"error": c.Tr("Confirm with your password"), "password": "required"})
		return false
	}
	pass := accounts.Acc.Get("SELECT pass FROM users WHERE id = ?", c.User.ID).Str("pass")
	if !auth.VerifyPassword(util.JSString(b.Get("password")), pass) {
		access.Log(c.R, "password_failed", access.Who{UserID: c.User.ID, Username: c.User.Username})
		for _, k := range keys {
			codeLimit.note(k)
		}
		util.Fail(400, "Wrong password")
	}
	return true
}

// ---------- what the API shows ----------

// rows lists devices (claimed ones: approved or waiting; never the revoked) with the tokens made from each;
// current marks the request's device.
func rows(c *api.Ctx, where string, args ...any) []*db.Row {
	list := accounts.Acc.All(`SELECT d.id, d.user_id, u.username, u.name AS user_name, d.name, d.platform,
      CASE WHEN d.status = 'pending' THEN 'waiting' ELSE d.status END AS status,
      d.created_at, d.approved_at, d.approved_by, a.name AS approved_by_name, d.last_seen, d.last_country
    FROM devices d JOIN users u ON u.id = d.user_id LEFT JOIN users a ON a.id = d.approved_by
    WHERE d.status != 'revoked' AND (`+where+`) ORDER BY d.last_seen DESC, d.id DESC`, args...)
	if len(list) == 0 {
		return list
	}
	byDevice := map[int64][]*db.Row{}
	for _, t := range accounts.Acc.All(`SELECT t.id, t.device_id, t.name, t.hint, t.created_at, t.last_used_at, t.workspace_id FROM api_tokens t
    JOIN devices d ON d.id = t.device_id WHERE d.status != 'revoked' AND (`+where+`) ORDER BY t.created_at DESC`, args...) {
		id := t.Int("device_id")
		t.Delete("device_id")
		byDevice[id] = append(byDevice[id], t)
	}
	var cur int64
	if d := Of(c.R); d != nil {
		cur = d.ID
	}
	for _, d := range list {
		tokens := byDevice[d.Int("id")]
		if tokens == nil {
			tokens = []*db.Row{}
		}
		d.Set("current", d.Int("id") == cur)
		d.Set("tokens", tokens)
	}
	return list
}

// Mine: the person's devices, as GET /api/devices and /api/sync show them.
func Mine(c *api.Ctx) []*db.Row { return rows(c, "d.user_id = ?", c.User.ID) }

// withoutDevice: the people (not bots) who have no approved device, of a workspace (0 = all of the instance): with
// the feature on they cannot sign in until a device of theirs is approved (by an admin, with a code).
func withoutDevice(wsID int64) []*db.Row {
	return accounts.Acc.All(`SELECT u.id, u.username, u.name FROM users u
    WHERE u.kind NOT IN ('bot', 'agent') AND (? = 0 OR u.id IN (SELECT user_id FROM memberships WHERE workspace_id = ?))
      AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.user_id = u.id AND d.status = 'approved')
    ORDER BY u.name COLLATE NOCASE`, wsID, wsID)
}

func settingsInfo() map[string]any {
	return map[string]any{
		"enabled":       Enabled(),         // the instance's setting
		"forcedOff":     config.DevicesOff, // DEVICES=off on the server: off whatever the setting says
		"required":      Required(),        // in force now
		"adminOk":       AdminOK(),
		"withoutDevice": withoutDevice(0),
	}
}

// stateOf: what GET /api/devices/state answers (and hello): the device's state; the pairing code (only while
// pending and not yet claimed, and only to the device itself: it is recomputed from the cookie's secret);
// required: whether this server asks for approved devices now.
func stateOf(d *Device) map[string]any {
	out := map[string]any{"status": d.State(), "required": gated(), "code": nil, "expires": nil, "name": nil, "platform": nil}
	if d == nil {
		return out
	}
	out["name"], out["platform"] = d.Name, d.Platform
	if d.Status == "pending" && d.UserID == 0 && d.row.Str("code_nonce") != "" && d.row.Str("code_expires") > util.Now() {
		out["code"] = Display(codeOf(d.secret, d.row.Str("code_nonce")))
		out["expires"] = d.row.Get("code_expires")
	}
	return out
}

// reload reads the device again (after a change).
func reload(d *Device) *Device {
	if d == nil {
		return nil
	}
	row := accounts.Acc.Get("SELECT * FROM devices WHERE id = ?", d.ID)
	if row == nil {
		return nil
	}
	return fromRow(row, d.secret)
}

// personID: a person's id from the body (an id or a username); 404 when there is no such person.
func personID(v any) int64 {
	var u *db.Row
	if n := util.JSNumber(v); n == n && n > 0 {
		u = accounts.Acc.Get("SELECT id FROM users WHERE id = ? AND kind NOT IN ('bot', 'agent')", n)
	} else {
		u = accounts.Acc.Get("SELECT id FROM users WHERE username = ? AND kind NOT IN ('bot', 'agent')", util.Str(v, 32))
	}
	if u == nil {
		util.Fail(404, "User not found")
	}
	return u.Int("id")
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func countryNote(c *api.Ctx) string {
	if cc := country(c.R); cc != "" {
		return " (" + cc + ")"
	}
	return ""
}

// revoke: the device stops at once: its sessions and tokens are deleted, its open streams closed (the person's
// other devices reconnect by themselves). The row stays, revoked: its cookie is recognised and refused.
func revoke(c *api.Ctx, d *db.Row) {
	id, uid := d.Int("id"), d.Int("user_id")
	accounts.Atx(func(q db.Q) {
		q.Exec("UPDATE devices SET status = 'revoked', code_hash = NULL, code_nonce = NULL, code_expires = NULL WHERE id = ?", id)
		q.Exec("DELETE FROM sessions WHERE device_id = ?", id)
		q.Exec("DELETE FROM api_tokens WHERE device_id = ?", id)
	})
	if uid == 0 {
		return
	}
	events.DropUser(uid, 0)
	access.Log(c.R, "device_revoked", access.Who{UserID: uid, Username: accounts.GetAccount(uid).Get("username")})
	notify.Notify([]int64{uid}, notify.Note{
		Kind:  "security",
		Title: notify.T("Device revoked: {name}", map[string]any{"name": d.Str("name")}),
		Body:  notify.T("Revoked by {actor}. Its sessions and tokens no longer work.", map[string]any{"actor": c.User.Name}),
		URL:   settingsURL,
		Tag:   "device-revoked",
	})
}

// paired: a device was added to uid's account (by: who approved it), noted and told to the person on their devices
// (also when they did it themselves: that is the alarm if it was not them).
func paired(c *api.Ctx, deviceName string, uid int64) {
	access.Log(c.R, "device_paired", access.Who{UserID: uid, Username: accounts.GetAccount(uid).Get("username")})
	notify.Notify([]int64{uid}, notify.Note{
		Kind:  "security",
		Title: notify.T("New device: {name}", map[string]any{"name": deviceName}),
		Body:  notify.T("Approved by {actor}. Not you? Revoke it in Settings → Devices.", map[string]any{"actor": c.User.Name}),
		URL:   settingsURL,
		Tag:   "device-added",
	})
}

func init() {
	// A device introduces itself: a new one gets its secret (cookie) and a pairing code; a pending one a new code
	// (the "new code" button); an approved or waiting one nothing new. Open to everyone (the gate lets it through),
	// so limited per address.
	api.Route("POST", "/api/devices/hello", func(c *api.Ctx) any {
		ip := util.ClientIP(c.R)
		if helloLimit.full("ip|" + ip) {
			access.LogOnce(c.R, "device_refused", "hello|"+ip, access.Who{})
			util.Fail(429, "Too many attempts, try again in a few minutes")
		}
		helloLimit.note("ip|" + ip)
		b := c.Body()
		name, platform := b.Str("name", 60), b.Str("platform", 30)
		d := Of(c.R)
		switch {
		case d.Approved() || d.Waiting():
		case d != nil && d.Status == "pending":
			if name != "" {
				accounts.Acc.Exec("UPDATE devices SET name = ?, platform = ? WHERE id = ?", name, platform, d.ID)
			}
			newCode(d)
		default: // none, or revoked: a new device (a revoked one pairs again from scratch)
			ua := c.Header("User-Agent")
			if name == "" {
				name = NameFromAgent(ua)
			}
			if platform == "" {
				platform = PlatformFromAgent(ua)
			}
			secret := newSecret()
			id := accounts.Acc.Exec(`INSERT INTO devices (secret_hash, name, platform, status, created_at, last_seen, last_ip, last_country)
        VALUES (?, ?, ?, 'pending', ?, ?, ?, ?)`, accounts.Sha(secret), name, platform, util.Now(), util.Now(), util.Str(ip, 64), country(c.R)).LastInsertID
			c.W.Header().Add("Set-Cookie", Cookie(c.R, secret))
			d = &Device{ID: id, secret: secret}
			newCode(d)
			access.Log(c.R, "device_hello", access.Who{})
		}
		return stateOf(reload(d))
	}, api.AuthNone, api.Quiet)

	// The device's state, for its pairing page (polled until approved).
	api.Route("GET", "/api/devices/state", func(c *api.Ctx) any {
		return stateOf(Of(c.R))
	}, api.AuthNone)

	api.Route("GET", "/api/devices", func(c *api.Ctx) any { return Mine(c) }, api.NoWS)

	api.Route("PATCH", "/api/devices/:id", func(c *api.Ctx) any {
		d := accounts.Acc.Get("SELECT id FROM devices WHERE id = ? AND user_id = ? AND status != 'revoked'", util.Num(c.Params["id"]), c.User.ID)
		if d == nil {
			util.Fail(404, "Device not found")
		}
		name := c.Body().Str("name", 60)
		if name == "" {
			util.Fail(400, "Give the device a name")
		}
		accounts.Acc.Exec("UPDATE devices SET name = ? WHERE id = ?", name, d.Get("id"))
		return db.NewRow("id", d.Get("id"), "name", name)
	}, api.NoWS, api.Quiet)

	// Revoke: one's own device, or (admins) one of the people of their workspaces. The app asks for confirmation
	// before revoking the device in use.
	api.Route("DELETE", "/api/devices/:id", func(c *api.Ctx) any {
		d := accounts.Acc.Get("SELECT * FROM devices WHERE id = ? AND user_id IS NOT NULL AND status != 'revoked'", util.Num(c.Params["id"]))
		if d == nil || (d.Int("user_id") != c.User.ID && !canManage(c.User.ID, d.Int("user_id"))) {
			util.Fail(404, "Device not found")
		}
		if c.User.APIToken != 0 {
			util.Fail(403, "Devices are managed from the app")
		}
		revoke(c, d)
		return nil
	}, api.NoWS)

	// Approve a code: the person for a new device of theirs (from an approved device, recent login or password),
	// or an admin for one of the people of their workspaces (`user`: id or username), e.g. whoever lost every
	// device. Wrong codes: 5 per approving device and per address in 15 minutes.
	api.Route("POST", "/api/devices/approve", func(c *api.Ctx) any {
		u := c.User
		if u.APIToken != 0 {
			util.Fail(403, "Devices are managed from the app")
		}
		b := c.Body()
		ip := util.ClientIP(c.R)
		self := "sid|" + accounts.Sha(c.Token)
		if d := Of(c.R); d != nil {
			self = "dev|" + util.NumberToString(float64(d.ID))
		}
		keys := []string{"ip|" + ip, self}
		for _, k := range keys {
			if codeLimit.full(k) {
				access.LogOnce(c.R, "device_refused", k, access.Who{UserID: u.ID, Username: u.Username})
				util.Fail(429, "Too many attempts, try again in a few minutes")
			}
		}
		target := u.ID
		if b.Truthy("user") {
			target = personID(b.Get("user"))
			if target != u.ID && !canManage(u.ID, target) {
				util.Fail(403, "Only an admin of their workspace can approve a device for someone else")
			}
		}
		if !confirmed(c, b, keys) {
			return nil
		}
		code := ""
		if b.Truthy("code") {
			code = NormCode(util.JSString(b.Get("code")))
		}
		var d *db.Row
		if len(code) == 8 {
			d = accounts.Acc.Get("SELECT * FROM devices WHERE code_hash = ? AND status = 'pending' AND user_id IS NULL AND code_expires > ?",
				accounts.Sha(code), util.Now())
		}
		if d == nil {
			access.Log(c.R, "device_refused", access.Who{UserID: u.ID, Username: u.Username})
			blocked := false
			for _, k := range keys {
				if codeLimit.note(k) {
					blocked = true
				}
			}
			if blocked {
				notify.Notify([]int64{u.ID}, notify.Note{
					Kind:  "security",
					Title: notify.T("Many wrong pairing codes", nil),
					Body:  notify.T("Pairing blocked for 15 minutes for {ip}{country}. If it was not you, change your password.", map[string]any{"ip": ip, "country": countryNote(c)}),
					URL:   settingsURL,
					Tag:   "device-codes",
				})
			}
			util.Fail(400, "Wrong or expired code")
		}
		id := d.Int("id")
		// Claimed in one step: of two approvals of the same code at once only one wins (the other: a used code).
		if accounts.Acc.Exec(`UPDATE devices SET user_id = ?, code_hash = NULL, code_nonce = NULL, code_expires = NULL
      WHERE id = ? AND status = 'pending' AND user_id IS NULL`, target, id).Changes == 0 {
			util.Fail(400, "Wrong or expired code")
		}
		// The instance's option: a person who is not an admin adds a device that waits for an admin's OK.
		if AdminOK() && target == u.ID && !canManage(u.ID, u.ID) {
			access.Log(c.R, "device_paired", access.Who{UserID: target, Username: u.Username})
			notify.Notify(managersOf(target), notify.Note{
				Kind:  "security",
				Title: notify.T("{actor} added a device: it needs your OK", map[string]any{"actor": u.Name}),
				Body:  notify.Plain(d.Str("name")),
				URL:   settingsURL,
				Actor: target,
				Tag:   "device-waiting",
			})
		} else {
			approve(id, target, u.ID)
			paired(c, d.Str("name"), target)
		}
		return map[string]any{"device": rows(c, "d.id = ?", id)[0]}
	}, api.NoWS)

	// An admin's OK for a device waiting for it (the instance's option).
	api.Route("POST", "/api/devices/:id/approve", func(c *api.Ctx) any {
		d := accounts.Acc.Get("SELECT * FROM devices WHERE id = ? AND user_id IS NOT NULL AND status = 'pending'", util.Num(c.Params["id"]))
		if d == nil || !canManage(c.User.ID, d.Int("user_id")) || d.Int("user_id") == c.User.ID && !canManage(c.User.ID, c.User.ID) {
			util.Fail(404, "Device not found")
		}
		if c.User.APIToken != 0 {
			util.Fail(403, "Devices are managed from the app")
		}
		if !confirmed(c, c.Body(), []string{"ip|" + util.ClientIP(c.R)}) {
			return nil
		}
		approve(d.Int("id"), d.Int("user_id"), c.User.ID)
		paired(c, d.Str("name"), d.Int("user_id"))
		return map[string]any{"device": rows(c, "d.id = ?", d.Get("id"))[0]}
	}, api.NoWS)

	// The admin's view: the devices of the active workspace's people (and who has none); the instance owner sees
	// everyone's with ?all=1.
	api.Route("GET", "/api/admin/devices", func(c *api.Ctx) any {
		if c.Query["all"] == "1" {
			if !accounts.IsOwner(c.User.ID) {
				util.Fail(403, "Only whoever runs the instance sees every device")
			}
			return map[string]any{"devices": rows(c, "1 = 1"), "withoutDevice": withoutDevice(0)}
		}
		if !c.User.IsAdmin {
			util.Fail(403, "Workspace admins only")
		}
		ws := c.User.WorkspaceID
		return map[string]any{
			"devices":       rows(c, "d.user_id IN (SELECT user_id FROM memberships WHERE workspace_id = ?)", ws),
			"withoutDevice": withoutDevice(ws),
		}
	})

	api.Route("GET", "/api/admin/devices/settings", func(c *api.Ctx) any {
		if !accounts.IsOwner(c.User.ID) {
			util.Fail(403, "Only whoever runs the instance can change this")
		}
		return settingsInfo()
	}, api.NoWS)

	// The instance's switches (owner only). Turning approved devices on approves the device in use for the owner
	// (they would be locked out otherwise; a cookie is set if the browser had none) and lists under their person's
	// first approved device the tokens made before; withoutDevice in the answer is the warning: those people cannot
	// sign in until a device of theirs is approved. Turning it off asks for a recent login or the password.
	api.Route("PATCH", "/api/admin/devices/settings", func(c *api.Ctx) any {
		u := c.User
		if !accounts.IsOwner(u.ID) {
			util.Fail(403, "Only whoever runs the instance can change this")
		}
		if u.APIToken != 0 {
			util.Fail(403, "Devices are managed from the app")
		}
		b := c.Body()
		if b.Has("enabled") {
			on := b.Truthy("enabled")
			switch {
			case on && config.DevicesOff:
				util.Fail(409, "Approved devices are turned off on this server (DEVICES=off)")
			case on && !Enabled():
				setSetting("devices", "on")
				id := claimHere(c, u.ID, u.ID)
				accounts.Acc.Exec("UPDATE sessions SET device_id = ? WHERE token_hash = ?", id, accounts.Sha(c.Token))
				attachTokens(0)
			case !on && Enabled():
				if !confirmed(c, b, []string{"ip|" + util.ClientIP(c.R)}) {
					return nil
				}
				setSetting("devices", "off")
			}
		}
		if b.Has("adminOk") {
			setSetting("devices_admin_ok", onOff(b.Truthy("adminOk")))
		}
		return settingsInfo()
	}, api.NoWS)

	// /api/sync: the person's devices, while the feature is in force (absent = off: the answer stays as without
	// devices).
	api.Sync("devices", func(s *api.SyncReq) map[string]any {
		if !Required() {
			return map[string]any{}
		}
		return map[string]any{"devices": Mine(s.C), "deviceRequired": true}
	})
}
