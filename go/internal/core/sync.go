package core

import (
	"strconv"
	"strings"
	"time"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/events"
	"organizer/internal/notify"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// ARCHIVE_DAYS: entries done longer ago than this are archived (not in /api/sync, see /api/archive).
const ARCHIVE_DAYS = 30

// GetUser is the person's copy in the workspace's users table (404 when missing).
func GetUser(w *db.WS, id any) *db.Row {
	u := w.Get("SELECT id, username, name, is_admin FROM users WHERE id = ?", util.JSNumber(id))
	if u == nil {
		util.Fail(404, "User not found")
	}
	return u
}

// ReadKey is the chat read marker (chatdata.js readKey): it changes without notifications (it only concerns the
// reader), so it is part of the sync ETag.
func ReadKey(w *db.WS, uid int64) int64 {
	return w.Get("SELECT COALESCE(SUM(read_id), 0) AS n FROM chat_reads WHERE user_id = ?", uid).Int("n")
}

func init() {
	api.Route("GET", "/api/sync", func(c *api.Ctx) any {
		user := c.User
		permsKey := ""
		if user.Perms != nil {
			permsKey = user.Perms.Joined()
		}
		etag := `"` + strconv.FormatInt(events.Rev(), 10) + "-" + strconv.FormatInt(user.ID, 10) + "-" + strconv.FormatInt(user.WorkspaceID, 10) +
			"-" + strconv.FormatInt(ReadKey(c.WS, user.ID), 10) + "-" + permsKey + `"`
		if c.Header("If-None-Match") == etag {
			c.W.Header().Set("ETag", etag)
			c.W.Header().Set("Cache-Control", "private, no-cache")
			c.W.WriteHeader(304)
			return nil
		}
		uid := user.ID
		cutoff := util.ISO(time.Now().Add(-ARCHIVE_DAYS * 24 * time.Hour))
		var kinds []string
		for _, k := range perms.ReadableKinds(user.Perms) {
			kinds = append(kinds, "'"+k+"'")
		}
		kindList := strings.Join(kinds, ", ")
		if kindList == "" {
			kindList = "''"
		}
		s := &api.SyncReq{
			C: c, UID: uid, Cutoff: cutoff, P: db.P{"uid": uid, "cutoff": cutoff}, Kinds: kindList,
			// Mails awaiting a reply stay in the data even after 30 days: they are threads still open.
			Where:   vis.VIS + " AND e.kind IN (" + kindList + ") AND (e.done_at IS NULL OR e.done_at > $cutoff OR e.awaiting_reply = 1)",
			OwnBots: db.Ints(c.WS.All("SELECT id FROM users WHERE bot = 1 AND bot_owner = ?", uid), "id"),
		}
		util.SendJSON(c.W, c.R, 200, api.BuildSync(s), map[string]string{"ETag": etag})
		return nil
	})

	// The keys of /api/sync that come from accounts.db and from the workspace's copy of the members; the areas' data
	// comes from their packages.
	api.Sync("core", func(s *api.SyncReq) map[string]any {
		c, user, uid := s.C, s.C.User, s.UID
		var memberPerms any
		// For admins: every member's permissions (Settings → Permissions).
		if user.IsAdmin {
			m := map[string]any{}
			for _, mb := range accounts.MembersOf(user.WorkspaceID) {
				m[mb.Str("id")] = accounts.PermsIn(user.WorkspaceID, mb.Get("id"))
			}
			memberPerms = m
		}
		var accessFailed any
		// Failed accesses in the last 24 hours, for whoever runs the instance (null = does not see the access log).
		if accounts.IsOwner(uid) {
			accessFailed = access.FailedSince(util.ISO(time.Now().Add(-24 * time.Hour)))
		}
		out := map[string]any{
			"perms":       user.Perms, // null = full access
			"memberPerms": memberPerms,
			"rev":         events.Rev(),
			"me":          GetUser(c.WS, uid),
			// Everyone who appears in the data (former members too, for names); member = 1 for current members.
			"users":      c.WS.All("SELECT id, username, name, is_admin, member, bot, bot_owner FROM users ORDER BY name COLLATE NOCASE"),
			"workspace":  WsInfo(user.WorkspaceID, uid),
			"workspaces": MyWorkspaces(user),
			// Mail with Thunderbird: whether the extension is connected.
			"mailExt":        events.MailExtOn(uid),
			"mailExtVersion": events.MailExtVersion(uid),
			"myAddresses":    accounts.MailAddressesOf(uid),
			"mailIgnore":     accounts.MailIgnoreOf(uid), // "to save" contacts not to suggest (addresses or parts)
			"feedbackOpen":   accounts.OpenFeedback(uid), // null = does not handle feedback
			"accessFailed":   accessFailed,
			// Each area lists the shares of what it sends and counts its trash (see api.Sync): these are the totals.
			"shares":     []*db.Row{},
			"trashCount": int64(0),
		}
		// onboarded (tour invitation already seen), tourWs (demo workspace)
		for k, v := range accounts.TourInfo(uid) {
			out[k] = v
		}
		// Notifications (of every workspace; of its own only for a bound token), unread ones, devices with push.
		for k, v := range notify.NotificationsOf(uid, user.Bound) {
			out[k] = v
		}
		return out
	})
}
