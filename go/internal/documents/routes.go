package documents

import (
	"io"
	"os"
	"regexp"
	"strings"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/entries"
	"organizer/internal/util"
	"organizer/internal/zip"
)

// SendLinked sends the file of a document that is a link to a file of a connected folder (folders.js sendLinked:
// read there). Set by the folders package, which imports this one; until then such documents are not found.
var SendLinked func(c *api.Ctx, d *db.Row, inline bool, name string)

var (
	httpRe     = regexp.MustCompile(`^[hH][tT][tT][pP][sS]?://`)
	zipBadRe   = regexp.MustCompile(`[\\/:*?"<>|\r\n]+`)
	kindNameRe = regexp.MustCompile(`^[\p{L}0-9_-]+$`)
)

// refreshFirmware: like at upload, the most recent firmware with a version gives the item its version (if one is
// left).
func refreshFirmware(w *db.WS, itemID any) {
	latest := w.Get(`SELECT version FROM documents WHERE item_id = ? AND kind = 'firmware' AND version != ''
    AND deleted_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 1`, itemID)
	if latest != nil {
		w.Exec("UPDATE items SET firmware = ?, updated_at = ? WHERE id = ?", latest.Get("version"), util.Now(), itemID)
	}
}

func liveDoc(w *db.WS, id any) *db.Row {
	d := w.Get("SELECT * FROM documents WHERE id = ? AND deleted_at IS NULL", util.JSNumber(id))
	if d == nil {
		util.Fail(404, "Document not found")
	}
	return d
}

func targetItem(w *db.WS, id any) *db.Row {
	it := w.Get("SELECT id, code FROM items WHERE id = ? AND deleted_at IS NULL", util.JSNumber(id))
	if it == nil {
		util.Fail(404, "Item not found")
	}
	return it
}

