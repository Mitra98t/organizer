package accounts

// The one test of test/bots.test.js that ran against the Go server and talks to it over HTTP. The others were the
// Node server's bots (skipped with Go: the personal agents replace them, go/internal/agents) or unit tests of the
// Node CLI's modules (cli/lib/cmd-agent.js: botStreak, explainRefs), which go away with the CLI.

import (
	"fmt"
	"testing"

	. "organizer/contract"
)

func TestBots(t *testing.T) {
	t.Parallel()
	srv := Start(t, Opts{})

	t.Run("tokens of a person can be bound to one workspace too", func(t *testing.T) {
		// A second workspace (in the JS file the first test made it).
		if len(srv.JSON(t, "GET", "/me", nil).List("workspaces")) < 2 {
			a := srv.JSON(t, "GET", "/me", nil).Get("workspace", "id")
			srv.JSON(t, "POST", "/workspaces", map[string]any{"name": "Lab B"})
			srv.JSON(t, "POST", fmt.Sprintf("/workspaces/%v/switch", a), nil)
		}
		ids := Pluck(srv.JSON(t, "GET", "/me", nil).Get("workspaces"), "id")
		a, b := ids[0], ids[1]
		tok := srv.JSON(t, "POST", "/tokens", map[string]any{"name": "script", "workspace": a})
		Equal(t, tok.Get("workspace_id"), a)
		token := tok.Str("token")
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Token(token), WS(b)).Status, 403)
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Token(token)).Status, 200)
		Equal(t, Pluck(srv.JSON(t, "GET", "/workspaces", nil, Token(token)).Body, "id"), []any{a})
		// An unbound one still works everywhere.
		free := srv.JSON(t, "POST", "/tokens", map[string]any{"name": "all"}).Str("token")
		Equal(t, srv.JSON(t, "GET", "/sync", nil, Token(free), WS(b)).Status, 200)
	})

	// In the JS file a bot's test (skipped with Go): sharing a whole topic is not about bots, and nothing else
	// covered it on the Go server. Here with a person, anna, in the bot's place: the same assertions.
	t.Run("a whole mail topic shared: all its conversations, also those that join it later", func(t *testing.T) {
		annaP := srv.AddUser(t, "anna")
		anna := Cookie(annaP.Cookie)
		sync := func(as ...Opt) Res { t.Helper(); return srv.JSON(t, "GET", "/sync", nil, as...) }
		incoming := func(id, subject, body string) float64 {
			t.Helper()
			return srv.JSON(t, "POST", "/mail/incoming", map[string]any{"message_id": "<" + id + "@maker.example>", "from": "Bruno <bruno@maker.example>",
				"to": "fede@lab.example", "subject": subject, "body": body, "inbox": true}).Num("thread")
		}
		has := func(list []any, ids ...float64) int {
			n := 0
			for _, x := range list {
				for _, id := range ids {
					if Path(x, "id") == id {
						n++
					}
				}
			}
			return n
		}
		a := incoming("tp1", "Enclosure for the rover", "First drawing attached.")
		b := incoming("tp2", "Rover enclosure: colours", "Grey or black?")
		topic := Find(sync().Get("mailThreads"), "id", a)["topic_id"]
		me := srv.User["id"]
		Equal(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/mailtopic/%v", topic), map[string]any{"users": []any{me}}, anna).Status, 403, "only its owner shares it")

		Equal(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/mailtopic/%v", topic), map[string]any{"users": []any{annaP.ID}}).Status, 204)
		s := sync(anna)
		True(t, has(s.List("mailThreads"), a) == 1, "the topic's conversation is shared")
		Equal(t, has(s.List("mailThreads"), b), 0, "another topic stays private")
		shared := false
		for _, x := range s.List("shares") {
			shared = shared || (Path(x, "kind") == "mailtopic" && Path(x, "obj_id") == topic && Path(x, "user_id") == annaP.ID)
		}
		True(t, shared, "the share is in sync")
		told := false
		for _, n := range srv.JSON(t, "GET", "/notifications?unread=1", nil, anna).List() {
			told = told || Path(n, "url") == fmt.Sprintf("#/t/%v", topic)
		}
		True(t, told, "anna is told")
		// A conversation moved into the topic later: shared too; the search finds it.
		Equal(t, srv.JSON(t, "PATCH", fmt.Sprintf("/mail/threads/%v", b), map[string]any{"topic": topic}).Get("topic"), topic)
		s = sync(anna)
		True(t, has(s.List("mailThreads"), b) == 1, "the conversation moved in is shared")
		Equal(t, srv.JSON(t, "GET", fmt.Sprintf("/mail/threads/%v", b), nil, anna).Get("messages", 0, "body"), "Grey or black?")
		Equal(t, srv.JSON(t, "GET", "/mail/search?q=colours", nil, anna).Body, []any{b})
		// Read only, as a conversation shared by itself.
		Equal(t, srv.JSON(t, "PATCH", fmt.Sprintf("/mail/threads/%v", b), map[string]any{"archived": true}, anna).Status, 404)
		// [[topic:ID]]: a link to the whole topic. Its name for whoever sees it, "not shared" for the others; the
		// topic knows where it is mentioned.
		ref := func(as ...Opt) any {
			t.Helper()
			return srv.JSON(t, "POST", "/refs", map[string]any{"refs": []any{[]any{"topic", topic}}}, as...).Get(fmt.Sprintf("topic:%v", topic))
		}
		Equal(t, ref(), map[string]any{"status": "ok", "title": "Enclosure for the rover", "threads": 2})
		Equal(t, ref(anna), map[string]any{"status": "ok", "title": "Enclosure for the rover", "threads": 2})
		cite := srv.JSON(t, "POST", "/entries", map[string]any{"text": fmt.Sprintf("send the enclosure files, see [[topic:%v]]", topic)}).Get("id")
		Equal(t, Pluck(srv.JSON(t, "GET", fmt.Sprintf("/backlinks/topic/%v", topic), nil).Body, "id"), []any{cite})
		// No longer shared: gone; everyone (+all) works the same.
		Equal(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/mailtopic/%v", topic), map[string]any{"users": []any{}}).Status, 204)
		Equal(t, Path(ref(anna), "status"), "hidden")
		Equal(t, srv.JSON(t, "POST", "/refs", map[string]any{"refs": []any{[]any{"topic", 999999}}}).Get("topic:999999", "status"), "gone")
		Equal(t, has(sync(anna).List("mailThreads"), a, b), 0)
		Equal(t, srv.JSON(t, "PUT", fmt.Sprintf("/shares/mailtopic/%v", topic), map[string]any{"users": []any{}, "all": true}).Status, 204)
		Equal(t, has(sync(anna).List("mailThreads"), a, b), 2)
		Equal(t, Find(sync().Get("mailTopics"), "id", topic)["shared_all"], 1)
	})
}
