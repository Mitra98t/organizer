package mcp_test

import (
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"organizer/internal/apitest"
	"organizer/internal/mcp"
)

// Errors in the caller's language (X-Lang, as for the API).
func TestLanguage(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{"tools": []any{"whoami"}})
	bot.Headers["X-Lang"] = "it"
	if e := modern(t, bot).refused("task_list", nil); e != "Non puoi usare lo strumento task_list: è fuori dai tuoi permessi (whoami dice cosa puoi fare)" {
		t.Errorf("in Italian: %q", e)
	}
}

// tools/list follows the policy: areas, levels, the tools list; a tool outside it cannot be called either.
func TestToolsFollowThePolicy(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{
		"areas": map[string]any{"magazzino": "read", "voci": "none", "documenti": "none", "chat": "none", "progetti": "none"},
		"tools": []any{"whoami", "inbox", "item_*", "task_list"},
	})
	m := legacy(t, bot, "2025-11-25")
	names := m.toolNames()
	want := []string{"inbox", "item_get", "item_list", "task_list", "whoami"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("tools: %v, want %v", names, want)
	}
	if e := m.refused("entry_list", nil); !strings.Contains(e, "outside your permissions") {
		t.Errorf("entry_list: %q", e)
	}
	m.refused("item_create", map[string]any{"code": "SCH-099"}) // inventory read only
	m.refused("search", map[string]any{"q": "x"})               // not among its tools
	me := m.ok("whoami", nil)
	if apitest.Path(me, "may", "areas", "magazzino") != "read" || apitest.Path(me, "owner", "username") != "fede" {
		t.Errorf("whoami: %v", me)
	}

	// A person's token: their permissions, no agent-only tools.
	pm := legacy(t, w.token(t, w.fede), "2025-11-25")
	pn := pm.toolNames()
	if has(pn, "peers") || has(pn, "approval_get") || !has(pn, "mail_draft_create") || !has(pn, "entry_create") {
		t.Errorf("a person's tools: %v", pn)
	}
	// marco without the inventory: no item tools for him.
	w.fede.JSON("PATCH", fmt.Sprintf("/api/admin/users/%d", w.marcoI), map[string]any{"perms": map[string]any{"magazzino": "none", "documenti": "none", "mail": "none", "chat": "read", "voci": "read", "progetti": "read"}})
	mn := legacy(t, w.token(t, w.marco), "2025-11-25").toolNames()
	if has(mn, "item_list") || has(mn, "doc_read") || has(mn, "entry_create") || !has(mn, "entry_list") {
		t.Errorf("marco's tools: %v", mn)
	}

	// Paused: only whoami, which says so.
	_, bot2 := w.agent(t, w.fede, "pausebot", nil)
	pb := modern(t, bot2)
	w.fede.JSON("PATCH", "/api/agents/"+fmt.Sprint(apitest.Path(pb.ok("whoami", nil), "you", "id")), map[string]any{"paused": true})
	if n := pb.toolNames(); strings.Join(n, ",") != "whoami" {
		t.Errorf("paused: %v", n)
	}
	if e := pb.refused("task_list", nil); !strings.Contains(e, "paused") {
		t.Errorf("paused call: %q", e)
	}
	if out := pb.ok("whoami", nil); apitest.Path(out, "you", "paused") != true {
		t.Errorf("paused whoami: %v", out)
	}
}

