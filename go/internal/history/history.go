// Package history is the inventory's history (port of server/history.js): every change to an item (fields,
// alternative codes, components, documents and their files) is kept as the item's whole state after it
// (db.ItemSnapshot), with who made it and when. Nobody saves anything by hand: the database's triggers note the
// items touched (item_dirty) and at the end of each request FlushHistory (an api.AfterWrite) writes their new state,
// only when it differs. Several edits of the same field by the same person within a few minutes make one change.
// A version is a point of the history with a name ("v3", "1.2"): the button Version on the item's page. A release
// freezes a tree (an item with its components, at any depth) with one version per item: a copy of each state stays
// in the release, so it can always be read and downloaded as it was, even after the items change or go.
package history

import (
	"log"
	"math"
	"regexp"
	"strings"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/util"
)

// MERGE_MS: the same field edited again by the same person within this time is one change.
const MERGE_MS = 3 * 60e3

func init() {
	// index.js: what a request changed in the items is written at its end, with its author; a failure is logged, the
	// request's answer stays what it was.
	api.AfterWrite(func(c *api.Ctx) {
		defer func() {
			if e := recover(); e != nil {
				log.Printf("Writing the inventory history failed %v", e)
			}
		}()
		var uid int64
		if c.User != nil {
			uid = c.User.ID
		}
		FlushHistory(c.WS, uid)
	})
}

// nullID is a user id for the database: 0 (nobody, e.g. a request without a user) is NULL.
func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// ---------- recording ----------

// FlushHistory writes the new state of every item marked in item_dirty and empties it (userID 0 = nobody). The
// marks are read inside the transaction (BEGIN IMMEDIATE): Go serves requests in parallel, and two flushes must not
// both take the same marks. Inside a transaction already open (a caller's) it runs in that one.
func FlushHistory(w *db.WS, userID int64) {
	if w.Get("SELECT 1 FROM item_dirty LIMIT 1") == nil {
		return
	}
	flush := func() {
		ids := db.Ints(w.All("SELECT item_id FROM item_dirty"), "item_id")
		w.Exec("DELETE FROM item_dirty")
		for _, id := range ids {
			record(w, id, userID)
		}
	}
	if w.InTx() {
		flush()
	} else {
		w.Tx(flush)
	}
}

func lastRow(w *db.WS, id int64) *db.Row {
	return w.Get("SELECT * FROM item_history WHERE item_id = ? ORDER BY id DESC LIMIT 1", id)
}

func rowBefore(w *db.WS, id, hid int64) *db.Row {
	return w.Get("SELECT * FROM item_history WHERE item_id = ? AND id < ? ORDER BY id DESC LIMIT 1", id, hid)
}

func versioned(w *db.WS, hid int64) bool {
	return w.Get("SELECT 1 FROM item_versions WHERE history_id = ?", hid) != nil
}

// state is JSON.parse of a stored snapshot (nil when there is none).
func state(r *db.Row, col string) *db.Row {
	if r == nil {
		return nil
	}
	v, err := db.ParseJSON([]byte(r.Str(col)))
	if err != nil {
		panic(err)
	}
	s, _ := v.(*db.Row)
	return s
}

func sameUser(v any, userID int64) bool {
	if userID == 0 {
		return v == nil
	}
	n, ok := v.(int64)
	return ok && n == userID
}

func record(w *db.WS, id, userID int64) {
	snap := db.ItemSnapshot(w, id)
	if snap == nil {
		return // purged: its history went with it
	}
	key := db.StateKey(snap)
	last := lastRow(w, id)
	if last != nil && db.StateKey(state(last, "snapshot")) == key {
		return
	}
	at := util.Now()
	// A change with a version or a note stays as it is: what comes after is another one.
	if last != nil && sameUser(last.Get("user_id"), userID) && withinMerge(last.Str("at"), at) && !versioned(w, last.Int("id")) && !last.Truthy("note") {
		if prev := rowBefore(w, id, last.Int("id")); prev != nil {
			before := state(prev, "snapshot")
			mid := state(last, "snapshot")
			a, b := DiffStates(before, mid), DiffStates(mid, snap)
			if len(a) == 1 && len(b) == 1 && a[0].Str("k") == "field" && b[0].Str("k") == "field" && a[0].Str("f") == b[0].Str("f") {
				// Back to how it was: the change is gone.
				if db.StateKey(before) == key {
					w.Exec("DELETE FROM item_history WHERE id = ?", last.Int("id"))
				} else {
					w.Exec("UPDATE item_history SET snapshot = ?, at = ? WHERE id = ?", util.JSON(snap), at, last.Int("id"))
				}
				return
			}
		}
	}
	w.Exec("INSERT INTO item_history (item_id, user_id, at, snapshot) VALUES (?, ?, ?, ?)", id, nullID(userID), at, util.JSON(snap))
}

