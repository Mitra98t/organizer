package folders

import (
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/events"
	"organizer/internal/tokens"
	"organizer/internal/util"
	"organizer/internal/vis"
)

func getFolder(w *db.WS, id any, user *api.User) *db.Row {
	f := w.Get("SELECT f.* FROM folders f WHERE f.id = $id AND "+vis.FVIS, db.P{"id": util.JSNumber(id), "uid": user.ID})
	if f == nil {
		util.Fail(404, "Folder not found")
	}
	return f
}

func ownFolder(w *db.WS, id any, user *api.User) *db.Row {
	f := getFolder(w, id, user)
	if f.Int("created_by") != user.ID {
		util.Fail(403, "Only whoever connected the folder can do this")
	}
	return f
}

func writable(f *db.Row) *db.Row {
	if !f.Truthy("can_write") {
		util.Fail(403, "The folder is connected read only")
	}
	return f
}

var (
	controlRe  = regexp.MustCompile(`[\x00-\x1f]`)
	badCharsRe = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)
	spacesRe   = regexp.MustCompile(util.JSSpace + `+`)
	edgesRe    = regexp.MustCompile(`^(?:[.]|` + util.JSSpace + `)+|(?:[.]|` + util.JSSpace + `)+$`)
)

// jsText is String(v ?? ""): what Node made of a value from the query or the body.
func jsText(v any) string {
	if v == nil {
		return ""
	}
	return util.JSString(v)
}

