package mail

// Mails written in the app (mail.js): recipients, subject, text, attachments (uploaded files or inventory
// documents). "Send" does not send from the server: the mail opens already filled in the mail client.
//   - local helper (tools/organizer-mail.sh): downloads the "package" with a one-time token that expires and runs
//     `thunderbird -compose` with the attachments;
//   - otherwise an .eml is downloaded, or mailto: is used (without attachments).

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/entries"
	"organizer/internal/util"
	"organizer/internal/vis"
)

const tokenMinutes = 15

func sha(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// refName: [[kind:ID]] links in the text become the name of what they link: the mail goes to people who do not use
// the app.
var refName = map[string]string{
	"doc":      "SELECT COALESCE(NULLIF(label, ''), filename, url) AS n FROM documents WHERE id = ?",
	"voce":     "SELECT title AS n FROM entries WHERE id = ?",
	"contatto": "SELECT COALESCE(NULLIF(name, ''), email) AS n FROM contacts WHERE id = ?",
	"progetto": "SELECT name AS n FROM projects WHERE id = ?",
	"mail":     "SELECT subject AS n FROM mail_threads WHERE id = ? AND deleted_at IS NULL",
	"topic":    "SELECT title AS n FROM mail_topics WHERE id = ?",
	"nota":     "SELECT substr(text, 1, 120) AS n FROM doc_notes WHERE id = ? AND deleted_at IS NULL",
}

var (
	refRe  = regexp.MustCompile(`\[\[(doc|voce|contatto|progetto|mail|topic|nota):t?(\d+)\]\]`)
	hashRe = regexp.MustCompile(`(^|` + util.JSSpace + `)#`)
)

// noHash: "#SCH-042" → "SCH-042" (the quick bar's marks are not for the recipient).
func noHash(s string) string { return hashRe.ReplaceAllString(s, "$1") }

func plainRefs(w *db.WS, text string) string {
	return refRe.ReplaceAllStringFunc(text, func(m string) string {
		p := refRe.FindStringSubmatch(m)
		if r := w.Get(refName[p[1]], util.Num(p[2])); r != nil && r.Truthy("n") {
			return noHash(r.Str("n"))
		}
		return m
	})
}

// File is an attachment of a mail written in the app: a safe name, its type and the path of the file.
type File struct {
	Name string
	Mime string
	File string
}

// Parts are what goes into the mail client: recipients, subject, text and files.
type Parts struct {
	To, Cc, Subject, Body string
	Files                 []File
}

// MailParts is mail.js mailParts(e): the mail as it leaves (links turned into names, the attachments whose file
// is still there).
func MailParts(w *db.WS, e *db.Row) Parts {
	var names []string
	var files []File
	for _, r := range w.All(`SELECT a.filename, a.mime, a.stored, d.stored AS doc_stored, d.mime AS doc_mime, d.filename AS doc_filename
    FROM mail_attachments a LEFT JOIN documents d ON d.id = a.doc_id AND d.deleted_at IS NULL
    WHERE a.entry_id = ? ORDER BY a.id`, e.Get("id")) {
		stored := orStr(r.Str("stored"), r.Str("doc_stored"))
		if stored == "" {
			continue
		}
		if _, err := os.Stat(documents.FileOf(stored)); err != nil {
			continue
		}
		names = append(names, orStr(r.Str("filename"), r.Str("doc_filename")))
		files = append(files, File{Mime: orStr(orStr(r.Str("mime"), r.Str("doc_mime")), "application/octet-stream"), File: documents.FileOf(stored)})
	}
	for i, n := range SafeNames(names) {
		files[i].Name = n
	}
	return Parts{
		To:      e.Str("contact"),
		Cc:      e.Str("mail_cc"),
		Subject: plainRefs(w, orStr(e.Str("mail_subject"), noHash(e.Str("title")))),
		Body:    plainRefs(w, e.Str("notes")),
		Files:   files,
	}
}

// OwnerSends: a reply written in someone else's conversation (a draft prepared by whoever it is shared with)
// leaves from the owner's Thunderbird, with the address that got the mail: only they send it. A new mail (its
// conversation has no message yet) is sent by whoever it was handed to: a bot's draft by its person, a colleague's
// by whoever they shared it with; the conversation becomes the sender's when it goes (HandOverThread). A bot never
// sends: it has no mailbox.
func OwnerSends(w *db.WS, e *db.Row, user *api.User) {
	if user.Agent {
		util.Fail(403, "An agent does not send mail: it writes the draft and shares it with whoever sends it")
	}
	if !e.Truthy("thread_id") {
		return
	}
	t := w.Get("SELECT owner_id FROM mail_threads WHERE id = ?", e.Get("thread_id"))
	if t != nil && t.Int("owner_id") != user.ID && ThreadHasMail(w, e.Get("thread_id")) {
		owner := accounts.Acc.Get("SELECT name, username FROM users WHERE id = ?", t.Get("owner_id"))
		name := "?"
		if owner != nil {
			name = orStr(orStr(owner.Str("name"), owner.Str("username")), "?")
		}
		util.Fail(409, "The conversation is {name}'s: they send it, from their Thunderbird", map[string]any{"name": name})
	}
}

// SendFile sends a file as a download with its name (mail.js sendFile).
func SendFile(rw http.ResponseWriter, file, name, mime string) {
	f, err := os.Open(file)
	if err != nil {
		panic(err) // Node's createReadStream failing after the headers: the checks before make it rare
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		panic(err)
	}
	h := rw.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	h.Set("Content-Disposition", documents.Disposition(name, false))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	rw.WriteHeader(200)
	io.Copy(rw, f)
}

// ---------- .eml ----------

var printable = regexp.MustCompile(`^[\x20-\x7e]*$`)

// MimeWord is a header value: as it is when printable ASCII, otherwise an encoded word (RFC 2047, base64).
func MimeWord(s string) string {
	if printable.MatchString(s) {
		return s
	}
	return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}

// B64Lines is base64 in lines of 76 characters (CRLF after each full line, as .replace(/.{76}/g, '$&\r\n')).
func B64Lines(data []byte) string {
	s := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for len(s) >= 76 {
		b.WriteString(s[:76] + "\r\n")
		s = s[76:]
	}
	b.WriteString(s)
	return b.String()
}

// Boundary is a new multipart boundary.
func Boundary() string {
	r := make([]byte, 8)
	rand.Read(r)
	return "=_organizer_" + hex.EncodeToString(r)
}

func buildEml(p Parts) []byte {
	out := []string{"To: " + MimeWord(p.To)}
	if p.Cc != "" { // no Cc line if empty (an empty line would end the headers)
		out = append(out, "Cc: "+MimeWord(p.Cc))
	}
	boundary := Boundary()
	out = append(out, "Subject: "+MimeWord(p.Subject), "X-Unsent: 1", "MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="`+boundary+`"`, "",
		"--"+boundary, "Content-Type: text/plain; charset=UTF-8", "Content-Transfer-Encoding: base64", "", B64Lines([]byte(p.Body)))
	for _, f := range p.Files {
		data, err := os.ReadFile(f.File)
		if err != nil {
			panic(err)
		}
		out = append(out, "--"+boundary, "Content-Type: "+f.Mime+`; name="`+f.Name+`"`, `Content-Disposition: attachment; filename="`+f.Name+`"`,
			"Content-Transfer-Encoding: base64", "", B64Lines(data))
	}
	out = append(out, "--"+boundary+"--", "")
	return []byte(strings.Join(out, "\r\n"))
}

// ---------- the package for the local helper ----------

// byToken: these endpoints do not use the session (the helper has no browser cookies): the token is enough.
func byToken(w *db.WS, token string) Parts {
	t := w.Get("SELECT entry_id FROM mail_tokens WHERE token_hash = ? AND expires_at > ?", sha(token), util.Now())
	if t == nil {
		util.Fail(404, `Link expired: press "Send" again`)
	}
	return MailParts(w, w.Get("SELECT * FROM entries WHERE id = ?", t.Get("entry_id")))
}

var (
	tabsRe = regexp.MustCompile(`[\t\r\n]+`)
	brRe   = regexp.MustCompile(`\r?\n`)
)

func oneLine(s string) string {
	return util.Trim(strings.ReplaceAll(tabsRe.ReplaceAllString(s, " "), "'", "’"))
}

// fileN is files[+n - 1]: only a whole number in range is an attachment.
func fileN(files []File, n string) (File, bool) {
	i := util.Num(n) - 1
	if i != math.Trunc(i) || i < 0 || int(i) >= len(files) {
		return File{}, false
	}
	return files[int(i)], true
}

func init() {
	// ---------- attachments ----------
	// { doc_id }: an inventory document; otherwise a file (?name=).
	api.Route("POST", "/api/entries/:id/attachments", func(c *api.Ctx) any {
		w := c.WS
		e := entries.EntryFor(w, c.Params["id"], c.User, "read")
		t := util.Now()
		if documents.IsJsonRequest(c) {
			b := c.Body()
			d := w.Get("SELECT * FROM documents WHERE id = ? AND deleted_at IS NULL AND stored IS NOT NULL", b.Num("doc_id"))
			if d == nil {
				util.Fail(404, "Document not found (external links cannot be attached)")
			}
			id := w.Exec(`INSERT INTO mail_attachments (entry_id, doc_id, filename, mime, size, created_by, created_at)
      VALUES (?, ?, ?, ?, ?, ?, ?)`, e.Get("id"), d.Get("id"), orStr(d.Str("filename"), "documento"), d.Get("mime"), d.Get("size"), c.User.ID, t).LastInsertID
			return map[string]any{"id": id}
		}
		u := documents.SaveUpload(c.R)
		id := w.Exec(`INSERT INTO mail_attachments (entry_id, filename, mime, size, stored, created_by, created_at)
    VALUES (?, ?, ?, ?, ?, ?, ?)`, e.Get("id"), orStr(util.Str(c.Query["name"], 255), "allegato"), u.Mime, u.Size, u.Stored, c.User.ID, t).LastInsertID
		return map[string]any{"id": id}
	}, api.Area("mail"))

	getAttachment := func(c *api.Ctx) *db.Row {
		a := c.WS.Get("SELECT * FROM mail_attachments WHERE id = ?", util.Num(c.Params["id"]))
		if a == nil {
			util.Fail(404, "Attachment not found")
		}
		entries.EntryFor(c.WS, a.Get("entry_id"), c.User, "read")
		return a
	}

	api.Route("DELETE", "/api/attachments/:id", func(c *api.Ctx) any {
		a := getAttachment(c)
		c.WS.Exec("DELETE FROM mail_attachments WHERE id = ?", a.Get("id"))
		if s := a.Str("stored"); s != "" {
			os.Remove(documents.FileOf(s))
		}
		return nil
	}, api.Area("mail"))

	api.Route("GET", "/api/attachments/:id/file", func(c *api.Ctx) any {
		a := getAttachment(c)
		stored := a.Str("stored")
		if stored == "" {
			stored = c.WS.Get("SELECT stored FROM documents WHERE id = ?", a.Get("doc_id")).Str("stored")
		}
		file := documents.FileOf(stored)
		if _, err := os.Stat(file); stored == "" || err != nil {
			util.Fail(404, "File missing")
		}
		SendFile(c.W, file, a.Str("filename"), "application/octet-stream")
		return nil
	}, api.Area("mail"))

	// ---------- .eml ----------
	api.Route("GET", "/api/entries/:id/eml", func(c *api.Ctx) any {
		e := entries.EntryFor(c.WS, c.Params["id"], c.User, "read")
		p := MailParts(c.WS, e)
		data := buildEml(p)
		name := util.Slice16(SafeNames([]string{orStr(p.Subject, "mail")})[0], 0, 60) + ".eml"
		h := c.W.Header()
		h.Set("Content-Type", "message/rfc822")
		h.Set("Content-Length", strconv.Itoa(len(data)))
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
		h.Set("Cache-Control", "no-store")
		c.W.WriteHeader(200)
		c.W.Write(data)
		return nil
	}, api.Area("mail"))

	// ---------- package for the local helper ----------
	api.Route("POST", "/api/entries/:id/send", func(c *api.Ctx) any {
		w := c.WS
		e := entries.EntryFor(w, c.Params["id"], c.User, "read")
		OwnerSends(w, e, c.User)
		w.Exec("DELETE FROM mail_tokens WHERE expires_at < ?", util.Now())
		// The token carries the workspace number (<id>x<random>): the helper has no session to know it.
		r := make([]byte, 24)
		rand.Read(r)
		token := strconv.FormatInt(w.ID, 10) + "x" + base64.RawURLEncoding.EncodeToString(r)
		w.Exec("INSERT INTO mail_tokens (token_hash, entry_id, expires_at) VALUES (?, ?, ?)",
			sha(token), e.Get("id"), util.ISO(time.Now().Add(tokenMinutes*time.Minute)))
		return map[string]any{"token": token}
	}, api.Area("mail"), api.Level("read"))

	api.Route("GET", "/api/mailpkg/:token/manifest", func(c *api.Ctx) any {
		p := byToken(c.WS, c.Params["token"])
		lines := []string{"TO\t" + oneLine(p.To), "CC\t" + oneLine(p.Cc), "SUBJECT\t" + oneLine(p.Subject)}
		for i, f := range p.Files {
			lines = append(lines, "ATTACH\t"+strconv.Itoa(i+1)+"\t"+f.Name)
		}
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.Header().Set("Cache-Control", "no-store")
		c.W.WriteHeader(200)
		io.WriteString(c.W, strings.Join(lines, "\n")+"\n")
		return nil
	}, api.AuthNone)

	// HTML body: Thunderbird uses it both in HTML and in plain-text composition, keeping line breaks.
	api.Route("GET", "/api/mailpkg/:token/body", func(c *api.Ctx) any {
		p := byToken(c.WS, c.Params["token"])
		esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(p.Body)
		esc = brRe.ReplaceAllString(esc, "<br>\n")
		h := c.W.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "sandbox")
		c.W.WriteHeader(200)
		io.WriteString(c.W, `<!doctype html><html><head><meta charset="utf-8"></head><body>`+esc+"</body></html>\n")
		return nil
	}, api.AuthNone)

	api.Route("GET", "/api/mailpkg/:token/file/:n", func(c *api.Ctx) any {
		f, ok := fileN(byToken(c.WS, c.Params["token"]).Files, c.Params["n"])
		if !ok {
			util.Fail(404, "No such attachment")
		}
		SendFile(c.W, f.File, f.Name, f.Mime)
		return nil
	}, api.AuthNone)

	// /api/sync: the conversations, the shares of what is sent, the conversations in the trash.
	api.Sync("mail", func(s *api.SyncReq) map[string]any {
		if !s.Can("mail") {
			return map[string]any{"mailTopics": []*db.Row{}, "topicLinks": []*db.Row{}, "mailThreads": []*db.Row{}, "mailMsgs": []*db.Row{}, "threadLinks": []*db.Row{}}
		}
		w := s.C.WS
		p := db.P{"uid": s.UID}
		out := ThreadsSync(w, s.UID)
		out["shares"] = w.All(`SELECT s.kind, s.obj_id, s.user_id FROM shares s WHERE
      (s.kind = 'mail' AND s.obj_id IN (SELECT t.id FROM mail_threads t WHERE t.deleted_at IS NULL AND `+vis.TVIS_ANY+`))
      OR (s.kind = 'mailtopic' AND s.obj_id IN (SELECT t.topic_id FROM mail_threads t WHERE t.deleted_at IS NULL AND `+vis.TVIS_ANY+`))`, p)
		out["trashCount"] = w.Get("SELECT COUNT(*) AS n FROM mail_threads WHERE owner_id = $uid AND deleted_at IS NOT NULL", p).Int("n")
		return out
	})
}