func init() {
	// Upload: the request body is the raw file, the metadata are in the query string (?name= always). A JSON body
	// without ?name= registers an external link instead (see IsJsonRequest).
	api.Route("POST", "/api/items/:id/docs", func(c *api.Ctx) any {
		w := c.WS
		it := entries.GetItem(w, c.Params["id"])
		kind := DocKind(w, queryValue(c, "kind"))
		t := util.Now()

		if IsJsonRequest(c) {
			b := c.Body()
			url := b.Str("url", 2000)
			if !httpRe.MatchString(url) {
				util.Fail(400, "The link must start with http:// or https://")
			}
			k := DocKind(w, b.Get("kind"))
			id := entries.InsertId(w.Exec(`INSERT INTO documents (item_id, kind, label, version, url, created_by, created_at)
      VALUES (?, ?, ?, ?, ?, ?, ?)`, it.Get("id"), k, b.Str("label", 200), b.Str("version", 60), url, c.User.ID, t))
			return db.NewRow("id", id)
		}

		up := SaveUpload(c.R)
		version := util.Str(c.Query["version"], 60)
		name := util.Str(c.Query["name"], 255)
		if name == "" {
			name = "file"
		}
		id := entries.InsertId(w.Exec(`INSERT INTO documents (item_id, kind, label, version, filename, mime, size, sha256, stored, created_by, created_at)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			it.Get("id"), kind, util.Str(c.Query["label"], 200), version, name, up.Mime, up.Size, up.Sha256, up.Stored, c.User.ID, t))
		if kind == "firmware" && version != "" {
			w.Exec("UPDATE items SET firmware = ?, updated_at = ? WHERE id = ?", version, t, it.Get("id"))
		}
		return db.NewRow("id", id)
	}, api.Area("documenti"))

	api.Route("GET", "/api/docs/:id/file", func(c *api.Ctx) any {
		// Not from the trash: a document there is out of reach like everywhere else (the history and the releases
		// keep their files on their own routes).
		d := c.WS.Get("SELECT * FROM documents WHERE id = ? AND deleted_at IS NULL", util.Num(c.Params["id"]))
		inline := c.Query["inline"] != ""
		// A link to a file of a connected folder: read there.
		if d.Truthy("folder_id") {
			if SendLinked == nil {
				util.Fail(404, "Document not found")
			}
			SendLinked(c, d, inline, DownloadName(d))
			return nil
		}
		if d.Str("stored") == "" {
			util.Fail(404, "Document not found")
		}
		SendStored(c.W, d, inline)
		return nil
	}, api.Area("documenti"))

	// All the files of an item in a .zip (links stay out: there is no file to download).
	api.Route("GET", "/api/items/:id/docs.zip", func(c *api.Ctx) any {
		w := c.WS
		id := util.Num(c.Params["id"])
		it := w.Get("SELECT code FROM items WHERE id = ?", id)
		if it == nil {
			util.Fail(404, "Item not found")
		}
		docs := w.All("SELECT * FROM documents WHERE item_id = ? AND deleted_at IS NULL AND stored IS NOT NULL ORDER BY created_at", id)
		used := map[string]bool{}
		var files []zip.File
		for _, d := range docs {
			data, err := os.ReadFile(FileOf(d.Str("stored")))
			if err != nil {
				continue
			}
			// Two documents with the same name: the second becomes "name (2).ext".
			name := DownloadName(d)
			ext := Extname(name)
			for n := 2; used[toLower(name)]; n++ {
				name = copyNumRe.ReplaceAllString(strings.TrimSuffix(name, ext), "") + " (" + util.JSString(n) + ")" + ext
			}
			used[toLower(name)] = true
			files = append(files, zip.File{Name: name, Data: data})
		}
		if len(files) == 0 {
			util.Fail(404, "The item has no files to download")
		}
		body := zip.Zip(files)
		h := c.W.Header()
		h.Set("Content-Type", "application/zip")
		h.Set("Content-Length", util.JSString(len(body)))
		h.Set("Content-Disposition", Disposition(zipBadRe.ReplaceAllString(it.Str("code"), "_")+"-documents.zip", false))
		h.Set("Cache-Control", "no-store")
		c.W.WriteHeader(200)
		c.W.Write(body)
		return nil
	}, api.Area("documenti"))

	// Name, kind, version; item_id moves it to another item (with its notes).
	api.Route("PATCH", "/api/docs/:id", func(c *api.Ctx) any {
		b := c.Body()
		w := c.WS
		d := liveDoc(w, c.Params["id"])
		f := db.NewRow()
		if b.Has("label") {
			f.Set("label", b.Str("label", 200))
		}
		if b.Has("version") {
			f.Set("version", b.Str("version", 60))
		}
		if b.Has("kind") {
			f.Set("kind", DocKind(w, b.Get("kind")))
		}
		if b.Has("item_id") {
			f.Set("item_id", targetItem(w, b.Get("item_id")).Int("id"))
		}
		w.Tx(func() {
			setFields(w, "documents", d.Int("id"), f)
			// Also when the document stops being a firmware (or changes item): the version of the most recent
			// firmware left comes back.
			kind := d.Str("kind")
			if f.Has("kind") {
				kind = f.Str("kind")
			}
			if kind == "firmware" || d.Str("kind") == "firmware" {
				refreshFirmware(w, d.Get("item_id"))
				if f.Has("item_id") && f.Int("item_id") != d.Int("item_id") {
					refreshFirmware(w, f.Get("item_id"))
				}
			}
		})
		return nil
	}, api.Area("documenti"))

	// A new revision of a document: the same document (name, kind, notes) with another file, the raw body as at
	// upload (?name= the file's name, ?version= optional). The file it had stays in the item's history,
	// downloadable from there.
	api.Route("POST", "/api/docs/:id/file", func(c *api.Ctx) any {
		w := c.WS
		d := liveDoc(w, c.Params["id"])
		if d.Truthy("url") || d.Truthy("folder_id") {
			util.Fail(400, "A link has no file to replace")
		}
		up := SaveUpload(c.R)
		version := d.Get("version")
		if v, ok := c.Query["version"]; ok {
			version = util.Str(v, 60)
		}
		name := util.Str(c.Query["name"], 255)
		var filename any = name
		if name == "" {
			filename = d.Get("filename")
		}
		w.Tx(func() {
			// Its date is the new file's: it is the latest firmware of the item, and the list shows when the file came.
			w.Exec("UPDATE documents SET stored = ?, size = ?, sha256 = ?, mime = ?, filename = ?, version = ?, created_at = ? WHERE id = ?",
				up.Stored, up.Size, up.Sha256, up.Mime, filename, version, util.Now(), d.Get("id"))
			// The item's firmware is the one just uploaded.
			if d.Str("kind") == "firmware" && util.Truthy(version) {
				w.Exec("UPDATE items SET firmware = ?, updated_at = ? WHERE id = ?", version, util.Now(), d.Get("item_id"))
			}
		})
		return db.NewRow("id", d.Get("id"))
	}, api.Area("documenti"))

	// A copy in another item (or the same one): a file of its own (or the saved page of a link), without the notes.
	api.Route("POST", "/api/docs/:id/copy", func(c *api.Ctx) any {
		w := c.WS
		d := liveDoc(w, c.Params["id"])
		it := targetItem(w, c.Body().Get("item_id"))
		var stored any
		if d.Truthy("stored") {
			src, err := os.Open(FileOf(d.Str("stored")))
			if err != nil {
				util.Fail(404, "File missing on the server")
			}
			name := RandomName()
			dst, err := os.Create(FileOf(name))
			if err != nil {
				src.Close()
				panic(err)
			}
			_, err = io.Copy(dst, src)
			src.Close()
			if cerr := dst.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				os.Remove(FileOf(name))
				panic(err)
			}
			stored = name
		}
		var id int64
		w.Tx(func() {
			id = entries.InsertId(w.Exec(`INSERT INTO documents (item_id, kind, label, version, filename, mime, size, sha256, stored, url, folder_id, folder_path, created_by, created_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, it.Get("id"), d.Get("kind"), d.Get("label"), d.Get("version"), d.Get("filename"), d.Get("mime"),
				d.Get("size"), d.Get("sha256"), stored, d.Get("url"), d.Get("folder_id"), d.Get("folder_path"), c.User.ID, util.Now()))
			if d.Str("kind") == "firmware" {
				refreshFirmware(w, it.Get("id"))
			}
			w.Exec("INSERT INTO doc_pages (doc_id, url, html, saved_at) SELECT ?, url, html, saved_at FROM doc_pages WHERE doc_id = ?", id, d.Get("id"))
		})
		return db.NewRow("id", id)
	}, api.Area("documenti"))

	// New document kind: one word (letters, digits, - _), lower case.
	api.Route("POST", "/api/doc-kinds", func(c *api.Ctx) any {
		w := c.WS
		name := spacesRe.ReplaceAllString(toLower(c.Body().Str("name", 24)), "-")
		if !kindNameRe.MatchString(name) {
			util.Fail(400, "Kind: one word, with letters, digits, - and _")
		}
		for _, k := range DocKinds(w) {
			if k == name {
				util.Fail(409, `The kind "{name}" already exists`, map[string]any{"name": name})
			}
		}
		w.Exec("INSERT INTO doc_kinds (name, created_by, created_at) VALUES (?, ?, ?)", name, c.User.ID, util.Now())
		return db.NewRow("name", name)
	}, api.Area("documenti"))

	// Deleting a kind added by hand moves its documents to "altro" (other); the built-in ones cannot be deleted.
	api.Route("DELETE", "/api/doc-kinds/:name", func(c *api.Ctx) any {
		w, name := c.WS, c.Params["name"]
		if w.Get("SELECT 1 FROM doc_kinds WHERE name = ?", name) == nil {
			util.Fail(404, "Only added kinds can be deleted")
		}
		w.Tx(func() {
			w.Exec("UPDATE documents SET kind = 'altro' WHERE kind = ?", name)
			w.Exec("DELETE FROM doc_kinds WHERE name = ?", name)
		})
		return nil
	}, api.Area("documenti"))

	api.Route("DELETE", "/api/docs/:id", func(c *api.Ctx) any {
		d := c.WS.Get("SELECT id FROM documents WHERE id = ? AND deleted_at IS NULL", util.Num(c.Params["id"]))
		if d == nil {
			util.Fail(404, "Document not found")
		}
		c.WS.Exec("UPDATE documents SET deleted_at = ?, deleted_by = ? WHERE id = ?", util.Now(), c.User.ID, d.Get("id"))
		return nil
	}, api.Area("documenti"))
}

// queryValue is query[k]: undefined (nil) when the query string does not have it.
func queryValue(c *api.Ctx, k string) any {
	if v, ok := c.Query[k]; ok {
		return v
	}
	return nil
}

// toLower is String.prototype.toLowerCase.
func toLower(s string) string { return strings.ToLower(s) }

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
