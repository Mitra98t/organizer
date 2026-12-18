// Package documents: the files and links of inventory items, their revisions, kinds and the notes on them (port of
// the documents part of server/api.js). SaveUpload, SendStored, DownloadName and DocKind are used by other modules
// (mail attachments, the history, connected folders, backups).
package documents

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/util"
)

// Document kinds: the built-in ones plus those created in the workspace (doc_kinds table); "altro" (other) always
// last.
var DOC_KINDS = []string{"firmware", "datasheet", "schema", "footprint", "manuale", "foto", "altro"}

// CustomDocKinds are the kinds created in the workspace.
func CustomDocKinds(w *db.WS) []string {
	return db.Strs(w.All("SELECT name FROM doc_kinds ORDER BY name"), "name")
}

// DocKinds are all the kinds, "altro" last.
func DocKinds(w *db.WS) []string {
	out := append([]string{}, DOC_KINDS[:len(DOC_KINDS)-1]...)
	return append(append(out, CustomDocKinds(w)...), "altro")
}

// DocKind is the kind given if it exists, otherwise "altro" (String(k): a missing kind is "undefined").
func DocKind(w *db.WS, k any) string {
	s := util.JSString(k)
	for _, x := range DocKinds(w) {
		if x == s {
			return s
		}
	}
	return "altro"
}

// MaxUpload is the largest file accepted (MAX_UPLOAD_MB, 200 by default).
func MaxUpload() int64 { return int64(config.MaxUploadMB * 1048576) }

// maxMB is MAX_UPLOAD >> 20 as JavaScript computes it (on 32 bits).
func maxMB() int64 { return int64(int32(uint32(MaxUpload())) >> 20) }

// Upload is a file saved by SaveUpload: its name in uploads/, size, SHA-256 and type.
type Upload struct {
	Stored string
	Size   int64
	Sha256 string
	Mime   string
}

// RandomName is a new random file name for uploads/.
func RandomName() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var errTooLarge = errors.New("too large")

// SaveUpload saves the request body (the raw file) in uploads/ under a random name. 413 beyond MAX_UPLOAD_MB, 400
// when empty; a broken upload leaves nothing behind.
func SaveUpload(r *http.Request) Upload {
	limit := MaxUpload()
	if n := util.Num(r.Header.Get("Content-Length")); n > float64(limit) {
		util.Fail(413, "File too large (max {mb} MB)", map[string]any{"mb": maxMB()})
	}
	stored := RandomName()
	dest := filepath.Join(config.UploadDir, stored)
	f, err := os.Create(dest)
	if err != nil {
		panic(err)
	}
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, h), &meter{r: r.Body, left: limit})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && size == 0 {
		os.Remove(dest)
		util.Fail(400, "Empty file")
	}
	if err != nil {
		os.Remove(dest)
		if errors.Is(err, errTooLarge) {
			util.Fail(413, "File too large (max {mb} MB)", map[string]any{"mb": maxMB()})
		}
		panic(err)
	}
	mime := util.Str(r.Header.Get("Content-Type"), 100)
	if mime == "" {
		mime = "application/octet-stream"
	}
	return Upload{Stored: stored, Size: size, Sha256: hex.EncodeToString(h.Sum(nil)), Mime: mime}
}

// meter stops a body longer than left bytes.
type meter struct {
	r    io.Reader
	left int64
}

func (m *meter) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	m.left -= int64(n)
	if m.left < 0 {
		return n, errTooLarge
	}
	return n, err
}

// IsJsonRequest: an upload's body is the raw file, the metadata are in the query string (?name= always). Without
// ?name= and with a JSON body an external link is registered instead (repo, wiki, drive...): an uploaded .json
// file has a JSON Content-Type but also a name, so it stays a file.
func IsJsonRequest(c *api.Ctx) bool {
	return c.Query["name"] == "" && strings.HasPrefix(c.Header("Content-Type"), "application/json")
}

// When downloaded, the file gets the name given in the app, always with the original file's extension: renaming
// "datasheet.pdf" to "datasheet" (or to "datasheet.") still downloads "datasheet.pdf". The extension comes from the
// original name (also double ones like .tar.gz); a file uploaded without one takes it from its type.
var MIME_EXT = map[string]string{
	"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
	"image/svg+xml": ".svg", "text/plain": ".txt", "text/csv": ".csv", "text/tab-separated-values": ".tsv",
	"text/html": ".html", "text/markdown": ".md", "application/json": ".json", "application/xml": ".xml", "text/xml": ".xml",
	"application/zip": ".zip", "application/gzip": ".gz", "application/x-7z-compressed": ".7z", "model/stl": ".stl",
	"model/3mf": ".3mf", "application/step": ".step", "image/vnd.dxf": ".dxf", "application/dxf": ".dxf",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": ".docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":       ".xlsx", "application/msword": ".doc",
	"application/vnd.ms-excel": ".xls",
}

