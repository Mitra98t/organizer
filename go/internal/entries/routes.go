package entries

import (
	"math"
	"time"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/notify"
	"organizer/internal/parse"
	"organizer/internal/perms"
	"organizer/internal/util"
	"organizer/internal/vis"
)

func init() {
	api.Route("GET", "/api/archive", func(c *api.Ctx) any {
		q := "%" + util.Str(c.Query["q"], 200) + "%"
		cutoff := util.ISO(time.Now().Add(-ARCHIVE_DAYS * 24 * time.Hour))
		return c.WS.All(`SELECT e.* FROM entries e WHERE `+vis.VIS+` AND e.kind IN (`+readableKinds(c.User)+`) AND e.done_at IS NOT NULL AND e.done_at <= $cutoff
    AND (e.title LIKE $q OR e.notes LIKE $q OR e.contact LIKE $q) ORDER BY e.done_at DESC LIMIT 200`,
			db.P{"uid": c.User.ID, "cutoff": cutoff, "q": q})
	})

	// ---------- entries (todo / mail / note) ----------
	api.Route("POST", "/api/entries", func(c *api.Ctx) any {
		b := c.Body()
		var id int64
		c.WS.Tx(func() { id = CreateEntry(c.WS, b, c.User) })
		return map[string]any{"id": id}
	})

	api.Route("POST", "/api/entries/:id/after", func(c *api.Ctx) any {
		b := c.Body()
		e := EntryFor(c.WS, c.Params["id"], c.User)
		c.WS.Tx(func() { addAfter(c.WS, e, b.Get("after_id"), c.User) })
		return nil
	})

	// All of them at once (dragging in the agenda: moved under another entry, or back to the top): the list given
	// replaces the current one; [] = it waits for nothing.
	api.Route("PUT", "/api/entries/:id/after", func(c *api.Ctx) any {
		b := c.Body()
		e := EntryFor(c.WS, c.Params["id"], c.User)
		var ids []float64
		for _, v := range b.Array("after_ids") {
			n := util.JSNumber(v)
			if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) {
				continue
			}
			dup := false
			for _, x := range ids {
				dup = dup || x == n
			}
			if !dup {
				ids = append(ids, n)
			}
		}
		ids = ids[:min(len(ids), 50)]
		c.WS.Tx(func() {
			c.WS.Exec("DELETE FROM entry_deps WHERE entry_id = ?", e.Get("id"))
			for _, id := range ids {
				addAfter(c.WS, e, id, c.User)
			}
		})
		return nil
	})

	api.Route("DELETE", "/api/entries/:id/after/:after", func(c *api.Ctx) any {
		e := EntryFor(c.WS, c.Params["id"], c.User)
		c.WS.Exec("DELETE FROM entry_deps WHERE entry_id = ? AND after_id = ?", e.Get("id"), util.Num(c.Params["after"]))
		return nil
	})

	// An entry with everything around it (for scripts, MCP and external programs: the app uses /api/sync).
	// Works for archived entries too, which /api/sync no longer sends.
	api.Route("GET", "/api/entries/:id", func(c *api.Ctx) any {
		w, uid := c.WS, c.User.ID
		e := EntryFor(w, c.Params["id"], c.User, "read")
		p := db.P{"id": e.Get("id"), "uid": uid}
		return e.Clone().
			Set("projects", w.All(`SELECT p.id, p.tag, p.name FROM projects p WHERE p.id IN
      (SELECT $pid UNION SELECT project_id FROM entry_projects WHERE entry_id = $id) AND `+vis.PVIS+`
      ORDER BY p.id != $pid, p.name COLLATE NOCASE`, db.P{"pid": e.Get("project_id"), "id": e.Get("id"), "uid": uid})).
			Set("items", w.All(`SELECT i.id, i.code, i.name FROM entry_items ei JOIN items i ON i.id = ei.item_id
      WHERE ei.entry_id = ? AND i.deleted_at IS NULL ORDER BY i.code`, e.Get("id"))).
			Set("logs", w.All("SELECT * FROM entry_log WHERE entry_id = ? ORDER BY id", e.Get("id"))).
			Set("subtasks", w.All("SELECT e.* FROM entries e WHERE e.parent_id = $id AND "+vis.VIS+" ORDER BY e.id", p)).
			// What it waits for, and what waits for it.
			Set("after", w.All(`SELECT e.id, e.kind, e.title, e.due, e.done_at FROM entry_deps d JOIN entries e ON e.id = d.after_id
      WHERE d.entry_id = $id AND `+vis.VIS+` AND e.deleted_at IS NULL ORDER BY e.id`, p)).
			Set("then", w.All(`SELECT e.id, e.kind, e.title, e.due, e.done_at FROM entry_deps d JOIN entries e ON e.id = d.entry_id
      WHERE d.after_id = $id AND `+vis.VIS+` AND e.deleted_at IS NULL ORDER BY e.id`, p)).
			Set("attachments", w.All("SELECT id, doc_id, filename, mime, size FROM mail_attachments WHERE entry_id = ? ORDER BY id", e.Get("id")))
	})

	api.Route("POST", "/api/refs", refs, api.Quiet)
	api.Route("GET", "/api/backlinks/:kind/:id", backlinks)

	api.Route("PATCH", "/api/entries/:id", func(c *api.Ctx) any {
		b := c.Body()
		c.WS.Tx(func() { UpdateEntry(c.WS, GetEntry(c.WS, c.Params["id"], c.User.ID), b, c.User) })
		return nil
	})

	// An entry's projects: the first one added becomes the main one; removing the main one promotes the next.
	api.Route("POST", "/api/entries/:id/projects", func(c *api.Ctx) any {
		b := c.Body()
		w := c.WS
		e := EntryFor(w, c.Params["id"], c.User)
		pid := GetProject(w, b.Get("project_id"), c.User.ID).Int("id")
		w.Tx(func() {
			if !e.Truthy("project_id") {
				w.Exec("UPDATE entries SET project_id = ?, updated_at = ? WHERE id = ?", pid, util.Now(), e.Get("id"))
				w.Exec("UPDATE entries SET project_id = ? WHERE parent_id = ?", pid, e.Get("id"))
			} else if pid != e.Int("project_id") {
				addEntryProject(w, e.Int("id"), pid)
			}
		})
		return nil
	})

	api.Route("DELETE", "/api/entries/:id/projects/:pid", func(c *api.Ctx) any {
		w := c.WS
		e := EntryFor(w, c.Params["id"], c.User)
		pid := util.Num(c.Params["pid"])
		w.Tx(func() {
			if !e.IsNull("project_id") && pid == float64(e.Int("project_id")) {
				var next any
				if r := w.Get("SELECT project_id FROM entry_projects WHERE entry_id = ? ORDER BY rowid LIMIT 1", e.Get("id")); r != nil {
					next = r.Get("project_id")
				}
				w.Exec("UPDATE entries SET project_id = ?, updated_at = ? WHERE id = ?", next, util.Now(), e.Get("id"))
				w.Exec("UPDATE entries SET project_id = ? WHERE parent_id = ?", next, e.Get("id"))
				if util.Truthy(next) {
					w.Exec("DELETE FROM entry_projects WHERE entry_id = ? AND project_id = ?", e.Get("id"), next)
				}
			} else {
				w.Exec("DELETE FROM entry_projects WHERE entry_id = ? AND project_id = ?", e.Get("id"), pid)
			}
		})
		return nil
	})

	// Deleting = moving to the trash. Subtasks follow the entry with the same instant, so restoring brings back
	// exactly what was deleted together.
	api.Route("DELETE", "/api/entries/:id", func(c *api.Ctx) any {
		e := EntryFor(c.WS, c.Params["id"], c.User)
		c.WS.Exec("UPDATE entries SET deleted_at = $t, deleted_by = $u WHERE (id = $id OR parent_id = $id) AND deleted_at IS NULL",
			db.P{"t": util.Now(), "u": c.User.ID, "id": e.Get("id")})
		return nil
	})

	// Update: a line telling what was found out. Accepts !date and +user to change the entry.
	api.Route("POST", "/api/entries/:id/log", func(c *api.Ctx) any {
		b := c.Body()
		w, user := c.WS, c.User
		w.Tx(func() {
			e := EntryFor(w, c.Params["id"], user)
			id := e.Int("id")
			p := parse.ParseQuick(b.Str("text", 4000), todayOf(b), e.Str("kind"))
			patch := util.Obj{"today": b.Get("today")}
			if p.HasDue {
				patch["due"] = nullable(p.Due)
			}
			var assignee int64
			if p.Assignee != "" {
				if u := findUser(w, p.Assignee); u != nil {
					assignee = u.Int("id")
					patch["assignee_id"] = float64(assignee)
				}
			}
			// +person in an update mentions them: it stays in the text, they get a notification and, if the entry
			// is yours, they see it.
			sh := ShareTargets(w, p.Shares)
			text := p.Title
			for _, n := range p.Shares {
				if n == p.Assignee {
					continue
				}
				if text != "" {
					text += " "
				}
				text += "+" + n
			}
			if text == "" && len(patch) == 1 {
				util.Fail(400, "Write something")
			}
			if len(sh.IDs) > 0 && vis.Owns(w, user.ID, e.Int("created_by")) {
				AddShares(w, "entry", id, without(without(sh.IDs, user.ID), e.Int("created_by")), false)
			}
			UpdateEntry(w, e, patch, user)
			if text != "" {
				AddLog(w, id, user.ID, text, false)
			}
			var cited []int64
			for _, uid := range sh.IDs {
				if uid != assignee && w.Get("SELECT 1 FROM entries e WHERE e.id = $id AND "+vis.VIS, db.P{"id": id, "uid": uid}) != nil {
					cited = append(cited, uid)
				}
			}
			if len(cited) > 0 {
				notify.Notify(cited, notify.Note{WS: w.ID, Kind: "mention", Title: notify.T("{actor} mentioned you in an update", map[string]any{"actor": ActorName(user)}),
					Body: notify.Plain(Plain(e.Str("title")) + ": " + Plain(text)), URL: "#/v/" + e.Str("id"), Actor: user.ID})
			}
			w.Exec("UPDATE entries SET updated_at = ? WHERE id = ?", util.Now(), id)
			SyncEntryItems(w, id, user)
		})
		return nil
	})

	api.Route("DELETE", "/api/logs/:id", func(c *api.Ctx) any {
		w := c.WS
		l := w.Get("SELECT * FROM entry_log WHERE id = ?", util.Num(c.Params["id"]))
		if l == nil {
			util.Fail(404, "Update not found")
		}
		EntryFor(w, l.Get("entry_id"), c.User)
		if !vis.Owns(w, c.User.ID, l.Int("user_id")) && !c.User.IsAdmin {
			util.Fail(403, "You can only delete your own updates")
		}
		w.Tx(func() {
			w.Exec("DELETE FROM entry_log WHERE id = ?", l.Get("id"))
			SyncEntryItems(w, l.Int("entry_id"), c.User)
		})
		return nil
	})
}

