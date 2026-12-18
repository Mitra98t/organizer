// Package entries: entries (todo, mail, note), projects, the inventory, sharing, links and backlinks (port of the
// parts of server/api.js that are not the core's nor the documents'). Other modules call the exported functions
// with Node's names capitalised (EntryFor, CreateEntry, UpdateEntry, AddLog, AddShares, ShareTargets…).
//
// The functions take the workspace (*db.WS: inside a transaction when the caller opened one) and the person who
// acts (*api.User). Texts written in the data during a request (update lines such as "reply received") are in the
// language of user.Lang: Node's tr() used the request's language, and the router puts it there.
package entries

import (
	"regexp"
	"strings"

	"organizer/internal/api"
	"organizer/internal/core"
	"organizer/internal/db"
	"organizer/internal/i18n"
	"organizer/internal/notify"
	"organizer/internal/parse"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

var (
	KINDS    = []string{"todo", "mail", "note"}
	STATUSES = []string{"open", "paused", "closed"}
)

// ARCHIVE_DAYS: entries done longer ago than this are archived (not in /api/sync, see /api/archive).
const ARCHIVE_DAYS = 30

// ---------- the mail side ----------
// Entries written as mails live in mail conversations (maildata.js). The mail package imports this one (entryFor,
// updateEntry…), so it cannot be imported from here: it sets these functions from its init. Until then a mail is
// an entry without conversation and nothing is linked.
var (
	// EnsureEntryThread is maildata.js ensureEntryThread(e): every mail written in Organizer is in a conversation; if
	// it does not have one yet (just created) it gets one. Returns the conversation's id (0 = none).
	EnsureEntryThread = func(w *db.WS, e *db.Row) int64 { return e.Int("thread_id") }
	// AutoLink is autoLink(threadId, uid, text): the codes and projects written in the text become the
	// conversation's automatic links.
	AutoLink = func(w *db.WS, threadID, uid int64, text string) {}
	// RelinkItem is relinkItem(itemId): an item whose codes changed is linked (or unlinked) in the active
	// conversations.
	RelinkItem = func(w *db.WS, itemID int64) {}
	// EnsureTopic is ensureTopic(threadId): a conversation without a topic gets a new one (trash.js).
	EnsureTopic = func(w *db.WS, threadID int64) {}
)

var cleanSubjectRe = regexp.MustCompile(`^` + util.JSSpace + `*((?:[rR][eE]|[rR]|[fF][wW]|[fF][wW][dD]|[iI]|[aA][wW]|[sS][vV])` +
	util.JSSpace + `*(\[\d+\])?` + util.JSSpace + `*:` + util.JSSpace + `*)+`)

// CleanSubject is maildata.js cleanSubject: "Re: R: Fwd: I: subject" → "subject", the conversation's title.
func CleanSubject(s string) string { return util.Trim(cleanSubjectRe.ReplaceAllString(s, "")) }

// ---------- lookups ----------

// InsertId is the id of the row an INSERT added.
func InsertId(r db.Result) int64 { return r.LastInsertID }

// GetEntry is an entry the user sees (not in the trash), or 404.
func GetEntry(w *db.WS, id any, uid int64) *db.Row {
	e := w.Get("SELECT e.* FROM entries e WHERE e.id = $id AND "+vis.VIS, db.P{"id": util.JSNumber(id), "uid": uid})
	if e == nil {
		util.Fail(404, "Entry not found")
	}
	return e
}

// EntryFor is an entry that is visible and in an area (todo/note or mail) the user can read or write (level:
// "write" by default).
func EntryFor(w *db.WS, id any, user *api.User, level ...string) *db.Row {
	lv := "write"
	if len(level) > 0 && level[0] != "" {
		lv = level[0]
	}
	e := GetEntry(w, id, user.ID)
	perms.AssertCan(user.Perms, perms.EntryArea(e.Str("kind")), lv)
	return e
}

// GetProject is a project the user sees (not in the trash), or 404.
func GetProject(w *db.WS, id any, uid int64) *db.Row {
	p := w.Get("SELECT p.* FROM projects p WHERE p.id = $id AND "+vis.PVIS, db.P{"id": util.JSNumber(id), "uid": uid})
	if p == nil {
		util.Fail(404, "Project not found")
	}
	return p
}

// GetItem is an inventory item not in the trash, or 404.
func GetItem(w *db.WS, id any) *db.Row {
	it := w.Get("SELECT * FROM items WHERE id = ? AND deleted_at IS NULL", util.JSNumber(id))
	if it == nil {
		util.Fail(404, "Item not found")
	}
	return it
}

// findUser: a current member of the workspace by username or name (any case); nil when nobody.
func findUser(w *db.WS, name string) *db.Row {
	return w.Get("SELECT id FROM users WHERE member = 1 AND (username = $n COLLATE NOCASE OR name = $n COLLATE NOCASE)", db.P{"n": name})
}

// tr is a text in the language of whoever acts (the request's).
func tr(user *api.User, s string, vars ...map[string]any) string {
	var v map[string]any
	if len(vars) > 0 {
		v = vars[0]
	}
	lang := "en"
	if user != nil && user.Lang != "" {
		lang = user.Lang
	}
	return i18n.TrIn(lang, s, v)
}

// setFields updates the columns of f (in their order) of row id of table.
func setFields(w *db.WS, table string, id int64, f *db.Row) {
	cols := f.Keys()
	if len(cols) == 0 {
		return
	}
	sets := make([]string, len(cols))
	args := make([]any, 0, len(cols)+1)
	for i, c := range cols {
		sets[i] = c + " = ?"
		args = append(args, f.Get(c))
	}
	w.Exec("UPDATE "+table+" SET "+strings.Join(sets, ", ")+" WHERE id = ?", append(args, id)...)
}

// merge is {...a, ...b}.
func merge(a, b *db.Row) *db.Row {
	m := a.Clone()
	for _, k := range b.Keys() {
		m.Set(k, b.Get(k))
	}
	return m
}

// toLowerJS is String.prototype.toLowerCase.
func toLowerJS(s string) string { return strings.ToLower(s) }

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func hasID(list []int64, id int64) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}