// cleanPath is a path inside the folder, always with "/" (empty: the folder itself, unless empty is false). The
// computer checks it again on the real files.
func cleanPath(p any, empty bool) string {
	var parts []string
	for _, x := range strings.Split(strings.ReplaceAll(jsText(p), `\`, "/"), "/") {
		if x != "" && x != "." {
			parts = append(parts, x)
		}
	}
	joined := strings.Join(parts, "/")
	for _, x := range parts {
		if x == ".." {
			util.Fail(400, "Invalid path")
		}
	}
	if controlRe.MatchString(joined) || util.Len16(joined) > 2000 {
		util.Fail(400, "Invalid path")
	}
	if len(parts) == 0 && !empty {
		util.Fail(400, "The file is missing")
	}
	return joined
}

// cleanName is a name for a new file or folder, without the characters that file servers refuse.
func cleanName(n any) string {
	name := badCharsRe.ReplaceAllString(jsText(n), " ")
	name = spacesRe.ReplaceAllString(name, " ")
	name = util.Slice16(edgesRe.ReplaceAllString(name, ""), 0, 200)
	if name == "" {
		util.Fail(400, "The name is missing")
	}
	return name
}

// MIME is the type of a file from its name (the file server does not say it).
var MIME = map[string]string{
	"pdf": "application/pdf", "png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif", "webp": "image/webp", "svg": "image/svg+xml",
	"txt": "text/plain", "log": "text/plain", "md": "text/plain", "csv": "text/csv", "tsv": "text/tab-separated-values", "html": "text/html", "htm": "text/html",
	"json": "application/json", "xml": "application/xml", "zip": "application/zip",
}

// MimeOfName is folders.js mimeOfName.
func MimeOfName(name string) string {
	ext := documents.Extname(name)
	if ext != "" {
		ext = ext[1:]
	}
	if m, ok := MIME[strings.ToLower(ext)]; ok {
		return m
	}
	return "application/octet-stream"
}

// maxUpload and its MB as Node's MAX_UPLOAD >> 20 (a 32-bit shift), as in the documents' messages.
func maxUpload() float64 { return float64(documents.MaxUpload()) }
func maxMB() int64       { return int64(int32(uint32(documents.MaxUpload())) >> 20) }

func tooLarge() { util.Fail(413, "File too large (max {mb} MB)", map[string]any{"mb": maxMB()}) }

// basename is Node's path.basename on Linux (posix).
func basename(p string) string {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	return path.Base(p)
}

// sendFile sends a file of the folder. The first piece is read before the answer starts, so that a problem there is
// still an answer with its reason; one later cuts the connection.
func sendFile(c *api.Ctx, ws int64, f *db.Row, p string, inline bool, name string) {
	st := statOf(ws, f, p)
	mime := MimeOfName(p)
	safe := documents.INLINE_OK.MatchString(mime)
	it := newPieces(ws, f, p, st)
	first, more := it.Next()
	h := c.W.Header()
	if safe {
		h.Set("Content-Type", mime)
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	h.Set("Content-Length", strconv.FormatFloat(st.size, 'f', -1, 64))
	h.Set("Content-Disposition", documents.Disposition(name, inline && safe))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	if mime != "application/pdf" {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'")
	}
	c.W.WriteHeader(200)
	for buf := first; more; buf, more = it.Next() {
		if _, err := c.W.Write(buf); err != nil {
			return // whoever was reading left
		}
	}
}

// sendLinked is folders.js sendLinked: a document that is a link to a file of a folder (GET /api/docs/:id/file),
// only for who sees the folder.
func sendLinked(c *api.Ctx, d *db.Row, inline bool, name string) {
	f := c.WS.Get("SELECT f.* FROM folders f WHERE f.id = $id AND "+vis.FVIS, db.P{"id": d.Get("folder_id"), "uid": c.User.ID})
	if f == nil {
		util.Fail(403, "This document is in a connected folder that is not shared with you, or no longer connected")
	}
	sendFile(c, c.User.WorkspaceID, f, d.Str("folder_path"), inline, name)
}

// write asks the computer to write a new file in dir (a name already there gets a number there).
func write(ws int64, f *db.Row, dir, name string, src *source) *job {
	return ask(ws, f, "write", db.NewRow("path", dir, "name", name, "size", src.size), writeWait, src)
}

// within is the answer of a copy, or {pending: true} when it takes longer than replyIn: it goes on and shows up by
// itself when it is done (its failure is only logged then).
func within(work func() any, what string) any {
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if e := recover(); e != nil {
				err, ok := e.(error)
				if !ok {
					err = &util.HttpError{Status: 500, Message: util.JSString(e)}
				}
				ch <- outcome{err: err}
			}
		}()
		ch <- outcome{v: work()}
	}()
	select {
	case o := <-ch:
		if o.err != nil {
			panic(o.err)
		}
		return o.v
	case <-time.After(replyIn):
		go func() {
			if o := <-ch; o.err != nil {
				log.Printf("%s: %s", what, o.err.Error())
			}
		}()
		return db.NewRow("pending", true)
	}
}

func init() {
	documents.SendLinked = sendLinked
	// A revoked token: the computer that connected with it stops serving folders at once.
	tokens.OnRevoke(endStreamsOf)

	// The folders of /api/sync and who they are shared with (the shares whatever the area, as api.js sent them).
	api.Sync("folders", func(s *api.SyncReq) map[string]any {
		w := s.C.WS
		folders := []*db.Row{}
		if s.Can("documenti") {
			folders = FoldersSync(w, s.C.User.WorkspaceID, s.UID)
		}
		return map[string]any{
			"folders": folders,
			"shares": w.All(`SELECT s.kind, s.obj_id, s.user_id FROM shares s WHERE s.kind = 'folder'
      AND s.obj_id IN (SELECT f.id FROM folders f WHERE `+vis.FVIS+`)`, db.P{"uid": s.UID}),
		}
	})

	// ---------- the folders ----------
	api.Route("GET", "/api/folders", func(c *api.Ctx) any {
		return FoldersSync(c.WS, c.User.WorkspaceID, c.User.ID)
	}, api.Area("documenti"))

	// From the computer that has the folder (the desktop app). One connected before with the same name comes back,
	// with its links and shares.
	api.Route("POST", "/api/folders", func(c *api.Ctx) any {
		if c.User.Agent {
			util.Fail(403, "Agents cannot connect folders")
		}
		b := c.Body()
		name := util.Slice16(cleanName(b.Get("name")), 0, 60)
		host := b.Str("host", 100)
		old := c.WS.Get("SELECT id, host, deleted_at FROM folders WHERE created_by = ? AND name = ? COLLATE NOCASE", c.User.ID, name)
		if old != nil {
			if h, ok := old.Get("host").(string); old.IsNull("deleted_at") && (!ok || h != host) {
				util.Fail(409, "You already have a folder with this name, on {host}: choose another name", map[string]any{"host": hostOr(old.Str("host"))})
			}
			c.WS.Exec("UPDATE folders SET name = ?, host = ?, can_write = ?, deleted_at = NULL WHERE id = ?", name, host, util.Bool(b.Get("write")), old.Get("id"))
			return db.NewRow("id", old.Get("id"), "name", name)
		}
		id := entries.InsertId(c.WS.Exec("INSERT INTO folders (name, host, can_write, created_by, created_at) VALUES (?, ?, ?, ?, ?)",
			name, host, util.Bool(b.Get("write")), c.User.ID, util.Now()))
		return db.NewRow("id", id, "name", name)
	}, api.Area("documenti"))

	api.Route("PATCH", "/api/folders/:id", func(c *api.Ctx) any {
		f := ownFolder(c.WS, c.Params["id"], c.User)
		name := util.Slice16(cleanName(c.Body().Get("name")), 0, 60)
		if c.WS.Get("SELECT 1 FROM folders WHERE created_by = ? AND name = ? COLLATE NOCASE AND id != ?", c.User.ID, name, f.Get("id")) != nil {
			util.Fail(409, "You already have a folder with this name")
		}
		c.WS.Exec("UPDATE folders SET name = ? WHERE id = ?", name, f.Get("id"))
		return nil
	}, api.Area("documenti"))

	// Disconnected: nobody sees it any more; the files stay where they are. Shared with nobody if it comes back.
	api.Route("DELETE", "/api/folders/:id", func(c *api.Ctx) any {
		f := ownFolder(c.WS, c.Params["id"], c.User)
		c.WS.Tx(func() {
			c.WS.Exec("UPDATE folders SET deleted_at = ?, shared_all = 0 WHERE id = ?", util.Now(), f.Get("id"))
			c.WS.Exec("DELETE FROM shares WHERE kind = 'folder' AND obj_id = ?", f.Get("id"))
		})
		key := linkKey(c.User.WorkspaceID, f.Int("id"))
		mu.Lock()
		for _, l := range links[key] {
			l.s.send("gone", db.NewRow("folder", f.Get("id")))
		}
		delete(links, key)
		mu.Unlock()
		return nil
	}, api.Area("documenti"))

	// ---------- the computer that has them ----------
	// Its connection: ?ids= the folders it has here. The latest one is asked (a connection lost and not noticed yet,
	// or a second computer with the same folder); when it goes, the one before it takes over (see links).
	api.Route("GET", "/api/folders/link", func(c *api.Ctx) any {
		if c.User.Agent {
			util.Fail(403, "Agents cannot connect folders")
		}
		ws := c.User.WorkspaceID
		mine := []int64{}
		for _, s := range strings.Split(c.Query["ids"], ",") {
			id := util.Num(s)
			if c.WS.Get("SELECT 1 FROM folders WHERE id = ? AND created_by = ? AND deleted_at IS NULL", id, c.User.ID) != nil {
				mine = append(mine, int64(id))
			}
		}
		if len(mine) == 0 {
			util.Fail(404, "Folder not found")
		}
		l := &link{s: newStream(), userID: c.User.ID, token: c.User.APIToken}
		mu.Lock()
		for _, id := range mine {
			links[linkKey(ws, id)] = append(links[linkKey(ws, id)], l)
		}
		mu.Unlock()
		events.Bump(c.User.ID, ws)
		l.s.serve(c.W, c.R, "event: hello\ndata: "+util.JSON(map[string]any{"ids": mine})+"\n\n")

		offline := false
		var waiting []*job
		mu.Lock()
		for _, id := range mine {
			dropLink(linkKey(ws, id), l)
			offline = offline || liveLink(linkKey(ws, id)) == nil
		}
		// The requests sent on this connection: the other computer never got them.
		for _, j := range jobs {
			if j.via == l {
				waiting = append(waiting, j)
			}
		}
		mu.Unlock()
		// What was waiting for it is told now, not after the time limit.
		for _, j := range waiting {
			finish(j, outcome{err: notConnected(j.host)})
		}
		if offline {
			events.Bump(c.User.ID, ws)
		}
		return nil
	}, api.Quiet, api.Area("documenti"))

	jobOf := func(c *api.Ctx) *job {
		mu.Lock()
		defer mu.Unlock()
		j := jobs[c.Params["id"]]
		if j == nil || j.userID != c.User.ID || j.ws != c.User.WorkspaceID {
			util.Fail(404, "Request expired")
		}
		return j
	}

	// The answer to a request: an object, a piece of a file (octet-stream), or what went wrong ({problem}).
	api.Route("POST", "/api/folders/jobs/:id", func(c *api.Ctx) any {
		j := jobOf(c)
		buf := api.ReadBody(c.R, CHUNK+65536)
		if !strings.Contains(c.R.Header.Get("Content-Type"), "json") {
			finish(j, outcome{v: buf})
			return nil
		}
		v, err := db.ParseJSON(buf)
		if err != nil {
			util.Fail(400, "Invalid JSON")
		}
		b := rowOf(v)
		if !b.Truthy("problem") {
			finish(j, outcome{v: v})
			return nil
		}
		pr, ok := PROBLEMS[util.JSString(b.Get("problem"))]
		if !ok {
			pr = PROBLEMS["failed"]
		}
		finish(j, outcome{err: &util.HttpError{Status: pr.status, Message: pr.message, Vars: map[string]any{"host": hostOr(j.host)}}})
		return nil
	}, api.Quiet, api.Area("documenti"), api.Level("read"))

	// The file to write there.
	api.Route("GET", "/api/folders/jobs/:id/data", func(c *api.Ctx) any {
		j := jobOf(c)
		mu.Lock()
		src := j.source
		j.source = nil // only once
		mu.Unlock()
		if src == nil {
			util.Fail(404, "Request expired")
		}
		r, err := src.open()
		if err != nil {
			panic(err)
		}
		defer r.Close()
		h := c.W.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Length", strconv.FormatInt(src.size, 10))
		h.Set("Cache-Control", "no-store")
		c.W.WriteHeader(200)
		// Cut short (whoever sent the file left): the connection is closed short of its length, the computer
		// removes the half-written file.
		io.Copy(c.W, r)
		return nil
	}, api.Quiet, api.Area("documenti"))

	pickRoutes()

	// ---------- files ----------
	// The content of a folder: folders first. The computer leaves out hidden and system files.
	api.Route("GET", "/api/folders/:id/ls", func(c *api.Ctx) any {
		f := getFolder(c.WS, c.Params["id"], c.User)
		p := cleanPath(c.Query["path"], true)
		r := rowOf(ask(c.User.WorkspaceID, f, "ls", db.NewRow("path", p), answerWait, nil).result())
		return db.NewRow("path", p, "entries", listOf(r), "cut", r.Truthy("cut"))
	}, api.Area("documenti"))

	// Files and folders whose name has all the words, from a folder down.
	api.Route("GET", "/api/folders/:id/find", func(c *api.Ctx) any {
		f := getFolder(c.WS, c.Params["id"], c.User)
		q := util.Str(c.Query["q"], 200)
		if util.Len16(q) < 2 {
			util.Fail(400, "Write at least two characters")
		}
		r := rowOf(ask(c.User.WorkspaceID, f, "find", db.NewRow("path", cleanPath(c.Query["path"], true), "q", q), answerWait, nil).result())
		return db.NewRow("entries", listOf(r), "cut", r.Truthy("cut"))
	}, api.Area("documenti"))

	api.Route("GET", "/api/folders/:id/file", func(c *api.Ctx) any {
		f := getFolder(c.WS, c.Params["id"], c.User)
		p := cleanPath(c.Query["path"], false)
		sendFile(c, c.User.WorkspaceID, f, p, c.Query["inline"] != "", basename(p))
		return nil
	}, api.Area("documenti"))

	// A new file in a folder (?path=), from this device: the request body is the file. A name already there gets a
	// number.
	api.Route("POST", "/api/folders/:id/file", func(c *api.Ctx) any {
		f := writable(getFolder(c.WS, c.Params["id"], c.User))
		size := c.R.ContentLength
		if size <= 0 {
			util.Fail(400, "Empty file")
		}
		if float64(size) > maxUpload() {
			tooLarge()
		}
		body := c.R.Body
		r := rowOf(write(c.User.WorkspaceID, f, cleanPath(c.Query["path"], true), cleanName(c.Query["name"]),
			&source{open: func() (io.ReadCloser, error) { return io.NopCloser(body), nil }, size: size}).result())
		return db.NewRow("path", cleanPath(r.Get("path"), false))
	}, api.Quiet, api.Area("documenti"))

	api.Route("POST", "/api/folders/:id/dir", func(c *api.Ctx) any {
		f := writable(getFolder(c.WS, c.Params["id"], c.User))
		b := c.Body()
		r := rowOf(ask(c.User.WorkspaceID, f, "mkdir", db.NewRow("path", cleanPath(b.Get("path"), true), "name", cleanName(b.Get("name"))), answerWait, nil).result())
		return db.NewRow("path", cleanPath(r.Get("path"), false))
	}, api.Quiet, api.Area("documenti"))

	// A file of the folder on an item: a copy (a document like the others) or a link (it opens the file there, as it
	// is then, for who sees the folder).
	api.Route("POST", "/api/folders/:id/to-item", func(c *api.Ctx) any {
		f := getFolder(c.WS, c.Params["id"], c.User)
		b := c.Body()
		p := cleanPath(b.Get("path"), false)
		it := c.WS.Get("SELECT id, code FROM items WHERE id = ? AND deleted_at IS NULL", util.JSNumber(b.Get("item_id")))
		if it == nil {
			util.Fail(404, "Item not found")
		}
		ws, uid := c.User.WorkspaceID, c.User.ID
		name := util.Slice16(basename(p), 0, 255)
		kind := documents.DocKind(c.WS, b.Get("kind"))
		version := b.Str("version", 60)
		st := statOf(ws, f, p)
		// The copy may end after the answer (within): it writes through a scope of its own, not the request's.
		w := db.Workspace(c.WS.ID, c.WS.File)
		add := func(sha256, stored, folder, at any) int64 {
			var id int64
			w.Tx(func() {
				id = entries.InsertId(w.Exec(`INSERT INTO documents (item_id, kind, label, version, filename, mime, size, sha256, stored, folder_id, folder_path, created_by, created_at)
      VALUES (?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, it.Get("id"), kind, version, name, MimeOfName(p), st.size, sha256, stored, folder, at, uid, util.Now()))
				if kind == "firmware" && version != "" {
					w.Exec("UPDATE items SET firmware = ?, updated_at = ? WHERE id = ?", version, util.Now(), it.Get("id"))
				}
			})
			return id
		}
		if b.Truthy("link") {
			id := add(nil, nil, f.Get("id"), p)
			events.Bump(uid, ws)
			return db.NewRow("id", id, "code", it.Get("code"))
		}
		if st.size > maxUpload() {
			tooLarge()
		}
		return within(func() any {
			req := &http.Request{Header: http.Header{}, Body: io.NopCloser(&piecesReader{it: newPieces(ws, f, p, st)})}
			req.Header.Set("Content-Length", strconv.FormatFloat(st.size, 'f', -1, 64))
			req.Header.Set("Content-Type", MimeOfName(p))
			up := documents.SaveUpload(req)
			id := add(nilIfEmpty(up.Sha256), nilIfEmpty(up.Stored), nil, nil)
			events.Bump(uid, ws)
			return db.NewRow("id", id, "code", it.Get("code"))
		}, "Copy from a connected folder")
	}, api.Quiet, api.Area("documenti"))

	// A document of the inventory into a folder, with the name it has in the app.
	api.Route("POST", "/api/folders/:id/from-doc", func(c *api.Ctx) any {
		f := writable(getFolder(c.WS, c.Params["id"], c.User))
		b := c.Body()
		d := c.WS.Get("SELECT * FROM documents WHERE id = ? AND deleted_at IS NULL", util.JSNumber(b.Get("doc_id")))
		if d == nil {
			util.Fail(404, "Document not found")
		}
		if !d.Truthy("stored") {
			util.Fail(400, "This document is a link: there is no file to copy")
		}
		file := documents.FileOf(d.Str("stored"))
		info, err := os.Stat(file)
		if err != nil {
			util.Fail(404, "File missing on the server")
		}
		j := write(c.User.WorkspaceID, f, cleanPath(b.Get("path"), true), cleanName(documents.DownloadName(d)),
			&source{open: func() (io.ReadCloser, error) { return os.Open(file) }, size: info.Size()})
		return within(func() any {
			return db.NewRow("path", cleanPath(rowOf(j.result()).Get("path"), false))
		}, "Copy to a connected folder")
	}, api.Quiet, api.Area("documenti"))
}

// listOf is r.entries || []: the computer's list as it sent it.
func listOf(r *db.Row) any {
	if v := r.Get("entries"); util.Truthy(v) {
		return v
	}
	return []any{}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
