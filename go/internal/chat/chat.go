package chat

// The chat's routes. Each channel has its own people (or belongs to everyone), see chatdata.go. The last
// messages of each channel arrive with /api/sync; earlier ones are read here. Without ?channel= the first channel
// applies (the first one the caller reads, or writes in).

import (
	"math"
	"regexp"
	"strings"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/notify"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

const MAX_TEXT = 4000
const COLS = "id, channel_id, user_id, text, created_at, edited_at"

var hashRe = regexp.MustCompile(`^#`)

// channelFor is the channel (by id or by name) if the user reads it; with write also if they can write in it.
// ref nil or "" = the first one (that they can write in, with write).
func channelFor(c *api.Ctx, ref any, write bool) *db.Row {
	list := MyChannels(c.WS, c.User.ID)
	var ch *db.Row
	if ref == nil || ref == "" {
		for _, x := range list {
			if !write || x.Truthy("can_write") {
				ch = x
				break
			}
		}
		if ch == nil {
			util.Fail(404, "You are not in any channel")
		}
	} else {
		n := util.JSNumber(ref)
		name := strings.ToLower(hashRe.ReplaceAllString(util.JSString(ref), ""))
		for _, x := range list {
			if float64(x.Int("id")) == n || strings.ToLower(x.Str("name")) == name {
				ch = x
				break
			}
		}
		if ch == nil {
			util.Fail(404, "Channel not found")
		}
	}
	if write && !ch.Truthy("can_write") {
		util.Fail(403, "In #{name} you can only read", map[string]any{"name": ch.Get("name")})
	}
	return ch
}

func getMessage(c *api.Ctx, id string) *db.Row {
	m := c.WS.Get("SELECT * FROM chat_messages WHERE id = ? AND deleted_at IS NULL", util.Num(id))
	if m == nil {
		util.Fail(404, "Message not found")
	}
	channelFor(c, m.Get("channel_id"), false)
	return m
}

// markRead: read up to id in the channel, never going back.
func markRead(w *db.WS, channelID, userID int64, id any) {
	w.Exec(`INSERT INTO chat_reads (channel_id, user_id, read_id) VALUES (?, ?, ?)
  ON CONFLICT (channel_id, user_id) DO UPDATE SET read_id = MAX(read_id, excluded.read_id)`, channelID, userID, id)
}

func chatURL(id int64) string { return "#/chat?c=" + util.JSString(id) }

var refRe = regexp.MustCompile(`\[\[(\w+):t?\d+\]\]`)

// notifyMessage: whoever is mentioned (+person) always; the others in the channel unless they muted it.
// Notifications of the same channel replace each other on the device (tag), not to fill the screen. Whoever the
// message does not reach (Reaches: someone else's agent without a link) is left out; it returns the ids of those
// mentioned among them.
func notifyMessage(c *api.Ctx, ch *db.Row, text string) (unreached []int64) {
	ws := c.WS.ID
	user := c.User
	var readers []Reader
	for _, r := range ChannelReaders(c.WS, ch.Int("id")) {
		if r.ID != user.ID && perms.Allows(accounts.PermsIn(ws, r.ID), "chat") {
			readers = append(readers, r)
		}
	}
	isReader := map[int64]bool{}
	for _, r := range readers {
		isReader[r.ID] = true
	}
	var members []*db.Row
	for _, u := range c.WS.All("SELECT id, username, name FROM users WHERE member = 1") {
		if isReader[u.Int("id")] {
			members = append(members, u)
		}
	}
	cited := map[int64]bool{}
	var citedList []int64
	for _, id := range notify.MentionedIn(text, members) {
		if Reaches != nil && !Reaches(c.WS, user.ID, id, ch.Int("id"), true) {
			unreached = append(unreached, id)
			continue
		}
		cited[id] = true
		citedList = append(citedList, id)
	}
	// The rest of the channel: whoever the message does not reach is not told either.
	if Reaches != nil {
		var kept []Reader
		for _, r := range readers {
			if cited[r.ID] || Reaches(c.WS, user.ID, r.ID, ch.Int("id"), ch.Truthy("direct")) {
				kept = append(kept, r)
			}
		}
		readers = kept
	}
	plain := refRe.ReplaceAllString(text, "…")
	who := user.Name
	if who == "" {
		who = user.Username
	}
	note := func(kind string, title notify.Text) notify.Note {
		return notify.Note{WS: ws, Kind: kind, Title: title, Body: notify.Plain(plain), URL: chatURL(ch.Int("id")), Actor: user.ID,
			Tag: "chat-" + util.JSString(ws) + "-" + util.JSString(ch.Int("id"))}
	}
	pick := func(ok func(r Reader) bool) []int64 {
		out := []int64{}
		for _, r := range readers {
			if ok(r) {
				out = append(out, r.ID)
			}
		}
		return out
	}
	// A private chat: the other one is told like a mention (a message there is always for them).
	if ch.Truthy("direct") {
		notify.Notify(pick(func(r Reader) bool { return !r.Muted || cited[r.ID] }), note("mention", notify.T("{who} wrote to you", map[string]any{"who": who})))
		return unreached
	}
	if len(citedList) > 0 {
		notify.Notify(citedList, note("mention", notify.T("{who} mentioned you in #{channel}", map[string]any{"who": who, "channel": ch.Get("name")})))
	}
	notify.Notify(pick(func(r Reader) bool { return !r.Muted && !cited[r.ID] }), note("chat", notify.Plain("#"+ch.Str("name")+" · "+who)))
	return unreached
}

// limit is Math.min(Math.max(+v || def, 1), max).
func limit(v string, def, max float64) float64 {
	n := util.Num(v)
	if n != n || n == 0 {
		n = def
	}
	return math.Min(math.Max(n, 1), max)
}

// ---------- managing channels ----------

// fields are the channel's fields in the body: name (60, without the leading #), everyone.
type fields struct {
	name        string
	hasName     bool
	everyone    int
	hasEveryone bool
}

func channelFields(b util.Obj) fields {
	var f fields
	if b.Has("name") {
		f.name = util.Trim(hashRe.ReplaceAllString(b.Str("name", 60), ""))
		if f.name == "" {
			util.Fail(400, "Give the channel a name")
		}
		f.hasName = true
	}
	if b.Has("everyone") {
		f.everyone, f.hasEveryone = util.Bool(b.Get("everyone")), true
	}
	return f
}

// members: [{ user_id, can_write }] — only current workspace members.
func setMembers(w *db.WS, channelID int64, members []any) {
	w.Exec("DELETE FROM chat_members WHERE channel_id = ?", channelID)
	for _, x := range members {
		if x == nil {
			panic("TypeError: Cannot read properties of null (reading 'user_id')") // a null member: a 500
		}
		m, _ := x.(map[string]any)        // a member that is not an object has no user_id: skipped below
		uid := util.Obj(m).Num("user_id") // +m.user_id: missing is NaN, never a user
		if w.Get("SELECT 1 FROM users WHERE id = ? AND member = 1", uid) == nil {
			continue
		}
		cw, ok := m["can_write"]
		if !ok || cw == nil { // m.can_write ?? true
			cw = true
		}
		w.Exec("INSERT OR REPLACE INTO chat_members (channel_id, user_id, can_write) VALUES (?, ?, ?)", channelID, uid, util.Bool(cw))
		// Whoever is added finds the earlier messages read.
		w.Exec(`INSERT OR IGNORE INTO chat_reads (channel_id, user_id, read_id)
      VALUES (?, ?, (SELECT IFNULL(MAX(id), 0) FROM chat_messages WHERE channel_id = ?))`, channelID, uid, channelID)
	}
}

func assertManager(u *api.User) {
	if !CanManageChannels(u) {
		util.Fail(403, "You are not allowed to manage channels")
	}
}

func nameTaken(w *db.WS, name string, selfID any) bool {
	return w.Get("SELECT 1 FROM chat_channels WHERE name = ? COLLATE NOCASE AND deleted_at IS NULL AND id IS NOT ?", name, selfID) != nil
}

func init() {
	// ?before=ID: earlier ones (to scroll back); ?after=ID: later ones (for whoever follows the chat, e.g. MCP).
	api.Route("GET", "/api/chat", func(c *api.Ctx) any {
		var ref any
		if v, ok := c.Query["channel"]; ok {
			ref = v
		}
		ch := channelFor(c, ref, false)
		n := limit(c.Query["limit"], 50, 500)
		if c.Query["after"] != "" {
			return c.WS.All("SELECT "+COLS+" FROM chat_messages WHERE channel_id = ? AND deleted_at IS NULL AND id > ? ORDER BY id LIMIT ?",
				ch.Get("id"), util.Num(c.Query["after"]), n)
		}
		before := util.Num(c.Query["before"])
		if before != before || before == 0 {
			before = 9007199254740991 // Number.MAX_SAFE_INTEGER
		}
		rows := c.WS.All("SELECT "+COLS+" FROM chat_messages WHERE channel_id = ? AND deleted_at IS NULL AND id < ? ORDER BY id DESC LIMIT ?",
			ch.Get("id"), before, n)
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
			rows[i], rows[j] = rows[j], rows[i]
		}
		return rows
	}, api.Area("chat"))

	api.Route("POST", "/api/chat", func(c *api.Ctx) any {
		b := c.Body()
		ch := channelFor(c, b.Get("channel"), true)
		text := util.CanonRefs(b.Str("text", MAX_TEXT))
		if text == "" {
			util.Fail(400, "Write something")
		}
		id := c.WS.Exec("INSERT INTO chat_messages (channel_id, user_id, text, created_at) VALUES (?, ?, ?, ?)", ch.Get("id"), c.User.ID, text, util.Now()).LastInsertID
		markRead(c.WS, ch.Int("id"), c.User.ID, id) // whoever writes has read everything up to their own message
		out := db.NewRow("id", id, "channel_id", ch.Get("id"))
		// Mentioned but not reached (someone else's agent without a link): the message is there for the others, the
		// writer is told who did not get it.
		if un := notifyMessage(c, ch, text); len(un) > 0 {
			names := []string{}
			for _, uid := range un {
				names = append(names, c.WS.Get("SELECT username FROM users WHERE id = ?", uid).Str("username"))
			}
			out.Set("unreached", names)
		}
		return out
	}, api.Area("chat"))

	api.Route("PATCH", "/api/chat/:id", func(c *api.Ctx) any {
		m := getMessage(c, c.Params["id"])
		if m.Int("user_id") != c.User.ID {
			util.Fail(403, "You can only edit your own messages")
		}
		text := util.CanonRefs(c.Body().Str("text", MAX_TEXT))
		if text == "" {
			util.Fail(400, "The message cannot be empty")
		}
		c.WS.Exec("UPDATE chat_messages SET text = ?, edited_at = ? WHERE id = ?", text, util.Now(), m.Get("id"))
		return nil
	}, api.Area("chat"))

	api.Route("DELETE", "/api/chat/:id", func(c *api.Ctx) any {
		m := getMessage(c, c.Params["id"])
		// Its author's, or the person's whose agent wrote it (who sees the channel: getMessage).
		if !vis.Owns(c.WS, c.User.ID, m.Int("user_id")) && !c.User.IsAdmin && !CanManageChannels(c.User) {
			util.Fail(403, "You can only delete your own messages")
		}
		c.WS.Exec("UPDATE chat_messages SET deleted_at = ? WHERE id = ?", util.Now(), m.Get("id"))
		return nil
	}, api.Area("chat"))

	// Muting a channel: no notification for every message, the ones where you are mentioned stay.
	api.Route("POST", "/api/chat/channels/:id/mute", func(c *api.Ctx) any {
		ch := channelFor(c, c.Params["id"], false)
		c.WS.Exec(`INSERT INTO chat_reads (channel_id, user_id, read_id, muted) VALUES (?, ?, 0, ?)
    ON CONFLICT (channel_id, user_id) DO UPDATE SET muted = excluded.muted`, ch.Get("id"), c.User.ID, util.Bool(c.Body().Get("muted")))
		return nil
	}, api.Area("chat"), api.Level("read"))

	// Read up to ID in the channel (never goes back). Only concerns the reader: no notification to the others.
	api.Route("POST", "/api/chat/read", func(c *api.Ctx) any {
		b := c.Body()
		id := b.Num("id")
		if id != math.Trunc(id) || math.IsInf(id, 0) || id < 0 {
			util.Fail(400, "Invalid message")
		}
		var ch *db.Row
		if b.Get("channel") == nil { // b.channel == null
			var ref any
			if m := c.WS.Get("SELECT channel_id FROM chat_messages WHERE id = ?", id); m != nil {
				ref = m.Get("channel_id")
			}
			ch = channelFor(c, ref, false)
		} else {
			ch = channelFor(c, b.Get("channel"), false)
		}
		markRead(c.WS, ch.Int("id"), c.User.ID, id)
		// Channel read: its notifications too.
		accounts.Acc.Exec("UPDATE notifications SET read_at = ? WHERE user_id = ? AND workspace_id = ? AND url = ? AND read_at IS NULL",
			util.Now(), c.User.ID, c.WS.ID, chatURL(ch.Int("id")))
		return nil
	}, api.Area("chat"), api.Level("read"), api.Quiet)

	// ---------- private chats ----------
	// Opens (making it the first time) the private chat with another member: a person, or one's own agent. An agent
	// opens the one with its owner.
	api.Route("POST", "/api/chat/direct", func(c *api.Ctx) any {
		other := c.WS.Get("SELECT id, bot, bot_owner FROM users WHERE id = ? AND member = 1", c.Body().Num("user_id"))
		if other == nil {
			util.Fail(404, "Person not found")
		}
		if other.Int("id") == c.User.ID {
			util.Fail(400, "A private chat is with someone else")
		}
		me := c.WS.Get("SELECT bot, bot_owner FROM users WHERE id = ?", c.User.ID)
		// Agents (users with bot = 1): who may talk to them privately is the agents module's (links); without it, only
		// an agent's owner.
		if MayDirect != nil {
			if !MayDirect(c.WS, c.User.ID, other.Int("id")) {
				name := c.WS.Get("SELECT username FROM users WHERE id = ?", other.Get("id")).Get("username")
				util.Fail(403, "There is no link between you and {name}: its owner can open one", map[string]any{"name": name})
			}
		} else {
			if other.Truthy("bot") && other.Int("bot_owner") != c.User.ID {
				util.Fail(403, "A private chat with an agent is only for whoever owns it")
			}
			if me != nil && me.Truthy("bot") && other.Int("id") != me.Int("bot_owner") {
				util.Fail(403, "An agent has a private chat only with whoever owns it")
			}
		}
		var out *db.Row
		c.WS.Tx(func() { out = DirectChannel(c.WS, c.User.ID, other.Int("id")) })
		return out
	}, api.Area("chat"))

	// ---------- managing channels ----------
	api.Route("POST", "/api/chat/channels", func(c *api.Ctx) any {
		assertManager(c.User)
		b := c.Body()
		withDefault := util.Obj{"everyone": false}
		for k, v := range b {
			withDefault[k] = v
		}
		f := channelFields(withDefault)
		if f.name == "" {
			util.Fail(400, "Give the channel a name")
		}
		if nameTaken(c.WS, f.name, nil) {
			util.Fail(409, "#{name} already exists", map[string]any{"name": f.name})
		}
		// A members value that is not a list fails.
		var list []any
		if b.Truthy("members") {
			arr, ok := b.Get("members").([]any)
			if !ok {
				panic("TypeError: (b.members || []).filter is not a function")
			}
			for _, m := range arr {
				if mm, ok := m.(map[string]any); ok && util.JSNumber(mm["user_id"]) == float64(c.User.ID) {
					continue
				} else if m == nil {
					panic("TypeError: Cannot read properties of null (reading 'user_id')")
				}
				list = append(list, m)
			}
		}
		// Whoever creates the channel is in it (even without putting themselves in the list).
		list = append(list, map[string]any{"user_id": float64(c.User.ID), "can_write": true})
		var id int64
		c.WS.Tx(func() {
			id = c.WS.Exec("INSERT INTO chat_channels (name, everyone, created_by, created_at) VALUES (?, ?, ?, ?)", f.name, f.everyone, c.User.ID, util.Now()).LastInsertID
			setMembers(c.WS, id, list)
		})
		return map[string]any{"id": id}
	}, api.Area("chat"))

	api.Route("PATCH", "/api/chat/channels/:id", func(c *api.Ctx) any {
		assertManager(c.User)
		ch := c.WS.Get("SELECT * FROM chat_channels WHERE id = ? AND deleted_at IS NULL AND direct = 0", util.Num(c.Params["id"]))
		if ch == nil {
			util.Fail(404, "Channel not found")
		}
		b := c.Body()
		f := channelFields(b)
		if f.hasName && nameTaken(c.WS, f.name, ch.Get("id")) {
			util.Fail(409, "#{name} already exists", map[string]any{"name": f.name})
		}
		c.WS.Tx(func() {
			// In the body's order, as Object.entries(f): name first, then everyone.
			if f.hasName {
				c.WS.Exec("UPDATE chat_channels SET name = ? WHERE id = ?", f.name, ch.Get("id"))
			}
			if f.hasEveryone {
				c.WS.Exec("UPDATE chat_channels SET everyone = ? WHERE id = ?", f.everyone, ch.Get("id"))
			}
			if b.Has("members") {
				setMembers(c.WS, ch.Int("id"), b.Array("members"))
			}
		})
		return nil
	}, api.Area("chat"))

	api.Route("DELETE", "/api/chat/channels/:id", func(c *api.Ctx) any {
		assertManager(c.User)
		ch := c.WS.Get("SELECT * FROM chat_channels WHERE id = ? AND deleted_at IS NULL AND direct = 0", util.Num(c.Params["id"]))
		if ch == nil {
			util.Fail(404, "Channel not found")
		}
		c.WS.Exec("UPDATE chat_channels SET deleted_at = ? WHERE id = ?", util.Now(), ch.Get("id"))
		return nil
	}, api.Area("chat"))
}