// without is ids.filter(x => x !== id).
func without(ids []int64, id int64) []int64 {
	out := []int64{}
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

// readableKinds is the SQL list of the entry kinds the user can read (” when none).
func readableKinds(user *api.User) string {
	var ks []string
	for _, k := range perms.ReadableKinds(user.Perms) {
		ks = append(ks, "'"+k+"'")
	}
	if len(ks) == 0 {
		return "''"
	}
	return strings.Join(ks, ", ")
}

// ---------- notifications ----------
// Notification titles are templates with placeholders: notify translates them into each recipient's language.

var (
	assignedTitle = map[string]string{"todo": "{actor} assigned you a todo", "note": "{actor} assigned you a note", "mail": "{actor} assigned you a mail"}
	sharedTitle   = map[string]string{"todo": "{actor} shared a todo with you", "note": "{actor} shared a note with you", "mail": "{actor} shared a mail with you"}
	plainRefRe    = regexp.MustCompile(`\[\[(\w+):t?\d+\]\]`)
	plainHashRe   = regexp.MustCompile(`(^|` + util.JSSpace + `)#`)
)

// ActorName is how a person is named in notifications.
func ActorName(user *api.User) string {
	if user.Name != "" {
		return user.Name
	}
	return user.Username
}

// Plain is a text for a notification: links become "…", #CODE loses its #.
func Plain(t string) string {
	return plainHashRe.ReplaceAllString(plainRefRe.ReplaceAllString(t, "…"), "$1")
}

// notifyEntry tells whoever receives an entry (shared with +person or from the panel, assigned with ++person or
// from the menu). e needs id, kind, title; assigned 0 = nobody.
func notifyEntry(w *db.WS, user *api.User, e *db.Row, ids []int64, assigned int64) {
	shared := without(ids, assigned)
	actor := map[string]any{"actor": ActorName(user)}
	base := func(title string) notify.Note {
		return notify.Note{WS: w.ID, Kind: "mention", Title: notify.T(title, actor), Body: notify.Plain(Plain(e.Str("title"))),
			URL: "#/v/" + e.Str("id"), Actor: user.ID}
	}
	if assigned != 0 {
		t, ok := assignedTitle[e.Str("kind")]
		if !ok {
			t = "{actor} assigned you an entry"
		}
		notify.Notify([]int64{assigned}, base(t))
	}
	if len(shared) > 0 {
		t, ok := sharedTitle[e.Str("kind")]
		if !ok {
			t = "{actor} shared an entry with you"
		}
		notify.Notify(shared, base(t))
	}
}

// ---------- sharing ----------

// SHARE_TABLES: what can be shared, by kind, and its table.
var SHARE_TABLES = map[string]string{"entry": "entries", "project": "projects", "contact": "contacts", "docnote": "doc_notes",
	"mail": "mail_threads", "mailtopic": "mail_topics", "folder": "folders"}

// The column of who decides (otherwise created_by).
var shareOwner = map[string]string{"mail": "owner_id", "mailtopic": "owner_id"}

// Targets: the names written with +person resolved to workspace members; All for "all"; the unknown names.
type Targets struct {
	IDs     []int64
	All     bool
	Unknown []string
}

// ShareTargets: names written with +person → workspace members (and "all"); unknown ones are returned.
func ShareTargets(w *db.WS, names []string) Targets {
	out := Targets{IDs: []int64{}, Unknown: []string{}}
	for _, n := range names {
		if n == parse.ALL {
			out.All = true
			continue
		}
		if u := findUser(w, n); u != nil {
			out.IDs = append(out.IDs, u.Int("id"))
		} else {
			out.Unknown = append(out.Unknown, n)
		}
	}
	return out
}

// AddShares adds people (and "everyone"): from +person things are only shared, nobody is ever removed.
func AddShares(w *db.WS, kind string, id int64, ids []int64, all bool) {
	for _, uid := range ids {
		w.Exec("INSERT OR IGNORE INTO shares (kind, obj_id, user_id) VALUES (?, ?, ?)", kind, id, uid)
	}
	if all {
		w.Exec("UPDATE "+SHARE_TABLES[kind]+" SET shared_all = 1 WHERE id = ?", id)
	}
}

func sharedUsers(w *db.WS, kind string, id int64) map[int64]bool {
	had := map[int64]bool{}
	for _, r := range w.All("SELECT user_id FROM shares WHERE kind = ? AND obj_id = ?", kind, id) {
		had[r.Int("user_id")] = true
	}
	return had
}

func init() {
	// Who it is shared with (from the "Visible to" panel): replaces the list. Only its creator changes it.
	api.Route("PUT", "/api/shares/:kind/:id", func(c *api.Ctx) any {
		w, user, kind := c.WS, c.User, c.Params["kind"]
		table, ok := SHARE_TABLES[kind]
		if !ok {
			util.Fail(404, "Unknown kind")
		}
		b := c.Body()
		owner := shareOwner[kind]
		if owner == "" {
			owner = "created_by"
		}
		o := w.Get("SELECT id, "+owner+" AS created_by FROM "+table+" WHERE id = ?", util.Num(c.Params["id"]))
		if o == nil {
			util.Fail(404, "Not found")
		}
		if o.IsNull("created_by") || o.Int("created_by") != user.ID {
			util.Fail(403, "Only its creator decides who to share it with")
		}
		oid := o.Int("id")
		before := sharedUsers(w, kind, oid)
		var ids []int64
		for _, v := range b.Array("users") {
			n := util.JSNumber(v)
			if id := int64(n); float64(id) == n && id != user.ID && w.Get("SELECT 1 FROM users WHERE id = ? AND member = 1", n) != nil {
				ids = append(ids, id)
			}
		}
		w.Tx(func() {
			w.Exec("DELETE FROM shares WHERE kind = ? AND obj_id = ?", kind, oid)
			w.Exec("UPDATE "+table+" SET shared_all = ? WHERE id = ?", util.Bool(b.Get("all")), oid)
			AddShares(w, kind, oid, ids, false)
		})
		// Only to whoever has just been added (not to "everyone": that would notify each person about everything).
		var added []int64
		for _, id := range ids {
			if !before[id] {
				added = append(added, id)
			}
		}
		if len(added) == 0 {
			return nil
		}
		if kind == "entry" {
			notifyEntry(w, user, w.Get("SELECT * FROM entries WHERE id = ?", oid), added, 0)
			return nil
		}
		row := w.Get("SELECT * FROM "+table+" WHERE id = ?", oid)
		what := map[string][3]string{
			"project":   {"{actor} shared a project with you", "name", "#/p/" + util.JSString(oid)},
			"contact":   {"{actor} shared a contact with you", "name", "#/contatti/" + util.JSString(oid)},
			"docnote":   {"{actor} shared a note on a document with you", "text", ""},
			"mail":      {"{actor} shared a mail conversation with you", "subject", "#/t/" + util.JSString(row.Get("topic_id")) + "?th=" + util.JSString(oid)},
			"mailtopic": {"{actor} shared a mail topic with you", "title", "#/t/" + util.JSString(oid)},
			"folder":    {"{actor} shared a connected folder with you", "name", "#/cartelle/" + util.JSString(oid)},
		}[kind]
		body := row.Get(what[1])
		if !util.Truthy(body) {
			body = row.Get("email")
		}
		text := ""
		if util.Truthy(body) {
			text = util.JSString(body)
		}
		url := what[2]
		if url == "" {
			url = "#/d/" + util.JSString(row.Get("doc_id")) + "?n=" + util.JSString(row.Get("id"))
		}
		notify.Notify(added, notify.Note{WS: w.ID, Kind: "mention", Title: notify.T(what[0], map[string]any{"actor": ActorName(user)}),
			Body: notify.Plain(Plain(text)), URL: url, Actor: user.ID})
		return nil
	})
}

// getUser is the person's copy in the workspace (404 when missing).
func getUser(w *db.WS, id any) *db.Row { return core.GetUser(w, id) }
