package history

import (
	"os"
	"regexp"
	"strconv"
	"strings"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/util"
	"organizer/internal/vis"
	"organizer/internal/zip"
)

// snapDoc is the document doc (+params.doc) of a stored state, or 404.
func snapDoc(s *db.Row, doc string) *db.Row {
	want := util.Num(doc)
	for _, d := range list(s, "docs") {
		if util.JSNumber(d.Get("id")) == want {
			return d
		}
	}
	util.Fail(404, "Document not found")
	return nil
}

func releaseByID(w *db.WS, id any) *db.Row {
	r := w.Get("SELECT * FROM releases WHERE id = ?", util.JSNumber(id))
	if r == nil {
		util.Fail(404, "Release not found")
	}
	return r
}

func releaseItems(w *db.WS, rid int64) []*db.Row {
	return w.All("SELECT item_id, version_id, tag, code, snapshot FROM release_items WHERE release_id = ? ORDER BY code COLLATE NOCASE", rid)
}

// visibleProject is a project not in the trash that the user can see, or 404.
func visibleProject(w *db.WS, id string, uid int64) *db.Row {
	p := w.Get("SELECT p.* FROM projects p WHERE p.id = $id AND p.deleted_at IS NULL AND "+vis.PVIS_ANY, db.P{"id": util.Num(id), "uid": uid})
	if p == nil {
		util.Fail(404, "Project not found")
	}
	return p
}

var (
	unsafeName = regexp.MustCompile(`[\\/:*?"<>|\r\n]+`)
	copyNumber = regexp.MustCompile(` \(\d+\)$`)
)

// safe: a name usable as a file or folder name in the .zip.
func safe(s string) string { return unsafeName.ReplaceAllString(s, "_") }