// What the owner wants to approve waits: pending → decided → allowed once.
func TestApprovals(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", map[string]any{"areas": map[string]any{"magazzino": "write"}, "approve": []any{"write"}})
	m := modern(t, bot)
	args := map[string]any{"code": "SCH-042", "name": "Relay board"}
	p := m.ok("item_create", args)
	if p["status"] != "pending" || p["approval"] == nil {
		t.Fatalf("pending: %v", p)
	}
	id := p["approval"]
	if again := m.ok("item_create", args); again["approval"] != id {
		t.Errorf("asked twice: %v", again)
	}
	if g := m.ok("approval_get", map[string]any{"id": id}); g["status"] != "pending" {
		t.Errorf("approval_get: %v", g)
	}
	_, items := w.fede.Obj("GET", "/api/sync", nil)
	if len(items["items"].([]any)) != 0 {
		t.Fatal("created before the approval")
	}
	// The owner's inbox has it; he allows it.
	fm := modern(t, w.token(t, w.fede))
	if in := fm.ok("inbox", nil); len(in["approvals"].([]any)) != 1 {
		t.Errorf("owner's inbox: %v", in)
	}
	if st, _ := w.fede.JSON("POST", fmt.Sprintf("/api/agent-approvals/%v", id), map[string]any{"decision": "allow"}); st != 204 {
		t.Fatalf("allow: %d", st)
	}
	if g := m.ok("approval_get", map[string]any{"id": id}); g["status"] != "allow" {
		t.Errorf("after allow: %v", g)
	}
	in := m.ok("inbox", nil)
	if len(in["approvals"].([]any)) != 1 {
		t.Errorf("agent's inbox: %v", in)
	}
	if it := m.ok("item_create", args); it["code"] != "SCH-042" {
		t.Errorf("after the allow: %v", it)
	}
	// Once: the next change asks again; an update with a quantity is item.qty, also covered by write.
	if p := m.ok("item_update", map[string]any{"code": "SCH-042", "qty": 3}); p["status"] != "pending" {
		t.Errorf("allowed once: %v", p)
	}
	// The log has the tool calls.
	_, log := w.fede.JSON("GET", fmt.Sprintf("/api/agents/%d/log", botID), nil)
	tools := map[string]bool{}
	for _, l := range log.([]any) {
		tools[l.(map[string]any)["tool"].(string)] = true
	}
	if !tools["item_create"] || !tools["approval_get"] || !tools["item_update"] {
		t.Errorf("log: %v", tools)
	}
}

// Requests per hour: real work counts, the inbox's long-poll does not.
func TestRateLimit(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{"maxPerHour": 3})
	m := modern(t, bot)
	for i := 0; i < 3; i++ {
		m.ok("item_list", nil)
	}
	out, isErr := m.tool("item_list", nil)
	if !isErr || out["retry_after_seconds"] == nil {
		t.Errorf("over the limit: %v", out)
	}
	m.ok("whoami", nil)
	m.ok("inbox", map[string]any{"wait": 1})
	m.ok("inbox", map[string]any{"wait": 1})
}

// An agent reaches through its tools only what it may see: someone else's private entry, mail, a contact.
func TestNothingBeyondVisibility(t *testing.T) {
	w := newWorld(t)
	_, e := w.marco.Obj("POST", "/api/entries", map[string]any{"text": "marco's secret plan for the rover"})
	secret := e["id"]
	_, mine := w.fede.Obj("POST", "/api/entries", map[string]any{"text": "fede's rover checklist"})
	_, c := w.marco.Obj("POST", "/api/contacts", map[string]any{"name": "Anna Bianchi", "email": "anna@example.com"})
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{"areas": map[string]any{"contatti": "read", "mail": "read"}})
	m := modern(t, bot)
	if e := m.refused("entry_get", map[string]any{"id": secret}); e != "Entry not found" {
		t.Errorf("entry_get: %q", e)
	}
	list := m.ok("entry_list", map[string]any{"q": "rover"})
	if len(list["entries"].([]any)) != 1 || apitest.Path(list, "entries", 0, "id") != mine["id"] {
		t.Errorf("entry_list: %v", list)
	}
	found := m.ok("search", map[string]any{"q": "rover"})
	for _, r := range found["results"].([]any) {
		if r.(map[string]any)["id"] == secret {
			t.Errorf("search found marco's entry: %v", found)
		}
	}
	m.refused("contact_get", map[string]any{"id": c["id"]})
	if l := m.ok("contact_list", nil); len(l["contacts"].([]any)) != 0 {
		t.Errorf("contacts: %v", l)
	}
	// An update through the route sees the same.
	m.refused("entry_update", map[string]any{"id": secret, "done": true})

	// Scope own: not even its owner's.
	_, own := w.agent(t, w.fede, "ownbot", map[string]any{"scope": "own"})
	om := modern(t, own)
	om.refused("entry_get", map[string]any{"id": mine["id"]})
	// A person's token: the person's own view.
	pm := modern(t, w.token(t, w.fede))
	pm.refused("entry_get", map[string]any{"id": secret})
	if g := pm.ok("entry_get", map[string]any{"id": mine["id"]}); g["link"] != fmt.Sprintf("[[voce:%v]]", mine["id"]) {
		t.Errorf("person entry_get: %v", g)
	}
}

