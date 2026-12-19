// Package chat: the workspace chat with channels (port of server/chat.js and server/chatdata.js). Short messages
// between members, with links to what is in the app (#CODE, @project, [[doc:ID]], [[voce:ID]], [[contatto:ID]])
// written in the text and shown as links.
//
// Channels: who reads, who writes, how many unread messages (this file, chatdata.js).
//   - everyone = 1: all the workspace members read and write (e.g. "general");
//   - otherwise chat_members, with can_write 0 for those who can only read;
//   - direct = 1: a private chat between two members (a person and a person, or a person and their own bot), made
//     the first time one of them opens it; nobody else sees it, not even whoever manages the channels.
//
// The sync ETag's read marker (chatdata.js readKey) is core.ReadKey.
package chat

import (
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/util"
)

// CHAT_IN_SYNC: last messages per channel in /api/sync; earlier ones with /api/chat?before=.
const CHAT_IN_SYNC = 100

// Reaches decides whether a message of from in the channel reaches to (its notification): mentioned, to was named in
// it with +name (in a private chat every message counts as one). Set by package agents: a person writing in a channel
// reaches someone else's agent only through a link, without being refused for it (the message is there for the
// others). nil = everyone in the channel.
var Reaches func(w *db.WS, from, to, channelID int64, mentioned bool) bool

// MayDirect decides who may open a private chat with whom (set by package agents: the links between people and
// agents); nil = the rule of 0.34 (a bot only with its owner).
var MayDirect func(w *db.WS, me, other int64) bool

// CanManageChannels: who creates, renames, deletes channels and picks their people: admins and whoever has the
// "channels" permission (canali).
func CanManageChannels(u *api.User) bool {
	return u != nil && (u.IsAdmin || u.Perms["canali"] == "write")
}

// MyChannels are the channels the user reads (id, name, everyone, direct, can_write), by id.
func MyChannels(w *db.WS, uid int64) []*db.Row {
	return w.All(`SELECT c.id, c.name, c.everyone, c.direct, CASE WHEN c.everyone = 1 THEN 1 ELSE m.can_write END AS can_write
    FROM chat_channels c LEFT JOIN chat_members m ON m.channel_id = c.id AND m.user_id = $uid
    WHERE c.deleted_at IS NULL AND (c.everyone = 1 OR m.user_id IS NOT NULL) ORDER BY c.id`, db.P{"uid": uid})
}

// ChatSync gives the channels, their recent messages and the unread counts for /api/sync. Whoever manages channels
// sees all of them (to manage them), but the messages only of those they are in; never someone else's private chat.
func ChatSync(w *db.WS, user *api.User) map[string]any {
	uid := user.ID
	mine := MyChannels(w, uid)
	ids := db.Ints(mine, "id")
	if ids == nil {
		ids = []int64{}
	}
	idsJSON := util.JSON(ids)
	manage := CanManageChannels(user)
	all := mine
	if manage {
		all = w.All(`SELECT id, name, everyone, direct FROM chat_channels WHERE deleted_at IS NULL
      AND (direct = 0 OR id IN (SELECT value FROM json_each(?))) ORDER BY id`, idsJSON)
	}
	byID := map[int64]*db.Row{}
	for _, m := range mine {
		byID[m.Int("id")] = m
	}
	channels := make([]*db.Row, 0, len(all))
	var total int64
	for _, c := range all {
		id := c.Int("id")
		m := byID[id]
		var r *db.Row
		if m != nil {
			r = w.Get("SELECT read_id, muted FROM chat_reads WHERE channel_id = ? AND user_id = ?", id, uid)
		}
		var readID, muted any = int64(0), int64(0)
		if r != nil {
			// `r?.read_id ?? 0`: a NULL stays 0.
			if !r.IsNull("read_id") {
				readID = r.Get("read_id")
			}
			if !r.IsNull("muted") {
				muted = r.Get("muted")
			}
		}
		var canWrite any = int64(0)
		var unread int64
		if m != nil {
			canWrite = m.Get("can_write")
			unread = w.Get("SELECT COUNT(*) AS n FROM chat_messages WHERE channel_id = ? AND deleted_at IS NULL AND user_id != ? AND id > ?",
				id, uid, readID).Int("n")
		}
		members := []*db.Row{}
		if !c.Truthy("everyone") {
			members = w.All("SELECT user_id, can_write FROM chat_members WHERE channel_id = ?", id)
		}
		total += unread
		channels = append(channels, db.NewRow("id", c.Get("id"), "name", c.Get("name"), "everyone", c.Get("everyone"), "direct", c.Get("direct"),
			"member", m != nil, "can_write", canWrite, "muted", muted, "members", members, "read_id", readID, "unread", unread))
	}
	chat := []*db.Row{}
	if len(ids) > 0 {
		chat = w.All(`SELECT id, channel_id, user_id, text, created_at, edited_at FROM (
      SELECT *, ROW_NUMBER() OVER (PARTITION BY channel_id ORDER BY id DESC) AS rn FROM chat_messages
      WHERE deleted_at IS NULL AND channel_id IN (SELECT value FROM json_each(?))) WHERE rn <= `+util.JSString(CHAT_IN_SYNC)+` ORDER BY id`, idsJSON)
	}
	return map[string]any{"chatChannels": channels, "chat": chat, "chatUnread": total, "canManageChannels": manage}
}