func init() {
	// ---------- history ----------
	api.Route("GET", "/api/items/:id/history", func(c *api.Ctx) any {
		it := entries.GetItem(c.WS, c.Params["id"])
		return map[string]any{"history": HistoryOf(c.WS, it.Int("id")), "versions": VersionsOf(c.WS, it.Int("id"))}
	}, api.Area("magazzino"))

	// One point of the history: the whole state then, and the one before (for the differences).
	api.Route("GET", "/api/items/:id/history/:hid", func(c *api.Ctx) any {
		r := historyRow(c.WS, c.Params["id"], c.Params["hid"])
		prev := state(rowBefore(c.WS, r.Int("item_id"), r.Int("id")), "snapshot")
		snapshot := state(r, "snapshot")
		return db.NewRow("id", r.Get("id"), "item_id", r.Get("item_id"), "user_id", r.Get("user_id"), "at", r.Get("at"), "note", r.Get("note"),
			"snapshot", snapshot, "prev", prev, "changes", DiffStates(prev, snapshot))
	}, api.Area("magazzino"))

	// The note on a change: why it was made, what was tried (empty: no note).
	api.Route("PATCH", "/api/items/:id/history/:hid", func(c *api.Ctx) any {
		r := historyRow(c.WS, c.Params["id"], c.Params["hid"])
		b := c.Body()
		if b.Has("note") {
			c.WS.Exec("UPDATE item_history SET note = ? WHERE id = ?", b.Str("note", 2000), r.Get("id"))
		}
		return db.NewRow("id", r.Get("id"), "note", c.WS.Get("SELECT note FROM item_history WHERE id = ?", r.Get("id")).Get("note"))
	}, api.Area("magazzino"))

	// A document's file as it was at that point of the history (also a file since replaced, or a document deleted).
	api.Route("GET", "/api/items/:id/history/:hid/docs/:doc/file", func(c *api.Ctx) any {
		d := snapDoc(state(historyRow(c.WS, c.Params["id"], c.Params["hid"]), "snapshot"), c.Params["doc"])
		documents.SendStored(c.W, d, c.Query["inline"] != "")
		return nil
	}, api.Area("documenti"))

	// ---------- versions ----------
	api.Route("POST", "/api/items/:id/versions", func(c *api.Ctx) any {
		b := c.Body()
		return MakeVersion(c.WS, entries.GetItem(c.WS, c.Params["id"]), c.User, VersionOpts{Tag: b.Get("tag"), Bump: b.Get("bump"), Note: b.Get("note"), HistoryID: b.Get("history_id")})
	}, api.Area("magazzino"))

	api.Route("PATCH", "/api/item-versions/:id", func(c *api.Ctx) any {
		v := versionByID(c.WS, c.Params["id"])
		b := c.Body()
		if b.Has("tag") {
			c.WS.Exec("UPDATE item_versions SET tag = ? WHERE id = ?", checkTag(c.WS, v.Int("item_id"), b.Str("tag", 40), v.Int("id")), v.Get("id"))
		}
		if b.Has("note") {
			c.WS.Exec("UPDATE item_versions SET note = ? WHERE id = ?", b.Str("note", 500), v.Get("id"))
		}
		return nil
	}, api.Area("magazzino"))

	// A version used by a release stays: the release names it.
	api.Route("DELETE", "/api/item-versions/:id", func(c *api.Ctx) any {
		v := versionByID(c.WS, c.Params["id"])
		if rel := c.WS.Get("SELECT r.name FROM release_items ri JOIN releases r ON r.id = ri.release_id WHERE ri.version_id = ? LIMIT 1", v.Get("id")); rel != nil {
			util.Fail(409, `Version {tag} is part of the release "{name}": delete the release first`, map[string]any{"tag": v.Get("tag"), "name": rel.Get("name")})
		}
		c.WS.Exec("DELETE FROM item_versions WHERE id = ?", v.Get("id"))
		return nil
	}, api.Area("magazzino"))

	// ---------- releases ----------
	api.Route("POST", "/api/releases", func(c *api.Ctx) any {
		b := c.Body()
		var pick any = map[string]any{}
		switch p := b.Get("pick").(type) {
		case map[string]any, []any:
			pick = p
		}
		return CreateRelease(c.WS, entries.GetItem(c.WS, b.Get("item_id")), c.User, b.Get("name"), b.Get("notes"), pick)
	}, api.Area("magazzino"))

	// A release with the state of each of its items as it was released (and, for each, whether it changed since).
	api.Route("GET", "/api/releases/:id", func(c *api.Ctx) any {
		w := c.WS
		r := releaseByID(w, c.Params["id"])
		links, err := db.ParseJSON([]byte(r.Str("links")))
		if err != nil {
			panic(err)
		}
		items := []*db.Row{}
		for _, x := range releaseItems(w, r.Int("id")) {
			head := lastRow(w, x.Int("item_id"))
			var vh *db.Row
			if x.Truthy("version_id") {
				vh = w.Get("SELECT history_id FROM item_versions WHERE id = ?", x.Get("version_id"))
			}
			changed := head != nil && (vh == nil || !vh.Truthy("history_id") || head.Int("id") > vh.Int("history_id"))
			x.Set("snapshot", state(x, "snapshot"))
			x.Set("exists", w.Get("SELECT 1 FROM items WHERE id = ? AND deleted_at IS NULL", x.Get("item_id")) != nil)
			x.Set("changed", changed)
			items = append(items, x)
		}
		return r.Clone().Set("links", links).Set("items", items)
	}, api.Area("magazzino"))

	api.Route("PATCH", "/api/releases/:id", func(c *api.Ctx) any {
		r := releaseByID(c.WS, c.Params["id"])
		b := c.Body()
		if b.Has("name") {
			name := b.Str("name", 120)
			if name == "" {
				name = r.Str("name")
			}
			c.WS.Exec("UPDATE releases SET name = ? WHERE id = ?", name, r.Get("id"))
		}
		if b.Has("notes") {
			c.WS.Exec("UPDATE releases SET notes = ? WHERE id = ?", b.Str("notes", 4000), r.Get("id"))
		}
		return nil
	}, api.Area("magazzino"))

	api.Route("DELETE", "/api/releases/:id", func(c *api.Ctx) any {
		c.WS.Exec("DELETE FROM releases WHERE id = ?", releaseByID(c.WS, c.Params["id"]).Get("id"))
		return nil
	}, api.Area("magazzino"))

	api.Route("GET", "/api/releases/:id/items/:item/docs/:doc/file", func(c *api.Ctx) any {
		x := c.WS.Get("SELECT snapshot FROM release_items WHERE release_id = ? AND item_id = ?", util.Num(c.Params["id"]), util.Num(c.Params["item"]))
		if x == nil {
			util.Fail(404, "Item not found")
		}
		documents.SendStored(c.W, snapDoc(state(x, "snapshot"), c.Params["doc"]), c.Query["inline"] != "")
		return nil
	}, api.Area("documenti"))

	// The whole release in a .zip: a folder per item (CODE tag) with its files as they were, and release.txt with
	// the list.
	api.Route("GET", "/api/releases/:id/files.zip", func(c *api.Ctx) any {
		r := releaseByID(c.WS, c.Params["id"])
		var files []zip.File
		at := r.Str("created_at")
		lines := []string{r.Str("name"), at[:min(10, len(at))], ""}
		for _, x := range releaseItems(c.WS, r.Int("id")) {
			s := state(x, "snapshot")
			line := x.Str("code") + "  " + x.Str("tag")
			if s.Truthy("name") {
				line += "  " + s.Str("name")
			}
			lines = append(lines, line)
			used := map[string]bool{}
			for _, d := range list(s, "docs") {
				if d.Truthy("url") {
					lines = append(lines, "    "+util.JSString(docLabel(d))+": "+d.Str("url"))
					continue
				}
				if !d.Truthy("stored") {
					continue
				}
				data, err := os.ReadFile(documents.FileOf(d.Str("stored")))
				if err != nil {
					continue
				}
				// Two files with the same name in a folder: the second becomes "name (2).ext".
				name := documents.DownloadName(d)
				ext := documents.Extname(name)
				for n := 2; used[strings.ToLower(name)]; n++ {
					base := name
					if ext != "" && len(base) > len(ext) && strings.HasSuffix(base, ext) {
						base = base[:len(base)-len(ext)]
					}
					name = copyNumber.ReplaceAllString(base, "") + " (" + strconv.Itoa(n) + ")" + ext
				}
				used[strings.ToLower(name)] = true
				files = append(files, zip.File{Name: safe(x.Str("code")+" "+x.Str("tag")) + "/" + name, Data: data})
				line := "    " + name
				if d.Truthy("version") {
					line += "  (" + d.Str("version") + ")"
				}
				sha := "?"
				if d.Truthy("sha256") {
					sha = d.Str("sha256")
				}
				lines = append(lines, line+"  sha256 "+sha)
			}
		}
		files = append([]zip.File{{Name: "release.txt", Data: []byte(strings.Join(lines, "\n") + "\n")}}, files...)
		body := zip.Zip(files)
		h := c.W.Header()
		h.Set("Content-Type", "application/zip")
		h.Set("Content-Length", strconv.Itoa(len(body)))
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Disposition", documents.Disposition(safe(r.Str("name"))+".zip", false))
		c.W.WriteHeader(200)
		c.W.Write(body)
		return nil
	}, api.Area("documenti"))

	// ---------- projects ----------
	// Whole trees linked to a project (besides single items): the project's page follows all their items, their
	// changes, versions and releases.
	api.Route("POST", "/api/projects/:id/trees", func(c *api.Ctx) any {
		p := visibleProject(c.WS, c.Params["id"], c.User.ID)
		code := strings.TrimPrefix(c.Body().Str("code", 64), "#")
		it := c.WS.Get(`SELECT id FROM items WHERE code = $c AND deleted_at IS NULL UNION ALL
    SELECT i.id FROM item_aliases a JOIN items i ON i.id = a.item_id WHERE a.code = $c AND i.deleted_at IS NULL`, db.P{"c": code})
		if it == nil {
			util.Fail(404, "Item {code} not found", map[string]any{"code": code})
		}
		c.WS.Exec("INSERT OR IGNORE INTO project_trees (project_id, item_id, created_at) VALUES (?, ?, ?)", p.Get("id"), it.Get("id"), util.Now())
		return db.NewRow("item_id", it.Get("id"))
	}, api.Area("progetti"))

	api.Route("DELETE", "/api/projects/:id/trees/:item", func(c *api.Ctx) any {
		p := visibleProject(c.WS, c.Params["id"], c.User.ID)
		c.WS.Exec("DELETE FROM project_trees WHERE project_id = ? AND item_id = ?", p.Get("id"), util.Num(c.Params["item"]))
		return nil
	}, api.Area("progetti"))

	// The project's dashboard: the latest changes of its items.
	api.Route("GET", "/api/projects/:id/activity", func(c *api.Ctx) any {
		p := visibleProject(c.WS, c.Params["id"], c.User.ID)
		items := ProjectItemIds(c.WS, p.Int("id"), c.Query["deep"] != "")
		return map[string]any{"items": items, "history": RecentHistory(c.WS, items, activityLimit(c.Query["limit"]))}
	}, api.Area("magazzino"), api.Level("read"))
}
