// Package accessapi: the access log, the usage and the API requests for whoever runs the instance (see packages
// access and usage).
package accessapi

import (
	"math"
	"strings"
	"time"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/usage"
	"organizer/internal/util"
)

// clampQuery is Math.min(Math.max(Number(q) || def, lo), hi).
func clampQuery(q string, def, lo, hi float64) int64 {
	n := util.Num(q)
	if q == "" || n == 0 || math.IsNaN(n) {
		n = def
	}
	return int64(math.Min(math.Max(n, lo), hi))
}

func ownerOnly(c *api.Ctx) {
	if !accounts.IsOwner(c.User.ID) {
		util.Fail(403, "Only whoever runs the instance sees the access log")
	}
}

func init() {
	api.Route("GET", "/api/admin/access", func(c *api.Ctx) any {
		ownerOnly(c)
		limit := clampQuery(c.Query["limit"], 200, 1, 2000)
		where := ""
		if c.Query["failed"] == "1" {
			where = "WHERE l.event IN (" + access.FailedIn + ")"
		}
		rows := accounts.Acc.All(`SELECT l.id, l.at, l.event, l.user_id, COALESCE(u.username, l.username) AS username, u.name, l.ip, l.country, l.agent,
    l.by_id, b.username AS by_username, b.name AS by_name
    FROM access_log l LEFT JOIN users u ON u.id = l.user_id LEFT JOIN users b ON b.id = l.by_id `+where+` ORDER BY l.id DESC LIMIT ?`, limit)
		day := util.ISO(time.Now().Add(-24 * time.Hour))
		return map[string]any{
			"rows":      rows,
			"failed24h": accounts.Acc.Get("SELECT COUNT(*) AS n FROM access_log WHERE at > ? AND event IN ("+access.FailedIn+")", day).Int("n"),
			"ips24h":    accounts.Acc.Get("SELECT COUNT(DISTINCT ip) AS n FROM access_log WHERE at > ? AND event IN ("+access.FailedIn+")", day).Int("n"),
			"failed":    access.FAILED,
		}
	}, api.NoWS)

	// Usage per person over the last `days` days: sections opened and changes saved per area and per day, last use,
	// sessions (devices) and tokens, and how many times each one involved the others (mentions, assignments,
	// shares, chat: from the notifications). Only numbers, never contents.
	api.Route("GET", "/api/admin/usage", func(c *api.Ctx) any {
		ownerOnly(c)
		days := clampQuery(c.Query["days"], 30, 1, 365)
		since := util.ISO(time.Now().Add(-time.Duration(days-1) * 24 * time.Hour))[:10]
		a := accounts.Acc
		users := []*db.Row{}
		for _, u := range a.All("SELECT id, username, name, created_at FROM users ORDER BY name COLLATE NOCASE") {
			id := u.Get("id")
			perDay := a.All("SELECT day, SUM(views) AS views, SUM(writes) AS writes FROM usage_daily WHERE user_id = ? AND day >= ? GROUP BY day ORDER BY day", id, since)
			var views, writes int64
			for _, d := range perDay {
				views += d.Int("views")
				writes += d.Int("writes")
			}
			users = append(users, u.Clone().
				Set("lastUse", a.Get("SELECT MAX(last_at) AS at FROM usage_daily WHERE user_id = ?", id).Get("at")).
				Set("lastLogin", a.Get("SELECT MAX(at) AS at FROM access_log WHERE user_id = ? AND event = 'login'", id).Get("at")).
				Set("activeDays", len(perDay)).
				Set("views", views).
				Set("writes", writes).
				Set("perDay", perDay).
				Set("areas", a.All(`SELECT area, SUM(views) AS views, SUM(writes) AS writes FROM usage_daily WHERE user_id = ? AND day >= ?
      GROUP BY area ORDER BY SUM(views) + SUM(writes) DESC`, id, since)).
				Set("sessions", a.All("SELECT created_at, last_seen, ip, agent FROM sessions WHERE user_id = ? ORDER BY last_seen DESC LIMIT 10", id)).
				Set("tokens", a.All("SELECT name, hint, created_at, last_used_at FROM api_tokens WHERE user_id = ? ORDER BY COALESCE(last_used_at, created_at) DESC", id)).
				Set("workspaces", a.All(`SELECT w.name, m.role FROM memberships m JOIN workspaces w ON w.id = m.workspace_id
      WHERE m.user_id = ? AND w.deleted_at IS NULL AND w.tour_of IS NULL ORDER BY w.id`, id)).
				Set("involved", a.All(`SELECT user_id, COUNT(*) AS n FROM notifications WHERE actor_id = ? AND user_id != actor_id AND created_at >= ?
      GROUP BY user_id ORDER BY n DESC`, id, since)).
				Set("requests", a.Get("SELECT COALESCE(SUM(app), 0) AS app, COALESCE(SUM(api), 0) AS api, COALESCE(SUM(errors), 0) AS errors FROM request_daily WHERE user_id = ? AND day >= ?", id, since)))
		}
		return map[string]any{"days": days, "since": since, "users": users}
	}, api.NoWS)

	// API requests: with a token (scripts, agents, Thunderbird) and without login (refused, nonexistent endpoints,
	// logins), newest first; who = token | anon, errors = 1 only those that ended with an error. With a summary per
	// token (7 days) and of the requests without login (24 hours: how many, from how many addresses, the most
	// frequent ones).
	api.Route("GET", "/api/admin/requests", func(c *api.Ctx) any {
		ownerOnly(c)
		limit := clampQuery(c.Query["limit"], 300, 1, 5000)
		var where []string
		if c.Query["who"] == "token" {
			where = append(where, "l.token_id IS NOT NULL")
		}
		if c.Query["who"] == "anon" {
			where = append(where, "l.user_id IS NULL")
		}
		if c.Query["errors"] == "1" {
			where = append(where, "l.status >= 400")
		}
		w := ""
		if len(where) > 0 {
			w = "WHERE " + strings.Join(where, " AND ")
		}
		a := accounts.Acc
		rows := a.All(`SELECT l.id, l.at, l.user_id, u.username, u.name, l.token_id, l.token_name, l.method, l.route, l.path, l.status, l.ms, l.ip, l.agent
    FROM api_log l LEFT JOIN users u ON u.id = l.user_id `+w+` ORDER BY l.id DESC LIMIT ?`, limit)
		week := util.ISO(time.Now().Add(-7 * 24 * time.Hour))
		day := util.ISO(time.Now().Add(-24 * time.Hour))
		return map[string]any{
			"rows": rows,
			"tokens": a.All(`SELECT l.token_id, l.token_name, u.username, COUNT(*) AS n, SUM(l.status >= 400) AS errors, MAX(l.at) AS last
      FROM api_log l LEFT JOIN users u ON u.id = l.user_id WHERE l.token_id IS NOT NULL AND l.at > ? GROUP BY l.token_id ORDER BY n DESC`, week),
			"anon": map[string]any{
				"n":       a.Get("SELECT COUNT(*) AS n FROM api_log WHERE user_id IS NULL AND at > ?", day).Int("n"),
				"refused": a.Get("SELECT COUNT(*) AS n FROM api_log WHERE user_id IS NULL AND at > ? AND status >= 400", day).Int("n"),
				"ips": a.All(`SELECT ip, COUNT(*) AS n, SUM(status >= 400) AS refused, MAX(at) AS last FROM api_log WHERE user_id IS NULL AND at > ?
        GROUP BY ip ORDER BY n DESC LIMIT 8`, day),
				// Endpoints that do not exist by their path (what a scanner looks for), the others by their pattern.
				"routes": a.All(`SELECT method, CASE route WHEN '(unknown)' THEN path ELSE route END AS route, COUNT(*) AS n FROM api_log
        WHERE user_id IS NULL AND at > ? GROUP BY 1, 2 ORDER BY n DESC LIMIT 8`, day),
			},
			"dropped": usage.DroppedCount(),
		}
	}, api.NoWS)
}