// message_send follows the links; a person may name someone else's agent in a channel, it is just not told.
func TestMessages(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", nil)
	w.agent(t, w.fede, "helper", nil)
	_, marcobot := w.agent(t, w.marco, "marcobot", nil)
	m := modern(t, bot)
	if e := m.refused("message_send", map[string]any{"to": "marco", "text": "hi"}); !strings.Contains(e, "no link") {
		t.Errorf("to marco without a link: %q", e)
	}
	m.refused("message_send", map[string]any{"to": "#general", "text": "hi all"})
	sent := m.ok("message_send", map[string]any{"to": "fede", "text": "BOM of #SCH-042 checked"})
	m.ok("message_send", map[string]any{"to": "helper", "text": "can you take the next one?"})
	if h := m.ok("chat_history", map[string]any{"with": "fede"}); len(h["messages"].([]any)) != 1 || apitest.Path(h, "messages", 0, "from") != "fedebot" {
		t.Errorf("history: %v", h)
	}
	_ = sent
	// marco (a person) names fede's agent in #general: sent, fedebot not told, marco hears who was not.
	mm := modern(t, w.token(t, w.marco))
	out := mm.ok("message_send", map[string]any{"to": "#general", "text": "+fedebot +fede the rover is ready"})
	if fmt.Sprint(out["unreached"]) != "[fedebot]" {
		t.Errorf("unreached: %v", out)
	}
	if in := m.ok("inbox", nil); len(in["messages"].([]any)) != 0 || len(in["notifications"].([]any)) != 0 {
		t.Errorf("fedebot was told: %v", in)
	}
	// marco's agent, linked with nobody, cannot write to fede.
	modern(t, marcobot).refused("message_send", map[string]any{"to": "fede", "text": "hello"})
}