// Reader is someone who reads a channel (for notifications); Muted: they silenced it.
type Reader struct {
	ID    int64
	Muted bool
}

// ChannelReaders: who reads the channel, all the workspace members or the channel's people.
func ChannelReaders(w *db.WS, channelID int64) []Reader {
	c := w.Get("SELECT everyone FROM chat_channels WHERE id = ?", channelID)
	var ids []int64
	if c != nil && c.Truthy("everyone") {
		ids = db.Ints(w.All("SELECT id FROM users WHERE member = 1"), "id")
	} else {
		ids = db.Ints(w.All("SELECT m.user_id AS id FROM chat_members m JOIN users u ON u.id = m.user_id AND u.member = 1 WHERE m.channel_id = ?", channelID), "id")
	}
	muted := map[int64]bool{}
	for _, id := range db.Ints(w.All("SELECT user_id FROM chat_reads WHERE channel_id = ? AND muted = 1", channelID), "user_id") {
		muted[id] = true
	}
	out := make([]Reader, 0, len(ids))
	for _, id := range ids {
		out = append(out, Reader{ID: id, Muted: muted[id]})
	}
	return out
}

// DirectChannel is the private chat of two members ({id, name}), made if it is not there yet (both write; each
// finds it read up to now). Call it inside a transaction (w.Tx).
func DirectChannel(w *db.WS, a, b int64) *db.Row {
	found := w.Get(`SELECT c.id, c.name FROM chat_channels c WHERE c.direct = 1 AND c.deleted_at IS NULL
    AND (SELECT COUNT(*) FROM chat_members m WHERE m.channel_id = c.id) = 2
    AND EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.user_id = ?)
    AND EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.user_id = ?)`, a, b)
	if found != nil {
		return found
	}
	name := "dm-" + util.JSString(min(a, b)) + "-" + util.JSString(max(a, b))
	id := w.Exec("INSERT INTO chat_channels (name, everyone, direct, created_by, created_at) VALUES (?, 0, 1, ?, ?)", name, a, util.Now()).LastInsertID
	for _, u := range []int64{a, b} {
		w.Exec("INSERT INTO chat_members (channel_id, user_id, can_write) VALUES (?, ?, 1)", id, u)
		w.Exec("INSERT OR IGNORE INTO chat_reads (channel_id, user_id, read_id) VALUES (?, ?, 0)", id, u)
	}
	return db.NewRow("id", id, "name", name)
}

func init() {
	api.Sync("chat", func(s *api.SyncReq) map[string]any {
		if !s.Can("chat") {
			return map[string]any{"chatChannels": []*db.Row{}, "chat": []*db.Row{}, "chatUnread": int64(0), "canManageChannels": false}
		}
		return ChatSync(s.C.WS, s.C.User)
	})
}
