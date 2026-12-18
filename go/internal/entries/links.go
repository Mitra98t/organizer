package entries

import (
	"regexp"
	"strings"
	"unicode"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/parse"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

var (
	tagBadRe  = regexp.MustCompile(`[^\p{L}0-9_-]+`)
	tagEdgeRe = regexp.MustCompile(`^-+|-+$`)
)

// cleanTag: a project's tag from what was written: no accents, lower case, only letters, digits, _ and -.
func cleanTag(s string) string {
	t := strings.ToLower(parse.StripAccents(s))
	t = tagEdgeRe.ReplaceAllString(tagBadRe.ReplaceAllString(t, "-"), "")
	return util.Slice16(t, 0, 32)
}

// tagText is String(v || ”): what cleanTag received from a request body.
func tagText(v any) string {
	if !util.Truthy(v) {
		return ""
	}
	return util.JSString(v)
}

func uniqueTag(w *db.WS, name string) string {
	base := cleanTag(name)
	if base == "" {
		base = "project"
	}
	for i := 1; ; i++ {
		tag := base
		if i > 1 {
			tag = base + "-" + util.JSString(i)
		}
		if w.Get("SELECT 1 FROM projects WHERE tag = ?", tag) == nil {
			return tag
		}
	}
}

// resolveProject: the project of an @tag written in an entry; a new one when nobody has it (permission to write
// projects needed).
func resolveProject(w *db.WS, tag string, user *api.User) int64 {
	p := w.Get("SELECT p.id, p.deleted_at FROM projects p WHERE p.tag = $tag AND "+vis.PVIS_ANY, db.P{"tag": tag, "uid": user.ID})
	// Writing the @tag of a project in the trash restores it: that is clearly what is meant.
	if p != nil && !p.IsNull("deleted_at") {
		w.Exec("UPDATE projects SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", p.Get("id"))
	}
	if p != nil {
		return p.Int("id")
	}
	if w.Get("SELECT 1 FROM projects WHERE tag = ?", tag) != nil {
		util.Fail(403, "@{tag} is another user's project, not shared with you", map[string]any{"tag": tag})
	}
	// Writing @new creates the project: that needs permission to write projects.
	if !perms.Allows(user.Perms, "progetti", "write") {
		util.Fail(403, "Project @{tag} does not exist and you are not allowed to create projects", map[string]any{"tag": tag})
	}
	t := util.Now()
	return InsertId(w.Exec("INSERT INTO projects (name, tag, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?)", tag, tag, user.ID, t, t))
}

// codeTaken: a code (main or alternative) belongs to one item only; the error's message and placeholders when it is
// taken (message "" = free). self: the item that may keep it (nil = none).
func codeTaken(w *db.WS, code string, self any) (string, map[string]any) {
	if main := w.Get("SELECT code, deleted_at FROM items WHERE code = ? AND id IS NOT ?", code, self); main != nil {
		if !main.IsNull("deleted_at") {
			return "{code} is in the trash: restore it from there", map[string]any{"code": main.Str("code")}
		}
		return "Code {code} already exists", map[string]any{"code": main.Str("code")}
	}
	alias := w.Get(`SELECT a.code, i.code AS main FROM item_aliases a JOIN items i ON i.id = a.item_id
    WHERE a.code = ? AND a.item_id IS NOT ?`, code, self)
	if alias != nil {
		return "{code} is an alternative code of {main}", map[string]any{"code": alias.Str("code"), "main": alias.Str("main")}
	}
	return "", nil
}

// ensureItem: the item of a #CODE (an alternative code leads to its item; one in the trash comes back); a new one
// when nobody has it, only for whoever can write the inventory (0: for the others it stays text).
func ensureItem(w *db.WS, code string, user *api.User) int64 {
	var it *db.Row
	if alias := w.Get("SELECT item_id FROM item_aliases WHERE code = ?", code); alias != nil {
		it = w.Get("SELECT id, deleted_at FROM items WHERE id = ?", alias.Get("item_id"))
	} else {
		it = w.Get("SELECT id, deleted_at FROM items WHERE code = ?", code)
	}
	if it != nil && !it.IsNull("deleted_at") {
		w.Exec("UPDATE items SET deleted_at = NULL, deleted_by = NULL WHERE id = ?", it.Get("id"))
	}
	if it != nil {
		return it.Int("id")
	}
	if !perms.Allows(user.Perms, "magazzino", "write") {
		return 0
	}
	t := util.Now()
	return InsertId(w.Exec("INSERT INTO items (code, created_by, created_at, updated_at) VALUES (?, ?, ?, ?)", code, user.ID, t, t))
}

func logTexts(w *db.WS, entryID int64) []string {
	return db.Strs(w.All("SELECT text FROM entry_log WHERE entry_id = ?", entryID), "text")
}

// SyncEntryItems: entry↔inventory links come from the text, every #CODE in title, notes or updates (then the other
// links, SyncEntryLinks).
func SyncEntryItems(w *db.WS, entryID int64, user *api.User) {
	e := w.Get("SELECT title, notes FROM entries WHERE id = ?", entryID)
	codes := parse.ExtractCodes(strings.Join(append([]string{e.Str("title"), e.Str("notes")}, logTexts(w, entryID)...), "\n"))
	w.Exec("DELETE FROM entry_items WHERE entry_id = ?", entryID)
	for _, c := range codes {
		if id := ensureItem(w, c, user); id != 0 {
			w.Exec("INSERT OR IGNORE INTO entry_items (entry_id, item_id) VALUES (?, ?)", entryID, id)
		}
	}
	SyncEntryLinks(w, entryID)
}

// LINK_KINDS: what [[kind:ID]] can point to. mail = a mail conversation (mail_threads): personal, only whoever
// receives it sees it. topic = a whole mail topic (mail_topics): seen by whoever sees one of its conversations.
// nota = a note on a document (doc_notes): private to whoever writes it, unless shared.
var LINK_KINDS = []string{"doc", "voce", "contatto", "progetto", "mail", "topic", "nota"}

var refRe = regexp.MustCompile(`\[\[(doc|voce|contatto|progetto|mail|topic|nota):t?(\d+)\]\]`)

// SyncEntryLinks: the other links (for backlinks): [[kind:ID]] anywhere in the entry's text and, in mails,
// inventory codes written without # (the autocomplete of the mail text inserts them that way).
func SyncEntryLinks(w *db.WS, entryID int64) {
	e := w.Get("SELECT kind, title, notes, mail_subject FROM entries WHERE id = ?", entryID)
	text := strings.Join(append([]string{e.Str("title"), e.Str("notes"), e.Str("mail_subject")}, logTexts(w, entryID)...), "\n")
	w.Exec("DELETE FROM entry_links WHERE entry_id = ?", entryID)
	for _, m := range refRe.FindAllStringSubmatch(text, -1) {
		id := util.Num(m[2])
		if !(m[1] == "voce" && id == float64(entryID)) {
			w.Exec("INSERT OR IGNORE INTO entry_links (entry_id, kind, target_id) VALUES (?, ?, ?)", entryID, m[1], id)
		}
	}
	if e.Str("kind") != "mail" {
		return
	}
	body := util.JSString(e.Get("notes")) + "\n" + e.Str("mail_subject")
	for _, it := range w.All(`SELECT id, code FROM items WHERE deleted_at IS NULL UNION ALL
    SELECT a.item_id, a.code FROM item_aliases a JOIN items i ON i.id = a.item_id WHERE i.deleted_at IS NULL`) {
		if codeIn(body, it.Str("code")) {
			w.Exec("INSERT OR IGNORE INTO entry_links (entry_id, kind, target_id) VALUES (?, ?, ?)", entryID, "articolo", it.Get("id"))
		}
	}
}

func isWord(r rune) bool { return r == '_' || r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) }

