package entries

import (
	"math"
	"regexp"
	"strings"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/parse"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// checkHue: a colour picked by hand, hue 0..359, or null (also "") to go back to the automatic colour. b[k] must be
// there (undefined is Number(undefined) = NaN: invalid).
func checkHue(b util.Obj, k string) any {
	if b.IsNull(k) || b.Get(k) == "" {
		return nil
	}
	n := b.Num(k)
	if n != math.Trunc(n) || math.IsInf(n, 0) || n < 0 || n > 359 {
		util.Fail(400, "Invalid colour")
	}
	return int64(n)
}

// checkParent: a project cannot end up inside itself or inside one of its descendants.
func checkParent(w *db.WS, p *db.Row, parentID any) {
	id := parentID
	for depth := 0; util.Truthy(id); depth++ {
		if util.JSNumber(id) == float64(p.Int("id")) || depth > 50 {
			util.Fail(400, "A project cannot be inside itself or one of its subprojects")
		}
		id = w.Get("SELECT parent_id FROM projects WHERE id = ?", id).Get("parent_id")
	}
}

func checkCode(code string) string {
	if !parse.CODE_OK.MatchString(code) {
		util.Fail(400, "Code: letters, digits and . _ - / (must start and end with a letter or digit)")
	}
	return code
}

// codeOf is str(b.code, 64) without a leading #.
func codeOf(b util.Obj) string { return strings.TrimPrefix(b.Str("code", 64), "#") }

var httpRe = regexp.MustCompile(`^[hH][tT][tT][pP][sS]?://`)

var itemStatuses = []string{"", "evaluation", "outdated", "discarded"}

// itemFields: the item's fields in a request (only those given).
func itemFields(b util.Obj) *db.Row {
	f := db.NewRow()
	for _, c := range []struct {
		k   string
		max int
	}{{"name", 200}, {"category", 60}, {"firmware", 100}, {"location", 100}, {"notes", 20000}, {"url", 2000}} {
		if b.Has(c.k) {
			f.Set(c.k, b.Str(c.k, c.max))
		}
	}
	if u := f.Str("url"); u != "" && !httpRe.MatchString(u) {
		f.Set("url", "https://"+u)
	}
	if b.Has("status") {
		s, ok := b.Get("status").(string)
		if !ok || !has(itemStatuses, s) {
			util.Fail(400, "Invalid status")
		}
		f.Set("status", s)
	}
	if b.Has("qty") {
		if b.IsNull("qty") || b.Get("qty") == "" {
			f.Set("qty", nil)
		} else if n := b.Num("qty"); n == math.Trunc(n) && !math.IsInf(n, 0) {
			f.Set("qty", n)
		} else {
			util.Fail(400, "Invalid quantity")
		}
	}
	return f
}

// renameCodeInEntries: renaming a code also updates the #references in the text of the linked entries.
func renameCodeInEntries(w *db.WS, it *db.Row, code string) {
	old := it.Str("code")
	fix := func(v any) any {
		s, ok := v.(string)
		if !ok || s == "" {
			return v
		}
		return renameCode(s, old, code)
	}
	for _, id := range db.Ints(w.All("SELECT entry_id FROM entry_items WHERE item_id = ?", it.Get("id")), "entry_id") {
		e := w.Get("SELECT title, notes FROM entries WHERE id = ?", id)
		w.Exec("UPDATE entries SET title = ?, notes = ? WHERE id = ?", fix(e.Get("title")), fix(e.Get("notes")), id)
		for _, l := range w.All("SELECT id, text FROM entry_log WHERE entry_id = ?", id) {
			w.Exec("UPDATE entry_log SET text = ? WHERE id = ?", fix(l.Get("text")), l.Get("id"))
		}
	}
}

func init() {
	// ---------- projects ----------
	api.Route("POST", "/api/projects", func(c *api.Ctx) any {
		b := c.Body()
		w, user := c.WS, c.User
		name := b.Str("name", 100)
		if name == "" {
			util.Fail(400, "The name is required")
		}
		var tag string
		if b.Truthy("tag") {
			tag = cleanTag(tagText(b.Get("tag")))
		} else {
			tag = uniqueTag(w, name)
		}
		if tag == "" {
			util.Fail(400, "Invalid tag")
		}
		if clash := w.Get("SELECT deleted_at FROM projects WHERE tag = ?", tag); clash != nil {
			msg := "A project @{tag} already exists"
			if clash.Truthy("deleted_at") {
				msg = "@{tag} is in the trash: restore it from there"
			}
			util.Fail(409, msg, map[string]any{"tag": tag})
		}
		var parentID any
		if b.Truthy("parent_id") {
			parentID = GetProject(w, b.Get("parent_id"), user.ID).Int("id")
		}
		// Private to its creator; share: the names written with +person (and "all") in the projects bar.
		var names []string
		for _, x := range b.Array("share") {
			names = append(names, util.Str(x, 64))
		}
		sh := ShareTargets(w, names)
		if len(sh.Unknown) > 0 {
			list := make([]string, len(sh.Unknown))
			for i, n := range sh.Unknown {
				list[i] = "+" + n
			}
			util.Fail(400, "There is nobody called {names} in this workspace", map[string]any{"names": strings.Join(list, ", ")})
		}
		t := util.Now()
		id := InsertId(w.Exec("INSERT INTO projects (name, tag, parent_id, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)",
			name, tag, parentID, user.ID, t, t))
		AddShares(w, "project", id, without(sh.IDs, user.ID), sh.All)
		return db.NewRow("id", id, "tag", tag)
	}, api.Area("progetti"))

	api.Route("PUT", "/api/categories/color", func(c *api.Ctx) any {
		b := c.Body()
		name := b.Str("name", 60)
		if name == "" {
			util.Fail(400, "Missing category")
		}
		hue := checkHue(b, "hue")
		if hue == nil {
			c.WS.Exec("DELETE FROM category_colors WHERE name = ?", name)
		} else {
			c.WS.Exec("INSERT INTO category_colors (name, hue) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET hue = excluded.hue", name, hue)
		}
		return nil
	}, api.Area("magazzino"))

	api.Route("PATCH", "/api/projects/:id", func(c *api.Ctx) any {
		b := c.Body()
		w := c.WS
		p := GetProject(w, c.Params["id"], c.User.ID)
		f := db.NewRow()
		if b.Has("name") {
			name := b.Str("name", 100)
			if name == "" {
				util.Fail(400, "The name is required")
			}
			f.Set("name", name)
		}
		if b.Has("tag") {
			tag := cleanTag(tagText(b.Get("tag")))
			if tag == "" {
				util.Fail(400, "Invalid tag")
			}
			f.Set("tag", tag)
			if w.Get("SELECT 1 FROM projects WHERE tag = ? AND id != ?", tag, p.Get("id")) != nil {
				util.Fail(409, "A project @{tag} already exists", map[string]any{"tag": tag})
			}
		}
		if b.Has("status") {
			s, ok := b.Get("status").(string)
			if !ok || !has(STATUSES, s) {
				util.Fail(400, "Invalid status")
			}
			f.Set("status", s)
		}
		if b.Has("notes") {
			f.Set("notes", b.Str("notes", 20000))
		}
		if b.Has("hue") {
			f.Set("hue", checkHue(b, "hue"))
		}
		if b.Has("parent_id") {
			var parentID any
			if b.Truthy("parent_id") {
				parentID = GetProject(w, b.Get("parent_id"), c.User.ID).Int("id")
			}
			f.Set("parent_id", parentID)
			checkParent(w, p, parentID)
		}
		f.Set("updated_at", util.Now())
		setFields(w, "projects", p.Int("id"), f)
		return nil
	}, api.Area("progetti"))

	// Inventory items linked to the project by hand (besides those mentioned with #CODE in entries).
	api.Route("POST", "/api/projects/:id/items", func(c *api.Ctx) any {
		b := c.Body()
		w := c.WS
		p := GetProject(w, c.Params["id"], c.User.ID)
		code := checkCode(codeOf(b))
		var out *db.Row
		w.Tx(func() {
			itemID := ensureItem(w, code, c.User)
			if itemID == 0 {
				util.Fail(403, "Item {code} does not exist and you are not allowed to create it", map[string]any{"code": code})
			}
			w.Exec("INSERT OR IGNORE INTO project_items (project_id, item_id, created_at) VALUES (?, ?, ?)", p.Get("id"), itemID, util.Now())
			out = db.NewRow("item_id", itemID)
		})
		return out
	}, api.Area("progetti"))

	api.Route("DELETE", "/api/projects/:id/items/:item", func(c *api.Ctx) any {
		p := GetProject(c.WS, c.Params["id"], c.User.ID)
		c.WS.Exec("DELETE FROM project_items WHERE project_id = ? AND item_id = ?", p.Get("id"), util.Num(c.Params["item"]))
		return nil
	}, api.Area("progetti"))

	api.Route("DELETE", "/api/projects/:id", func(c *api.Ctx) any {
		p := GetProject(c.WS, c.Params["id"], c.User.ID)
		if !vis.Owns(c.WS, c.User.ID, p.Int("created_by")) && !c.User.IsAdmin {
			util.Fail(403, "Only the project's creator (or an admin) can delete it")
		}
		c.WS.Exec("UPDATE projects SET deleted_at = ?, deleted_by = ? WHERE id = ?", util.Now(), c.User.ID, p.Get("id"))
		return nil
	}, api.Area("progetti"))

	// ---------- inventory ----------
	api.Route("POST", "/api/items", func(c *api.Ctx) any {
		b := c.Body()
		w := c.WS
		code := checkCode(b.Str("code", 64))
		if msg, vars := codeTaken(w, code, nil); msg != "" {
			util.Fail(409, msg, vars)
		}
		var projectID any
		if b.Truthy("project_id") {
			projectID = GetProject(w, b.Get("project_id"), c.User.ID).Int("id")
		}
		t := util.Now()
		var id int64
		w.Tx(func() {
			id = InsertId(w.Exec("INSERT INTO items (code, created_by, created_at, updated_at) VALUES (?, ?, ?, ?)", code, c.User.ID, t, t))
			setFields(w, "items", id, itemFields(b))
			if projectID != nil {
				w.Exec("INSERT INTO project_items (project_id, item_id, created_at) VALUES (?, ?, ?)", projectID, id, t)
			}
			RelinkItem(w, id) // active mails that already mentioned it are now linked to it
		})
		return db.NewRow("id", id)
	}, api.Area("magazzino"))

	api.Route("PATCH", "/api/items/:id", func(c *api.Ctx) any {
		b := c.Body()
		w := c.WS
		it := GetItem(w, c.Params["id"])
		id := it.Int("id")
		f := itemFields(b)
		w.Tx(func() {
			if s, same := b.Get("code").(string); b.Has("code") && !(same && s == it.Str("code")) {
				code := checkCode(b.Str("code", 64))
				f.Set("code", code)
				if msg, vars := codeTaken(w, code, id); msg != "" {
					util.Fail(409, msg, vars)
				}
				// An alternative code becomes the main one: the previous one stays among the alternatives.
				if w.Exec("DELETE FROM item_aliases WHERE code = ? AND item_id = ?", code, id).Changes > 0 &&
					toLowerJS(code) != toLowerJS(it.Str("code")) {
					w.Exec("INSERT INTO item_aliases (code, item_id, created_at) VALUES (?, ?, ?)", it.Get("code"), id, util.Now())
				}
				renameCodeInEntries(w, it, code)
			}
			f.Set("updated_at", util.Now())
			setFields(w, "items", id, f)
			if f.Str("code") != "" {
				RelinkItem(w, id) // new code: active mails are checked again (linked or unlinked)
			}
		})
		return nil
	}, api.Area("magazzino"))

	api.Route("DELETE", "/api/items/:id", func(c *api.Ctx) any {
		it := GetItem(c.WS, c.Params["id"])
		c.WS.Exec("UPDATE items SET deleted_at = ?, deleted_by = ? WHERE id = ?", util.Now(), c.User.ID, it.Get("id"))
		return nil
	}, api.Area("magazzino"))

	// Alternative codes: added and removed; in texts #ALTERNATIVE leads to the item.
	api.Route("POST", "/api/items/:id/aliases", func(c *api.Ctx) any {
		w := c.WS
		it := GetItem(w, c.Params["id"])
		id := it.Int("id")
		code := checkCode(codeOf(c.Body()))
		if toLowerJS(code) == toLowerJS(it.Str("code")) {
			util.Fail(400, "It is already the main code")
		}
		if msg, vars := codeTaken(w, code, id); msg != "" {
			util.Fail(409, msg, vars)
		}
		w.Tx(func() {
			w.Exec("INSERT OR IGNORE INTO item_aliases (code, item_id, created_at) VALUES (?, ?, ?)", code, id, util.Now())
			// The entries that already mentioned it (#CODE) are now linked to the item.
			q := "%#" + strings.NewReplacer("%", `\%`, "_", `\_`, `\`, `\\`).Replace(code) + "%"
			ids := w.All(`SELECT DISTINCT e.id FROM entries e LEFT JOIN entry_log l ON l.entry_id = e.id
      WHERE e.title LIKE $q ESCAPE '\' OR e.notes LIKE $q ESCAPE '\' OR l.text LIKE $q ESCAPE '\'`, db.P{"q": q})
			for _, e := range ids {
				SyncEntryItems(w, e.Int("id"), c.User)
			}
			RelinkItem(w, id) // and the active mail conversations that mention it
		})
		return nil
	}, api.Area("magazzino"))

	api.Route("DELETE", "/api/items/:id/aliases/:code", func(c *api.Ctx) any {
		it := GetItem(c.WS, c.Params["id"])
		if c.WS.Exec("DELETE FROM item_aliases WHERE code = ? AND item_id = ?", c.Params["code"], it.Get("id")).Changes == 0 {
			util.Fail(404, "Alternative code not found")
		}
		RelinkItem(c.WS, it.Int("id")) // mails that mentioned it only with that code are no longer linked (if it was automatic)
		return nil
	}, api.Area("magazzino"))

	api.Route("POST", "/api/items/:id/children", func(c *api.Ctx) any {
		b := c.Body()
		w := c.WS
		it := GetItem(w, c.Params["id"])
		code := checkCode(codeOf(b))
		w.Tx(func() {
			childID := ensureItem(w, code, c.User)
			if childID == it.Int("id") {
				util.Fail(400, "An item cannot contain itself")
			}
			w.Exec("INSERT OR IGNORE INTO item_links (parent_id, child_id) VALUES (?, ?)", it.Get("id"), nullable(childID))
		})
		return nil
	}, api.Area("magazzino"))

	api.Route("DELETE", "/api/items/:id/children/:child", func(c *api.Ctx) any {
		c.WS.Exec("DELETE FROM item_links WHERE parent_id = ? AND child_id = ?", util.Num(c.Params["id"]), util.Num(c.Params["child"]))
		return nil
	}, api.Area("magazzino"))
}