// withinMerge is Date.parse(at) - Date.parse(lastAt) < MERGE_MS (false when a date does not parse: NaN).
func withinMerge(lastAt, at string) bool {
	a, ok1 := util.ParseISO(lastAt)
	b, ok2 := util.ParseISO(at)
	return ok1 && ok2 && float64(b.Sub(a).Milliseconds()) < MERGE_MS
}

// ---------- differences ----------

// eq is JavaScript's === between values of a snapshot: a state read back from JSON has float64 numbers where a fresh
// one has int64.
func eq(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	switch x := a.(type) {
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case int64, float64, int:
		switch b.(type) {
		case int64, float64, int:
			return util.JSNumber(a) == util.JSNumber(b)
		}
		return false
	}
	return a == b
}

// orEmpty is v ?? "" in JavaScript.
func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

// orEmptyIfFalsy is v || "" in JavaScript.
func orEmptyIfFalsy(v any) any {
	if !util.Truthy(v) {
		return ""
	}
	return v
}

func list(s *db.Row, k string) []*db.Row {
	var out []*db.Row
	items, _ := s.Get(k).([]any)
	for _, x := range items {
		if r, ok := x.(*db.Row); ok {
			out = append(out, r)
		}
	}
	return out
}

func strs(s *db.Row, k string) []string {
	var out []string
	items, _ := s.Get(k).([]any)
	for _, x := range items {
		out = append(out, util.JSString(x))
	}
	return out
}

// idKey is a Map key for an id: SameValueZero, so 3 and 3.0 are the same.
func idKey(v any) float64 { return util.JSNumber(v) }

// docLabel is how a document is named in a change: its label, file name or link, or #id.
func docLabel(d *db.Row) any {
	for _, k := range []string{"label", "filename", "url"} {
		if d.Truthy(k) {
			return d.Get(k)
		}
	}
	return "#" + util.JSString(d.Get("id"))
}

