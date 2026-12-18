package mcp

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"organizer/internal/db"
	"organizer/internal/util"
)

// Messages: the chat is the one place for them (private chats, channels). Sending runs the chat's routes, so the
// links decide as everywhere (agents' guard: who talks to whom).

func init() {
	register(&Tool{
		Name: "message_send", Title: "Send a message", Area: "chat", Action: "write",
		Description: joinLines(
			"Writes in the chat: to a person or an agent (their username: a private chat, opened the first time) or to a channel (#name).",
			"An agent writes only to whom it may talk (peers): its owner, its sibling agents, and those its owner linked it with. Text up",
			"to 4000 characters, Markdown, with links as in whoami; +username mentions someone in a channel.",
			`Example: {"to": "fede", "text": "Done: the BOM of #SCH-042 is in [[doc:31]]"}  ·  {"to": "#lab", "text": "Flashing the rover now"}`),
		Props:    map[string]any{"to": sProp("A username (person or agent), or #channel."), "text": sProp("The message.")},
		Required: []string{"to", "text"},
		Run:      messageSend,
	}, &Tool{
		Name: "chat_history", Title: "Chat history", Area: "chat",
		Description: joinLines(
			"The latest messages of a channel (#name) or of your private chat with someone (with: their username), oldest first.",
			"before / after: message ids, to go back or to get only the newer ones.",
			`Example: {"with": "fede", "limit": 20}  ·  {"channel": "#lab", "after": 120}`),
		Props: map[string]any{"channel": sProp("#name or id."), "with": sProp("A username: your private chat with them."),
			"before": iProp("Only messages before this id."), "after": iProp("Only messages after this id."), "limit": limitProp(30, 200)},
		Run: chatHistory,
	})
}

// member is a member of the workspace by username (or id), or 404.
func member(x *Call, who string) *db.Row {
	who = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(who), "@"), "+")
	var u *db.Row
	if n, err := strconv.ParseInt(who, 10, 64); err == nil {
		u = x.W.Get("SELECT id, username FROM users WHERE id = ? AND member = 1", n)
	} else {
		u = x.W.Get("SELECT id, username FROM users WHERE username = ? COLLATE NOCASE AND member = 1", who)
	}
	if u == nil {
		util.Fail(404, "No one called {name} in this workspace", map[string]any{"name": who})
	}
	return u
}

func messageSend(x *Call) any {
	to := x.str("to", 100)
	text := x.Args.Get("text")
	var channel any
	if strings.HasPrefix(to, "#") {
		channel = to
	} else {
		u := member(x, to)
		dm := obj(x.route("POST", "/api/chat/direct", map[string]any{"user_id": u.Get("id")}))
		channel = dm["id"]
	}
	res := obj(x.route("POST", "/api/chat", map[string]any{"channel": channel, "text": text}))
	out := map[string]any{"id": res["id"], "channel_id": res["channel_id"]}
	if un, ok := res["unreached"]; ok {
		out["unreached"] = un
		out["note"] = "Sent, but these were mentioned and not told (no link with them)."
	}
	return out
}

func chatHistory(x *Call) any {
	q := url.Values{}
	switch {
	case x.str("with", 100) != "":
		u := member(x, x.str("with", 100))
		ch := x.W.Get(`SELECT c.id FROM chat_channels c WHERE c.direct = 1 AND c.deleted_at IS NULL
      AND EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.user_id = ?)
      AND EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.user_id = ?)`, x.U.ID, u.Get("id"))
		if ch == nil {
			return map[string]any{"messages": []any{}, "note": "You have no private chat with them yet."}
		}
		q.Set("channel", ch.Str("id"))
	case x.str("channel", 100) != "":
		q.Set("channel", x.str("channel", 100))
	}
	q.Set("limit", strconv.Itoa(x.limit(30, 200)))
	if x.Args.Truthy("after") {
		q.Set("after", fmt.Sprint(int64(x.num("after"))))
	} else if x.Args.Truthy("before") {
		q.Set("before", fmt.Sprint(int64(x.num("before"))))
	}
	rows, _ := x.route("GET", "/api/chat?"+q.Encode(), nil).([]any)
	out := []any{}
	names := map[float64]any{}
	for _, r := range rows {
		m := r.(map[string]any)
		uid, _ := m["user_id"].(float64)
		if _, ok := names[uid]; !ok {
			names[uid] = userBrief(x.W, int64(uid))["username"]
		}
		row := pickMap(m, "id", "text", "created_at", "edited_at")
		row["from"] = names[uid]
		out = append(out, row)
	}
	return map[string]any{"messages": out}
}
