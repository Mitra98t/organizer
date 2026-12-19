package entries

import (
	"log"
	"strings"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/notify"
	"organizer/internal/parse"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

var logf = log.Printf

// today is isYmd(b.today) ? b.today : today(): the client's day, when it sends one.
func todayOf(b util.Obj) string {
	if parse.IsYmd(b.Get("today")) {
		return b.Get("today").(string)
	}
	return parse.Today()
}

// resolveContact: ">marco" becomes the email of the address-book contact with that name (if there is only one).
func resolveContact(w *db.WS, s string, user *api.User) string {
	if strings.Contains(s, "@") {
		return s
	}
	name := strings.NewReplacer(".", " ", "_", " ").Replace(s)
	exact := w.All(`SELECT email FROM contacts c WHERE c.deleted_at IS NULL AND c.email != '' AND c.name = $name COLLATE NOCASE AND `+vis.CVIS_ANY,
		db.P{"name": name, "uid": user.ID})
	if len(exact) == 1 {
		return exact[0].Str("email")
	}
	like := strings.NewReplacer("%", `\%`, "_", `\_`, `\`, `\\`).Replace(name) + "%"
	prefix := w.All(`SELECT email FROM contacts c WHERE c.deleted_at IS NULL AND c.email != '' AND c.name LIKE $like ESCAPE '\' AND `+vis.CVIS_ANY,
		db.P{"like": like, "uid": user.ID})
	if len(prefix) == 1 {
		return prefix[0].Str("email")
	}
	return s
}

func addEntryProject(w *db.WS, entryID, projectID int64) {
	w.Exec("INSERT OR IGNORE INTO entry_projects (entry_id, project_id) VALUES (?, ?)", entryID, projectID)
}

// nullable is a value for SQL where 0 (or "") means NULL.
func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// CreateEntry creates an entry from the quick-bar text and the request's fields (b: text, kind, today, notes,
// parent_id, project_id, assignee_id, after_id, shared_all, done, client_id). Returns its id. Call it in a
// transaction.
func CreateEntry(w *db.WS, b util.Obj, user *api.User) int64 {
	// Entry created offline that has already arrived (sending was repeated): return that one.
	var clientID any
	if b.Truthy("client_id") {
		cid := b.Str("client_id", 64)
		clientID = cid
		if cid != "" {
			if seen := w.Get("SELECT id FROM entries WHERE created_by = ? AND client_id = ?", user.ID, cid); seen != nil {
				return seen.Int("id")
			}
		}
	}
	base := todayOf(b)
	kindIn := "todo"
	if k, ok := b.Get("kind").(string); ok && has(KINDS, k) {
		kindIn = k
	}
	p := parse.ParseQuick(util.CanonRefs(b.Str("text", 1000)), base, kindIn)
	if p.Title == "" {
		util.Fail(400, "Write at least a few words")
	}

	var parent *db.Row
	if b.Truthy("parent_id") {
		parent = GetEntry(w, b.Get("parent_id"), user.ID)
		if !parent.IsNull("parent_id") {
			parent = GetEntry(w, parent.Get("parent_id"), user.ID) // a single level of subtasks
		}
	}
	kind := p.Kind
	if !p.KindExplicit && parent != nil {
		kind = "todo"
	}
	perms.AssertCan(user.Perms, perms.EntryArea(kind), "write")

	// All the projects: those written with @ (the first becomes the main one) plus the page's one.
	var projectIDs []int64
	add := func(id int64) {
		if !hasID(projectIDs, id) {
			projectIDs = append(projectIDs, id)
		}
	}
	for _, tag := range p.Projects {
		add(resolveProject(w, tag, user))
	}
	if b.Truthy("project_id") {
		add(GetProject(w, b.Get("project_id"), user.ID).Int("id"))
	}
	var projectID any
	if len(projectIDs) > 0 {
		projectID = projectIDs[0]
	} else if parent != nil {
		projectID = parent.Get("project_id")
	}

	title := p.Title
	var assigneeID int64
	if b.Truthy("assignee_id") {
		assigneeID = getUser(w, b.Get("assignee_id")).Int("id")
	}
	var contact any
	if p.Contact != "" {
		contact = resolveContact(w, p.Contact, user)
	}
	// +person shares, ++person shares and assigns, +all shares with everyone; unknown names stay in the title.
	sh := ShareTargets(w, p.Shares)
	if p.Assignee != "" {
		if u := findUser(w, p.Assignee); u != nil {
			assigneeID = u.Int("id")
		}
	}
	for _, n := range sh.Unknown {
		title += " +" + n
	}

	t := util.Now()
	// done: a todo marked done while offline arrives already done (at its time).
	var doneAt any
	if b.Truthy("done") {
		doneAt = t
		if s, ok := b.Get("done").(string); ok {
			if at, ok := util.ParseISO(s); ok {
				doneAt = util.ISO(at)
			}
		}
	}
	if kind == "note" {
		doneAt = nil
	}
	notes := ""
	if b.Truthy("notes") {
		notes = util.CanonRefs(b.Str("notes", 20000))
	}
	var due any
	if p.HasDue && p.Due != "" {
		due = p.Due
	}
	eventually := 0
	if kind != "note" && p.Eventually != nil && *p.Eventually {
		eventually = 1
	}
	var parentID any
	if parent != nil {
		parentID = parent.Get("id")
	}
	id := InsertId(w.Exec(`INSERT INTO entries
    (kind, title, notes, contact, due, eventually, project_id, parent_id, assignee_id, created_by, created_at, updated_at, client_id, done_at)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		kind, title, notes, contact, due, eventually, projectID, parentID, nullable(assigneeID), user.ID, t, t, clientID, doneAt))
	AddShares(w, "entry", id, without(sh.IDs, user.ID), p.ShareAll || b.Truthy("shared_all"))
	e := db.NewRow("id", id, "kind", kind, "title", title)
	notifyEntry(w, user, e, sh.IDs, assigneeID)
	for _, pid := range projectIDs[min(1, len(projectIDs)):] {
		addEntryProject(w, id, pid)
	}
	after := append([]float64{}, p.After...)
	if b.Truthy("after_id") {
		after = append(after, b.Num("after_id"))
	}
	for _, aid := range after {
		addAfter(w, e, aid, user)
	}
	if kind == "mail" { // every mail is in a thread
		tid := EnsureEntryThread(w, db.NewRow("id", id, "kind", kind, "title", title, "created_by", user.ID))
		if tid != 0 {
			AutoLink(w, tid, user.ID, title)
		}
	}
	SyncEntryItems(w, id, user)
	return id
}

func fmtDate(user *api.User, d any) string {
	s, _ := d.(string)
	if s == "" {
		return tr(user, "none")
	}
	return util.Slice16(s, 8, util.Len16(s)) + "/" + util.Slice16(s, 5, 7)
}

// UpdateEntry changes an entry (e as read, b the request's fields: title with the quick-bar tokens, notes, kind,
// due, eventually, archived, contact, mail_cc, mail_subject, project_id, assignee_id, done, awaiting, pinned,
// today). Call it in a transaction.
func UpdateEntry(w *db.WS, e *db.Row, b util.Obj, user *api.User) {
	f := db.NewRow()
	base := todayOf(b)
	kindNow := func() string {
		if f.Has("kind") {
			return f.Str("kind")
		}
		return e.Str("kind")
	}
	if b.Has("title") {
		// The title accepts the same tokens as the quick line: "!fri" while editing moves the due date.
		p := parse.ParseQuick(util.CanonRefs(b.Str("title", 1000)), base, e.Str("kind"))
		if p.Title == "" {
			util.Fail(400, "The title cannot be empty")
		}
		f.Set("title", p.Title)
		if p.KindExplicit {
			f.Set("kind", p.Kind)
		}
		if p.HasDue {
			f.Set("due", nullable(p.Due))
		}
		if p.Eventually != nil {
			f.Set("eventually", util.Bool(*p.Eventually))
		}
		// @project in the title adds the project (does not remove the others); if there is no main one, it becomes it.
		for _, tag := range p.Projects {
			pid := resolveProject(w, tag, user)
			if e.IsNull("project_id") && !f.Has("project_id") {
				f.Set("project_id", pid)
			} else {
				main := e.Get("project_id")
				if f.Has("project_id") && !f.IsNull("project_id") {
					main = f.Get("project_id")
				}
				if util.JSNumber(main) != float64(pid) {
					addEntryProject(w, e.Int("id"), pid)
				}
			}
		}
		if p.Contact != "" {
			f.Set("contact", resolveContact(w, p.Contact, user))
		}
		for _, aid := range p.After {
			addAfter(w, merge(e, db.NewRow("kind", kindNow())), aid, user)
		}
		// +person / ++person / +all in the title add shares (they never remove any): only the entry's creator (or the
		// person whose agent created it).
		sh := ShareTargets(w, p.Shares)
		if p.Assignee != "" {
			if u := findUser(w, p.Assignee); u != nil {
				f.Set("assignee_id", u.Int("id"))
			}
		}
		for _, n := range sh.Unknown {
			f.Set("title", f.Str("title")+" +"+n)
		}
		if len(sh.IDs) > 0 || p.ShareAll {
			if e.IsNull("created_by") || !vis.Owns(w, user.ID, e.Int("created_by")) {
				util.Fail(403, "Only the entry's creator decides who to share it with")
			}
			had := sharedUsers(w, "entry", e.Int("id"))
			AddShares(w, "entry", e.Int("id"), without(without(sh.IDs, user.ID), e.Int("created_by")), p.ShareAll)
			var news []int64
			for _, id := range sh.IDs {
				if !had[id] {
					news = append(news, id)
				}
			}
			notifyEntry(w, user, merge(e, db.NewRow("title", f.Get("title"))), news, 0)
		}
	}
	if b.Has("notes") {
		f.Set("notes", util.CanonRefs(b.Str("notes", 20000)))
	}
	if b.Has("kind") {
		k, ok := b.Get("kind").(string)
		if !ok || !has(KINDS, k) {
			util.Fail(400, "Invalid kind")
		}
		f.Set("kind", k)
	}
	// "eventually" also comes from due: "!eventually" (written as a date) means it.
	eventually, hasEventually := b.Get("eventually"), b.Has("eventually")
	if b.Has("due") {
		// Besides YYYY-MM-DD, the quick-bar dates: "fri", "3d", "25/11", "no" (= none), "eventually".
		word := ""
		if !b.IsNull("due") {
			word = strings.ToLower(strings.TrimPrefix(b.Str("due", 30), "!"))
		}
		if has(parse.EVENTUALLY, word) {
			eventually, hasEventually = true, true
		} else {
			var due any
			switch {
			case b.IsNull("due"):
			case parse.IsYmd(b.Get("due")):
				due = b.Get("due")
			default:
				d, ok := parse.ParseDate(word, base, kindNow() == "note")
				if !ok {
					util.Fail(400, "Invalid date")
				}
				due = nullable(d)
			}
			f.Set("due", due)
			f.Set("eventually", 0) // a date, or "no due date": no longer "eventually"
		}
	}
	if hasEventually {
		ev := 0
		if util.Truthy(eventually) && kindNow() != "note" {
			ev = 1
		}
		f.Set("eventually", ev)
		if ev == 1 {
			f.Set("due", nil)
		}
	}
	// Archived (only notes): out of the Journal, not deleted.
	if b.Has("archived") {
		if kindNow() != "note" && b.Truthy("archived") {
			util.Fail(400, "Only notes can be archived")
		}
		var at any
		if b.Truthy("archived") {
			at = e.Get("archived_at")
			if !util.Truthy(at) {
				at = util.Now()
			}
		}
		f.Set("archived_at", at)
	}
	if f.Has("kind") && f.Str("kind") != "note" && util.Truthy(e.Get("archived_at")) {
		f.Set("archived_at", nil)
	}
	for _, c := range []struct {
		k   string
		max int
	}{{"contact", 1000}, {"mail_cc", 1000}, {"mail_subject", 300}} {
		if b.Has(c.k) {
			f.Set(c.k, nullable(b.Str(c.k, c.max)))
		}
	}
	if b.Has("project_id") {
		var pid any
		if b.Truthy("project_id") {
			pid = GetProject(w, b.Get("project_id"), user.ID).Int("id")
		}
		f.Set("project_id", pid)
	}
	if b.Has("assignee_id") {
		var aid any
		if b.Truthy("assignee_id") {
			aid = getUser(w, b.Get("assignee_id")).Int("id")
		}
		f.Set("assignee_id", aid)
	}
	if b.Has("done") {
		var at any
		if b.Truthy("done") {
			at = e.Get("done_at")
			if !util.Truthy(at) {
				at = util.Now()
			}
		}
		f.Set("done_at", at)
		// A sent mail awaits a reply (until someone says it arrived or is not needed); reopened, it does not.
		if kindNow() == "mail" {
			var aw any = 0
			if b.Truthy("done") {
				aw = 1
				if util.Truthy(e.Get("done_at")) {
					aw = e.Get("awaiting_reply")
				}
			}
			f.Set("awaiting_reply", aw)
		}
	}
	if b.Has("awaiting") {
		f.Set("awaiting_reply", util.Bool(b.Get("awaiting")))
		if e.Truthy("awaiting_reply") && !b.Truthy("awaiting") && e.Truthy("done_at") {
			AddLog(w, e.Int("id"), user.ID, tr(user, "reply received"), true)
		}
	}
	if b.Has("pinned") {
		f.Set("pinned", util.Bool(b.Get("pinned")))
	}
	if len(f.Keys()) == 0 {
		return
	}
	// Permissions: writing in the entry's area and, if the kind changes (todo ↔ mail), in the new one too.
	perms.AssertCan(user.Perms, perms.EntryArea(e.Str("kind")), "write")
	if f.Has("kind") && f.Str("kind") != e.Str("kind") {
		perms.AssertCan(user.Perms, perms.EntryArea(f.Str("kind")), "write")
	}
	f.Set("updated_at", util.Now())
	id := e.Int("id")
	setFields(w, "entries", id, f)

	if f.Has("project_id") {
		w.Exec("UPDATE entries SET project_id = ? WHERE parent_id = ?", f.Get("project_id"), id)
	}
	// Mails written here are in a thread; the codes and projects they mention become its links.
	if kindNow() == "mail" {
		m := merge(e, f)
		if tid := EnsureEntryThread(w, m); tid != 0 {
			// While the conversation is only this draft, it takes its subject (or the title).
			if f.Has("title") || f.Has("mail_subject") {
				alone := w.Get("SELECT 1 FROM mail_messages WHERE thread_id = ?", tid) == nil &&
					w.Get("SELECT 1 FROM entries WHERE thread_id = ? AND id != ? AND deleted_at IS NULL", tid, id) == nil
				subj := m.Str("mail_subject")
				if subj == "" {
					subj = m.Str("title")
				}
				subject := util.Slice16(CleanSubject(subj), 0, 300)
				if alone && subject != "" {
					w.Exec("UPDATE mail_threads SET subject = ? WHERE id = ?", subject, tid)
				}
			}
			if f.Has("kind") || f.Has("notes") || f.Has("mail_subject") || f.Has("title") {
				AutoLink(w, tid, user.ID, m.Str("title")+" "+m.Str("mail_subject")+" "+m.Str("notes"))
			}
		}
	}
	// Assigned to someone else (with ++person or from the Assigned menu): tell them.
	if a := f.Int("assignee_id"); a != 0 && (e.IsNull("assignee_id") || a != e.Int("assignee_id")) {
		notifyEntry(w, user, merge(e, f), nil, a)
	}
	if util.Truthy(f.Get("done_at")) && !e.Truthy("done_at") {
		notifyFreed(w, e, user)
	}
	if e.Truthy("due") && f.Has("due") && util.JSString(f.Get("due")) != e.Str("due") {
		to := fmtDate(user, f.Get("due"))
		if util.Truthy(f.Get("eventually")) {
			to = tr(user, "eventually")
		}
		AddLog(w, id, user.ID, tr(user, "due date {from} → {to}", map[string]any{"from": fmtDate(user, e.Get("due")), "to": to}), true)
	}
	if f.Has("title") || f.Has("notes") {
		SyncEntryItems(w, id, user)
	} else if f.Has("mail_subject") || f.Has("kind") {
		SyncEntryLinks(w, id)
	}
}

// ---------- dependencies: an entry that waits for another ----------
// "try the PS5 ^12": it waits for 12 ("Mirko lands"). Until 12 is done it is not in the agenda by its date but
// under 12. Only todos and mails (notes are never done), only entries one can see, no loops.

var waits = []string{"todo", "mail"}

// addAfter: e (id, kind) waits for afterID.
func addAfter(w *db.WS, e *db.Row, afterID any, user *api.User) {
	a := GetEntry(w, afterID, user.ID)
	if !a.IsNull("deleted_at") {
		util.Fail(404, "Entry not found")
	}
	eid, aid := e.Int("id"), a.Int("id")
	if aid == eid {
		util.Fail(400, "An entry cannot wait for itself")
	}
	if !has(waits, e.Str("kind")) || !has(waits, a.Str("kind")) {
		util.Fail(400, "Only todos and mails can wait for each other")
	}
	// A loop: a already waits (also through others) for e.
	seen := map[int64]bool{}
	for stack := []int64{aid}; len(stack) > 0; {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if x == eid {
			util.Fail(400, `"{title}" already waits for this entry: they would wait for each other`, map[string]any{"title": util.Slice16(a.Str("title"), 0, 80)})
		}
		if seen[x] {
			continue
		}
		seen[x] = true
		stack = append(stack, db.Ints(w.All("SELECT after_id FROM entry_deps WHERE entry_id = ?", x), "after_id")...)
	}
	w.Exec("INSERT OR IGNORE INTO entry_deps (entry_id, after_id, created_by, created_at) VALUES (?, ?, ?, ?)", eid, aid, user.ID, util.Now())
}

// notifyFreed: done; who was waiting only for this one (assignee, otherwise creator) is told they can go on.
func notifyFreed(w *db.WS, e *db.Row, user *api.User) {
	waiting := w.All(`SELECT x.* FROM entry_deps d JOIN entries x ON x.id = d.entry_id
    WHERE d.after_id = ? AND x.done_at IS NULL AND x.deleted_at IS NULL`, e.Get("id"))
	for _, x := range waiting {
		still := w.Get(`SELECT 1 FROM entry_deps d JOIN entries a ON a.id = d.after_id
      WHERE d.entry_id = ? AND a.id != ? AND a.done_at IS NULL AND a.deleted_at IS NULL`, x.Get("id"), e.Get("id"))
		if still != nil {
			continue
		}
		to := x.Int("assignee_id")
		if to == 0 {
			to = x.Int("created_by")
		}
		notify.Notify([]int64{to}, notify.Note{WS: w.ID, Kind: "mention", Actor: user.ID, URL: "#/v/" + x.Str("id"),
			Title: notify.T(`{actor} completed "{after}": you can go on`, map[string]any{"actor": ActorName(user), "after": util.Slice16(Plain(e.Str("title")), 0, 80)}),
			Body:  notify.Plain(Plain(x.Str("title")))})
	}
}