// DiffStates is what changed from state a to state b, as a list the app and the CLI write in words:
// start (the first state), deleted / restored, field (f, from, to), alias+ / alias- (code), child+ / child- (id,
// code), doc+ / doc- (id, name), docfile (id, name, version: a new file in the same document), docmeta (id, name, f,
// from, to). a nil is the first state.
func DiffStates(a, b *db.Row) []*db.Row {
	if a == nil {
		return []*db.Row{db.NewRow("k", "start")}
	}
	out := []*db.Row{}
	if !a.Truthy("deleted") && b.Truthy("deleted") {
		out = append(out, db.NewRow("k", "deleted"))
	}
	if a.Truthy("deleted") && !b.Truthy("deleted") {
		out = append(out, db.NewRow("k", "restored"))
	}
	for _, f := range db.ITEM_FIELDS {
		if !eq(orEmpty(a.Get(f)), orEmpty(b.Get(f))) {
			out = append(out, db.NewRow("k", "field", "f", f, "from", orEmpty(a.Get(f)), "to", orEmpty(b.Get(f))))
		}
	}
	lower := func(l []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range l {
			m[strings.ToLower(x)] = true
		}
		return m
	}
	aAl, bAl := strs(a, "aliases"), strs(b, "aliases")
	aa, ba := lower(aAl), lower(bAl)
	for _, c := range bAl {
		if !aa[strings.ToLower(c)] {
			out = append(out, db.NewRow("k", "alias+", "code", c))
		}
	}
	for _, c := range aAl {
		if !ba[strings.ToLower(c)] {
			out = append(out, db.NewRow("k", "alias-", "code", c))
		}
	}
	ids := func(l []*db.Row) map[float64]*db.Row {
		m := map[float64]*db.Row{}
		for _, x := range l {
			m[idKey(x.Get("id"))] = x
		}
		return m
	}
	aCh, bCh := list(a, "children"), list(b, "children")
	ac, bc := ids(aCh), ids(bCh)
	for _, c := range bCh {
		if ac[idKey(c.Get("id"))] == nil {
			out = append(out, db.NewRow("k", "child+", "id", c.Get("id"), "code", c.Get("code")))
		}
	}
	for _, c := range aCh {
		if bc[idKey(c.Get("id"))] == nil {
			out = append(out, db.NewRow("k", "child-", "id", c.Get("id"), "code", c.Get("code")))
		}
	}
	aDocs, bDocs := list(a, "docs"), list(b, "docs")
	ad, bd := ids(aDocs), ids(bDocs)
	for _, d := range bDocs {
		o := ad[idKey(d.Get("id"))]
		if o == nil {
			out = append(out, db.NewRow("k", "doc+", "id", d.Get("id"), "name", docLabel(d), "kind", d.Get("kind")))
			continue
		}
		file := !eq(o.Get("sha256"), d.Get("sha256")) || !eq(o.Get("stored"), d.Get("stored")) || !eq(o.Get("url"), d.Get("url"))
		if file {
			out = append(out, db.NewRow("k", "docfile", "id", d.Get("id"), "name", docLabel(d), "version", orEmptyIfFalsy(d.Get("version")), "from", orEmptyIfFalsy(o.Get("version"))))
		}
		fields := []string{"label", "kind", "version"}
		if file {
			fields = fields[:2]
		}
		for _, f := range fields {
			if !eq(orEmpty(o.Get(f)), orEmpty(d.Get(f))) {
				out = append(out, db.NewRow("k", "docmeta", "id", d.Get("id"), "name", docLabel(d), "f", f, "from", orEmpty(o.Get(f)), "to", orEmpty(d.Get(f))))
			}
		}
	}
	for _, d := range aDocs {
		if bd[idKey(d.Get("id"))] == nil {
			out = append(out, db.NewRow("k", "doc-", "id", d.Get("id"), "name", docLabel(d)))
		}
	}
	return out
}

// brief: long texts (the notes) are not sent whole in the list, only that they changed.
func brief(changes []*db.Row) []*db.Row {
	for i, c := range changes {
		if c.Str("k") == "field" && c.Str("f") == "notes" {
			changes[i] = db.NewRow("k", "field", "f", "notes")
		}
	}
	return changes
}

// HistoryOf is the history of an item, oldest first: each change with what it changed (without the states).
func HistoryOf(w *db.WS, itemID int64) []*db.Row {
	var prev *db.Row
	out := []*db.Row{}
	for _, r := range w.All("SELECT id, user_id, at, note, snapshot FROM item_history WHERE item_id = ? ORDER BY id", itemID) {
		s := state(r, "snapshot")
		changes := brief(DiffStates(prev, s))
		prev = s
		out = append(out, db.NewRow("id", r.Get("id"), "item_id", itemID, "user_id", r.Get("user_id"), "at", r.Get("at"), "note", r.Get("note"), "changes", changes))
	}
	return out
}

// RecentHistory is the latest changes of several items (a project's dashboard), newest first. limit is a
// JavaScript number, bound as it is (Node passed Math.min(200, +query.limit || 60)).
func RecentHistory(w *db.WS, itemIDs []int64, limit float64) []*db.Row {
	out := []*db.Row{}
	if len(itemIDs) == 0 {
		return out
	}
	rows := w.All(`SELECT id, item_id, user_id, at, note, snapshot FROM item_history WHERE item_id IN (SELECT value FROM json_each(?))
    ORDER BY id DESC LIMIT ?`, util.JSON(itemIDs), limit)
	for _, r := range rows {
		prev := rowBefore(w, r.Int("item_id"), r.Int("id"))
		out = append(out, db.NewRow("id", r.Get("id"), "item_id", r.Get("item_id"), "user_id", r.Get("user_id"), "at", r.Get("at"), "note", r.Get("note"),
			"changes", brief(DiffStates(state(prev, "snapshot"), state(r, "snapshot")))))
	}
	return out
}

