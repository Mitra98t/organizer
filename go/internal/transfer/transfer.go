// Package transfer exports and imports a person's data, to take it to another workspace or another server (port of
// server/transfer.js, Settings → Your data). Anyone can do it, not only admins.
//   - Export (GET /api/export): a .zip with organizer-export.json (the table rows, readable) and in files/ the real
//     files of documents and attachments. Inside: all the workspace's inventory and documents (they belong to
//     everyone) and what the person created: entries (todos, journal, written mails), projects, contacts, notes on
//     documents, their mail. Nothing private of others, no chat. Only the areas they can read.
//   - Import (POST /api/import): added to the current workspace, overwriting nothing, only in the areas one can
//     write. An item with the same code (or alternative code) stays as it is and only takes the documents it is
//     missing; a project with the same tag and a contact with the same email are merged with the existing ones.
//     Everything that arrives belongs to whoever imports it. Ids change: [[…]] links in the texts are updated;
//     those to things not exported become their name in plain text.
package transfer

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/zip"
)

const FORMAT = "organizer-export"

var refRe = regexp.MustCompile(`\[\[(doc|voce|contatto|progetto|mail|topic|nota):t?(\d+)\]\]`)

// refName: the query that names the thing a [[kind:id]] link points to.
var refName = map[string]string{
	"doc":      "SELECT COALESCE(NULLIF(label, ''), filename, url) AS n FROM documents WHERE id = ?",
	"voce":     "SELECT title AS n FROM entries WHERE id = ?",
	"contatto": "SELECT COALESCE(NULLIF(name, ''), email) AS n FROM contacts WHERE id = ?",
	"progetto": "SELECT name AS n FROM projects WHERE id = ?",
	"mail":     "SELECT subject AS n FROM mail_threads WHERE id = ?",
	"topic":    "SELECT title AS n FROM mail_topics WHERE id = ?",
	"nota":     "SELECT substr(text, 1, 120) AS n FROM doc_notes WHERE id = ?",
}

// ---------- export ----------

