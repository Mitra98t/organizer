package accounts

// Contract: GET /api/sync, the one answer the app reads everything from, and GET /api/events, the stream that tells
// it to read again. The top-level keys and the keys of every kind of object are fixed here: an admin and a member
// with restricted permissions get the same keys; what they cannot read comes empty. (test/contract-sync.test.js)
//
// The JS file had two sets of keys: Node 0.35's bots and the Go server's personal agents. Only the agents' are here
// (the bots' were the Node server's only).

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	. "organizer/contract"
)

var SYNC_KEYS = []string{
	"agentApprovals", "agentLinks", "agentRules", "agentTasks", "agents", "accessFailed", "attachments", "canManageChannels",
	"categoryColors", "chat", "chatChannels", "chatUnread", "contacts", "customDocKinds", "docKinds", "docNotes", "docs", "entries",
	"entryDeps", "entryItems", "entryProjects", "feedbackOpen", "folders", "itemAliases", "itemLinks", "itemVersions", "items", "logs",
	"mailExt", "mailExtVersion", "mailIgnore", "mailMsgs", "mailThreads", "mailTopics", "me", "memberPerms", "myAddresses",
	"notifUnread", "notifications", "onboarded", "perms", "projectItems", "projectTrees", "projects", "pushDevices", "releaseItems",
	"releases", "rev", "shares", "threadLinks", "topicLinks", "tourWs", "trashCount", "users", "workspace", "workspaces",
}

// The keys of each kind of object in the lists of /api/sync.
var SHAPES = map[string][]string{
	"users":      {"bot", "bot_owner", "id", "is_admin", "member", "name", "username"},
	"workspaces": {"id", "name", "role", "tour"},
	"projects": {"created_at", "created_by", "deleted_at", "deleted_by", "hue", "id", "name", "notes", "parent_id", "private", "shared_all",
		"status", "tag", "updated_at"},
	"entries": {"archived_at", "assignee_id", "awaiting_reply", "client_id", "contact", "created_at", "created_by", "deleted_at", "deleted_by",
		"done_at", "due", "eventually", "id", "kind", "mail_cc", "mail_subject", "mail_thread", "notes", "parent_id", "pinned", "private",
		"project_id", "reply_to", "shared_all", "thread_id", "title", "updated_at"},
	"logs":       {"created_at", "entry_id", "id", "system", "text", "user_id"},
	"entryDeps":  {"after_id", "entry_id"},
	"entryItems": {"entry_id", "item_id"},
	"items": {"category", "code", "created_at", "created_by", "deleted_at", "deleted_by", "firmware", "head", "id", "location", "name", "notes",
		"qty", "status", "updated_at", "url"},
	"itemVersions":  {"created_at", "created_by", "history_id", "id", "item_id", "note", "tag"},
	"releases":      {"created_at", "created_by", "id", "item_id", "name", "notes"},
	"releaseItems":  {"code", "item_id", "release_id", "tag", "version_id"},
	"projectTrees":  {"item_id", "project_id"},
	"itemAliases":   {"code", "item_id"},
	"itemLinks":     {"child_id", "parent_id"},
	"entryProjects": {"entry_id", "project_id"},
	"projectItems":  {"item_id", "project_id"},
	"docs": {"created_at", "created_by", "filename", "folder_id", "folder_path", "id", "item_id", "kind", "label", "mime", "sha256", "size",
		"url", "version"},
	"folders": {"can_write", "created_at", "created_by", "host", "id", "name", "online", "shared_all"},
	"contacts": {"company", "created_at", "created_by", "deleted_at", "deleted_by", "email", "hue", "id", "name", "notes", "phone", "role",
		"shared_all", "timeslot", "updated_at"},
	"categoryColors": {"hue", "name"},
	"docNotes": {"created_at", "created_by", "deleted_at", "deleted_by", "doc_id", "id", "marks", "page", "quote", "resolved_at", "shared_all",
		"text", "updated_at", "x", "y", "z"},
	"shares":      {"kind", "obj_id", "user_id"},
	"attachments": {"doc_id", "entry_id", "filename", "id", "mime", "size"},
	"agents":      {"created_at", "description", "id", "name", "owner_id", "paused", "perms", "policy", "username", "vendor"},
	"agentTasks": {"active", "agent_id", "auto", "channel_id", "created_at", "created_by", "description", "due", "id", "last_run_at", "last_status",
		"owner_id", "parent_id", "priority", "result", "run_now", "schedule", "status", "title", "updated_at"},
	"agentLinks":     {"agent_id", "consent_at", "consent_by", "created_at", "created_by", "direction", "id", "owner_id", "peer_id", "peer_kind", "status"},
	"agentApprovals": {"action", "agent_id", "created_at", "decided_at", "decided_by", "id", "key", "status", "used_at", "what"},
	"notifications":  {"actor_id", "body", "created_at", "id", "kind", "read_at", "title", "url", "workspace_id"},
	"mailTopics":     {"created_at", "created_by", "hue", "id", "shared_all", "starred", "title"},
	"topicLinks":     {"kind", "target_id", "topic_id"},
	"mailThreads":    {"archived_at", "created_at", "created_by", "hue", "id", "last_at", "shared_all", "starred", "subject", "topic_id"},
	"mailMsgs": {"cc", "date", "direction", "entry_id", "from_addr", "has_att", "id", "in_reply_to", "message_id", "read_at", "refs", "snippet",
		"subject", "thread_id", "to_addr"},
	"threadLinks":  {"auto", "kind", "manual", "target_id", "thread_id"},
	"chatChannels": {"can_write", "direct", "everyone", "id", "member", "members", "muted", "name", "read_id", "unread"},
	"chat":         {"channel_id", "created_at", "edited_at", "id", "text", "user_id"},
}

