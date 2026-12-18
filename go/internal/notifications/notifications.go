// Package notifications: the routes of the bell (port of server/notifications.js, the helpers are in package
// notify): read, the list, opening from a system notification, push subscriptions of the devices.
package notifications

import (
	"regexp"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/i18n"
	"organizer/internal/notify"
	"organizer/internal/push"
	"organizer/internal/util"
)

// bound is `user.bound ?? null`: a token bound to a workspace touches only that workspace's notifications.
func bound(u *api.User) any {
	if u.Bound == 0 {
		return nil
	}
	return u.Bound
}

// limit is Math.min(Math.max(+v || def, 1), max).
func limit(v string, def, max float64) float64 {
	n := util.Num(v)
	if n != n || n == 0 {
		n = def
	}
	if n < 1 {
		n = 1
	}
	if n > max {
		n = max
	}
	return n
}

var httpsRe = regexp.MustCompile(`^https://`)

const mine = "user_id = ? AND (? IS NULL OR workspace_id = ?)"

func init() {
	// Mark as read: some (ids), those leading to an address (url, e.g. the entry just opened) or all.
	api.Route("POST", "/api/notifications/read", func(c *api.Ctx) any {
		b := c.Body()
		t := util.Now()
		ws := bound(c.User)
		uid := c.User.ID
		if b.Truthy("all") {
			accounts.Acc.Exec("UPDATE notifications SET read_at = ? WHERE "+mine+" AND read_at IS NULL", t, uid, ws, ws)
		}
		ids := b.Array("ids")
		if len(ids) > 200 {
			ids = ids[:200]
		}
		for _, id := range ids {
			accounts.Acc.Exec("UPDATE notifications SET read_at = COALESCE(read_at, ?) WHERE id = ? AND "+mine, t, util.JSNumber(id), uid, ws, ws)
		}
		if b.Truthy("url") {
			accounts.Acc.Exec("UPDATE notifications SET read_at = ? WHERE "+mine+" AND url = ? AND read_at IS NULL", t, uid, ws, ws, b.Str("url", 300))
		}
		return nil
	}, api.NoWS, api.Bound)

	// The list (CLI, programs): the latest 40, or only the unread ones (unread=1). A bound token: only its workspace.
	api.Route("GET", "/api/notifications", func(c *api.Ctx) any {
		ws := bound(c.User)
		unread := ""
		if c.Query["unread"] != "" {
			unread = "AND read_at IS NULL"
		}
		return accounts.Acc.All(`SELECT id, workspace_id, kind, title, body, url, actor_id, created_at, read_at FROM notifications
    WHERE user_id = ? AND (? IS NULL OR workspace_id = ?) `+unread+` ORDER BY id DESC LIMIT ?`, c.User.ID, ws, ws, limit(c.Query["limit"], 40, 200))
	}, api.NoWS, api.Bound)

	// A system notification opens #/n/ID: where it leads (and in which workspace); meanwhile it is read.
	api.Route("GET", "/api/notifications/:id", func(c *api.Ctx) any {
		n := accounts.Acc.Get("SELECT id, workspace_id, url FROM notifications WHERE id = ? AND user_id = ?", util.Num(c.Params["id"]), c.User.ID)
		if n == nil || (c.User.Bound != 0 && n.Int("workspace_id") != c.User.Bound) {
			util.Fail(404, "Notification not found")
		}
		accounts.Acc.Exec("UPDATE notifications SET read_at = COALESCE(read_at, ?) WHERE id = ?", util.Now(), n.Get("id"))
		return n
	}, api.NoWS, api.Quiet, api.Bound)

	api.Route("GET", "/api/push/key", func(c *api.Ctx) any {
		return map[string]any{"key": push.VapidPublic()}
	}, api.NoWS)

	// A device (browser or installed app) that wants notifications with the app closed too.
	api.Route("POST", "/api/push/subscribe", func(c *api.Ctx) any {
		b := c.Body()
		endpoint := b.Str("endpoint", 1000)
		keys := b.Obj("keys")
		if !httpsRe.MatchString(endpoint) || !keys.Truthy("p256dh") || !keys.Truthy("auth") {
			util.Fail(400, "Invalid subscription")
		}
		// The site's address (e.g. https://organizer.example.com): Apple's push service wants it as the sender.
		scheme := "http"
		if util.IsHTTPS(c.R) {
			scheme = "https"
		}
		origin := scheme + "://" + c.R.Host
		accounts.Acc.Exec(`INSERT INTO push_subs (user_id, endpoint, p256dh, auth, client, origin, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
    ON CONFLICT (endpoint) DO UPDATE SET user_id = excluded.user_id, p256dh = excluded.p256dh, auth = excluded.auth, origin = excluded.origin`,
			c.User.ID, endpoint, keys.Str("p256dh", 200), keys.Str("auth", 100), util.Str(c.Header("User-Agent"), 300), origin, util.Now())
		return nil
	}, api.NoWS, api.Quiet)

	api.Route("POST", "/api/push/unsubscribe", func(c *api.Ctx) any {
		accounts.Acc.Exec("DELETE FROM push_subs WHERE user_id = ? AND endpoint = ?", c.User.ID, c.Body().Str("endpoint", 1000))
		return nil
	}, api.NoWS, api.Quiet)

	api.Route("POST", "/api/push/test", func(c *api.Ctx) any {
		n := accounts.Acc.Get("SELECT COUNT(*) AS n FROM push_subs WHERE user_id = ?", c.User.ID).Int("n")
		if n == 0 {
			util.Fail(409, "No device with notifications turned on")
		}
		notify.PushTo(c.User.ID, db.NewRow("title", "Organizer", "body", i18n.TrIn(c.User.Lang, "Notifications work on this device.", nil),
			"url", "#/impostazioni/notifiche", "tag", "test"))
		return map[string]any{"devices": n}
	}, api.NoWS, api.Quiet)
}