// indent is JSON.stringify(v, null, 1).
func indent(v any) []byte {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(util.JSON(v)), "", " "); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func export(c *api.Ctx) any {
	w, user := c.WS, c.User
	uid := user.ID
	can := func(area string) bool { return perms.Allows(user.Perms, area) }
	p := db.P{"uid": uid}
	T := &db.Row{} // the tables, in Node's order
	if can("magazzino") {
		T.Set("items", w.All("SELECT * FROM items WHERE deleted_at IS NULL"))
		T.Set("item_aliases", w.All("SELECT a.* FROM item_aliases a JOIN items i ON i.id = a.item_id WHERE i.deleted_at IS NULL"))
		T.Set("item_links", w.All(`SELECT l.* FROM item_links l JOIN items p ON p.id = l.parent_id JOIN items c ON c.id = l.child_id
      WHERE p.deleted_at IS NULL AND c.deleted_at IS NULL`))
		T.Set("category_colors", w.All("SELECT * FROM category_colors"))
	}
	if can("documenti") {
		// Not the links to a connected folder (folders.js): it is only in this workspace.
		T.Set("documents", w.All("SELECT d.* FROM documents d JOIN items i ON i.id = d.item_id WHERE d.deleted_at IS NULL AND i.deleted_at IS NULL AND d.folder_id IS NULL"))
		T.Set("doc_kinds", w.All("SELECT * FROM doc_kinds"))
		T.Set("doc_pages", w.All("SELECT p.* FROM doc_pages p JOIN documents d ON d.id = p.doc_id JOIN items i ON i.id = d.item_id WHERE d.deleted_at IS NULL AND i.deleted_at IS NULL"))
		T.Set("doc_notes", w.All(`SELECT n.* FROM doc_notes n JOIN documents d ON d.id = n.doc_id
      WHERE n.created_by = $uid AND n.deleted_at IS NULL AND d.deleted_at IS NULL AND d.folder_id IS NULL`, p))
	}
	if can("progetti") {
		T.Set("projects", w.All("SELECT * FROM projects WHERE created_by = $uid AND deleted_at IS NULL", p))
		T.Set("project_items", w.All("SELECT pi.* FROM project_items pi JOIN projects p ON p.id = pi.project_id WHERE p.created_by = $uid AND p.deleted_at IS NULL", p))
	}
	if can("contatti") {
		T.Set("contacts", w.All("SELECT * FROM contacts WHERE created_by = $uid AND deleted_at IS NULL", p))
	}
	pk := db.P{"uid": uid, "kinds": util.JSON(perms.ReadableKinds(user.Perms))}
	T.Set("entries", w.All("SELECT * FROM entries WHERE created_by = $uid AND deleted_at IS NULL AND kind IN (SELECT value FROM json_each($kinds))", pk))
	const mine = "SELECT id FROM entries WHERE created_by = $uid AND deleted_at IS NULL AND kind IN (SELECT value FROM json_each($kinds))"
	T.Set("entry_log", w.All("SELECT * FROM entry_log WHERE entry_id IN ("+mine+")", pk))
	T.Set("entry_projects", w.All("SELECT * FROM entry_projects WHERE entry_id IN ("+mine+")", pk))
	T.Set("entry_deps", w.All("SELECT entry_id, after_id FROM entry_deps WHERE entry_id IN ("+mine+") AND after_id IN ("+mine+")", pk))
	T.Set("entry_items", w.All("SELECT * FROM entry_items WHERE entry_id IN ("+mine+")", pk))
	T.Set("entry_links", w.All("SELECT * FROM entry_links WHERE entry_id IN ("+mine+")", pk))
	if can("mail") {
		T.Set("mail_attachments", w.All("SELECT * FROM mail_attachments WHERE entry_id IN ("+mine+")", pk))
		T.Set("mail_topics", w.All("SELECT * FROM mail_topics WHERE owner_id = $uid", p))
		T.Set("mail_topic_links", w.All("SELECT l.* FROM mail_topic_links l JOIN mail_topics t ON t.id = l.topic_id WHERE t.owner_id = $uid", p))
		T.Set("mail_threads", w.All("SELECT * FROM mail_threads WHERE owner_id = $uid AND deleted_at IS NULL", p))
		const threads = "SELECT id FROM mail_threads WHERE owner_id = $uid AND deleted_at IS NULL"
		T.Set("mail_messages", w.All("SELECT * FROM mail_messages WHERE thread_id IN ("+threads+")", p))
		T.Set("mail_thread_links", w.All("SELECT * FROM mail_thread_links WHERE thread_id IN ("+threads+")", p))
	}
	rows := func(k string) []*db.Row { r, _ := T.Get(k).([]*db.Row); return r }

	// The names of things mentioned in the texts ([[voce:12]]…): if they do not arrive with the export, on import
	// they become plain text (the ids from there would belong to other things).
	names := &db.Row{}
	var texts []any
	for _, e := range rows("entries") {
		texts = append(texts, e.Get("title"), e.Get("notes"), e.Get("mail_subject"))
	}
	for _, t := range []struct{ table, col string }{{"entry_log", "text"}, {"doc_notes", "text"}, {"projects", "notes"}, {"contacts", "notes"}, {"items", "notes"}} {
		for _, r := range rows(t.table) {
			texts = append(texts, r.Get(t.col))
		}
	}
	for _, t := range texts {
		s := ""
		if util.Truthy(t) {
			s = util.JSString(t)
		}
		for _, m := range refRe.FindAllStringSubmatch(s, -1) {
			if names.Truthy(m[0]) {
				continue
			}
			var n any
			if r := w.Get(refName[m[1]], util.Num(m[2])); r != nil && r.Truthy("n") {
				n = r.Get("n")
			}
			names.Set(m[0], n)
		}
	}

	// The files: documents and attachments that really are on the server.
	var files []zip.File
	seen := map[string]bool{}
	for _, r := range append(rows("documents"), rows("mail_attachments")...) {
		f := r.Str("stored")
		if !r.Truthy("stored") || seen[f] {
			continue
		}
		seen[f] = true
		if data, err := os.ReadFile(documents.FileOf(f)); err == nil {
			files = append(files, zip.File{Name: "files/" + f, Data: data})
		}
	}
	wsName := ""
	if ws := accounts.WorkspaceByID(user.WorkspaceID); ws != nil {
		wsName = ws.Str("name")
	}
	me := accounts.Acc.Get("SELECT id, username, name FROM users WHERE id = ?", uid)
	meta := db.NewRow("format", FORMAT, "version", 1, "exported_at", util.Now(), "by", me, "workspace", wsName, "names", names, "tables", T)
	body := zip.Zip(append([]zip.File{{Name: "organizer-export.json", Data: indent(meta)}}, files...))
	stamp := util.ISO(time.Now())[:10]
	h := c.W.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Content-Disposition", `attachment; filename="organizer-`+me.Str("username")+"-"+stamp+`.zip"`)
	c.W.WriteHeader(200)
	c.W.Write(body)
	return nil
}

