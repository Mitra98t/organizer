package thunderbird

// Received attachments (preview and inventory documents) and whole conversations as .eml. The files are in
// Thunderbird: Organizer asks the extension to upload them, as an item's document (with the same API as uploads,
// in the active workspace) or for the preview (it sends the file here and the server keeps it in memory for a
// while: reopening it or sending it to the inventory soon after no longer goes through Thunderbird). Requests are
// kept in memory: if the server restarts they are made again from the app.

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/documents"
	"organizer/internal/events"
	"organizer/internal/mail"
	"organizer/internal/util"
)

const (
	previewExt   = "1.6" // the first version of the extension that can send an attachment for the preview
	previewWait  = 60 * time.Second
	previewTTL   = 30 * time.Minute
	previewMax   = 60 * 1048576
	previewCache = 200 * 1048576
	rawExt       = "1.10" // the first version of the extension that sends a whole message
	rawWait      = 45 * time.Second
)

type previewFile struct {
	buf []byte
	typ string
	at  time.Time
}

// pending is a file the extension is sending (Node's Promise): settled once, with the file or an error.
type pending struct {
	done chan struct{}
	once sync.Once
	file *previewFile
	err  any
}

func (p *pending) settle(f *previewFile, err any) {
	p.once.Do(func() {
		p.file, p.err = f, err
		close(p.done)
	})
}

// fetchReq is a request for the extension: fields are the ones Node had defined (item_id, kind, message_id, part,
// name, type), written as they were (an undefined one is left out of the JSON).
type fetchReq struct {
	id      int64
	created time.Time
	user    int64
	ws      int64
	preview bool
	raw     bool
	fields  *db.Row
	key     string
	wait    *pending // a preview's: whoever waits for the file
	claimed bool
}

var (
	fmu      sync.Mutex
	fetches  = map[int64]*fetchReq{}
	fetchSeq int64
	previews = map[string]*previewFile{} // "workspace:message:n" → file
	order    []string                    // previews' keys, oldest first
	waiting  = map[string]*pending{}     // same key → the file the extension is sending
)

func newFetch(f *fetchReq) int64 {
	fmu.Lock()
	defer fmu.Unlock()
	fetchSeq++
	f.id, f.created = fetchSeq, time.Now()
	fetches[f.id] = f
	return f.id
}

// startFetch: the file of key requested from the extension, or the request already waiting for it. The request
// expires after wait with the error msg.
func startFetch(f *fetchReq, wait time.Duration, msg string) *pending {
	fmu.Lock()
	if p := waiting[f.key]; p != nil {
		fmu.Unlock()
		return p
	}
	p := &pending{done: make(chan struct{})}
	f.wait = p
	waiting[f.key] = p
	fmu.Unlock()
	id := newFetch(f)
	timer := time.AfterFunc(wait, func() {
		fmu.Lock()
		delete(fetches, id)
		fmu.Unlock()
		p.settle(nil, &util.HttpError{Status: 409, Message: msg})
	})
	go func() {
		<-p.done
		timer.Stop()
		fmu.Lock()
		if waiting[f.key] == p {
			delete(waiting, f.key)
		}
		fmu.Unlock()
	}()
	return p
}

func cachedPreview(key string) *previewFile {
	fmu.Lock()
	defer fmu.Unlock()
	keep := order[:0]
	for _, k := range order {
		if time.Since(previews[k].at) > previewTTL {
			delete(previews, k)
		} else {
			keep = append(keep, k)
		}
	}
	order = keep
	return previews[key]
}

func cachePreview(key string, f *previewFile) {
	fmu.Lock()
	defer fmu.Unlock()
	for i, k := range order {
		if k == key {
			order = append(order[:i:i], order[i+1:]...)
			break
		}
	}
	previews[key] = f
	order = append(order, key)
	total := 0
	for _, k := range order {
		total += len(previews[k].buf)
	}
	for len(order) > 0 && total > previewCache && order[0] != key {
		total -= len(previews[order[0]].buf)
		delete(previews, order[0])
		order = order[1:]
	}
}