// Backlinks: the entries (archived ones too) that link to something. For an item also #CODE and the codes in
// mails, for a document also attachments, for a contact also the mails sent to their address.
// [[kind:ID]] links the app does not have in its data: archived (with the title, if they can be seen), not shared
// with the reader (only that is said, without content) or deleted.
func refs(c *api.Ctx) any {
	b := c.Body()
	w, user, uid := c.WS, c.User, c.User.ID
	out := db.NewRow()
	list := b.Array("refs")
	for _, ref := range list[:min(len(list), 200)] {
		kind, raw, hasRaw := pair(ref)
		id := math.NaN() // +undefined
		if hasRaw {
			id = util.JSNumber(raw)
		}
		key := util.JSString(kind) + ":" + util.NumberToString(id)
		status := func(s string) *db.Row { return db.NewRow("status", s) }
		k, _ := kind.(string)
		switch k {
		case "voce":
			e := w.Get("SELECT id, kind, title, done_at, deleted_at FROM entries WHERE id = ?", id)
			switch {
			case e == nil || e.Truthy("deleted_at"):
				out.Set(key, status("gone"))
			case w.Get("SELECT 1 FROM entries e WHERE e.id = $id AND "+vis.VIS, db.P{"id": id, "uid": uid}) != nil && perms.Allows(user.Perms, perms.EntryArea(e.Str("kind"))):
				out.Set(key, db.NewRow("status", "ok", "kind", e.Get("kind"), "title", e.Get("title"), "done", e.Truthy("done_at")))
			default:
				out.Set(key, status("hidden"))
			}
		case "progetto", "contatto":
			table, a, v, area := "projects", "p", vis.PVIS_ANY, "progetti"
			if k == "contatto" {
				table, a, v, area = "contacts", "c", vis.CVIS_ANY, "contatti"
			}
			o := w.Get("SELECT id, deleted_at FROM "+table+" WHERE id = ?", id)
			if o == nil || o.Truthy("deleted_at") {
				out.Set(key, status("gone"))
			} else if w.Get("SELECT 1 FROM "+table+" "+a+" WHERE "+a+".id = $id AND "+v, db.P{"id": id, "uid": uid}) != nil && perms.Allows(user.Perms, area) {
				out.Set(key, status("ok"))
			} else {
				out.Set(key, status("hidden"))
			}
		case "doc":
			d := w.Get("SELECT deleted_at FROM documents WHERE id = ?", id)
			switch {
			case d == nil || d.Truthy("deleted_at"):
				out.Set(key, status("gone"))
			case perms.Allows(user.Perms, "documenti"):
				out.Set(key, status("ok"))
			default:
				out.Set(key, status("hidden"))
			}
		case "mail":
			t := w.Get("SELECT owner_id, topic_id, subject, deleted_at FROM mail_threads WHERE id = ?", id)
			switch {
			case t == nil || t.Truthy("deleted_at"):
				out.Set(key, status("gone"))
			case w.Get("SELECT 1 FROM mail_threads t WHERE t.id = $id AND "+vis.TVIS_ANY, db.P{"id": id, "uid": uid}) != nil && perms.Allows(user.Perms, "mail"):
				out.Set(key, db.NewRow("status", "ok", "title", t.Get("subject"), "topic", t.Get("topic_id")))
			default:
				out.Set(key, status("hidden"))
			}
		case "topic":
			// A topic is seen through its conversations: all of them if it is shared whole, otherwise those shared one
			// by one.
			tp := w.Get("SELECT title FROM mail_topics WHERE id = ?", id)
			if tp == nil {
				out.Set(key, status("gone"))
				break
			}
			n := w.Get("SELECT COUNT(*) AS n FROM mail_threads t WHERE t.topic_id = $id AND t.deleted_at IS NULL AND "+vis.TVIS_ANY, db.P{"id": id, "uid": uid}).Int("n")
			if n > 0 && perms.Allows(user.Perms, "mail") {
				out.Set(key, db.NewRow("status", "ok", "title", tp.Get("title"), "threads", n))
			} else {
				out.Set(key, status("hidden"))
			}
		case "nota":
			n := w.Get(`SELECT n.id, n.doc_id, n.text, n.resolved_at, n.deleted_at, d.deleted_at AS doc_deleted
        FROM doc_notes n JOIN documents d ON d.id = n.doc_id WHERE n.id = ?`, id)
			switch {
			case n == nil || n.Truthy("deleted_at") || n.Truthy("doc_deleted"):
				out.Set(key, status("gone"))
			case w.Get("SELECT 1 FROM doc_notes n WHERE n.id = $id AND "+vis.NVIS_ANY, db.P{"id": id, "uid": uid}) != nil && perms.Allows(user.Perms, "documenti"):
				out.Set(key, db.NewRow("status", "ok", "title", n.Get("text"), "doc", n.Get("doc_id"), "done", n.Truthy("resolved_at")))
			default:
				out.Set(key, status("hidden"))
			}
		}
	}
	return out
}