// The inbox's long-poll wakes up when something arrives, also as an SSE answer; the cursor moves on.
func TestInboxWakesUp(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", nil)
	m := modern(t, bot)
	first := m.ok("inbox", nil)
	cursor := first["cursor"].(string)
	_, dm := w.fede.Obj("POST", "/api/chat/direct", map[string]any{"user_id": apitest.Path(m.ok("whoami", nil), "you", "id")})
	go func() {
		time.Sleep(300 * time.Millisecond)
		w.fede.Obj("POST", "/api/chat", map[string]any{"channel": dm["id"], "text": "please check the PSU of #SCH-042"})
	}()
	start := time.Now()
	in := m.ok("inbox", map[string]any{"since": cursor, "wait": 30})
	if d := time.Since(start); d > 10*time.Second || len(in["messages"].([]any)) != 1 {
		t.Fatalf("woke after %v with %v", d, in)
	}
	if apitest.Path(in, "messages", 0, "from", "username") != "fede" || apitest.Path(in, "messages", 0, "channel") != "private chat" {
		t.Errorf("message: %v", in["messages"])
	}
	// Nothing new: it waits the time asked and answers empty, with the same place in the cursor.
	start = time.Now()
	again := m.ok("inbox", map[string]any{"since": in["cursor"], "wait": 1})
	if time.Since(start) < 900*time.Millisecond || len(again["messages"].([]any)) != 0 {
		t.Errorf("empty long-poll: %v", again)
	}
	// Waiting longer than a keep-alive: the answer becomes an SSE stream, with progress notifications (the client
	// asked for them with a progressToken), then the result: a task given to it meanwhile.
	defer mcp.SetWaitTick(100 * time.Millisecond)()
	botID := apitest.Path(m.ok("whoami", nil), "you", "id")
	go func() {
		time.Sleep(450 * time.Millisecond)
		w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "Count the relays", "agent_id": botID})
	}()
	body := map[string]any{"jsonrpc": "2.0", "id": 77, "method": "tools/call", "params": map[string]any{"name": "inbox",
		"arguments": map[string]any{"since": again["cursor"], "wait": 10},
		"_meta":     map[string]any{"progressToken": "p1", "io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}}
	res := bot.Do("POST", "/mcp", body, map[string]string{"Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2026-07-28",
		"Mcp-Method": "tools/call", "Mcp-Name": "inbox"})
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	s := string(raw)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") || !strings.Contains(s, `"method":"notifications/progress"`) ||
		!strings.Contains(s, `"progressToken":"p1"`) || !strings.Contains(s, `"id":77`) || !strings.Contains(s, "Count the relays") {
		t.Errorf("SSE answer: %s\n%s", res.Header, s)
	}
}

// The board through the tools: delegate to a sibling, work, comment, run.
func TestTasks(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", nil)
	_, helper := w.agent(t, w.fede, "helper", nil)
	m, hm := modern(t, bot), modern(t, helper)
	hc := hm.ok("inbox", nil)["cursor"]
	parent := m.ok("task_create", map[string]any{"title": "Release the rover firmware"})
	sub := m.ok("task_create", map[string]any{"title": "Check the BOM", "agent": "helper", "parent_id": parent["id"], "priority": 2})
	in := hm.ok("inbox", map[string]any{"since": hc})
	if len(in["tasks"].([]any)) != 1 || apitest.Path(in, "tasks", 0, "id") != sub["id"] {
		t.Errorf("helper's inbox: %v", in)
	}
	mine := hm.ok("task_list", map[string]any{"mine": true})
	if len(mine["tasks"].([]any)) != 1 || apitest.Path(mine, "tasks", 0, "agent") != "helper" {
		t.Errorf("task_list mine: %v", mine)
	}
	hm.ok("task_update", map[string]any{"id": sub["id"], "status": "doing"})
	run := hm.ok("task_run_start", map[string]any{"id": sub["id"], "runner": "lab-pc"})
	hm.ok("task_comment", map[string]any{"id": sub["id"], "text": "two parts missing"})
	hm.ok("task_run_end", map[string]any{"run_id": run["run_id"], "status": "ok", "summary": "checked"})
	done := hm.ok("task_update", map[string]any{"id": sub["id"], "status": "done", "result": "BOM ok but 2 parts, see the comment"})
	if done["status"] != "done" {
		t.Errorf("update: %v", done)
	}
	g := m.ok("task_get", map[string]any{"id": sub["id"]})
	if len(g["comments"].([]any)) != 1 || len(g["runs"].([]any)) != 1 || g["result"] == nil {
		t.Errorf("task_get: %v", g)
	}
	// Someone else's agent's board: no link, no task.
	_, mb := w.agent(t, w.marco, "marcobot", nil)
	modern(t, mb).refused("task_create", map[string]any{"title": "do my work", "agent": "helper"})
}

// Documents: a text uploaded and read back, a new revision, HTML as text, a PDF pointed to its download.
func TestDocuments(t *testing.T) {
	w := newWorld(t)
	w.fede.Obj("POST", "/api/items", map[string]any{"code": "SCH-042", "name": "Relay board"})
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{"areas": map[string]any{"documenti": "write"}})
	m := modern(t, bot)
	d := m.ok("doc_upload", map[string]any{"item": "SCH-042", "name": "notes.md", "kind": "altro", "content_text": "# Test\n\nAll relays click."})
	r := m.ok("doc_read", map[string]any{"id": d["id"]})
	if r["text"] != "# Test\n\nAll relays click." {
		t.Errorf("read: %v", r)
	}
	if r := m.ok("doc_read", map[string]any{"id": d["id"], "offset": 8, "max_chars": 3}); r["text"] != "All" || r["next_offset"] != 11.0 {
		t.Errorf("a piece: %v", r)
	}
	m.ok("doc_upload", map[string]any{"doc_id": d["id"], "name": "notes.md", "content_base64": base64.StdEncoding.EncodeToString([]byte("rev 2"))})
	if r := m.ok("doc_read", map[string]any{"id": d["id"]}); r["text"] != "rev 2" {
		t.Errorf("new revision: %v", r)
	}
	h := m.ok("doc_upload", map[string]any{"item": "SCH-042", "name": "page.html", "content_text": "<html><head><title>x</title><style>p{}</style></head><body><h1>Manual</h1><p>Press <b>reset</b>.</p><ul><li>one</li><li>two</li></ul></body></html>"})
	if r := m.ok("doc_read", map[string]any{"id": h["id"]}); r["text"] != "# Manual\n\nPress reset.\n\n- one\n- two" {
		t.Errorf("html: %q", r["text"])
	}
	p := m.ok("doc_upload", map[string]any{"item": "SCH-042", "name": "datasheet.pdf", "content_base64": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 ..."))})
	if r := m.ok("doc_read", map[string]any{"id": p["id"]}); r["text"] != nil || !strings.HasSuffix(fmt.Sprint(r["download"]), fmt.Sprintf("/api/docs/%v/file", p["id"])) {
		t.Errorf("pdf: %v", r)
	}
	if l := m.ok("doc_list", map[string]any{"item": "SCH-042"}); len(l["documents"].([]any)) != 3 {
		t.Errorf("doc_list: %v", l)
	}
	// The resource of the same document.
	res := m.rpc("resources/read", map[string]any{"uri": fmt.Sprintf("organizer://doc/%v", d["id"])})
	if apitest.Path(res, "contents", 0, "text") != "rev 2" {
		t.Errorf("resource: %v", res)
	}
	item := m.rpc("resources/read", map[string]any{"uri": "organizer://item/SCH-042"})
	if !strings.Contains(apitest.Path(item, "contents", 0, "text").(string), `"code":"SCH-042"`) {
		t.Errorf("item resource: %v", item)
	}
	if st, v, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 99, "method": "resources/read", "params": map[string]any{"uri": "organizer://item/NOPE"}}); st != 400 || apitest.Path(v, "error", "code") != -32602.0 {
		t.Errorf("missing resource: %d %v", st, v)
	}
}

// An agent writes a mail draft: shared with its owner, who sends it; never sent from here.
func TestMailDraft(t *testing.T) {
	w := newWorld(t)
	_, bot := w.agent(t, w.fede, "fedebot", map[string]any{"areas": map[string]any{"mail": "write", "contatti": "read"}})
	m := modern(t, bot)
	d := m.ok("mail_draft_create", map[string]any{"to": "anna@example.com", "subject": "Quote for 20 relay boards", "body": "Hello Anna,\nthe quote."})
	if d["shared_with"] != "fede" {
		t.Errorf("draft: %v", d)
	}
	_, e := w.fede.Obj("GET", fmt.Sprintf("/api/entries/%v", d["id"]), nil)
	if e["kind"] != "mail" || e["contact"] != "anna@example.com" || e["done_at"] != nil || !strings.Contains(e["notes"].(string), "Hello Anna") {
		t.Errorf("fede sees the draft: %v", e)
	}
	names := m.toolNames()
	for _, n := range names {
		if strings.Contains(n, "send") && n != "message_send" {
			t.Errorf("a sending tool: %s", n)
		}
	}
}

// Entries, items, projects, search through the tools.
func TestWork(t *testing.T) {
	w := newWorld(t)
	pm := modern(t, w.token(t, w.fede))
	e := pm.ok("entry_create", map[string]any{"text": "flash fw 2.3.1 on #SCH-042 @rover !2026-11-25", "notes": "use the image"})
	g := pm.ok("entry_get", map[string]any{"id": e["id"]})
	if g["due"] != "2026-11-25" || len(g["items"].([]any)) != 1 || len(g["projects"].([]any)) != 1 {
		t.Errorf("entry: %v", g)
	}
	pm.ok("entry_update", map[string]any{"id": e["id"], "done": true, "log": "flashed"})
	if g := pm.ok("entry_get", map[string]any{"id": e["id"]}); g["done_at"] == nil || len(g["logs"].([]any)) == 0 {
		t.Errorf("updated: %v", g)
	}
	it := pm.ok("item_update", map[string]any{"code": "SCH-042", "name": "Relay board", "qty": 4, "category": "boards"})
	if it["qty"] != 4.0 {
		t.Errorf("item: %v", it)
	}
	ig := pm.ok("item_get", map[string]any{"code": "sch-042", "include": []any{"history"}})
	if ig["link"] != "#SCH-042" || len(ig["history"].([]any)) == 0 {
		t.Errorf("item_get: %v", ig)
	}
	pr := pm.ok("project_get", map[string]any{"tag": "rover"})
	if len(pr["items"].([]any)) != 0 || pr["link"] == nil {
		t.Errorf("project_get: %v", pr)
	}
	s := pm.ok("search", map[string]any{"q": "relay"})
	kinds := map[string]bool{}
	for _, r := range s["results"].([]any) {
		kinds[r.(map[string]any)["kind"].(string)] = true
	}
	if !kinds["item"] {
		t.Errorf("search: %v", s)
	}
	if l := pm.ok("entry_list", map[string]any{"status": "done"}); len(l["entries"].([]any)) != 1 {
		t.Errorf("done entries: %v", l)
	}
	if n := pm.ok("notification_list", nil); n["notifications"] == nil {
		t.Errorf("notifications: %v", n)
	}
}

// Settings → Agents: the configurations to paste, for the owner only.
func TestConnect(t *testing.T) {
	w := newWorld(t)
	id, bot := w.agent(t, w.fede, "fedebot", nil)
	st, v := w.fede.Obj("GET", fmt.Sprintf("/api/agents/%d/connect", id), nil)
	cmd, _ := apitest.Path(v, "clients", "claude_code", "command").(string)
	if st != 200 || !strings.HasPrefix(cmd, "claude mcp add -s user --transport http organizer-fedebot http://") || !strings.Contains(cmd, `/mcp --header "Authorization: Bearer $ORGANIZER_TOKEN"`) ||
		!strings.Contains(apitest.Path(v, "clients", "codex", "text").(string), "bearer_token_env_var") ||
		apitest.Path(v, "snippets", "claude") != cmd || !strings.HasPrefix(apitest.Path(v, "snippets", "codex").(string), "# ~/.codex/config.toml") {
		t.Errorf("connect: %d %v", st, v)
	}
	if st, _ := w.marco.Obj("GET", fmt.Sprintf("/api/agents/%d/connect", id), nil); st != 403 {
		t.Errorf("someone else's agent: %d", st)
	}
	if st, _ := bot.Obj("GET", fmt.Sprintf("/api/agents/%d/connect", id), nil); st != 403 {
		t.Errorf("with the agent's token: %d", st)
	}
	if st, v := w.fede.Obj("GET", fmt.Sprintf("/api/agents/%d/connect", id), nil, map[string]string{"X-Forwarded-Proto": "https"}); st != 200 || !strings.HasPrefix(v["url"].(string), "https://") {
		t.Errorf("behind the tunnel: %v", v)
	}
}

// Started for what is new (the runner's work): inbox between the cursors of the claim reads just that, the updates
// on its entries included, and task_run_end ends the run without a task.
func TestInboxOfARun(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", nil)
	m := modern(t, bot)
	_, e := w.fede.Obj("POST", "/api/entries", map[string]any{"text": "check the PSU ++fedebot"})
	w.fede.Do("POST", fmt.Sprintf("/api/entries/%v/log", e["id"]), map[string]any{"text": "the 24V one first"}).Body.Close()
	st, run := w.fede.Obj("POST", "/api/agents/runner/claim", map[string]any{"agent_id": botID, "reason": "messages", "runner": "lab-pc"})
	if st != 200 {
		t.Fatalf("claim: %d %v", st, run)
	}
	_, dm := w.fede.Obj("POST", "/api/chat/direct", map[string]any{"user_id": botID})
	w.fede.Do("POST", "/api/chat", map[string]any{"channel": dm["id"], "text": "and after the claim"}).Body.Close()
	in := m.ok("inbox", map[string]any{"since": run["since"], "until": run["until"], "wait": 30})
	if len(in["notifications"].([]any)) != 1 || len(in["updates"].([]any)) != 1 || len(in["messages"].([]any)) != 0 ||
		apitest.Path(in, "updates", 0, "text") != "the 24V one first" || apitest.Path(in, "updates", 0, "entry") != fmt.Sprintf("[[voce:%v]]", e["id"]) {
		t.Errorf("the run's inbox: %v", in)
	}
	m.ok("task_run_end", map[string]any{"run_id": run["run_id"], "status": "ok", "summary": "PSU checked"})
	// What came after the claim is still to answer.
	_, work := w.fede.JSON("GET", fmt.Sprintf("/api/agents/runner/work?agents=%d", botID), nil)
	if l := work.([]any); len(l) != 1 || apitest.Path(l[0], "pending") != 1.0 {
		t.Errorf("work after the run: %v", work)
	}
}