// receivedAttachment: the file is in the Thunderbird of the conversation's owner (tb), also when it is shared
// with someone else.
func receivedAttachment(c *api.Ctx, msgID, n any) (src, att *db.Row, key string, tb int64) {
	src = c.WS.Get("SELECT * FROM mail_messages WHERE id = ?", util.JSNumber(msgID))
	if src == nil {
		util.Fail(404, "Message not found")
	}
	t := seeThread(c.WS, src.Get("thread_id"), c.User)
	list, _ := parseMsg(src.Clone()).Get("attachments").([]any)
	i := util.JSNumber(n)
	var a any
	if i == math.Trunc(i) && i >= 0 && int(i) < len(list) {
		a = list[int(i)]
	}
	if !util.Truthy(a) {
		util.Fail(404, "No such attachment")
	}
	att, _ = a.(*db.Row)
	if !att.Truthy("part") {
		util.Fail(400, "This attachment cannot be fetched: the mail arrived with an old version of the extension")
	}
	key = fmt.Sprintf("%d:%d:%s", c.User.WorkspaceID, src.Int("id"), util.NumberToString(i))
	return src, att, key, t.Int("owner_id")
}

// attFields: what the extension needs to find the attachment (only the fields the attachment has).
func attFields(src, att *db.Row, before ...any) *db.Row {
	r := db.NewRow(before...)
	r.Set("message_id", src.Get("message_id"))
	for _, k := range []string{"part", "name", "type"} {
		if att.Has(k) {
			r.Set(k, att.Get(k))
		}
	}
	return r
}

// tbOffline: Thunderbird not connected: one's own, or that of whoever shared the conversation.
func tbOffline(user *api.User, tb int64) {
	if tb == user.ID {
		util.Fail(409, "Thunderbird is not connected: the file is there, open it and try again")
	}
	o := accounts.Acc.Get("SELECT name, username FROM users WHERE id = ?", tb)
	util.Fail(409, "The Thunderbird of {name}, who shared the conversation, is not connected: try again when it is",
		map[string]any{"name": orStr(orStr(o.Str("name"), o.Str("username")), "?")})
}

// await is the pending file, or the error it failed with (as the request's answer).
func await(p *pending) *previewFile {
	<-p.done
	if p.err != nil {
		panic(p.err)
	}
	return p.file
}

// ---------- a conversation as .eml ----------
// One .eml with every message of the conversation attached as a mail of its own (message/rfc822): it opens in any
// mail client and can be forwarded as it is. Each message is the original, from the Thunderbird of the
// conversation's owner (with its HTML and attachments); when that cannot be (Thunderbird closed, an old extension,
// the message no longer there) it is rebuilt from the text kept here, without attachments, and the file says so.

func rawFromThunderbird(c *api.Ctx, tb int64, src *db.Row) *pending {
	key := fmt.Sprintf("%d:raw:%d", c.User.WorkspaceID, src.Int("id"))
	if cached := cachedPreview(key); cached != nil {
		p := &pending{done: make(chan struct{})}
		p.settle(cached, nil)
		return p
	}
	return startFetch(&fetchReq{user: tb, ws: c.User.WorkspaceID, preview: true, raw: true, key: key,
		fields: db.NewRow("message_id", src.Get("message_id"), "name", "message.eml", "type", "message/rfc822")},
		rawWait, "Thunderbird did not send the message")
}

// crlf: every line ending as CRLF (/\r?\n/ → \r\n on the bytes).
func crlf(buf []byte) []byte {
	out := make([]byte, 0, len(buf)+len(buf)/40)
	for i, c := range buf {
		if c == '\n' && (i == 0 || buf[i-1] != '\r') {
			out = append(out, '\r')
		}
		out = append(out, c)
	}
	return out
}

// mailDate: an instant as a mail's Date (toUTCString with +0000); now when it cannot be read.
func mailDate(iso string) string {
	t, ok := util.ParseISO(iso)
	if !ok {
		t = time.Now()
	}
	return t.UTC().Format("Mon, 02 Jan 2006 15:04:05 +0000")
}

var lineEndRe = regexp.MustCompile(`\r?\n`)