var (
	tarExtRe  = regexp.MustCompile(`\.[tT][aA][rR]\.(?:[gG][zZ]|[bB][zZ]2|[xX][zZ]|[zZ][sS][tT])$`)
	extOkRe   = regexp.MustCompile(`^\.[\w-]+(\.[\w-]+)?$`)
	badNameRe = regexp.MustCompile(`[\\/:*?"<>|\r\n]+`)
	spacesRe  = regexp.MustCompile(util.JSSpace + `+`)
	spaceExt  = regexp.MustCompile(util.JSSpace + `+(\.\w+)$`)
	tailRe    = regexp.MustCompile(`[.\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+$`)
	copyNumRe = regexp.MustCompile(` \(\d+\)$`)
)

// Extname is Node's path.extname (posix): from the last dot of the last part, unless that part starts with it.
func Extname(p string) string {
	startDot, startPart, end := -1, 0, -1
	matchedSlash := true
	preDotState := 0
	for i := len(p) - 1; i >= 0; i-- {
		c := p[i]
		if c == '/' {
			if !matchedSlash {
				startPart = i + 1
				break
			}
			continue
		}
		if end == -1 {
			matchedSlash = false
			end = i + 1
		}
		if c == '.' {
			if startDot == -1 {
				startDot = i
			} else if preDotState != 1 {
				preDotState = 1
			}
		} else if startDot != -1 {
			preDotState = -1
		}
	}
	if startDot == -1 || end == -1 || preDotState == 0 ||
		(preDotState == 1 && startDot == end-1 && startDot == startPart+1) {
		return ""
	}
	return p[startDot:end]
}

func extOf(d *db.Row) string {
	f := d.Str("filename")
	ext := tarExtRe.FindString(f)
	if ext == "" {
		ext = Extname(f)
	}
	if extOkRe.MatchString(ext) {
		return ext
	}
	mime := strings.ToLower(util.Trim(strings.SplitN(d.Str("mime"), ";", 2)[0]))
	return MIME_EXT[mime]
}

// cleanName: characters not allowed in file names (Windows, macOS) become spaces; no trailing dots or spaces.
func cleanName(n string) string {
	n = badNameRe.ReplaceAllString(n, " ")
	n = spacesRe.ReplaceAllString(n, " ")
	n = spaceExt.ReplaceAllString(n, "$1")
	n = tailRe.ReplaceAllString(n, "")
	return util.Trim(n)
}

// DownloadName is the name a document's file is downloaded with (d: label, filename, mime, id).
func DownloadName(d *db.Row) string {
	ext := extOf(d)
	name := cleanName(d.Str("label"))
	if name == "" {
		name = cleanName(d.Str("filename"))
	}
	if name == "" {
		name = "document-" + util.JSString(d.Get("id"))
	}
	if ext != "" && !strings.HasSuffix(strings.ToLower(name), strings.ToLower(ext)) {
		return name + ext
	}
	return name
}

// asciiName is name.replace(/[^\x20-\x7e]|"/g, '_'), counting UTF-16 units as JavaScript does (an emoji is "__").
func asciiName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 0x10000:
			b.WriteString("__")
		case r < 0x20 || r > 0x7e || r == '"':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Disposition is the Content-Disposition of a file sent with its name (inline: shown in the browser).
func Disposition(name string, inline bool) string {
	kind := "attachment"
	if inline {
		kind = "inline"
	}
	return kind + `; filename="` + asciiName(name) + `"; filename*=UTF-8''` + util.EncodeURIComponent(name)
}

// INLINE_OK: the types the browser may show by themselves (the others are always downloaded).
var INLINE_OK = regexp.MustCompile(`^(application/pdf|image/(png|jpeg|gif|webp)|text/plain)$`)

// SendStored sends a stored file (of a document now, or as it was in the history or in a release) with its name.
// d: stored, mime, label, filename, id.
func SendStored(w http.ResponseWriter, d *db.Row, inline bool) {
	if d.Str("stored") == "" {
		util.Fail(404, "Document not found")
	}
	file := filepath.Join(config.UploadDir, d.Str("stored"))
	f, err := os.Open(file)
	if err != nil {
		util.Fail(404, "File missing on the server")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		panic(err)
	}
	mime := d.Str("mime")
	safe := INLINE_OK.MatchString(mime)
	h := w.Header()
	if safe {
		h.Set("Content-Type", mime)
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	h.Set("Content-Disposition", Disposition(DownloadName(d), inline && safe))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	if mime != "application/pdf" {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'")
	}
	w.WriteHeader(200)
	io.Copy(w, f)
}

// FileOf is the path of a stored file in uploads/.
func FileOf(stored string) string { return filepath.Join(config.UploadDir, stored) }

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
