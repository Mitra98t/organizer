package mcp

import (
	"fmt"
	"net/url"
	"strings"

	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/history"
	"organizer/internal/parse"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// Entries, projects, the inventory (items, their history, versions and releases) and contacts. Reading is SQL with
// the visibility conditions of package vis (what /api/sync sends: an agent's scope included); every change runs the
// app's route (inner.go).

// sharesIn: the text shares or assigns (+name, ++name, +all): for the owner's approvals it is a "share".
func sharesIn(fields ...string) func(x *Call) string {
	return func(x *Call) string {
		for _, f := range fields {
			if s, ok := x.Args.Get(f).(string); ok && len(parse.ParseShares(s).Names) > 0 {
				return "share"
			}
		}
		if x.Args.Truthy("assignee_id") {
			return "share"
		}
		return "write"
	}
}

func init() {
	register(&Tool{
		Name: "search", Title: "Search everything",
		Description: joinLines(
			"The ⌘K search of the app: a few words, each found in some field, across entries (todos, notes, mails written here), mail",
			"conversations (their full text), inventory items (code, name, category, notes, alternative codes), documents, projects and",
			"contacts you may see. Returns {results: [{kind, id, title, link, sub}]} best first; then use the *_get tool of that kind.",
			`kinds limits it: entry, mail, item, doc, project, contact. Example: {"q": "relay rev B", "kinds": ["item", "doc"]}`),
		Props: map[string]any{"q": sProp("The words."), "kinds": map[string]any{"type": "array", "items": eProp("A kind.", "entry", "mail", "item", "doc", "project", "contact"),
			"description": "Only these kinds."}, "limit": limitProp(20, 100)},
		Required: []string{"q"},
		Run:      search,
	}, &Tool{
		Name: "entry_list", Title: "List entries", Area: "voci",
		Description: joinLines(
			"Entries you see: todos, journal notes and mails written in Organizer (kind todo, note, mail). status open (default: not done),",
			"done (the last ones) or all; q filters by words in title, notes, recipient, subject; project_id; assigned_to_me.",
			`Example: {"kind": "todo", "status": "open", "q": "firmware"}`),
		Props: map[string]any{"kind": eProp("Only this kind.", "todo", "note", "mail"), "status": eProp("Open, done or all.", "open", "done", "all"),
			"q": sProp("Words to find."), "project_id": iProp("Only entries of this project."), "assigned_to_me": bProp("Only those assigned to you."),
			"limit": limitProp(50, 200)},
		Run: entryList,
	}, &Tool{
		Name: "entry_get", Title: "Get an entry", Area: "voci",
		Description: "An entry in full: notes, due date, projects, items, history of updates (logs), subtasks, what it waits for, attachments. " +
			`Example: {"id": 12}`,
		Props: map[string]any{"id": iProp("The entry.")}, Required: []string{"id"},
		Run: entryGet,
	}, &Tool{
		Name: "entry_create", Title: "Create an entry", Area: "voci", Action: "write", ActionOf: sharesIn("text"),
		Description: joinLines(
			"A new todo or journal note, written as in the app's quick bar: the server reads the tokens in text. !fri / !2026-11-25 / !3d",
			"due date, @tag project (made if new), #CODE an item, +user shares, ++user shares and assigns, t: n: at the start for todo or",
			"note. notes is the longer text (Markdown). Returns its id and link.",
			`Example: {"text": "flash fw 2.3.1 on #SCH-042 @rover !fri", "notes": "Use the image in [[doc:31]]"}`),
		Props: map[string]any{"text": sProp("The quick bar text (title with tokens)."), "kind": eProp("todo (default) or note.", "todo", "note"),
			"notes": sProp("Longer text, Markdown."), "parent_id": iProp("Makes it a subtask of that entry."), "project_id": iProp("Its project."),
			"today": sProp("Today in your time zone (YYYY-MM-DD), for relative dates.")},
		Required: []string{"text"},
		Run:      entryCreate,
	}, &Tool{
		Name: "entry_update", Title: "Update an entry", Area: "voci", Action: "write", ActionOf: sharesIn("title", "log"),
		Description: joinLines(
			"Changes an entry: only the fields given. title takes the quick bar tokens (!mon moves the date, @tag adds a project); done",
			"true/false; due a date, \"fri\", \"none\"; log adds an update to its history (it may also say !date, +user, ++user).",
			`Example: {"id": 12, "done": true, "log": "Flashed, all tests green"}`),
		Props: map[string]any{"id": iProp("The entry."), "title": sProp("New title (quick bar tokens work)."), "notes": sProp("New notes (replace them)."),
			"done": bProp("Done or not."), "due": sProp(`Due date: "2026-11-25", "fri", "3d", or "none".`), "project_id": iProp("Main project (null: none)."),
			"log": sProp("An update to add to its history."), "today": sProp("Today (YYYY-MM-DD), for relative dates.")},
		Required: []string{"id"},
		Run:      entryUpdate,
	}, &Tool{
		Name: "project_list", Title: "List projects", Area: "progetti",
		Description: `Projects you see (name, @tag, status open/paused/closed, parent). q filters by name, tag or notes. Example: {"q": "rover"}`,
		Props:       map[string]any{"q": sProp("Words to find."), "status": eProp("Only this status.", "open", "paused", "closed"), "limit": limitProp(100, 500)},
		Run:         projectList,
	}, &Tool{
		Name: "project_get", Title: "Get a project", Area: "progetti",
		Description: `A project with its notes, subprojects, open entries and inventory items. By id or by tag. Example: {"tag": "rover"}`,
		Props:       map[string]any{"id": iProp("The project."), "tag": sProp("Its @tag, without @.")},
		Run:         projectGet,
	}, &Tool{
		Name: "item_list", Title: "List inventory items", Area: "magazzino",
		Description: joinLines(
			"Inventory items (boards, parts, products…): code, name, category, quantity, location, firmware. q finds words in code, name,",
			"category, location, notes and alternative codes; project_id: the items of a project.",
			`Example: {"q": "relay", "category": "boards"}`),
		Props: map[string]any{"q": sProp("Words to find."), "category": sProp("Only this category."), "project_id": iProp("Only the items of this project."),
			"limit": limitProp(50, 500)},
		Run: itemList,
	}, &Tool{
		Name: "item_get", Title: "Get an item", Area: "magazzino",
		Description: joinLines(
			"An inventory item by code (or id), with its alternative codes, components and where it is used, its documents, its versions",
			"and the releases it is in. include adds more: history (the changes, newest first). Example: {\"code\": \"SCH-042\", \"include\": [\"history\"]}"),
		Props: map[string]any{"code": sProp("Its code (or an alternative code)."), "id": iProp("Its id."),
			"include": map[string]any{"type": "array", "items": eProp("Extra.", "history"), "description": "Extra parts."}},
		Run: itemGet,
	}, &Tool{
		Name: "item_create", Title: "Create an item", Area: "magazzino", Action: "write",
		Description: `A new inventory item. code is unique (letters, digits, - _ .). Example: {"code": "SCH-043", "name": "Relay board rev C", "category": "boards", "qty": 4}`,
		Props: map[string]any{"code": sProp("Unique code."), "name": sProp("Name."), "category": sProp("Category."), "location": sProp("Where it is."),
			"qty": iProp("Quantity."), "notes": sProp("Notes (Markdown)."), "url": sProp("A web page of it."), "project_id": iProp("Adds it to a project.")},
		Required: []string{"code"},
		Run:      itemCreate,
	}, &Tool{
		Name: "item_update", Title: "Update an item", Area: "magazzino", Action: "write",
		ActionOf: func(x *Call) string {
			if x.Args.Has("qty") {
				return "item.qty"
			}
			return "write"
		},
		Description: `Changes an item (by code or id): only the fields given. Every change goes into its history with your name. Example: {"code": "SCH-042", "qty": 3, "location": "shelf B2"}`,
		Props: map[string]any{"code": sProp("Its code."), "id": iProp("Its id."), "new_code": sProp("A new code."), "name": sProp("Name."), "category": sProp("Category."),
			"location": sProp("Where it is."), "qty": iProp("Quantity."), "notes": sProp("Notes (replace them)."), "status": sProp("A short status."), "url": sProp("A web page of it.")},
		Run: itemUpdate,
	}, &Tool{
		Name: "release_get", Title: "Get a release", Area: "magazzino",
		Description: `A release (a tree of items frozen at their versions): its notes and each item with the version it had and whether it changed since. Example: {"id": 4}`,
		Props:       map[string]any{"id": iProp("The release.")}, Required: []string{"id"},
		Run: func(x *Call) any {
			return x.route("GET", fmt.Sprintf("/api/releases/%d", int64(x.num("id"))), nil)
		},
	}, &Tool{
		Name: "contact_list", Title: "List contacts", Area: "contatti",
		Description: `Contacts of the address book you see. q finds words in name, email, company, role, phone. Example: {"q": "acme"}`,
		Props:       map[string]any{"q": sProp("Words to find."), "limit": limitProp(50, 500)},
		Run:         contactList,
	}, &Tool{
		Name: "contact_get", Title: "Get a contact", Area: "contatti",
		Description: `A contact in full: email, phone, company, role, time slot, notes. Example: {"id": 9}`,
		Props:       map[string]any{"id": iProp("The contact.")}, Required: []string{"id"},
		Run: contactGet,
	})
}

// ---------- entries ----------

func readableKinds(x *Call) string {
	ks := perms.ReadableKinds(x.U.Perms)
	if len(ks) == 0 {
		return "''"
	}
	return "'" + strings.Join(ks, "', '") + "'"
}

func entryBrief(w *db.WS, e *db.Row) map[string]any {
	out := pick(e, "id", "kind", "title", "due", "done_at", "project_id", "parent_id", "contact", "mail_subject", "updated_at")
	out["link"] = entryLink(e.Get("id"))
	if e.Truthy("assignee_id") {
		out["assignee"] = userBrief(w, e.Int("assignee_id"))["username"]
	}
	if e.Truthy("eventually") {
		out["eventually"] = true
	}
	if n := snippet(e.Str("notes"), 160); n != "" {
		out["notes"] = n
	}
	return out
}

func entryList(x *Call) any {
	p := x.uid()
	where := []string{vis.VIS, "e.kind IN (" + readableKinds(x) + ")"}
	if k := x.str("kind", 10); k != "" {
		where = append(where, "e.kind = $kind")
		p["kind"] = k
	}
	order := "e.done_at IS NOT NULL, e.due IS NULL, e.due, e.id DESC"
	switch x.str("status", 10) {
	case "", "open":
		where = append(where, "e.done_at IS NULL")
	case "done":
		where = append(where, "e.done_at IS NOT NULL")
		order = "e.done_at DESC"
	}
	if x.Args.Truthy("project_id") {
		p["pid"] = x.num("project_id")
		where = append(where, "(e.project_id = $pid OR EXISTS (SELECT 1 FROM entry_projects ep WHERE ep.entry_id = e.id AND ep.project_id = $pid))")
	}
	if x.boolArg("assigned_to_me") {
		where = append(where, "e.assignee_id = $uid")
	}
	where = append(where, wordsWhere(words(x.str("q", 200)), []string{"e.title", "e.notes", "IFNULL(e.contact, '')", "IFNULL(e.mail_subject, '')"}, p))
	limit := x.limit(50, 200)
	p["lim"] = limit + 1
	rows := x.W.All("SELECT e.* FROM entries e WHERE "+strings.Join(where, " AND ")+" ORDER BY "+order+" LIMIT $lim", p)
	out := []any{}
	for i, e := range rows {
		if i == limit {
			break
		}
		out = append(out, entryBrief(x.W, e))
	}
	return map[string]any{"entries": out, "more": len(rows) > limit}
}

func entryGet(x *Call) any {
	e := obj(x.route("GET", fmt.Sprintf("/api/entries/%d", int64(x.num("id"))), nil))
	out := pickMap(e, "id", "kind", "title", "notes", "due", "done_at", "eventually", "contact", "mail_cc", "mail_subject", "pinned", "private",
		"project_id", "parent_id", "assignee_id", "created_by", "created_at", "updated_at", "archived_at", "thread_id")
	out["link"] = entryLink(e["id"])
	for _, k := range []string{"projects", "items", "subtasks", "after", "then", "attachments"} {
		if l, ok := e[k].([]any); ok && len(l) > 0 {
			out[k] = l
		}
	}
	if l, ok := e["logs"].([]any); ok && len(l) > 0 {
		logs := []any{}
		for _, v := range l {
			lg := v.(map[string]any)
			row := pickMap(lg, "id", "text", "created_at", "system")
			if uid, ok := lg["user_id"].(float64); ok {
				row["by"] = userBrief(x.W, int64(uid))["username"]
			}
			logs = append(logs, row)
		}
		out["logs"] = logs
	}
	return out
}

func entryCreate(x *Call) any {
	b := map[string]any{}
	for _, k := range []string{"text", "kind", "notes", "parent_id", "project_id", "today"} {
		if v, ok := x.Args[k]; ok && v != nil {
			b[k] = v
		}
	}
	res := obj(x.route("POST", "/api/entries", b))
	return map[string]any{"id": res["id"], "link": entryLink(res["id"])}
}

func entryUpdate(x *Call) any {
	id := int64(x.num("id"))
	b := map[string]any{}
	for _, k := range []string{"title", "notes", "done", "due", "project_id", "today"} {
		if v, ok := x.Args[k]; ok {
			b[k] = v
		}
	}
	if len(b) > 0 && !(len(b) == 1 && b["today"] != nil) {
		x.route("PATCH", fmt.Sprintf("/api/entries/%d", id), b)
	}
	if lg := x.str("log", 4000); lg != "" {
		x.route("POST", fmt.Sprintf("/api/entries/%d/log", id), map[string]any{"text": lg, "today": x.Args.Get("today")})
	}
	return entryBrief(x.W, entries.GetEntry(x.W, id, x.U.ID))
}

// ---------- projects ----------

func projectBrief(p *db.Row) map[string]any {
	out := pick(p, "id", "name", "tag", "status", "parent_id", "updated_at")
	out["link"] = projectLink(p.Get("id"))
	return out
}

func projectList(x *Call) any {
	p := x.uid()
	where := []string{vis.PVIS}
	if s := x.str("status", 10); s != "" {
		where = append(where, "p.status = $status")
		p["status"] = s
	}
	where = append(where, wordsWhere(words(x.str("q", 200)), []string{"p.name", "p.tag", "p.notes"}, p))
	limit := x.limit(100, 500)
	p["lim"] = limit
	out := []any{}
	for _, r := range x.W.All("SELECT p.* FROM projects p WHERE "+strings.Join(where, " AND ")+" ORDER BY p.name COLLATE NOCASE LIMIT $lim", p) {
		out = append(out, projectBrief(r))
	}
	return map[string]any{"projects": out}
}

func projectGet(x *Call) any {
	var p *db.Row
	if tag := strings.TrimPrefix(x.str("tag", 60), "@"); tag != "" {
		p = x.W.Get("SELECT p.* FROM projects p WHERE p.tag = $tag COLLATE NOCASE AND "+vis.PVIS, db.P{"uid": x.U.ID, "tag": tag})
		if p == nil {
			util.Fail(404, "Project not found")
		}
	} else {
		p = entries.GetProject(x.W, x.num("id"), x.U.ID)
	}
	out := pick(p, "id", "name", "tag", "status", "notes", "parent_id", "created_at", "updated_at")
	out["link"] = projectLink(p.Get("id"))
	sub := []any{}
	for _, r := range x.W.All("SELECT p.* FROM projects p WHERE p.parent_id = $pid AND "+vis.PVIS+" ORDER BY p.name COLLATE NOCASE", db.P{"uid": x.U.ID, "pid": p.Get("id")}) {
		sub = append(sub, projectBrief(r))
	}
	out["subprojects"] = sub
	ents := []any{}
	for _, e := range x.W.All(`SELECT e.* FROM entries e WHERE `+vis.VIS+` AND e.kind IN (`+readableKinds(x)+`) AND e.done_at IS NULL
    AND (e.project_id = $pid OR EXISTS (SELECT 1 FROM entry_projects ep WHERE ep.entry_id = e.id AND ep.project_id = $pid))
    ORDER BY e.due IS NULL, e.due, e.id DESC LIMIT 100`, db.P{"uid": x.U.ID, "pid": p.Get("id")}) {
		ents = append(ents, entryBrief(x.W, e))
	}
	out["open_entries"] = ents
	if x.can("magazzino") {
		items := []any{}
		for _, it := range x.W.All(`SELECT i.* FROM project_items pi JOIN items i ON i.id = pi.item_id WHERE pi.project_id = ? AND i.deleted_at IS NULL
      ORDER BY i.code COLLATE NOCASE`, p.Get("id")) {
			items = append(items, itemBrief(it))
		}
		out["items"] = items
	}
	return out
}

// ---------- inventory ----------

func itemBrief(it *db.Row) map[string]any {
	out := pick(it, "id", "code", "name", "category", "qty", "location", "firmware", "status")
	out["link"] = "#" + it.Str("code")
	return out
}

// itemOf is the item of the arguments code (or an alternative code) or id, or 404.
func itemOf(x *Call) *db.Row {
	if code := strings.TrimPrefix(x.str("code", 64), "#"); code != "" {
		it := x.W.Get(`SELECT * FROM items WHERE deleted_at IS NULL AND (code = $c COLLATE NOCASE
      OR id = (SELECT item_id FROM item_aliases WHERE code = $c COLLATE NOCASE))`, db.P{"c": code})
		if it == nil {
			util.Fail(404, "Item not found")
		}
		return it
	}
	return entries.GetItem(x.W, x.num("id"))
}

func itemList(x *Call) any {
	p := db.P{}
	where := []string{"i.deleted_at IS NULL"}
	if c := x.str("category", 100); c != "" {
		where = append(where, "i.category = $cat COLLATE NOCASE")
		p["cat"] = c
	}
	if x.Args.Truthy("project_id") {
		where = append(where, "i.id IN (SELECT item_id FROM project_items WHERE project_id = $pid)")
		p["pid"] = x.num("project_id")
	}
	where = append(where, wordsWhere(words(x.str("q", 200)), []string{"i.code", "i.name", "i.category", "i.location", "i.notes",
		"IFNULL((SELECT group_concat(a.code, ' ') FROM item_aliases a WHERE a.item_id = i.id), '')"}, p))
	limit := x.limit(50, 500)
	p["lim"] = limit + 1
	rows := x.W.All("SELECT i.* FROM items i WHERE "+strings.Join(where, " AND ")+" ORDER BY i.code COLLATE NOCASE LIMIT $lim", p)
	out := []any{}
	for i, it := range rows {
		if i == limit {
			break
		}
		out = append(out, itemBrief(it))
	}
	return map[string]any{"items": out, "more": len(rows) > limit}
}

func itemGet(x *Call) any {
	it := itemOf(x)
	id := it.Int("id")
	out := pick(it, "id", "code", "name", "category", "qty", "location", "firmware", "status", "url", "notes", "created_at", "updated_at")
	out["link"] = "#" + it.Str("code")
	out["aliases"] = db.Strs(x.W.All("SELECT code FROM item_aliases WHERE item_id = ? ORDER BY code", id), "code")
	parts := []any{}
	for _, r := range x.W.All("SELECT i.* FROM item_links l JOIN items i ON i.id = l.child_id WHERE l.parent_id = ? AND i.deleted_at IS NULL ORDER BY i.code", id) {
		parts = append(parts, itemBrief(r))
	}
	out["components"] = parts
	usedIn := []any{}
	for _, r := range x.W.All("SELECT i.* FROM item_links l JOIN items i ON i.id = l.parent_id WHERE l.child_id = ? AND i.deleted_at IS NULL ORDER BY i.code", id) {
		usedIn = append(usedIn, itemBrief(r))
	}
	out["used_in"] = usedIn
	if x.can("documenti") {
		docs := []any{}
		for _, d := range x.W.All("SELECT * FROM documents WHERE item_id = ? AND deleted_at IS NULL ORDER BY kind, id", id) {
			docs = append(docs, docBrief(d))
		}
		out["documents"] = docs
	}
	versions := []any{}
	for _, v := range history.VersionsOf(x.W, id) {
		versions = append(versions, pick(v, "id", "tag", "note", "created_at"))
	}
	out["versions"] = versions
	releases := []any{}
	for _, r := range x.W.All(`SELECT r.id, r.name, r.created_at, ri.tag, r.item_id FROM release_items ri JOIN releases r ON r.id = ri.release_id
    WHERE ri.item_id = ? ORDER BY r.id DESC LIMIT 20`, id) {
		releases = append(releases, pick(r, "id", "name", "tag", "created_at"))
	}
	out["releases"] = releases
	for _, inc := range x.Args.Array("include") {
		if inc == "history" {
			h := history.HistoryOf(x.W, id)
			list := []any{}
			for i := len(h) - 1; i >= 0 && len(list) < 30; i-- {
				row := pick(h[i], "id", "at", "note", "changes")
				if h[i].Truthy("user_id") {
					row["by"] = userBrief(x.W, h[i].Int("user_id"))["username"]
				}
				list = append(list, row)
			}
			out["history"] = list
		}
	}
	return out
}

var itemKeys = []string{"name", "category", "location", "qty", "notes", "status", "url", "firmware"}

func itemCreate(x *Call) any {
	b := map[string]any{"code": x.Args.Get("code")}
	for _, k := range append(itemKeys, "project_id") {
		if v, ok := x.Args[k]; ok {
			b[k] = v
		}
	}
	res := obj(x.route("POST", "/api/items", b))
	return itemBrief(entries.GetItem(x.W, res["id"]))
}

func itemUpdate(x *Call) any {
	it := itemOf(x)
	b := map[string]any{}
	for _, k := range itemKeys {
		if v, ok := x.Args[k]; ok {
			b[k] = v
		}
	}
	if v, ok := x.Args["new_code"]; ok {
		b["code"] = v
	}
	if len(b) == 0 {
		util.Fail(400, "Nothing to change")
	}
	x.route("PATCH", fmt.Sprintf("/api/items/%d", it.Int("id")), b)
	return itemBrief(entries.GetItem(x.W, it.Get("id")))
}

// ---------- contacts ----------

func contactList(x *Call) any {
	p := x.uid()
	where := "c.deleted_at IS NULL AND " + vis.CVIS_ANY + " AND " +
		wordsWhere(words(x.str("q", 200)), []string{"c.name", "c.email", "c.company", "c.role", "c.phone"}, p)
	p["lim"] = x.limit(50, 500)
	out := []any{}
	for _, c := range x.W.All("SELECT c.* FROM contacts c WHERE "+where+" ORDER BY c.name COLLATE NOCASE LIMIT $lim", p) {
		row := pick(c, "id", "name", "email", "phone", "company", "role")
		row["link"] = contactLink(c.Get("id"))
		out = append(out, row)
	}
	return map[string]any{"contacts": out}
}

func contactGet(x *Call) any {
	c := x.W.Get("SELECT c.* FROM contacts c WHERE c.id = $id AND c.deleted_at IS NULL AND "+vis.CVIS_ANY, db.P{"uid": x.U.ID, "id": x.num("id")})
	if c == nil {
		util.Fail(404, "Contact not found")
	}
	out := pick(c, "id", "name", "email", "phone", "company", "role", "timeslot", "notes", "created_at", "updated_at")
	out["link"] = contactLink(c.Get("id"))
	return out
}

// ---------- search ----------

func search(x *Call) any {
	ws := words(x.str("q", 200))
	if len(ws) == 0 {
		util.Fail(400, "Write what to search for")
	}
	want := map[string]bool{}
	for _, k := range x.Args.Array("kinds") {
		want[util.JSString(k)] = true
	}
	kind := func(k string) bool { return len(want) == 0 || want[k] }
	limit := x.limit(20, 100)
	var out []any
	add := func(r map[string]any) { out = append(out, r) }
	q := func(sql string, fields []string, p db.P) []*db.Row {
		p["lim"] = limit
		return x.W.All(strings.Replace(sql, "$words", wordsWhere(ws, fields, p), 1)+" LIMIT $lim", p)
	}
	if kind("entry") && len(perms.ReadableKinds(x.U.Perms)) > 0 {
		for _, e := range q(`SELECT e.* FROM entries e WHERE `+vis.VIS+` AND e.kind IN (`+readableKinds(x)+`) AND $words
      ORDER BY e.done_at IS NOT NULL, e.updated_at DESC`, []string{"e.title", "e.notes", "IFNULL(e.contact, '')", "IFNULL(e.mail_subject, '')"}, x.uid()) {
			add(map[string]any{"kind": "entry", "id": e.Get("id"), "title": e.Get("title"), "link": entryLink(e.Get("id")),
				"sub": strings.TrimSpace(e.Str("kind") + " " + doneWord(e) + " " + snippet(e.Str("notes"), 80))})
		}
	}
	if kind("mail") && x.can("mail") {
		ids, _ := x.route("GET", "/api/mail/search?"+url.Values{"q": {strings.Join(ws, " ")}}.Encode(), nil).([]any)
		for i, id := range ids {
			if i == limit {
				break
			}
			t := x.W.Get("SELECT id, subject, last_at FROM mail_threads WHERE id = ?", id)
			if t != nil {
				add(map[string]any{"kind": "mail", "id": t.Get("id"), "title": t.Get("subject"), "link": threadLink(t.Get("id")), "sub": "conversation, last " + t.Str("last_at")})
			}
		}
	}
	if kind("item") && x.can("magazzino") {
		for _, it := range q(`SELECT i.* FROM items i WHERE i.deleted_at IS NULL AND $words ORDER BY i.code COLLATE NOCASE`,
			[]string{"i.code", "i.name", "i.category", "i.notes", "IFNULL((SELECT group_concat(a.code, ' ') FROM item_aliases a WHERE a.item_id = i.id), '')"}, db.P{}) {
			add(map[string]any{"kind": "item", "id": it.Get("id"), "title": it.Str("code") + " " + it.Str("name"), "link": "#" + it.Str("code"), "sub": it.Get("category")})
		}
	}
	if kind("doc") && x.can("documenti") {
		for _, d := range q(`SELECT d.*, i.code FROM documents d JOIN items i ON i.id = d.item_id WHERE d.deleted_at IS NULL AND i.deleted_at IS NULL AND $words
      ORDER BY d.created_at DESC`, []string{"IFNULL(d.filename, '')", "d.label", "d.kind", "d.version", "IFNULL(d.url, '')", "i.code"}, db.P{}) {
			add(map[string]any{"kind": "doc", "id": d.Get("id"), "title": docTitle(d), "link": docLink(d.Get("id")), "sub": d.Str("kind") + " of #" + d.Str("code")})
		}
	}
	if kind("project") && x.can("progetti") {
		for _, p := range q(`SELECT p.* FROM projects p WHERE `+vis.PVIS+` AND $words ORDER BY p.name COLLATE NOCASE`, []string{"p.name", "p.tag", "p.notes"}, x.uid()) {
			add(map[string]any{"kind": "project", "id": p.Get("id"), "title": p.Get("name"), "link": projectLink(p.Get("id")), "sub": "@" + p.Str("tag") + " " + p.Str("status")})
		}
	}
	if kind("contact") && x.can("contatti") {
		for _, c := range q(`SELECT c.* FROM contacts c WHERE c.deleted_at IS NULL AND `+vis.CVIS_ANY+` AND $words ORDER BY c.name COLLATE NOCASE`,
			[]string{"c.name", "c.email", "c.company", "c.role"}, x.uid()) {
			add(map[string]any{"kind": "contact", "id": c.Get("id"), "title": c.Get("name"), "link": contactLink(c.Get("id")), "sub": strings.TrimSpace(c.Str("company") + " " + c.Str("email"))})
		}
	}
	if out == nil {
		out = []any{}
	}
	res := map[string]any{"results": out}
	if len(out) > limit {
		res["results"], res["more"] = out[:limit], true
	}
	return res
}

func doneWord(e *db.Row) string {
	if e.IsNull("done_at") {
		return ""
	}
	if e.Str("kind") == "mail" {
		return "sent"
	}
	return "done"
}