// TreeItems are the items of a tree: the root and its components at any depth (not those in the trash; loops are
// fine).
func TreeItems(w *db.WS, rootID any) []int64 {
	return db.Ints(w.All(`WITH RECURSIVE t(id) AS (SELECT ? UNION SELECT l.child_id FROM item_links l JOIN t ON l.parent_id = t.id)
    SELECT t.id FROM t JOIN items i ON i.id = t.id WHERE i.deleted_at IS NULL`, util.JSNumber(rootID)), "id")
}

// historyRow is a point of an item's history, or 404.
func historyRow(w *db.WS, itemID, hid any) *db.Row {
	r := w.Get("SELECT * FROM item_history WHERE id = ? AND item_id = ?", util.JSNumber(hid), util.JSNumber(itemID))
	if r == nil {
		util.Fail(404, "Point of the history not found")
	}
	return r
}

// ---------- versions ----------

// VersionsOf are an item's versions, oldest first.
func VersionsOf(w *db.WS, itemID int64) []*db.Row {
	return w.All(`SELECT id, item_id, history_id, tag, note, created_by, created_at FROM item_versions
  WHERE item_id = ? ORDER BY id`, itemID)
}

// NextTag is the name the next version gets when none is given: major.minor.patch, the highest one of the item with
// the part chosen (bump: patch, minor, major) up by one; the first one is 1.0.0.
func NextTag(w *db.WS, itemID int64, bump string) string {
	return BumpTag(db.Strs(w.All("SELECT tag FROM item_versions WHERE item_id = ?", itemID), "tag"), bump)
}

// tagOK: a version name starts with a letter or digit (Unicode letters too), up to 40 characters.
var tagOK = regexp.MustCompile(`^[\p{L}\d][\p{L}\d._+-]{0,39}$`)

// checkTag: a valid name, not used by another version of the item (self: the version being renamed, 0 = none).
func checkTag(w *db.WS, itemID int64, tag string, self int64) string {
	if !tagOK.MatchString(tag) {
		util.Fail(400, "Version: up to 40 letters, digits and . _ + - (e.g. 1.2.0, rev-B)")
	}
	if w.Get("SELECT 1 FROM item_versions WHERE item_id = ? AND tag = ? AND id IS NOT ?", itemID, tag, nullID(self)) != nil {
		util.Fail(409, "Version {tag} already exists", map[string]any{"tag": tag})
	}
	return tag
}

// VersionOpts are makeVersion's options: Tag and Bump as sent (any JSON value), Note, HistoryID (a point of the
// history; nil or falsy = the item's state of now).
type VersionOpts struct {
	Tag, Bump, Note, HistoryID any
}