// rebuiltMessage: a message rebuilt from what Organizer keeps: headers and text.
func rebuiltMessage(c *api.Ctx, m *db.Row) []byte {
	var names []string
	list, _ := parseMsg(m.Clone()).Get("attachments").([]any)
	for _, a := range list {
		if r, ok := a.(*db.Row); ok && r.Truthy("name") {
			names = append(names, r.Str("name"))
		}
	}
	body := m.Str("body")
	if len(names) > 0 {
		body += "\n\n[" + c.Tr("Attachments not included: {list}", map[string]any{"list": strings.Join(names, ", ")}) + "]"
	}
	lines := []string{"From: " + mail.MimeWord(m.Str("from_addr")), "To: " + mail.MimeWord(m.Str("to_addr"))}
	if m.Truthy("cc") {
		lines = append(lines, "Cc: "+mail.MimeWord(m.Str("cc")))
	}
	lines = append(lines, "Subject: "+mail.MimeWord(m.Str("subject")), "Date: "+mailDate(m.Str("date")), "Message-ID: <"+m.Str("message_id")+">",
		"X-Organizer: "+c.Tr("rebuilt from the copy in Organizer, without attachments"), "MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8", "Content-Transfer-Encoding: base64", "",
		mail.B64Lines([]byte(lineEndRe.ReplaceAllString(body, "\r\n"))), "")
	return []byte(strings.Join(lines, "\r\n"))
}