// jsFold is how a JavaScript regexp with /i (without /u) compares characters: by their upper case, unless that
// turns a non-ASCII character into an ASCII one.
func jsFold(r rune) rune {
	u := unicode.ToUpper(r)
	if r >= 128 && u < 128 {
		return r
	}
	return u
}

// codeAt: code (case-insensitive) at rs[i:], not followed by a word character nor by . - / and a word character:
// the end of the match, or -1.
func codeAt(rs, code []rune, i int) int {
	if i+len(code) > len(rs) {
		return -1
	}
	for k, c := range code {
		if jsFold(rs[i+k]) != jsFold(c) {
			return -1
		}
	}
	j := i + len(code)
	if j < len(rs) && isWord(rs[j]) {
		return -1
	}
	if j+1 < len(rs) && strings.ContainsRune(".-/", rs[j]) && isWord(rs[j+1]) {
		return -1
	}
	return j
}

// codeIn is /(^|[^\w#])CODE(?![\w]|[.\-/][\w])/i: the code written in a text as a word of its own, with or
// without # (Go's regexps have no lookahead).
func codeIn(text, code string) bool {
	rs, cs := []rune(text), []rune(code)
	for i := 0; i+len(cs) <= len(rs); i++ {
		if i > 0 && (isWord(rs[i-1]) || rs[i-1] == '#') {
			continue
		}
		if codeAt(rs, cs, i) >= 0 {
			return true
		}
	}
	return false
}

// renameCode is s.replace(/(^|[\s(\[,;:])#OLD(?![\w]|[.\-/][\w])/gi, '$1#NEW').
func renameCode(s, old, code string) string {
	rs, cs := []rune(s), []rune("#"+old)
	var b strings.Builder
	last := 0
	for i := 0; i < len(rs); {
		start, end := -1, -1
		if i == 0 {
			if j := codeAt(rs, cs, 0); j >= 0 {
				start, end = 0, j
			}
		}
		if start < 0 && (util.IsJSSpace(rs[i]) || strings.ContainsRune("([,;:", rs[i])) {
			if j := codeAt(rs, cs, i+1); j >= 0 {
				start, end = i+1, j
			}
		}
		if start < 0 {
			i++
			continue
		}
		b.WriteString(string(rs[last:start]))
		b.WriteString("#" + code)
		last, i = end, end
	}
	b.WriteString(string(rs[last:]))
	return b.String()
}

// BackfillLinks: the first time with the links table, compute them for the entries already there. How many.
func BackfillLinks(w *db.WS) int {
	if w.Get("SELECT 1 FROM entry_links LIMIT 1") != nil {
		return 0
	}
	ids := db.Ints(w.All("SELECT id FROM entries"), "id")
	w.Tx(func() {
		for _, id := range ids {
			SyncEntryLinks(w, id)
		}
	})
	return len(ids)
}

// AddLog adds an update line to an entry (system: written by the server, e.g. "due date 25/11 → 28/11").
func AddLog(w *db.WS, entryID, userID int64, text string, system bool) {
	w.Exec("INSERT INTO entry_log (entry_id, user_id, text, system, created_at) VALUES (?, ?, ?, ?, ?)",
		entryID, userID, util.CanonRefs(text), util.Bool(system), util.Now())
}

func init() {
	// Entry links (backlinks): computed once for data written before they existed.
	api.Startup("entries-backfill-links", func() {
		for _, ws := range accounts.Acc.All("SELECT id, file FROM workspaces WHERE deleted_at IS NULL") {
			if n := BackfillLinks(accounts.Scope(ws)); n > 0 {
				logf("Links computed for %d entries of workspace %d", n, ws.Int("id"))
			}
		}
	})
}