// The lists of plain values.
var STRINGS = []string{"docKinds", "customDocKinds", "myAddresses", "mailIgnore"}

// sortedShapes is SHAPES' keys in order, for stable messages.
func sortedShapes() []string {
	k := make([]string, 0, len(SHAPES))
	for x := range SHAPES {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func TestSync(t *testing.T) {
	t.Parallel()
	// Every kind of object of the workspace, so that each list of /api/sync has at least one.
	srv := Start(t, Opts{})
	anna := srv.AddUser(t, "anna")
	tbToken := srv.Token(t, "thunderbird", "", nil) // fede's token for the Thunderbird extension
	ok := func(r Res, what string) Res {
		t.Helper()
		if r.Status >= 300 {
			t.Fatalf("%s: %d %s", what, r.Status, r.Bytes)
		}
		return r
	}
	json := func(method, p string, body any, opts ...Opt) Res {
		t.Helper()
		return srv.JSON(t, method, p, body, opts...)
	}

	rover := ok(json("POST", "/projects", map[string]any{"name": "Rover", "tag": "rover"}), "project").Get("id")
	ok(json("POST", "/projects", map[string]any{"name": "Bench", "tag": "bench"}), "project 2")
	flash := ok(json("POST", "/entries", map[string]any{"text": "flash fw #SCH-042 @rover @bench !tomorrow +anna"}), "entry").Get("id")
	ok(json("POST", "/entries", map[string]any{"text": fmt.Sprintf("test the board ^%v", flash)}), "waiting entry")
	ok(json("POST", fmt.Sprintf("/entries/%v/log", flash), map[string]any{"text": "tried 2.3.1"}), "log")
	offer := ok(json("POST", "/entries", map[string]any{"text": "m: offer for SCH-042 >buyer@example.com"}), "mail").Get("id")
	ok(json("POST", fmt.Sprintf("/entries/%v/attachments?name=offer.txt", offer), nil, Raw("the offer", "text/plain")), "attachment")

	sch := Find(json("GET", "/sync", nil).Get("items"), "code", "SCH-042")["id"]
	ok(json("PATCH", fmt.Sprintf("/items/%v", sch), map[string]any{"name": "Motor board", "category": "boards", "qty": 3}), "item")
	ok(json("POST", fmt.Sprintf("/items/%v/aliases", sch), map[string]any{"code": "SCH-042B"}), "alias")
	ok(json("POST", fmt.Sprintf("/items/%v/children", sch), map[string]any{"code": "MOT-001"}), "child")
	doc := ok(json("POST", fmt.Sprintf("/items/%v/docs?name=fw.bin&kind=firmware&version=1.0", sch), nil, Raw([]byte("fw"), "application/octet-stream")), "doc").Get("id")
	ok(json("POST", fmt.Sprintf("/docs/%v/notes", doc), map[string]any{"text": "check the reset pin", "page": 1, "x": 0.5, "y": 0.5}), "doc note")
	ok(json("POST", "/contacts", map[string]any{"name": "Buyer", "email": "buyer@example.com"}), "contact")
	ok(json("PUT", "/categories/color", map[string]any{"name": "boards", "hue": 120}), "category colour")
	ok(json("POST", "/doc-kinds", map[string]any{"name": "gerber"}), "doc kind")
	ok(json("POST", "/chat", map[string]any{"text": "the rover leaves on Monday +anna"}), "chat")
	ok(json("POST", fmt.Sprintf("/items/%v/versions", sch), map[string]any{}), "version")
	ok(json("POST", "/releases", map[string]any{"item_id": sch, "name": "Rover R1"}), "release")
	ok(json("POST", fmt.Sprintf("/projects/%v/trees", rover), map[string]any{"code": "SCH-042"}), "project tree")
	ok(json("POST", fmt.Sprintf("/projects/%v/items", rover), map[string]any{"code": "MOT-001"}), "project item")

	// Mail from Thunderbird: a received message in a conversation of its own, linked to the item it names.
	ok(json("POST", "/mail/incoming", map[string]any{
		"message_id": "<offer-1@example.com>", "from": "Buyer <buyer@example.com>", "to": "fede@example.com", "subject": "Offer SCH-042", "body": "Hello, the offer.",
		"date": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "inbox": true,
		"attachments": []any{map[string]any{"name": "offer.pdf", "part": "1.2", "size": 3, "type": "application/pdf"}},
	}, Token(tbToken)), "incoming mail")
	topic := json("GET", "/sync", nil).Get("mailTopics", 0, "id")
	ok(json("POST", fmt.Sprintf("/mail/topics/%v/links", topic), map[string]any{"kind": "progetto", "id": rover}), "topic link")

	ok(json("POST", "/folders", map[string]any{"name": "NAS", "host": "lab-pc", "write": true}, Token(tbToken)), "folder")

	// An agent of fede's with a task, a link to anna waiting for her consent, and a deletion waiting for fede's approval.
	ag := ok(json("POST", "/agents", map[string]any{"username": "claude", "name": "Claude", "description": "Checks the drawings", "vendor": "claude"}), "agent")
	agentToken := ag.Str("token")
	agentID := ag.Get("agent", "id")
	ok(json("POST", "/agent-tasks", map[string]any{"title": "Check the drawings of SCH-042", "agent_id": agentID, "schedule": map[string]any{"kind": "daily", "at": "08:30"}}), "agent task")
	ok(json("POST", "/agent-links", map[string]any{"agent_id": agentID, "peer_kind": "person", "peer_id": anna.ID}), "agent link")
	mine := ok(json("POST", "/entries", map[string]any{"text": "a todo of the agent"}, Token(agentToken)), "agent entry").Get("id")
	wait := json("DELETE", fmt.Sprintf("/entries/%v", mine), nil, Token(agentToken))
	if wait.Str("status") != "pending" {
		t.Fatalf("the agent's deletion: %s", wait.Bytes)
	}

	t.Run("sync for an admin: the top-level keys, their types, and the keys of every kind of object", func(t *testing.T) {
		r := srv.JSON(t, "GET", "/sync", nil)
		Equal(t, r.Status, 200)
		Match(t, r.Header.Get("Content-Type"), `^application/json`, "content-type")
		True(t, r.Header.Get("ETag") != "", "an ETag")
		s := r.Obj()
		HasKeys(t, s, SYNC_KEYS, "sync")

		// Every list has at least one object here, with exactly its keys.
		for _, k := range sortedShapes() {
			l, isList := s[k].([]any)
			True(t, isList && len(l) > 0, k, " is a non-empty list")
			for _, o := range l {
				HasKeys(t, o, SHAPES[k], k+"[]")
			}
		}
		for _, k := range STRINGS {
			l, isList := s[k].([]any)
			all := isList
			for _, x := range l {
				_, str := x.(string)
				all = all && str
			}
			True(t, all, k, ": strings")
		}

		// The single objects and values.
		HasKeys(t, s["me"], []string{"id", "is_admin", "name", "username"}, "me")
		Equal(t, s["me"], map[string]any{"id": srv.User["id"], "username": "fede", "name": "fede", "is_admin": 1})
		HasKeys(t, s["workspace"], []string{"id", "name", "role"}, "workspace")
		Equal(t, r.Get("workspace", "role"), "admin")
		Equal(t, s["perms"], nil) // admins: everything
		// memberPerms: { userId: perms | null } of every member, for admins.
		var members []string
		for _, u := range r.List("users") {
			m := u.(map[string]any)
			if m["member"] != 0.0 && m["member"] != nil && m["member"] != false {
				members = append(members, fmt.Sprint(m["id"]))
			}
		}
		sort.Strings(members)
		Equal(t, Keys(s["memberPerms"]), members, "memberPerms' keys")
		for _, p := range r.Obj("memberPerms") {
			_, isObj := p.(map[string]any)
			True(t, p == nil || isObj, "memberPerms: null or an object")
		}
		_, isNum := s["rev"].(float64)
		True(t, isNum, "rev is a number")
		for _, k := range []string{"chatUnread", "notifUnread", "pushDevices", "trashCount", "feedbackOpen", "accessFailed"} {
			_, isNum := s[k].(float64)
			True(t, isNum, k, " is a number")
		}
		for _, k := range []string{"mailExt", "onboarded", "canManageChannels"} {
			_, isBool := s[k].(bool)
			True(t, isBool, k, " is a boolean")
		}
		Equal(t, s["mailExt"], false)
		Equal(t, s["mailExtVersion"], nil)
		Equal(t, s["tourWs"], nil)
		Equal(t, s["canManageChannels"], true)
		// The built-in document kinds, the added ones before "altro" (other), always last.
		Equal(t, s["docKinds"], []any{"firmware", "datasheet", "schema", "footprint", "manuale", "foto", "gerber", "altro"})
		Equal(t, s["customDocKinds"], []any{"gerber"})

		// A few values the app relies on.
		flash := Find(s["entries"], "title", "flash fw #SCH-042")
		if !True(t, flash != nil, "the quick-bar tokens are out of the title, #CODE stays") {
			return
		}
		Equal(t, flash["kind"], "todo")
		Match(t, fmt.Sprint(flash["due"]), `^\d{4}-\d{2}-\d{2}$`, "due")
		True(t, IsISO(flash["created_at"]) && IsISO(flash["updated_at"]), "created_at, updated_at ISO")
		rover := Find(s["projects"], "tag", "rover")
		Equal(t, flash["project_id"], rover["id"]) // the first @ is the main project
		Equal(t, s["entryProjects"], []any{map[string]any{"entry_id": flash["id"], "project_id": Find(s["projects"], "tag", "bench")["id"]}})
		shared := false
		for _, x := range r.List("shares") {
			m := x.(map[string]any)
			shared = shared || (m["kind"] == "entry" && m["obj_id"] == flash["id"] && m["user_id"] == anna.ID)
		}
		True(t, shared, "the entry is shared with anna")
		sch := Find(s["items"], "code", "SCH-042")
		Equal(t, []any{sch["name"], sch["category"], sch["qty"], sch["firmware"]}, []any{"Motor board", "boards", 3, "1.0"})
		_, isNum = sch["head"].(float64)
		True(t, isNum, "head is a number")
		Equal(t, s["itemAliases"], []any{map[string]any{"item_id": sch["id"], "code": "SCH-042B"}})
		Equal(t, s["itemLinks"], []any{map[string]any{"parent_id": sch["id"], "child_id": Find(s["items"], "code", "MOT-001")["id"]}})
		Equal(t, s["categoryColors"], []any{map[string]any{"name": "boards", "hue": 120}})
		Equal(t, len(r.Str("docs", 0, "sha256")), 64)
		Equal(t, r.Get("docNotes", 0, "text"), "check the reset pin")
		Equal(t, r.Get("mailMsgs", 0, "direction"), "in")
		Equal(t, r.Get("mailMsgs", 0, "read_at"), nil)                      // a new mail is unread
		Equal(t, r.Get("mailMsgs", 0, "message_id"), "offer-1@example.com") // without the angle brackets
		linked := false
		for _, x := range r.List("threadLinks") {
			m := x.(map[string]any)
			linked = linked || (m["kind"] == "articolo" && m["target_id"] == sch["id"])
		}
		True(t, linked, "the code in the mail links the item")
		Equal(t, r.Get("folders", 0, "online"), false)
		Equal(t, r.Get("chatChannels", 0, "name"), "general")
		Equal(t, r.Get("chatChannels", 0, "everyone"), 1)
		Equal(t, r.Get("chatChannels", 0, "members"), []any{})
		HasKeys(t, s["agentRules"], []string{"areasMax", "channels", "crossOwner", "maxAgentsPerPerson"}, "agentRules")
		Equal(t, r.Get("agents", 0, "username"), "claude")
		Equal(t, r.Get("agents", 0, "policy", "scope"), "owner") // its owner gets it in full
		Equal(t, r.Get("agentTasks", 0, "schedule"), map[string]any{"kind": "daily", "at": "08:30", "days": "1234567"})
		Equal(t, r.Get("agentLinks", 0, "status"), "pending") // anna has not consented yet
		Match(t, r.Str("agentApprovals", 0, "what"), `^DELETE /api/entries/\d+$`, "approval")
		bot := false
		for _, x := range r.List("users") {
			m := x.(map[string]any)
			bot = bot || (m["username"] == "claude" && m["bot"] == 1.0 && m["bot_owner"] == srv.User["id"])
		}
		True(t, bot, "the agent is among the users, a bot owned by who made it")
	})

	t.Run("sync for a member with restricted permissions: the same keys, nothing of the areas they cannot read", func(t *testing.T) {
		// anna: no mail, chat, contacts, documents; projects and inventory only read (her todos need them).
		set := srv.JSON(t, "PATCH", fmt.Sprintf("/admin/users/%v", anna.ID), map[string]any{"perms": map[string]any{"mail": "none", "chat": "none",
			"contatti": "none", "documenti": "none", "progetti": "read", "magazzino": "read"}})
		Equal(t, set.Status, 200)
		perms := map[string]any{"voci": "write", "mail": "none", "progetti": "read", "magazzino": "read", "documenti": "none", "contatti": "none",
			"chat": "none", "canali": "none", "agenti": "none", "bot": "none"}
		Equal(t, set.Body, map[string]any{"perms": perms})

		r := srv.JSON(t, "GET", "/sync", nil, Cookie(anna.Cookie))
		s := r.Obj()
		HasKeys(t, s, SYNC_KEYS, "sync")
		Equal(t, s["perms"], perms)
		Equal(t, s["memberPerms"], nil) // not an admin
		Equal(t, s["me"], map[string]any{"id": anna.ID, "username": "anna", "name": "anna", "is_admin": 0})
		Equal(t, r.Get("workspace", "role"), "member")
		// The areas she cannot read come empty.
		for _, k := range []string{"docs", "folders", "contacts", "docNotes", "mailTopics", "topicLinks", "mailThreads", "mailMsgs", "threadLinks", "chatChannels", "chat"} {
			Equal(t, s[k], []any{}, k)
		}
		Equal(t, s["chatUnread"], 0)
		Equal(t, s["canManageChannels"], false)
		Equal(t, s["accessFailed"], nil) // only whoever runs the instance
		Equal(t, s["feedbackOpen"], nil)
		Equal(t, s["agentApprovals"], []any{})               // fede's agent asks fede
		Equal(t, s["agentTasks"], []any{})                   // a board is its owner's only
		Equal(t, r.Get("agents", 0, "policy"), nil)          // someone else's agent: brief
		Equal(t, r.Get("agentLinks", 0, "peer_id"), anna.ID) // the link waiting for her consent
		// Private by default: of fede's entries she sees only the one shared with her (+anna), not the mail nor the others.
		Equal(t, Pluck(s["entries"], "title"), []any{"flash fw #SCH-042"})
		Equal(t, len(r.List("logs")), 1)
		Equal(t, s["projects"], []any{}) // projects are private: not shared with her
		Equal(t, s["entryProjects"], []any{})
		// The objects she gets have the same keys as an admin's.
		for _, k := range sortedShapes() {
			for _, o := range r.List(k) {
				HasKeys(t, o, SHAPES[k], k+"[] (member)")
			}
		}
		// Inventory belongs to the workspace: read.
		True(t, Find(s["items"], "code", "SCH-042") != nil, "the items are read")
		True(t, len(r.List("itemVersions")) > 0 && len(r.List("releases")) > 0, "versions and releases are read")
		// The notifications are hers: shared todo, chat mention (before chat was taken away).
		True(t, len(r.List("notifications")) >= 1, "she has notifications")
		for _, n := range r.List("notifications") {
			HasKeys(t, n, SHAPES["notifications"], "notifications[]")
		}
		// The documents area forbidden: 403 with the reason.
		IsError(t, srv.JSON(t, "GET", "/folders", nil, Cookie(anna.Cookie)), 403, "You are not allowed to see the Documents area in this workspace")
		IsError(t, srv.JSON(t, "POST", "/chat", map[string]any{"text": "hi"}, Cookie(anna.Cookie)), 403, "You are not allowed to change the Chat area in this workspace")
	})

	t.Run("sync: ETag and If-None-Match, 304 until something changes", func(t *testing.T) {
		a := srv.JSON(t, "GET", "/sync", nil)
		etag := a.Header.Get("ETag")
		b := srv.JSON(t, "GET", "/sync", nil, Header("If-None-Match", etag))
		Equal(t, b.Status, 304)
		Equal(t, b.Text(), "")
		// A change: the next read is a full answer with another ETag.
		srv.JSON(t, "POST", "/entries", map[string]any{"text": "one more"})
		c := srv.JSON(t, "GET", "/sync", nil, Header("If-None-Match", etag))
		Equal(t, c.Status, 200)
		True(t, c.Header.Get("ETag") != etag, "another ETag")
		// Without a session: 401.
		IsError(t, srv.JSON(t, "GET", "/sync", nil, NoCookie), 401, "Login required")
	})

	t.Run("events: the stream starts with a change event, then one at every write in the workspace", func(t *testing.T) {
		req, _ := http.NewRequest("GET", srv.URL+"/api/events", nil)
		req.Header.Set("Cookie", anna.Cookie)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		Equal(t, res.StatusCode, 200)
		Match(t, res.Header.Get("Content-Type"), `^text/event-stream`, "content-type")
		events := eventStream(res.Body)
		func() {
			defer events.close()
			first := events.next(t, func(e sse) bool { return e.event == "change" }, "first change")
			Equal(t, first.retry, 3000)
			var d struct{ Rev *float64 }
			if err := unmarshal(first.data, &d); err != nil || d.Rev == nil {
				t.Fatalf("first change: %q", first.data)
			}
			rev := *d.Rev
			// fede writes: anna's stream gets a change with a higher rev and who made it.
			srv.JSON(t, "POST", "/entries", map[string]any{"text": "a write that bumps"})
			ev := events.next(t, func(e sse) bool {
				var m struct{ Rev float64 }
				return e.event == "change" && unmarshal(e.data, &m) == nil && m.Rev > rev
			}, "change after a write")
			var m map[string]any
			unmarshal(ev.data, &m)
			Equal(t, Keys(m), []string{"by", "rev"})
			Equal(t, m["by"], srv.User["id"])
		}()
		IsError(t, srv.JSON(t, "GET", "/events", nil, NoCookie), 401, "Login required")
	})
}

func unmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// sse is one Server-Sent Event.
type sse struct {
	event, data string
	retry       int
}

// stream reads the events of an answer: next waits for the next event matching a test (comments are skipped).
type stream struct {
	body  io.ReadCloser
	mu    sync.Mutex
	queue []sse
	done  chan struct{}
}

func eventStream(body io.ReadCloser) *stream {
	s := &stream{body: body, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		rd := bufio.NewReader(body)
		ev, comment := sse{event: "message"}, false
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case line == "":
				if !comment {
					s.mu.Lock()
					s.queue = append(s.queue, ev)
					s.mu.Unlock()
				}
				ev, comment = sse{event: "message"}, false
			case strings.HasPrefix(line, ":"):
				comment = true
			case strings.HasPrefix(line, "event:"):
				ev.event = strings.TrimSpace(line[6:])
			case strings.HasPrefix(line, "data:"):
				ev.data += strings.TrimSpace(line[5:])
			case strings.HasPrefix(line, "retry:"):
				ev.retry, _ = strconv.Atoi(strings.TrimSpace(line[6:]))
			}
		}
	}()
	return s
}

func (s *stream) next(t *testing.T, fn func(sse) bool, what string) sse {
	t.Helper()
	var got sse
	Until(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i, e := range s.queue {
			if fn(e) {
				got = e
				s.queue = append(s.queue[:i], s.queue[i+1:]...)
				return true
			}
		}
		return false
	}, what)
	return got
}

func (s *stream) close() {
	s.body.Close()
	<-s.done
}