var fileUnsafeRe = regexp.MustCompile(`[\\/:*?"<>|\r\n]+`)

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func threadEml(c *api.Ctx) any {
	w, user := c.WS, c.User
	t := seeThread(w, c.Params["id"], user)
	msgs := w.All("SELECT * FROM mail_messages WHERE thread_id = ? ORDER BY date, id", t.Get("id"))
	if len(msgs) == 0 {
		util.Fail(404, "The conversation has no messages yet")
	}
	tb := t.Int("owner_id")
	fromTb := events.MailExtOn(tb) && versionAtLeast(events.MailExtVersion(tb), rawExt)
	var raws []*pending
	if fromTb {
		for _, m := range msgs {
			raws = append(raws, rawFromThunderbird(c, tb, m))
		}
		events.NotifyMailExt(tb, "fetch")
	}
	type part struct {
		m       *db.Row
		buf     []byte
		rebuilt bool
	}
	parts := make([]part, len(msgs))
	rebuilt := 0
	for i, m := range msgs {
		var raw []byte
		if fromTb {
			p := raws[i]
			<-p.done // a failed one (not sent in time, not found) is rebuilt
			if p.err == nil && p.file != nil {
				raw = p.file.buf
			}
		}
		if len(raw) > 0 {
			parts[i] = part{m, crlf(raw), false}
		} else {
			parts[i] = part{m, rebuiltMessage(c, m), true}
			rebuilt++
		}
	}

	subject := orStr(orStr(t.Str("subject"), msgs[0].Str("subject")), c.Tr("(no subject)"))
	why := c.Tr("Thunderbird did not send them")
	if !events.MailExtOn(tb) {
		why = c.Tr("Thunderbird was not connected")
	} else if !fromTb {
		why = c.Tr("the Thunderbird extension is older than {version}", map[string]any{"version": rawExt})
	}
	summary := []string{c.Tr(`Conversation "{subject}": {n} messages, each attached as a mail of its own.`, map[string]any{"subject": subject, "n": len(msgs)})}
	if rebuilt > 0 {
		summary = append(summary, c.Tr("{n} of them rebuilt from the copy in Organizer, without attachments ({why}).", map[string]any{"n": rebuilt, "why": why}))
	}
	summary = append(summary, "")
	for i, p := range parts {
		line := pad2(i+1) + ". " + strings.Replace(util.Slice16(p.m.Str("date"), 0, 16), "T", " ", 1) + "  " + p.m.Str("from_addr") + "  " + p.m.Str("subject")
		if p.rebuilt {
			line += "  (" + c.Tr("rebuilt") + ")"
		}
		summary = append(summary, line)
	}

	boundary := mail.Boundary()
	var data bytes.Buffer
	data.WriteString(strings.Join([]string{
		"From: Organizer <organizer@organizer.invalid>",
		"Subject: " + mail.MimeWord(subject),
		"Date: " + mailDate(util.Now()),
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="` + boundary + `"`,
		"",
		"--" + boundary,
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: base64",
		"",
		mail.B64Lines([]byte(strings.ReplaceAll(strings.Join(summary, "\n"), "\n", "\r\n"))),
		"",
	}, "\r\n"))
	for i, p := range parts {
		name := mail.MimeWord(pad2(i+1) + " " + util.Slice16(fileUnsafeRe.ReplaceAllString(orStr(p.m.Str("subject"), "mail"), "_"), 0, 60) + ".eml")
		data.WriteString(strings.Join([]string{"--" + boundary, `Content-Type: message/rfc822; name="` + name + `"`,
			`Content-Disposition: attachment; filename="` + name + `"`, "Content-Transfer-Encoding: 8bit", "", ""}, "\r\n"))
		data.Write(p.buf)
		data.WriteString("\r\n")
	}
	data.WriteString("--" + boundary + "--\r\n")
	file := util.Slice16(fileUnsafeRe.ReplaceAllString(subject, "_"), 0, 60) + ".eml"
	h := c.W.Header()
	h.Set("Content-Type", "message/rfc822")
	h.Set("Content-Length", strconv.Itoa(data.Len()))
	h.Set("Content-Disposition", documents.Disposition(file, false))
	h.Set("X-Organizer-Rebuilt", strconv.Itoa(rebuilt))
	h.Set("Cache-Control", "no-store")
	c.W.WriteHeader(200)
	c.W.Write(data.Bytes())
	return nil
}

func init() {
	// The file of a received attachment, to view it: from memory or requested from Thunderbird (waiting for it).
	api.Route("GET", "/api/mail/messages/:id/attachments/:n", func(c *api.Ctx) any {
		src, att, key, tb := receivedAttachment(c, c.Params["id"], c.Params["n"])
		f := cachedPreview(key)
		if f == nil {
			fmu.Lock()
			p := waiting[key]
			fmu.Unlock()
			if p == nil {
				if !events.MailExtOn(tb) {
					tbOffline(c.User, tb)
				}
				if !versionAtLeast(events.MailExtVersion(tb), previewExt) {
					util.Fail(409, "The preview needs Thunderbird extension {version}: update it from Settings → Mail", map[string]any{"version": previewExt})
				}
				p = startFetch(&fetchReq{user: tb, ws: c.User.WorkspaceID, preview: true, key: key, fields: attFields(src, att)},
					previewWait, "Thunderbird did not send the file: try again")
				events.NotifyMailExt(tb, "fetch")
			}
			f = await(p)
		}
		name := orStr(att.Str("name"), "allegato")
		h := c.W.Header()
		h.Set("Content-Type", f.typ)
		h.Set("Content-Length", strconv.Itoa(len(f.buf)))
		h.Set("Content-Disposition", documents.Disposition(name, false))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		h.Set("Cache-Control", "no-store")
		c.W.WriteHeader(200)
		c.W.Write(f.buf)
		return nil
	}, api.Area("mail"), api.Quiet)

	// "→ inventory": if the file is already here (preview just seen) it becomes a document at once, otherwise
	// Thunderbird uploads it.
	api.Route("POST", "/api/mail/attachments/save", func(c *api.Ctx) any {
		w, user := c.WS, c.User
		b := c.Body()
		it := w.Get("SELECT id, code FROM items WHERE id = ? AND deleted_at IS NULL", util.JSNumber(b.Get("item_id")))
		if it == nil {
			util.Fail(404, "Item not found")
		}
		src, att, key, tb := receivedAttachment(c, b.Get("id"), b.Get("n"))
		if cached := cachedPreview(key); cached != nil {
			req, _ := http.NewRequest("POST", "/", bytes.NewReader(cached.buf))
			req.Header.Set("Content-Length", strconv.Itoa(len(cached.buf)))
			req.Header.Set("Content-Type", cached.typ)
			u := documents.SaveUpload(req)
			w.Exec(`INSERT INTO documents (item_id, kind, label, version, filename, mime, size, sha256, stored, created_by, created_at)
      VALUES (?, ?, '', '', ?, ?, ?, ?, ?, ?, ?)`, it.Get("id"), documents.DocKind(w, b.Get("kind")), orStr(util.Str(att.Get("name"), 255), "file"),
				u.Mime, u.Size, u.Sha256, u.Stored, user.ID, util.Now())
			events.Bump(user.ID, user.WorkspaceID)
			return db.NewRow("code", it.Get("code"), "saved", true)
		}
		if !events.MailExtOn(tb) {
			tbOffline(user, tb)
		}
		newFetch(&fetchReq{user: tb, ws: user.WorkspaceID, key: key,
			fields: attFields(src, att, "item_id", it.Get("id"), "kind", documents.DocKind(w, b.Get("kind")))})
		events.NotifyMailExt(tb, "fetch")
		return db.NewRow("code", it.Get("code"))
	}, api.Area("documenti"), api.Quiet)

	// Requests for the extension. Preview ones only to the versions that know them (they send their version).
	api.Route("GET", "/api/mail/fetches", func(c *api.Ctx) any {
		previewOk := versionAtLeast(c.Header("X-Organizer-Ext"), previewExt)
		fmu.Lock()
		defer fmu.Unlock()
		var ids []int64
		for id, f := range fetches {
			if time.Since(f.created) > time.Hour {
				delete(fetches, id)
				continue
			}
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		out := []*db.Row{}
		for _, id := range ids {
			f := fetches[id]
			if f.user != c.User.ID || f.claimed || (f.preview && !previewOk) {
				continue
			}
			r := db.NewRow("id", f.id, "ws", f.ws, "preview", f.preview, "raw", f.raw)
			for _, k := range f.fields.Keys() {
				r.Set(k, f.fields.Get(k))
			}
			out = append(out, r)
		}
		return out
	}, api.NoWS)

	api.Route("POST", "/api/mail/fetches/:id/claim", func(c *api.Ctx) any {
		fmu.Lock()
		defer fmu.Unlock()
		f := fetches[int64(util.Num(c.Params["id"]))]
		if f == nil || f.user != c.User.ID || float64(f.id) != util.Num(c.Params["id"]) {
			util.Fail(404, "Request not found")
		}
		if f.claimed {
			util.Fail(409, "Already taken")
		}
		f.claimed = true
		return nil
	}, api.NoWS, api.Quiet)

	// A preview's file, from the extension.
	api.Route("POST", "/api/mail/fetches/:id/file", func(c *api.Ctx) any {
		fmu.Lock()
		f := fetches[int64(util.Num(c.Params["id"]))]
		if f == nil || f.wait == nil || !f.preview || f.user != c.User.ID || float64(f.id) != util.Num(c.Params["id"]) {
			fmu.Unlock()
			util.Fail(404, "Request not found")
		}
		delete(fetches, f.id)
		fmu.Unlock()
		defer func() {
			if e := recover(); e != nil {
				if he, ok := e.(*util.HttpError); ok && he.Status == 413 {
					f.wait.settle(nil, &util.HttpError{Status: 413, Message: "File too large for the preview (max {mb} MB): send it to the inventory or open it in Thunderbird",
						Vars: map[string]any{"mb": previewMax >> 20}})
				} else {
					f.wait.settle(nil, e)
				}
				panic(e)
			}
		}()
		buf := api.ReadBody(c.R, previewMax)
		typ := util.Str(c.Header("Content-Type"), 100)
		if typ == "" {
			typ = orStr(f.fields.Str("type"), "application/octet-stream")
		}
		file := &previewFile{buf: buf, typ: typ, at: time.Now()}
		cachePreview(f.key, file)
		f.wait.settle(file, nil)
		return nil
	}, api.NoWS, api.Quiet)

	api.Route("GET", "/api/mail/threads/:id/eml", threadEml, api.Area("mail"), api.Quiet)

	// Done (or failed: error says why, and the preview that was waiting shows it).
	api.Route("POST", "/api/mail/fetches/:id/done", func(c *api.Ctx) any {
		fmu.Lock()
		f := fetches[int64(util.Num(c.Params["id"]))]
		if f == nil || f.user != c.User.ID || float64(f.id) != util.Num(c.Params["id"]) {
			fmu.Unlock()
			return nil
		}
		delete(fetches, f.id)
		fmu.Unlock()
		var b util.Obj
		func() {
			defer func() {
				if recover() != nil {
					b = util.Obj{}
				}
			}()
			b = c.Body()
		}()
		if f.wait != nil {
			if b.Truthy("error") {
				f.wait.settle(nil, &util.HttpError{Status: 409, Message: "Thunderbird: {error}", Vars: map[string]any{"error": b.Str("error", 300)}})
			} else {
				f.wait.settle(nil, &util.HttpError{Status: 409, Message: "Thunderbird did not send the file"})
			}
		}
		return nil
	}, api.NoWS, api.Quiet)
}
