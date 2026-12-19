package mail

// Contract: the workspace chat (channels, messages, read markers, private chats) and notifications (the bell, read,
// opened, push subscriptions). (test/contract-chat.test.js)

import (
	"fmt"
	"math"
	"sort"
	"testing"

	. "organizer/contract"
)

var (
	chatMessageKeys  = []string{"channel_id", "created_at", "edited_at", "id", "text", "user_id"}
	channelKeys      = []string{"can_write", "direct", "everyone", "id", "member", "members", "muted", "name", "read_id", "unread"}
	notificationKeys = []string{"actor_id", "body", "created_at", "id", "kind", "read_at", "title", "url", "workspace_id"}
)

func TestChat(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})
	anna := srv.AddUser(t, "anna")
	marco := srv.AddUser(t, "marco")
	fedeID := srv.User["id"].(float64)
	req := func(t *testing.T, method, p string, body any, opts ...Opt) Res {
		t.Helper()
		return srv.JSON(t, method, p, body, opts...)
	}
	sync := func(t *testing.T, cookie ...string) Res {
		t.Helper()
		c := srv.Cookie
		if len(cookie) > 0 {
			c = cookie[0]
		}
		return req(t, "GET", "/sync", nil, Cookie(c))
	}
	// say writes a message (channel nil: the first one; cookie "": fede).
	say := func(t *testing.T, text string, channel any, cookie string) Res {
		t.Helper()
		b := map[string]any{"text": text}
		if channel != nil {
			b["channel"] = channel
		}
		if cookie == "" {
			cookie = srv.Cookie
		}
		r := req(t, "POST", "/chat", b, Cookie(cookie))
		if r.Status != 200 {
			t.Fatalf("say %q: %d %s", text, r.Status, r.Bytes)
		}
		return r
	}
	channelOf := func(s Res, id any) map[string]any { return Find(s.Get("chatChannels"), "id", id) }

	t.Run("messages: written in the first channel, read back in order, before/after, edited and deleted", func(t *testing.T) {
		general := sync(t).Obj("chatChannels", 0)
		HasKeys(t, general, channelKeys, "chatChannels[]")
		Equal(t, []any{general["name"], general["everyone"], general["direct"], general["member"], general["can_write"]}, []any{"general", 1, 0, true, 1})

		first := say(t, "good morning", nil, "")
		HasKeys(t, first.Body, []string{"channel_id", "id"})
		Equal(t, first.Get("channel_id"), general["id"])
		second := say(t, "the rover leaves on Monday", "general", anna.Cookie) // by name
		third := say(t, "ok", general["id"], marco.Cookie)                     // by id

		all := req(t, "GET", fmt.Sprintf("/chat?channel=%v", general["id"]), nil)
		for _, m := range all.List() {
			HasKeys(t, m, chatMessageKeys, "chat[]")
		}
		Equal(t, ids(all.Body), []any{first.Get("id"), second.Get("id"), third.Get("id")})
		m := all.Obj(1)
		Equal(t, []any{m["user_id"], m["text"], m["edited_at"]}, []any{anna.ID, "the rover leaves on Monday", nil})
		True(t, IsISO(m["created_at"]), "created_at")
		Equal(t, ids(req(t, "GET", fmt.Sprintf("/chat?channel=general&before=%v&limit=1", third.Get("id")), nil).Body), []any{second.Get("id")})
		Equal(t, ids(req(t, "GET", fmt.Sprintf("/chat?after=%v", first.Get("id")), nil).Body), []any{second.Get("id"), third.Get("id")})
		chat := ids(sync(t).Get("chat"))
		if len(chat) >= 3 {
			chat = chat[len(chat)-3:]
		}
		Equal(t, chat, []any{first.Get("id"), second.Get("id"), third.Get("id")})

		// Edited only by its author.
		Equal(t, req(t, "PATCH", fmt.Sprintf("/chat/%v", second.Get("id")), map[string]any{"text": "the rover leaves on Tuesday"}, Cookie(anna.Cookie)).Status, 204)
		edited := req(t, "GET", fmt.Sprintf("/chat?after=%v", first.Get("id")), nil).Obj(0)
		Equal(t, edited["text"], "the rover leaves on Tuesday")
		True(t, IsISO(edited["edited_at"]), "edited_at")
		IsError(t, req(t, "PATCH", fmt.Sprintf("/chat/%v", second.Get("id")), map[string]any{"text": "mine now"}), 403, "You can only edit your own messages")
		IsError(t, req(t, "PATCH", fmt.Sprintf("/chat/%v", second.Get("id")), map[string]any{"text": " "}, Cookie(anna.Cookie)), 400, "The message cannot be empty")
		IsError(t, req(t, "POST", "/chat", map[string]any{"text": ""}), 400, "Write something")
		// Deleted: by its author, or by an admin; not by another member.
		IsError(t, req(t, "DELETE", fmt.Sprintf("/chat/%v", second.Get("id")), nil, Cookie(marco.Cookie)), 403, "You can only delete your own messages")
		Equal(t, req(t, "DELETE", fmt.Sprintf("/chat/%v", third.Get("id")), nil, Cookie(marco.Cookie)).Status, 204)
		Equal(t, req(t, "DELETE", fmt.Sprintf("/chat/%v", second.Get("id")), nil).Status, 204) // fede is admin
		Equal(t, req(t, "GET", fmt.Sprintf("/chat?after=%v", first.Get("id")), nil).Body, []any{})
		IsError(t, req(t, "DELETE", fmt.Sprintf("/chat/%v", second.Get("id")), nil), 404, "Message not found")
		IsError(t, req(t, "GET", "/chat?channel=nowhere", nil), 404, "Channel not found")
	})

	t.Run("unread and read markers: per channel, never going back; muted channels", func(t *testing.T) {
		general := sync(t).Get("chatChannels", 0, "id")
		say(t, "one for anna", general, marco.Cookie)
		last := say(t, "two for anna", general, marco.Cookie).Get("id")
		s := sync(t, anna.Cookie)
		Equal(t, s.Get("chatChannels", 0, "unread"), 2)
		Equal(t, s.Get("chatUnread"), 2)
		Equal(t, req(t, "POST", "/chat/read", map[string]any{"id": last, "channel": general}, Cookie(anna.Cookie)).Status, 204)
		s = sync(t, anna.Cookie)
		Equal(t, []any{s.Get("chatChannels", 0, "unread"), s.Get("chatChannels", 0, "read_id"), s.Get("chatUnread")}, []any{0, last, 0})
		// Never back: an older id changes nothing.
		req(t, "POST", "/chat/read", map[string]any{"id": 1, "channel": general}, Cookie(anna.Cookie))
		Equal(t, sync(t, anna.Cookie).Get("chatChannels", 0, "read_id"), last)
		IsError(t, req(t, "POST", "/chat/read", map[string]any{"id": -1}, Cookie(anna.Cookie)), 400, "Invalid message")

		// Muted: no notification for every message, mentions still arrive.
		Equal(t, req(t, "POST", fmt.Sprintf("/chat/channels/%v/mute", general), map[string]any{"muted": true}, Cookie(anna.Cookie)).Status, 204)
		Equal(t, sync(t, anna.Cookie).Get("chatChannels", 0, "muted"), 1)
		before := sync(t, anna.Cookie).Get("notifUnread")
		say(t, "nothing for anna", general, marco.Cookie)
		Equal(t, sync(t, anna.Cookie).Get("notifUnread"), before)
		say(t, "this one is for +anna", general, marco.Cookie)
		n := req(t, "GET", "/notifications?unread=1", nil, Cookie(anna.Cookie)).Obj(0)
		Equal(t, []any{n["kind"], n["title"], n["url"]}, []any{"mention", "marco mentioned you in #general", fmt.Sprintf("#/chat?c=%v", general)})
		req(t, "POST", fmt.Sprintf("/chat/channels/%v/mute", general), map[string]any{"muted": false}, Cookie(anna.Cookie))
		// Reading the channel reads its notifications too.
		top := req(t, "GET", fmt.Sprintf("/chat?channel=%v&limit=1", general), nil).Get(0, "id")
		req(t, "POST", "/chat/read", map[string]any{"id": top, "channel": general}, Cookie(anna.Cookie))
		for _, x := range filter(req(t, "GET", "/notifications", nil, Cookie(anna.Cookie)).Body, func(x map[string]any) bool {
			return x["url"] == fmt.Sprintf("#/chat?c=%v", general)
		}) {
			True(t, x["read_at"] != nil, "the channel's notifications are read: ", x["id"])
		}
	})

	t.Run("channels: made by who manages them, with their people (some only reading), renamed, deleted", func(t *testing.T) {
		IsError(t, req(t, "POST", "/chat/channels", map[string]any{"name": "lab"}, Cookie(anna.Cookie)), 403, "You are not allowed to manage channels")
		made := req(t, "POST", "/chat/channels", map[string]any{"name": "#lab",
			"members": []any{map[string]any{"user_id": anna.ID, "can_write": true}, map[string]any{"user_id": marco.ID, "can_write": false}}})
		HasKeys(t, made.Body, []string{"id"})
		lab := made.Get("id")
		IsError(t, req(t, "POST", "/chat/channels", map[string]any{"name": "LAB"}), 409, "#LAB already exists")
		IsError(t, req(t, "POST", "/chat/channels", map[string]any{"name": " "}), 400, "Give the channel a name")

		c := channelOf(sync(t), lab)
		Equal(t, []any{c["name"], c["everyone"], c["member"], c["can_write"]}, []any{"lab", 0, true, 1})
		// The creator is in it even without putting themselves in the list.
		members := pick(c["members"], "user_id", "can_write")
		sort.Slice(members, func(i, j int) bool { return members[i][0].(float64) < members[j][0].(float64) })
		want := [][]any{{fedeID, 1}, {anna.ID, 1}, {marco.ID, 0}}
		sort.Slice(want, func(i, j int) bool { return want[i][0].(float64) < want[j][0].(float64) })
		Equal(t, members, want)
		for _, m := range objs(c["members"]) {
			Equal(t, Keys(m), []string{"can_write", "user_id"})
		}
		// marco reads, does not write.
		c = channelOf(sync(t, marco.Cookie), lab)
		Equal(t, []any{c["member"], c["can_write"]}, []any{true, 0})
		IsError(t, req(t, "POST", "/chat", map[string]any{"text": "hello", "channel": lab}, Cookie(marco.Cookie)), 403, "In #lab you can only read")
		say(t, "lab is open", lab, anna.Cookie)

		Equal(t, req(t, "PATCH", fmt.Sprintf("/chat/channels/%v", lab), map[string]any{"name": "workshop", "members": []any{map[string]any{"user_id": anna.ID}}}).Status, 204)
		Equal(t, channelOf(sync(t, anna.Cookie), lab)["name"], "workshop")
		// marco is out: he does not see it any more.
		True(t, channelOf(sync(t, marco.Cookie), lab) == nil, "marco does not see it")
		IsError(t, req(t, "GET", fmt.Sprintf("/chat?channel=%v", lab), nil, Cookie(marco.Cookie)), 404, "Channel not found")
		IsError(t, req(t, "PATCH", fmt.Sprintf("/chat/channels/%v", lab), map[string]any{"name": "general"}), 409, "#general already exists")
		IsError(t, req(t, "PATCH", fmt.Sprintf("/chat/channels/%v", lab), map[string]any{"name": "x"}, Cookie(anna.Cookie)), 403, "You are not allowed to manage channels")

		// Who has the "channels" permission manages them too.
		req(t, "PATCH", fmt.Sprintf("/admin/users/%v", anna.ID), map[string]any{"perms": map[string]any{"canali": "write"}})
		Equal(t, sync(t, anna.Cookie).Get("canManageChannels"), true)
		Equal(t, req(t, "DELETE", fmt.Sprintf("/chat/channels/%v", lab), nil, Cookie(anna.Cookie)).Status, 204)
		True(t, channelOf(sync(t), lab) == nil, "the channel is gone")
		IsError(t, req(t, "DELETE", fmt.Sprintf("/chat/channels/%v", lab), nil), 404, "Channel not found")
		req(t, "PATCH", fmt.Sprintf("/admin/users/%v", anna.ID), map[string]any{"perms": nil})
	})

	t.Run("private chats: made the first time, the same afterwards, seen only by the two", func(t *testing.T) {
		dm := req(t, "POST", "/chat/direct", map[string]any{"user_id": anna.ID})
		HasKeys(t, dm.Body, []string{"id", "name"})
		Equal(t, dm.Get("name"), fmt.Sprintf("dm-%v-%v", math.Min(fedeID, anna.ID), math.Max(fedeID, anna.ID)))
		Equal(t, req(t, "POST", "/chat/direct", map[string]any{"user_id": fedeID}, Cookie(anna.Cookie)).Body, dm.Body)
		c := channelOf(sync(t, anna.Cookie), dm.Get("id"))
		Equal(t, []any{c["direct"], c["everyone"], c["can_write"]}, []any{1, 0, 1})
		// Not even an admin (fede manages channels) sees someone else's: marco's with anna.
		theirs := req(t, "POST", "/chat/direct", map[string]any{"user_id": anna.ID}, Cookie(marco.Cookie)).Get("id")
		True(t, channelOf(sync(t), theirs) == nil, "fede does not see marco's chat with anna")
		// A message there is for the other one: a mention.
		say(t, "can you call me?", dm.Get("id"), "")
		n := req(t, "GET", "/notifications?unread=1", nil, Cookie(anna.Cookie)).Obj(0)
		Equal(t, []any{n["kind"], n["title"]}, []any{"mention", "fede wrote to you"})
		IsError(t, req(t, "POST", "/chat/direct", map[string]any{"user_id": fedeID}), 400, "A private chat is with someone else")
		IsError(t, req(t, "POST", "/chat/direct", map[string]any{"user_id": 999999}), 404, "Person not found")
	})

	t.Run("notifications: the list, read by ids, by url, all; opened from the system notification", func(t *testing.T) {
		// Three notifications for marco.
		req(t, "POST", "/entries", map[string]any{"text": "check the wiring +marco"})
		req(t, "POST", "/entries", map[string]any{"text": "order screws ++marco"})
		say(t, "ping +marco", nil, "")
		list := req(t, "GET", "/notifications", nil, Cookie(marco.Cookie))
		for _, n := range list.List() {
			HasKeys(t, n, notificationKeys, "notifications[]")
		}
		l := objs(list.Body)
		if !True(t, len(l) >= 3, "at least 3 notifications") {
			return
		}
		for i := 1; i < len(l); i++ {
			True(t, l[i]["id"].(float64) < l[i-1]["id"].(float64), "newest first")
		}
		chat, assigned, shared := l[0], l[1], l[2]
		Equal(t, []any{chat["kind"], assigned["title"], shared["title"]}, []any{"mention", "fede assigned you a todo", "fede shared a todo with you"})
		Equal(t, shared["actor_id"], fedeID)
		_, isNum := shared["workspace_id"].(float64)
		True(t, isNum, "workspace_id is a number")
		Equal(t, len(req(t, "GET", "/notifications?limit=1", nil, Cookie(marco.Cookie)).List()), 1)

		// Opened from the system notification: where it leads; it is read.
		open := req(t, "GET", fmt.Sprintf("/notifications/%v", shared["id"]), nil, Cookie(marco.Cookie))
		Equal(t, open.Body, map[string]any{"id": shared["id"], "workspace_id": shared["workspace_id"], "url": shared["url"]})
		IsError(t, req(t, "GET", fmt.Sprintf("/notifications/%v", shared["id"]), nil), 404, "Notification not found") // not fede's
		Equal(t, req(t, "POST", "/notifications/read", map[string]any{"ids": []any{assigned["id"]}}, Cookie(marco.Cookie)).Status, 204)
		req(t, "POST", "/notifications/read", map[string]any{"url": chat["url"]}, Cookie(marco.Cookie))
		unread := ids(req(t, "GET", "/notifications?unread=1", nil, Cookie(marco.Cookie)).Body)
		for _, id := range []any{shared["id"], assigned["id"], chat["id"]} {
			for _, u := range unread {
				True(t, u != id, "read: ", id)
			}
		}
		req(t, "POST", "/notifications/read", map[string]any{"all": true}, Cookie(marco.Cookie))
		Equal(t, req(t, "GET", "/notifications?unread=1", nil, Cookie(marco.Cookie)).Body, []any{})
		Equal(t, sync(t, marco.Cookie).Get("notifUnread"), 0)
	})

	t.Run("push: the public key, subscriptions of a device, a test notification", func(t *testing.T) {
		key := req(t, "GET", "/push/key", nil)
		HasKeys(t, key.Body, []string{"key"})
		Match(t, key.Str("key"), `^[\w-]{80,}$`) // a P-256 public key, base64url
		IsError(t, req(t, "POST", "/push/test", nil), 409, "No device with notifications turned on")
		IsError(t, req(t, "POST", "/push/subscribe", map[string]any{"endpoint": "http://insecure.example/x", "keys": map[string]any{"p256dh": "a", "auth": "b"}}),
			400, "Invalid subscription")
		// A device that cannot be reached here (nothing listens): the subscription is kept, sending fails quietly.
		endpoint := "https://127.0.0.1:9/push/device-1"
		Equal(t, req(t, "POST", "/push/subscribe", map[string]any{"endpoint": endpoint, "keys": map[string]any{"p256dh": "BPk", "auth": "c2VjcmV0"}}).Status, 204)
		Equal(t, sync(t).Get("pushDevices"), 1)
		Equal(t, req(t, "POST", "/push/test", nil).Body, map[string]any{"devices": 1})
		Equal(t, req(t, "POST", "/push/unsubscribe", map[string]any{"endpoint": endpoint}).Status, 204)
		Equal(t, sync(t).Get("pushDevices"), 0)
	})
}