// ---------- import ----------

// row is a decoded row of the export (a JSON object).
type row = map[string]any

// cols are the columns a table really has.
func cols(w *db.WS, table string) map[string]bool {
	out := map[string]bool{}
	for _, c := range w.All("SELECT name FROM pragma_table_info(?)", table) {
		out[c.Str("name")] = true
	}
	return out
}

// with is {...r, k: v, …}.
func with(r row, kv ...any) row {
	out := row{}
	for k, v := range r {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

// ids maps the export's ids to the new ones (0: none, as a Map that has nothing or null for it). Only numbers are
// keys, as in a JavaScript Map where 5 and "5" differ.
type ids map[float64]int64

func key(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	}
	return 0, false
}

func (m ids) get(v any) int64 {
	if k, ok := key(v); ok {
		return m[k]
	}
	return 0
}

func (m ids) set(v any, id int64) {
	if k, ok := key(v); ok {
		m[k] = id
	}
}

// orNull is `id ?? null` for a new id.
func orNull(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

type importer struct {
	w     *db.WS
	meta  util.Obj
	files map[string]zip.Entry
	cols  map[string]map[string]bool
}

// insert adds a row with the columns the table really has (the export may come from another version): its new id,
// or 0 when it was ignored (already there).
func (im *importer) insert(table string, r row) int64 {
	if im.cols[table] == nil {
		im.cols[table] = cols(im.w, table)
	}
	var keys []string
	for k := range r {
		if k != "id" && im.cols[table][k] {
			keys = append(keys, k)
		}
	}
	quoted := make([]string, len(keys))
	marks := make([]string, len(keys))
	args := make([]any, len(keys))
	for i, k := range keys {
		quoted[i] = `"` + k + `"`
		marks[i] = "?"
		args[i] = r[k]
	}
	res := im.w.Exec(`INSERT OR IGNORE INTO "`+table+`" (`+strings.Join(quoted, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...)
	if res.Changes == 0 {
		return 0
	}
	return res.LastInsertID
}

// copyFile writes a file of the archive (files/<old name>) in uploads/ under a new name ("" when it is not there).
func (im *importer) copyFile(old any) string {
	if !util.Truthy(old) {
		return ""
	}
	f, ok := im.files["files/"+util.JSString(old)]
	if !ok {
		return ""
	}
	data, err := f()
	if err != nil {
		panic(err)
	}
	name := documents.RandomName()
	if err := os.WriteFile(documents.FileOf(name), data, 0o644); err != nil {
		panic(err)
	}
	return name
}

func table(T util.Obj, name string) []row {
	var out []row
	for _, x := range T.Array(name) {
		if r, ok := x.(map[string]any); ok {
			out = append(out, r)
		} else {
			out = append(out, row{}) // a row that is not an object: all its fields are undefined
		}
	}
	return out
}

var (
	hashAfterSpace = regexp.MustCompile(`(^|` + util.JSSpace + `)#`)
	anyRef         = regexp.MustCompile(`\[\[\w+:t?\d+\]\]`)
)

func (im *importer) run(user *api.User) *db.Row {
	w, meta := im.w, im.meta
	T := meta.Obj("tables")
	uid := user.ID
	var from any
	if by := meta.Obj("by"); by != nil {
		from = by["id"]
	}
	can := func(area string) bool { return perms.Allows(user.Perms, area, "write") }
	at := util.Now()
	M := map[string]ids{"items": {}, "documents": {}, "projects": {}, "contacts": {}, "entries": {}, "mail_topics": {}, "mail_threads": {}, "mail_messages": {}, "doc_notes": {}}
	n := db.NewRow("articoli", 0, "articoliUniti", 0, "documenti", 0, "voci", 0, "progetti", 0, "progettiUniti", 0, "contatti", 0, "contattiUniti", 0,
		"note", 0, "conversazioni", 0)
	count := map[string]int{}
	skipped := []any{}
	skip := func(area string) {
		for _, s := range skipped {
			if s == area {
				return
			}
		}
		skipped = append(skipped, area)
	}
	has := func(name string) bool { return len(T.Array(name)) > 0 }
	mine := func(r row, kv ...any) row {
		return with(with(r, "created_by", uid, "deleted_at", nil, "deleted_by", nil), kv...)
	}
	// [[kind:id]] links: to the new id, or to the plain name if the thing did not arrive.
	refMap := map[string]string{"doc": "documents", "voce": "entries", "contatto": "contacts", "progetto": "projects", "mail": "mail_threads", "topic": "mail_topics", "nota": "doc_notes"}
	names := meta.Obj("names")
	fixRefs := func(s any) any {
		if s == nil {
			return s
		}
		return refRe.ReplaceAllStringFunc(util.JSString(s), func(m string) string {
			g := refRe.FindStringSubmatch(m)
			if to := M[refMap[g[1]]].get(util.Num(g[2])); to != 0 {
				return "[[" + g[1] + ":" + strconv.FormatInt(to, 10) + "]]"
			}
			plain := m[2 : len(m)-2]
			if names != nil && util.Truthy(names[m]) {
				plain = util.JSString(names[m])
			}
			return hashAfterSpace.ReplaceAllString(plain, "$1")
		})
	}

	// Inventory: by code (also alternative, also in the trash: then it comes back).
	if has("items") && !can("magazzino") {
		skip("magazzino")
	}
	if can("magazzino") {
		for _, it := range table(T, "items") {
			hit := w.Get(`SELECT id, deleted_at FROM items WHERE code = ? UNION ALL
        SELECT i.id, i.deleted_at FROM item_aliases a JOIN items i ON i.id = a.item_id WHERE a.code = ?`, it["code"], it["code"])
			if hit != nil {
				if hit.Truthy("deleted_at") {
					w.Exec("UPDATE items SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", hit.Get("id"))
				}
				M["items"].set(it["id"], hit.Int("id"))
				count["articoliUniti"]++
			} else {
				created := it["created_at"]
				if !util.Truthy(created) {
					created = at
				}
				M["items"].set(it["id"], im.insert("items", mine(it, "created_at", created, "updated_at", at)))
				count["articoli"]++
			}
		}
		for _, a := range table(T, "item_aliases") {
			if id := M["items"].get(a["item_id"]); id != 0 {
				im.insert("item_aliases", with(a, "item_id", id))
			}
		}
		for _, l := range table(T, "item_links") {
			p, c := M["items"].get(l["parent_id"]), M["items"].get(l["child_id"])
			if p != 0 && c != 0 {
				im.insert("item_links", with(l, "parent_id", p, "child_id", c))
			}
		}
		for _, c := range table(T, "category_colors") {
			im.insert("category_colors", c)
		}
	} else {
		// Without being able to write the inventory, the items already there are still needed (documents, entries).
		for _, it := range table(T, "items") {
			if hit := w.Get("SELECT id FROM items WHERE code = ? AND deleted_at IS NULL", it["code"]); hit != nil {
				M["items"].set(it["id"], hit.Int("id"))
			}
		}
	}

	// Documents: those the item does not have yet (same content or same link), with their file.
	if has("documents") && !can("documenti") {
		skip("documenti")
	}
	if can("documenti") {
		for _, k := range table(T, "doc_kinds") {
			im.insert("doc_kinds", with(k, "created_by", uid))
		}
		for _, d := range table(T, "documents") {
			item := M["items"].get(d["item_id"])
			if item == 0 {
				continue
			}
			var same *db.Row
			if util.Truthy(d["url"]) {
				same = w.Get("SELECT id FROM documents WHERE item_id = ? AND url = ? AND deleted_at IS NULL", item, d["url"])
			} else if util.Truthy(d["sha256"]) {
				same = w.Get("SELECT id FROM documents WHERE item_id = ? AND sha256 = ? AND deleted_at IS NULL", item, d["sha256"])
			}
			if same != nil {
				M["documents"].set(d["id"], same.Int("id"))
				continue
			}
			var stored any
			if !util.Truthy(d["url"]) {
				s := im.copyFile(d["stored"])
				if s == "" {
					continue // the file is not in the archive
				}
				stored = s
			}
			M["documents"].set(d["id"], im.insert("documents", mine(d, "item_id", item, "stored", stored)))
			count["documenti"]++
		}
		// Saved copies of link pages, for the documents that do not have one yet.
		for _, p := range table(T, "doc_pages") {
			doc := M["documents"].get(p["doc_id"])
			if doc != 0 && w.Get("SELECT 1 FROM doc_pages WHERE doc_id = ?", doc) == nil {
				im.insert("doc_pages", with(p, "doc_id", doc))
			}
		}
	}

	// Projects (by tag) and contacts (by address).
	if has("projects") && !can("progetti") {
		skip("progetti")
	}
	if can("progetti") {
		for _, p := range table(T, "projects") {
			if hit := w.Get("SELECT id FROM projects WHERE tag = ? AND deleted_at IS NULL", p["tag"]); hit != nil {
				M["projects"].set(p["id"], hit.Int("id"))
				count["progettiUniti"]++
				continue
			}
			M["projects"].set(p["id"], im.insert("projects", mine(p, "parent_id", nil)))
			count["progetti"]++
		}
		for _, p := range table(T, "projects") {
			if util.Truthy(p["parent_id"]) {
				if parent := M["projects"].get(p["parent_id"]); parent != 0 {
					w.Exec("UPDATE projects SET parent_id = ? WHERE id = ? AND parent_id IS NULL", parent, orNull(M["projects"].get(p["id"])))
				}
			}
		}
		for _, x := range table(T, "project_items") {
			pid, iid := M["projects"].get(x["project_id"]), M["items"].get(x["item_id"])
			if pid != 0 && iid != 0 {
				im.insert("project_items", with(x, "project_id", pid, "item_id", iid))
			}
		}
	} else {
		for _, p := range table(T, "projects") {
			if hit := w.Get("SELECT id FROM projects WHERE tag = ? AND deleted_at IS NULL", p["tag"]); hit != nil {
				M["projects"].set(p["id"], hit.Int("id"))
			}
		}
	}
	if has("contacts") && !can("contatti") {
		skip("contatti")
	}
	if can("contatti") {
		for _, c := range table(T, "contacts") {
			if util.Truthy(c["email"]) {
				if hit := w.Get("SELECT id FROM contacts WHERE email != '' AND lower(email) = lower(?) AND deleted_at IS NULL", c["email"]); hit != nil {
					M["contacts"].set(c["id"], hit.Int("id"))
					count["contattiUniti"]++
					continue
				}
			}
			M["contacts"].set(c["id"], im.insert("contacts", mine(c)))
			count["contatti"]++
		}
	}

	// Mail: topics and conversations first, because the mails written here belong to them.
	mailOk := can("mail")
	if has("mail_threads") && !mailOk {
		skip("mail")
	}
	if mailOk {
		for _, t := range table(T, "mail_topics") {
			M["mail_topics"].set(t["id"], im.insert("mail_topics", with(t, "owner_id", uid, "shared_all", 0)))
		}
		for _, t := range table(T, "mail_threads") {
			id := im.insert("mail_threads", with(t, "owner_id", uid, "topic_id", orNull(M["mail_topics"].get(t["topic_id"])), "shared_all", 0, "deleted_at", nil, "deleted_by", nil))
			M["mail_threads"].set(t["id"], id)
			if id != 0 {
				entries.EnsureTopic(w, id) // without its topic (e.g. an export from before topics): a new one
			}
			count["conversazioni"]++
		}
	}

	// Notes on documents before entries, which may mention them ([[nota:…]]); their texts are fixed at the end.
	if can("documenti") {
		for _, x := range table(T, "doc_notes") {
			doc := M["documents"].get(x["doc_id"])
			if doc == 0 {
				continue
			}
			M["doc_notes"].set(x["id"], im.insert("doc_notes", mine(x, "doc_id", doc)))
			count["note"]++
		}
	}

	// Entries: mine, with their updates, projects, items and links.
	areaOf := func(kind any) string {
		if k, ok := kind.(string); ok && k == "mail" {
			return "mail"
		}
		return "voci"
	}
	for _, e := range table(T, "entries") {
		if !can(areaOf(e["kind"])) {
			skip(areaOf(e["kind"]))
			continue
		}
		var assignee any
		if util.Truthy(e["assignee_id"]) && same(e["assignee_id"], from) {
			assignee = uid
		}
		M["entries"].set(e["id"], im.insert("entries", mine(e, "parent_id", nil, "reply_to", nil,
			"project_id", orNull(M["projects"].get(e["project_id"])), "assignee_id", assignee, "thread_id", orNull(M["mail_threads"].get(e["thread_id"])))))
		count["voci"]++
	}
	if mailOk {
		for _, m := range table(T, "mail_messages") {
			if th := M["mail_threads"].get(m["thread_id"]); th != 0 {
				M["mail_messages"].set(m["id"], im.insert("mail_messages", with(m, "thread_id", th, "entry_id", orNull(M["entries"].get(m["entry_id"])))))
			}
		}
	}
	for _, e := range table(T, "entries") {
		id := M["entries"].get(e["id"])
		if id == 0 {
			continue
		}
		w.Exec("UPDATE entries SET parent_id = ?, reply_to = ?, title = ?, notes = ?, mail_subject = ? WHERE id = ?",
			orNull(M["entries"].get(e["parent_id"])), orNull(M["mail_messages"].get(e["reply_to"])), fixRefs(e["title"]), fixRefs(e["notes"]), fixRefs(e["mail_subject"]), id)
	}
	for _, l := range table(T, "entry_log") {
		if id := M["entries"].get(l["entry_id"]); id != 0 {
			im.insert("entry_log", with(l, "entry_id", id, "user_id", uid, "text", fixRefs(l["text"])))
		}
	}
	for _, x := range table(T, "entry_deps") {
		a, b := M["entries"].get(x["entry_id"]), M["entries"].get(x["after_id"])
		if a != 0 && b != 0 {
			im.insert("entry_deps", row{"entry_id": a, "after_id": b, "created_by": uid, "created_at": util.Now()})
		}
	}
	for _, x := range table(T, "entry_projects") {
		e, p := M["entries"].get(x["entry_id"]), M["projects"].get(x["project_id"])
		if e != 0 && p != 0 {
			im.insert("entry_projects", row{"entry_id": e, "project_id": p})
		}
	}
	for _, x := range table(T, "entry_items") {
		e, i := M["entries"].get(x["entry_id"]), M["items"].get(x["item_id"])
		if e != 0 && i != 0 {
			im.insert("entry_items", row{"entry_id": e, "item_id": i})
		}
	}
	target := map[string]string{"doc": "documents", "voce": "entries", "contatto": "contacts", "progetto": "projects", "mail": "mail_threads", "topic": "mail_topics", "nota": "doc_notes", "articolo": "items"}
	targetOf := func(kind, id any) int64 {
		k, _ := kind.(string)
		if m, ok := M[target[k]]; ok && target[k] != "" {
			return m.get(id)
		}
		return 0
	}
	for _, x := range table(T, "entry_links") {
		e, to := M["entries"].get(x["entry_id"]), targetOf(x["kind"], x["target_id"])
		if e != 0 && to != 0 {
			im.insert("entry_links", row{"entry_id": e, "kind": x["kind"], "target_id": to})
		}
	}
	for _, a := range table(T, "mail_attachments") {
		entry := M["entries"].get(a["entry_id"])
		if entry == 0 {
			continue
		}
		var doc int64
		if util.Truthy(a["doc_id"]) {
			doc = M["documents"].get(a["doc_id"])
		}
		stored := ""
		if util.Truthy(a["stored"]) {
			stored = im.copyFile(a["stored"])
		}
		if doc == 0 && stored == "" {
			continue
		}
		var s any
		if stored != "" {
			s = stored
		}
		im.insert("mail_attachments", with(a, "entry_id", entry, "doc_id", orNull(doc), "stored", s, "created_by", uid))
	}
	if mailOk {
		for _, l := range table(T, "mail_thread_links") {
			th, to := M["mail_threads"].get(l["thread_id"]), targetOf(l["kind"], l["target_id"])
			if th != 0 && to != 0 {
				im.insert("mail_thread_links", with(l, "thread_id", th, "target_id", to))
			}
		}
		for _, l := range table(T, "mail_topic_links") {
			tp, to := M["mail_topics"].get(l["topic_id"]), targetOf(l["kind"], l["target_id"])
			if tp != 0 && to != 0 {
				im.insert("mail_topic_links", with(l, "topic_id", tp, "target_id", to))
			}
		}
	}

	// Texts of new notes, projects, contacts and items: links updated.
	for _, t := range []string{"doc_notes", "projects", "contacts", "items"} {
		field := "notes"
		if t == "doc_notes" {
			field = "text"
		}
		for _, r := range table(T, t) {
			id := M[t].get(r["id"])
			if id != 0 && util.Truthy(r[field]) && anyRef.MatchString(util.JSString(r[field])) {
				w.Exec("UPDATE "+t+" SET "+field+" = ? WHERE id = ? AND "+field+" = ?", fixRefs(r[field]), id, r[field])
			}
		}
	}
	for _, k := range n.Keys() {
		n.Set(k, count[k])
	}
	return n.Set("saltati", skipped)
}

// same is === between two JSON values (numbers or strings).
func same(a, b any) bool {
	if x, ok := key(a); ok {
		y, ok := key(b)
		return ok && x == y
	}
	x, ok1 := a.(string)
	y, ok2 := b.(string)
	return ok1 && ok2 && x == y
}

func init() {
	api.Route("GET", "/api/export", export, api.Quiet)

	api.Route("POST", "/api/import", func(c *api.Ctx) any {
		up := documents.SaveUpload(c.R)
		file := documents.FileOf(up.Stored)
		defer os.Remove(file)
		data, err := os.ReadFile(file)
		if err != nil {
			panic(err)
		}
		files, _, err := zip.Unzip(data)
		if err != nil {
			util.Fail(400, `The file is not an Organizer export (it needs the .zip downloaded from "Export my data")`)
		}
		var meta util.Obj
		if raw, ok := files["organizer-export.json"]; ok {
			text, err := raw()
			if err != nil {
				panic(err)
			}
			var v any
			if err := json.Unmarshal(text, &v); err != nil {
				panic(err) // JSON.parse threw: a 500, as in Node
			}
			if m, ok := v.(map[string]any); ok {
				meta = m
			}
		}
		if s, _ := meta.Get("format").(string); s != FORMAT {
			util.Fail(400, "The file is not an Organizer export")
		}
		if meta.Has("version") && util.JSNumber(meta.Get("version")) > 1 {
			util.Fail(400, "The export comes from a newer version of the app: update the app first")
		}
		var out *db.Row
		c.WS.Tx(func() {
			out = (&importer{w: c.WS, meta: meta, files: files, cols: map[string]map[string]bool{}}).run(c.User)
		})
		return out
	})
}
