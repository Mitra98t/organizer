package mcp

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/util"
)

// Documents: listed, read as text where the server can (plain text, Markdown, code, CSV, JSON, HTML and saved web
// pages as text; a PDF or another binary file: what it is and where to download it), uploaded as a new document or as
// a new revision of one (base64, or plain text for a text file).

// MAX_UPLOAD: the largest file doc_upload takes (its base64 is a third larger; the endpoint's body limit has room).
const MAX_UPLOAD = 16 << 20

// TEXT_MIME: the types of the text files an agent writes most, which the system's table may not know (macOS has no .md).
var TEXT_MIME = map[string]string{".md": "text/markdown; charset=utf-8", ".markdown": "text/markdown; charset=utf-8", ".txt": "text/plain; charset=utf-8",
	".csv": "text/csv; charset=utf-8", ".json": "application/json", ".yaml": "application/yaml", ".yml": "application/yaml", ".log": "text/plain; charset=utf-8"}

// MAX_READ: the most of a file doc_read loads to give its text.
const MAX_READ = 4 << 20

func init() {
	register(&Tool{
		Name: "doc_list", Title: "List documents", Area: "documenti",
		Description: joinLines(
			"Documents of the inventory (schematics, manuals, photos, firmware, links…), each on an item: id, kind, name, version, size.",
			"item (a code) limits it to that item's documents; kind to one kind; q to words in the name, label, kind or the item's code.",
			`Example: {"item": "SCH-042", "kind": "firmware"}`),
		Props: map[string]any{"item": sProp("The item's code."), "kind": sProp("Only this kind (schema, manuale, foto, firmware, altro, or a custom one)."),
			"q": sProp("Words to find."), "limit": limitProp(50, 500)},
		Run: docList,
	}, &Tool{
		Name: "doc_read", Title: "Read a document", Area: "documenti",
		Description: joinLines(
			"The text of a document: plain text, Markdown, code, CSV, JSON as they are; HTML and the saved copy of a web link as text. A PDF",
			"or another binary file is not turned into text: the answer says what it is and gives download (GET it with the same",
			"Authorization header). Long texts come in pieces: offset and max_chars (default 20000), and next_offset when there is more.",
			`Example: {"id": 31, "offset": 20000}`),
		Props:    map[string]any{"id": iProp("The document."), "offset": iProp("Where to start (characters)."), "max_chars": iProp("How much (default 20000, at most 100000).")},
		Required: []string{"id"},
		Run:      docRead,
	}, &Tool{
		Name: "doc_upload", Title: "Upload a document", Area: "documenti", Action: "write",
		Description: joinLines(
			"Uploads a file: a new document of an item (item = its code, with name and kind), or a new revision of an existing document",
			"(doc_id: same document, new file; the previous file stays in the item's history). Give content_base64, or content_text for a",
			fmt.Sprintf("text file (Markdown, CSV…). At most %d MB.", MAX_UPLOAD>>20),
			`Example: {"item": "SCH-042", "name": "test-report.md", "kind": "altro", "content_text": "# Test report\n..."}`,
			`Example: {"doc_id": 31, "name": "fw-2.3.2.bin", "version": "2.3.2", "content_base64": "f0VMRgIBAQ..."}`),
		Props: map[string]any{"item": sProp("The item's code (a new document)."), "doc_id": iProp("The document (a new revision)."), "name": sProp("The file's name, with its extension."),
			"kind": sProp("Its kind (schema, manuale, foto, firmware, altro…), for a new document."), "label": sProp("A label, for a new document."),
			"version": sProp("Its version (firmware: becomes the item's)."), "content_base64": sProp("The file, base64."), "content_text": sProp("The file as text (UTF-8), instead of base64.")},
		Required: []string{"name"},
		Run:      docUpload,
	})
}

func docTitle(d *db.Row) string {
	for _, k := range []string{"label", "filename", "url"} {
		if s := d.Str(k); s != "" {
			return s
		}
	}
	return "document " + d.Str("id")
}

func docBrief(d *db.Row) map[string]any {
	out := pick(d, "id", "item_id", "kind", "label", "version", "filename", "mime", "size", "url", "created_at")
	out["link"] = docLink(d.Get("id"))
	if d.Truthy("folder_id") {
		out["in_folder"] = d.Get("folder_path")
	}
	return out
}

func docList(x *Call) any {
	p := db.P{}
	where := []string{"d.deleted_at IS NULL", "i.deleted_at IS NULL"}
	if code := strings.TrimPrefix(x.str("item", 64), "#"); code != "" {
		x.Args["code"] = code
		p["item"] = itemOf(x).Get("id")
		where = append(where, "d.item_id = $item")
	}
	if k := x.str("kind", 40); k != "" {
		p["kind"] = k
		where = append(where, "d.kind = $kind")
	}
	where = append(where, wordsWhere(words(x.str("q", 200)), []string{"IFNULL(d.filename, '')", "d.label", "d.kind", "IFNULL(d.url, '')", "i.code"}, p))
	limit := x.limit(50, 500)
	p["lim"] = limit + 1
	rows := x.W.All("SELECT d.*, i.code FROM documents d JOIN items i ON i.id = d.item_id WHERE "+strings.Join(where, " AND ")+" ORDER BY i.code, d.kind, d.id LIMIT $lim", p)
	out := []any{}
	for i, d := range rows {
		if i == limit {
			break
		}
		b := docBrief(d)
		b["item"] = d.Get("code")
		out = append(out, b)
	}
	return map[string]any{"documents": out, "more": len(rows) > limit}
}