// pair is `const [kind, raw] = ref`: an array's first two elements, a string's first two characters (hasRaw false:
// raw is undefined); anything else cannot be destructured (a 500).
func pair(v any) (kind, raw any, hasRaw bool) {
	switch x := v.(type) {
	case []any:
		if len(x) > 0 {
			kind = x[0]
		}
		if len(x) > 1 {
			raw, hasRaw = x[1], true
		}
		return
	case string:
		rs := []rune(x)
		if len(rs) > 0 {
			kind = string(rs[0])
		}
		if len(rs) > 1 {
			raw, hasRaw = string(rs[1]), true
		}
		return
	}
	panic("ref is not iterable")
}

func backlinks(c *api.Ctx) any {
	w, user := c.WS, c.User
	kind := c.Params["kind"]
	id := util.Num(c.Params["id"])
	if !has(LINK_KINDS, kind) && kind != "articolo" {
		util.Fail(404, "Unknown kind")
	}
	ids := db.Ints(w.All("SELECT entry_id AS id FROM entry_links WHERE kind = ? AND target_id = ?", kind, id), "id")
	if kind == "articolo" {
		ids = append(ids, db.Ints(w.All("SELECT entry_id AS id FROM entry_items WHERE item_id = ?", id), "id")...)
	}
	if kind == "doc" {
		ids = append(ids, db.Ints(w.All("SELECT entry_id AS id FROM mail_attachments WHERE doc_id = ?", id), "id")...)
	}
	if kind == "contatto" {
		r := w.Get(`SELECT email FROM contacts c WHERE c.id = $id AND c.email != '' AND `+vis.CVIS_ANY, db.P{"id": id, "uid": user.ID})
		if email := r.Str("email"); email != "" {
			ids = append(ids, db.Ints(w.All(`SELECT id FROM entries WHERE kind = 'mail' AND (',' || REPLACE(LOWER(contact), ' ', '') || ',') LIKE ?`,
				"%,"+toLowerJS(email)+",%"), "id")...)
		}
	}
	uniq := []int64{}
	seen := map[int64]bool{}
	for _, x := range ids {
		if !seen[x] {
			seen[x] = true
			uniq = append(uniq, x)
		}
	}
	return w.All(`SELECT e.id, e.kind, e.title, e.due, e.done_at, e.awaiting_reply, e.contact, e.mail_subject, e.project_id, e.parent_id, e.updated_at
    FROM entries e WHERE e.id IN (SELECT value FROM json_each($ids)) AND `+vis.VIS+`
    AND e.kind IN (SELECT value FROM json_each($kinds)) ORDER BY e.updated_at DESC`,
		db.P{"ids": util.JSON(uniq), "kinds": util.JSON(perms.ReadableKinds(user.Perms)), "uid": user.ID})
}