// MakeVersion makes a version of the item it at a point of its history, by default its state of now. Returns
// {id, tag, history_id}.
func MakeVersion(w *db.WS, it *db.Row, user *api.User, o VersionOpts) *db.Row {
	FlushHistory(w, user.ID) // what was just changed is in the history
	itemID := it.Int("id")
	var hid int64
	if util.Truthy(o.HistoryID) {
		hid = historyRow(w, itemID, o.HistoryID).Int("id")
	} else if last := lastRow(w, itemID); last != nil {
		hid = last.Int("id")
	}
	if hid == 0 {
		util.Fail(409, "The item has no history yet")
	}
	tag := util.Str(o.Tag, 40)
	if tag == "" {
		bump := "minor"
		if s, ok := o.Bump.(string); ok {
			for _, b := range BUMPS {
				if s == b {
					bump = s
				}
			}
		}
		tag = NextTag(w, itemID, bump)
	}
	t := checkTag(w, itemID, tag, 0)
	id := w.Exec("INSERT INTO item_versions (item_id, history_id, tag, note, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		itemID, hid, t, util.Str(o.Note, 500), user.ID, util.Now()).LastInsertID
	return db.NewRow("id", id, "tag", t, "history_id", hid)
}

func versionByID(w *db.WS, id any) *db.Row {
	v := w.Get("SELECT * FROM item_versions WHERE id = ?", util.JSNumber(id))
	if v == nil {
		util.Fail(404, "Version not found")
	}
	return v
}

// ---------- releases ----------

// pickOf is `pick[id] ?? pick[String(id)] ?? 'new'` on the body's pick (an object, or an array indexed by id).
func pickOf(pick any, id int64) any {
	var v any
	switch p := pick.(type) {
	case map[string]any:
		v = p[util.JSString(id)]
	case util.Obj:
		v = p[util.JSString(id)]
	case []any:
		if id >= 0 && id < int64(len(p)) {
			v = p[id]
		}
	}
	if v == nil {
		return "new"
	}
	return v
}

// CreateRelease makes a new release of the tree of root: pick says the version of each item of the tree (version
// id), or "new" for its state of now (a version is made if its last one is not already that state); items not in
// pick are taken as "new". pick is the body's value (an object; anything else is no choice). Returns {id}.
func CreateRelease(w *db.WS, root *db.Row, user *api.User, name, notes, pick any) *db.Row {
	n := util.Str(name, 120)
	if n == "" {
		util.Fail(400, "The release needs a name")
	}
	FlushHistory(w, user.ID)
	var id int64
	w.Tx(func() {
		items := TreeItems(w, root.Int("id"))
		type relItem struct {
			itemID, versionID int64
			tag, code, snap   any
		}
		var rows []relItem
		for _, iid := range items {
			it := w.Get("SELECT id, code FROM items WHERE id = ?", iid)
			want := pickOf(pick, iid)
			var v *db.Row
			if s, ok := want.(string); ok && s == "new" {
				head := lastRow(w, iid)
				last := w.Get("SELECT * FROM item_versions WHERE item_id = ? ORDER BY id DESC LIMIT 1", iid)
				if last != nil && head != nil && last.Int("history_id") == head.Int("id") {
					v = last
				} else {
					v = versionByID(w, MakeVersion(w, it, user, VersionOpts{Note: n}).Int("id"))
				}
			} else {
				v = w.Get("SELECT * FROM item_versions WHERE id = ? AND item_id = ?", util.JSNumber(want), iid)
				if v == nil {
					util.Fail(400, "The version chosen for {code} is not one of its versions", map[string]any{"code": it.Get("code")})
				}
			}
			snap := w.Get("SELECT snapshot FROM item_history WHERE id = ?", v.Get("history_id"))
			rows = append(rows, relItem{iid, v.Int("id"), v.Get("tag"), state(snap, "snapshot").Get("code"), snap.Get("snapshot")})
		}
		set := map[int64]bool{}
		for _, i := range items {
			set[i] = true
		}
		links := [][2]int64{}
		for _, l := range w.All("SELECT parent_id, child_id FROM item_links") {
			if set[l.Int("parent_id")] && set[l.Int("child_id")] {
				links = append(links, [2]int64{l.Int("parent_id"), l.Int("child_id")})
			}
		}
		id = w.Exec("INSERT INTO releases (item_id, name, notes, links, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			root.Get("id"), n, util.Str(notes, 4000), util.JSON(links), user.ID, util.Now()).LastInsertID
		for _, r := range rows {
			w.Exec("INSERT INTO release_items (release_id, item_id, version_id, tag, code, snapshot) VALUES (?, ?, ?, ?, ?, ?)",
				id, r.itemID, r.versionID, r.tag, r.code, r.snap)
		}
	})
	return db.NewRow("id", id)
}

// ---------- projects ----------

// ProjectItemIds are the items a project follows: linked by hand, and all those of its trees (deep: its
// subprojects' too), in the order met.
func ProjectItemIds(w *db.WS, projectID int64, deep bool) []int64 {
	pids := []int64{projectID}
	if deep {
		pids = db.Ints(w.All(`WITH RECURSIVE t(id) AS (SELECT ? UNION SELECT p.id FROM projects p JOIN t ON p.parent_id = t.id
    WHERE p.deleted_at IS NULL) SELECT id FROM t`, projectID), "id")
	}
	seen := map[int64]bool{}
	ids := []int64{}
	add := func(id int64) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, pid := range pids {
		for _, r := range w.All("SELECT item_id FROM project_items WHERE project_id = ?", pid) {
			add(r.Int("item_id"))
		}
		for _, r := range w.All("SELECT item_id FROM project_trees WHERE project_id = ?", pid) {
			for _, id := range TreeItems(w, r.Int("item_id")) {
				add(id)
			}
		}
	}
	return ids
}

// activityLimit is Math.min(200, +query.limit || 60) (a missing limit is "" here: 0, so 60 as well).
func activityLimit(q string) float64 {
	n := util.Num(q)
	if math.IsNaN(n) || n == 0 {
		n = 60
	}
	return math.Min(200, n)
}