// textual: the file is text the server can give as it is (or HTML, to make text of).
func textual(mimeType, name string) (text, html bool) {
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	ext := strings.ToLower(path.Ext(name))
	if mt == "text/html" || ext == ".html" || ext == ".htm" {
		return true, true
	}
	if strings.HasPrefix(mt, "text/") {
		return true, false
	}
	switch mt {
	case "application/json", "application/xml", "application/x-yaml", "application/yaml", "application/javascript", "application/x-sh", "application/sql":
		return true, false
	}
	switch ext {
	case ".txt", ".md", ".markdown", ".csv", ".tsv", ".json", ".xml", ".yaml", ".yml", ".ini", ".toml", ".cfg", ".conf", ".log", ".c", ".h",
		".cpp", ".hpp", ".py", ".js", ".ts", ".go", ".rs", ".java", ".sh", ".sql", ".svg", ".kicad_sch", ".kicad_pcb", ".net", ".s", ".asm", ".ld":
		return true, false
	}
	return false, false
}

func docRead(x *Call) any {
	id := int64(x.num("id"))
	d := x.W.Get("SELECT * FROM documents WHERE id = ? AND deleted_at IS NULL", id)
	if d == nil {
		util.Fail(404, "Document not found")
	}
	out := docBrief(d)
	download := publicBase(x.C) + fmt.Sprintf("/api/docs/%d/file", id)
	var text string
	switch {
	case d.Truthy("url") && !d.Truthy("folder_id"):
		pg := x.W.Get("SELECT url, html, saved_at FROM doc_pages WHERE doc_id = ?", id)
		if pg == nil {
			out["note"] = "A link to a web page, with no copy saved in Organizer: open the url yourself if you can."
			return out
		}
		out["saved_at"] = pg.Get("saved_at")
		text = htmlText(pg.Str("html"))
	default:
		name := d.Str("filename")
		if name == "" {
			name = d.Str("folder_path")
		}
		isText, isHTML := textual(d.Str("mime"), name)
		if !isText {
			kind := "a binary file"
			if strings.Contains(d.Str("mime"), "pdf") || strings.EqualFold(path.Ext(name), ".pdf") {
				kind = "a PDF"
			}
			out["note"] = "This is " + kind + ": its text is not extracted here. Download it (GET download with your Authorization header) to read it with your own tools."
			out["download"] = download
			return out
		}
		a := x.routeRaw("GET", fmt.Sprintf("/api/docs/%d/file", id), "", nil, MAX_READ)
		body := a.Body
		if a.Cut {
			out["file_cut"] = fmt.Sprintf("only the first %d MB were read", MAX_READ>>20)
		}
		if !utf8.Valid(body) {
			body = bytes.ToValidUTF8(body, []byte("�"))
		}
		text = string(body)
		if isHTML {
			text = htmlText(text)
		}
	}
	// A piece of the text: offset and max_chars count characters (runes).
	runes := []rune(text)
	off := int(x.num("offset"))
	if off < 0 || x.num("offset") != x.num("offset") {
		off = 0
	}
	n := int(x.num("max_chars"))
	if x.num("max_chars") != x.num("max_chars") || n <= 0 {
		n = 20000
	}
	n = min(n, 100000)
	off = min(off, len(runes))
	end := min(off+n, len(runes))
	out["text"], out["offset"], out["total_chars"] = string(runes[off:end]), off, len(runes)
	if end < len(runes) {
		out["next_offset"] = end
	}
	return out
}

func docUpload(x *Call) any {
	var data []byte
	switch {
	case x.Args.Has("content_text"):
		data = []byte(util.JSString(x.Args.Get("content_text")))
	case x.Args.Has("content_base64"):
		s := strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == ' ' {
				return -1
			}
			return r
		}, util.JSString(x.Args.Get("content_base64")))
		var err error
		if data, err = base64.StdEncoding.DecodeString(s); err != nil {
			if data, err = base64.RawStdEncoding.DecodeString(s); err != nil {
				util.Fail(400, "content_base64 is not base64")
			}
		}
	default:
		util.Fail(400, "Give the file: content_base64, or content_text for a text file")
	}
	if len(data) == 0 {
		util.Fail(400, "Empty file")
	}
	if len(data) > MAX_UPLOAD || int64(len(data)) > documents.MaxUpload() {
		util.Fail(413, "File too large (max {mb} MB)", map[string]any{"mb": min(MAX_UPLOAD, int(documents.MaxUpload())) >> 20})
	}
	name := x.str("name", 255)
	ext := strings.ToLower(path.Ext(name))
	ctype := TEXT_MIME[ext]
	if ctype == "" {
		ctype = mime.TypeByExtension(ext)
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	q := url.Values{"name": {name}}
	if v := x.str("version", 60); v != "" {
		q.Set("version", v)
	}
	var target string
	if x.Args.Truthy("doc_id") {
		target = fmt.Sprintf("/api/docs/%d/file?%s", int64(x.num("doc_id")), q.Encode())
	} else {
		code := strings.TrimPrefix(x.str("item", 64), "#")
		if code == "" {
			util.Fail(400, "Say where it goes: item (a code) for a new document, doc_id for a new revision")
		}
		x.Args["code"] = code
		it := itemOf(x)
		if k := x.str("kind", 40); k != "" {
			q.Set("kind", k)
		}
		if l := x.str("label", 200); l != "" {
			q.Set("label", l)
		}
		target = fmt.Sprintf("/api/items/%d/docs?%s", it.Int("id"), q.Encode())
	}
	a := x.routeRaw("POST", target, ctype, bytes.NewReader(data), 1<<20)
	id := obj(a.Value)["id"]
	d := x.W.Get("SELECT * FROM documents WHERE id = ?", id)
	return docBrief(d)
}
