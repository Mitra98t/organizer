package documents

import (
	"math"
	"strings"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/notify"
	"organizer/internal/parse"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// ---------- notes on documents ----------

func unit(n float64) bool { return n >= 0 && n <= 1 }

// notePosition: page and point (0..1); z only for 3D models. Without a page, none.
func notePosition(b util.Obj) *db.Row {
	if b.Get("page") == nil {
		return db.NewRow("page", nil, "x", nil, "y", nil, "z", nil)
	}
	page := b.Num("page")
	x, y := b.Num("x"), b.Num("y")
	var z any
	zOK := true
	if b.Get("z") != nil {
		zn := b.Num("z")
		z, zOK = zn, unit(zn)
	}
	if page != math.Trunc(page) || math.IsInf(page, 0) || page < 1 || !unit(x) || !unit(y) || !zOK {
		util.Fail(400, "Invalid position")
	}
	return db.NewRow("page", page, "x", x, "y", y, "z", z)
}

// jsRound is Math.round: halves go up.
func jsRound(x float64) float64 {
	r := math.Floor(x)
	if x-r >= 0.5 {
		r++
	}
	return r
}

// noteMarks: highlighted text (only for notes with a page): the selected text and its boxes. quote, marks: nil
// when none.
func noteMarks(b util.Obj, page any) (quote, marks any) {
	list := b.Array("marks")
	if page == nil || len(list) == 0 {
		return nil, nil
	}
	isUnit := func(v any) bool {
		n, ok := v.(float64)
		return ok && n >= -0.01 && n <= 1.01
	}
	out := [][]float64{}
	for _, v := range list[:min(len(list), 300)] {
		m, ok := v.([]any)
		valid := ok && len(m) == 5
		if valid {
			first, isNum := m[0].(float64)
			valid = isNum && first == math.Trunc(first) && !math.IsInf(first, 0) && first >= 1
			for _, n := range m[1:] {
				valid = valid && isUnit(n)
			}
		}
		if !valid {
			util.Fail(400, "Invalid highlight")
		}
		row := []float64{m[0].(float64)}
		for _, n := range m[1:] {
			row = append(row, jsRound(math.Min(1, math.Max(0, n.(float64)))*1e4)/1e4)
		}
		out = append(out, row)
	}
	q := ""
	if b.Truthy("quote") {
		q = util.JSString(b.Get("quote"))
	}
	q = util.Slice16(util.Trim(spacesRe.ReplaceAllString(q, " ")), 0, 2000)
	if q != "" {
		quote = q
	}
	return quote, util.JSON(out)
}

// getNote: a note the user sees, or 404. Notes are private to whoever writes them; +person / +all in the text
// share them (and do not stay in the text).
func getNote(w *db.WS, id any, user *api.User) *db.Row {
	n := w.Get("SELECT * FROM doc_notes n WHERE n.id = $id AND n.deleted_at IS NULL AND "+vis.NVIS_ANY, db.P{"id": util.JSNumber(id), "uid": user.ID})
	if n == nil {
		util.Fail(404, "Note not found")
	}
	return n
}

type noteTextOut struct {
	text string
	ids  []int64
	all  bool
}

// noteText: the text of a note without +person / +all (whoever does not exist stays written, as in entries).
func noteText(w *db.WS, raw any) noteTextOut {
	ps := parse.ParseShares(util.Str(raw, 5000))
	sh := entries.ShareTargets(w, ps.Names)
	parts := []string{}
	if ps.Text != "" {
		parts = append(parts, ps.Text)
	}
	for _, n := range sh.Unknown {
		parts = append(parts, "+"+n)
	}
	return noteTextOut{text: strings.Join(parts, " "), ids: sh.IDs, all: ps.All}
}

// notifyNote: whoever is mentioned in a note on a document (+person: shares it with them).
func notifyNote(w *db.WS, user *api.User, n *db.Row, ids []int64) {
	d := w.Get("SELECT label, filename, url FROM documents WHERE id = ?", n.Get("doc_id"))
	actor := entries.ActorName(user)
	title := notify.T("{actor} mentioned you in a note on a document", map[string]any{"actor": actor})
	if doc := d.Str("label"); doc != "" || d.Str("filename") != "" {
		if doc == "" {
			doc = d.Str("filename")
		}
		title = notify.T("{actor} mentioned you in a note on {doc}", map[string]any{"actor": actor, "doc": doc})
	}
	notify.Notify(ids, notify.Note{WS: w.ID, Kind: "mention", Title: title, Body: notify.Plain(entries.Plain(n.Str("text"))),
		URL: "#/d/" + n.Str("doc_id") + "?n=" + n.Str("id"), Actor: user.ID})
}

func without(ids []int64, id int64) []int64 {
	out := []int64{}
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

func init() {
	api.Route("POST", "/api/docs/:id/notes", func(c *api.Ctx) any {
		b := c.Body()
		w, user := c.WS, c.User
		d := w.Get("SELECT id FROM documents WHERE id = ? AND deleted_at IS NULL", util.Num(c.Params["id"]))
		if d == nil {
			util.Fail(404, "Document not found")
		}
		nt := noteText(w, b.Get("text"))
		if nt.text == "" {
			util.Fail(400, "Write the note")
		}
		pos := notePosition(b)
		var page any
		if pos.Get("z") == nil {
			page = pos.Get("page")
		}
		quote, marks := noteMarks(b, page)
		t := util.Now()
		id := entries.InsertId(w.Exec(`INSERT INTO doc_notes (doc_id, page, x, y, z, text, quote, marks, created_by, created_at, updated_at)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, d.Get("id"), pos.Get("page"), pos.Get("x"), pos.Get("y"), pos.Get("z"), nt.text, quote, marks, user.ID, t, t))
		entries.AddShares(w, "docnote", id, without(nt.ids, user.ID), nt.all)
		notifyNote(w, user, db.NewRow("id", id, "doc_id", d.Get("id"), "text", nt.text), nt.ids)
		return db.NewRow("id", id)
	}, api.Area("documenti"))

	api.Route("PATCH", "/api/doc-notes/:id", func(c *api.Ctx) any {
		b := c.Body()
		w, user := c.WS, c.User
		n := getNote(w, c.Params["id"], user)
		f := db.NewRow()
		if b.Has("text") {
			nt := noteText(w, b.Get("text"))
			if nt.text == "" {
				util.Fail(400, "The note cannot be empty")
			}
			f.Set("text", nt.text)
			if len(nt.ids) > 0 || nt.all {
				if !vis.Owns(w, user.ID, n.Int("created_by")) {
					util.Fail(403, "Only the note's author decides who to share it with")
				}
				had := map[int64]bool{}
				for _, r := range w.All("SELECT user_id FROM shares WHERE kind = 'docnote' AND obj_id = ?", n.Get("id")) {
					had[r.Int("user_id")] = true
				}
				entries.AddShares(w, "docnote", n.Int("id"), without(without(nt.ids, user.ID), n.Int("created_by")), nt.all)
				var news []int64
				for _, id := range nt.ids {
					if !had[id] {
						news = append(news, id)
					}
				}
				notifyNote(w, user, n.Clone().Set("text", nt.text), news)
			}
		}
		if b.Has("resolved") {
			var at any
			if b.Truthy("resolved") {
				at = n.Get("resolved_at")
				if !util.Truthy(at) {
					at = util.Now()
				}
			}
			f.Set("resolved_at", at)
		}
		if b.Has("page") {
			pos := notePosition(b)
			for _, k := range pos.Keys() {
				f.Set(k, pos.Get(k))
			}
		}
		f.Set("updated_at", util.Now())
		setFields(w, "doc_notes", n.Int("id"), f)
		return nil
	}, api.Area("documenti"))

	api.Route("DELETE", "/api/doc-notes/:id", func(c *api.Ctx) any {
		n := getNote(c.WS, c.Params["id"], c.User)
		c.WS.Exec("UPDATE doc_notes SET deleted_at = ?, deleted_by = ? WHERE id = ?", util.Now(), c.User.ID, n.Get("id"))
		return nil
	}, api.Area("documenti"))

	// The documents of /api/sync: their list (with the path in a connected folder only for whoever sees the
	// folder), the kinds, the notes one sees and who they are shared with, the trash counts.
	api.Sync("documents", func(s *api.SyncReq) map[string]any {
		w := s.C.WS
		uid := db.P{"uid": s.UID}
		var trash int64
		if s.Can("documenti") {
			trash = w.Get(`SELECT COUNT(*) AS n FROM documents d WHERE d.deleted_at IS NOT NULL
        AND EXISTS (SELECT 1 FROM items i WHERE i.id = d.item_id AND i.deleted_at IS NULL)`).Int("n") +
				w.Get(`SELECT COUNT(*) AS n FROM doc_notes n WHERE n.deleted_at IS NOT NULL AND `+vis.NVIS_ANY+`
        AND EXISTS (SELECT 1 FROM documents d WHERE d.id = n.doc_id AND d.deleted_at IS NULL)`, uid).Int("n")
		}
		return map[string]any{
			"docs": s.All("documenti", `SELECT id, item_id, kind, label, version, filename, mime, size, sha256, url, folder_id,
      CASE WHEN folder_id IN (SELECT f.id FROM folders f WHERE `+vis.FVIS+`) THEN folder_path END AS folder_path, created_by, created_at
      FROM documents WHERE deleted_at IS NULL ORDER BY created_at DESC`, uid),
			"docKinds":       DocKinds(w),
			"customDocKinds": CustomDocKinds(w),
			"docNotes": s.All("documenti", `SELECT n.* FROM doc_notes n JOIN documents d ON d.id = n.doc_id
      WHERE n.deleted_at IS NULL AND d.deleted_at IS NULL AND `+vis.NVIS_ANY+` ORDER BY n.id`, uid),
			"shares": w.All(`SELECT s.kind, s.obj_id, s.user_id FROM shares s WHERE s.kind = 'docnote'
      AND s.obj_id IN (SELECT n.id FROM doc_notes n WHERE n.deleted_at IS NULL AND `+vis.NVIS_ANY+`)`, uid),
			"trashCount": trash,
		}
	})
}
