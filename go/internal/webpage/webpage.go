package webpage

// The routes of webpage.js: the little browser (/api/web), the saved copies of link documents (doc_pages: notes stay
// where they were put even if the site changes, and the page is still there if the site removes it; "Update"
// downloads it again), uploaded .html files shown cleaned, or run with their scripts in an origin of their own.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/util"
)

// Page is a downloaded page with its style sheets.
type Page struct {
	URL    string
	HTML   string
	Sheets map[string]string
}

var (
	htmlOrXMLRe = regexp.MustCompile(`(?i)html|xml`)
	httpLinkRe  = regexp.MustCompile(`(?i)^https?:\/\/`)
)

// LoadPage downloads the page and its style sheets (in parallel; those that do not answer stay links).
func LoadPage(raw string) Page {
	page := FetchPublic(raw, FetchOpts{Accept: "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5", MaxBytes: pageMax,
		Timeout: 15 * time.Second, TooLarge: "Page too large (max {mb} MB)"})
	if page.Type != "" && !htmlOrXMLRe.MatchString(page.Type) {
		util.Fail(415, "The link does not lead to a web page ({type})", map[string]any{"type": strings.SplitN(page.Type, ";", 2)[0]})
	}
	html := DecodeHtml(page.Buf, page.Type)
	var hrefs []string
	seen := map[string]bool{}
	for _, t := range linkTagRe.FindAllString(html, -1) {
		rel := attrS(t, "rel")
		if !stylesheetIRe.MatchString(rel) || alternateIRe.MatchString(rel) {
			continue
		}
		href := attrS(t, "href")
		if href == "" {
			continue
		}
		if u := Abs(decodeEnt(href), page.URL); u != "" && !seen[u] {
			seen[u] = true
			hrefs = append(hrefs, u)
		}
	}
	if len(hrefs) > cssFiles {
		hrefs = hrefs[:cssFiles]
	}
	sheets := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, u := range hrefs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { recover() }() // stays a link
			r := FetchPublic(u, FetchOpts{Accept: "text/css,*/*;q=0.1", MaxBytes: cssMax, Timeout: 10 * time.Second})
			css := DecodeHtml(r.Buf, r.Type)
			mu.Lock()
			sheets[u] = css
			mu.Unlock()
		}()
	}
	wg.Wait()
	return Page{URL: page.URL, HTML: html, Sheets: sheets}
}

// headers of the cleaned pages: no scripts, no forms, no frames; the page's images, styles and fonts come from its
// site. Same origin (so the app can measure it and place the notes), but without scripts: also opened on its own it
// cannot do anything.
var pageHeaders = map[string]string{
	"Content-Type":            "text/html; charset=utf-8",
	"X-Content-Type-Options":  "nosniff",
	"Referrer-Policy":         "no-referrer",
	"Content-Security-Policy": "sandbox allow-same-origin; default-src 'none'; img-src * data: blob:; style-src * 'unsafe-inline'; font-src * data:; media-src *; form-action 'none'; frame-ancestors 'self'; base-uri http: https:",
}

func send(c *api.Ctx, html, cache string) {
	h := c.W.Header()
	for k, v := range pageHeaders {
		h.Set(k, v)
	}
	h.Set("Content-Length", strconv.Itoa(len(html)))
	h.Set("Cache-Control", cache)
	c.W.WriteHeader(200)
	c.W.Write([]byte(html))
}

// live is the little browser's cache: the page as it is now, kept 10 minutes (the app redraws often), the 40 most
// recent addresses.
var live = struct {
	sync.Mutex
	order []string
	pages map[string]livePage
}{pages: map[string]livePage{}}

type livePage struct {
	html string
	at   time.Time
}

const liveFor = 10 * time.Minute

func liveGet(url string) (string, bool) {
	live.Lock()
	defer live.Unlock()
	p, ok := live.pages[url]
	if !ok || time.Since(p.at) > liveFor {
		return "", false
	}
	return p.html, true
}

func livePut(url, html string) {
	live.Lock()
	defer live.Unlock()
	for i, u := range live.order {
		if u == url {
			live.order = append(live.order[:i], live.order[i+1:]...)
			break
		}
	}
	live.order = append(live.order, url)
	live.pages[url] = livePage{html, time.Now()}
	for len(live.order) > 40 {
		delete(live.pages, live.order[0])
		live.order = live.order[1:]
	}
}

func linkDoc(c *api.Ctx, id string) *db.Row {
	d := c.WS.Get("SELECT id, url FROM documents WHERE id = ? AND deleted_at IS NULL AND url IS NOT NULL", util.Num(id))
	if d == nil {
		util.Fail(404, "Document not found")
	}
	return d
}

func savePage(c *api.Ctx, d *db.Row) (html, savedAt string) {
	p := LoadPage(d.Str("url"))
	at := util.Now()
	html = CleanPage(p.HTML, p.URL, p.Sheets, at)
	c.WS.Exec(`INSERT INTO doc_pages (doc_id, url, html, saved_at) VALUES (?, ?, ?, ?)
    ON CONFLICT (doc_id) DO UPDATE SET url = excluded.url, html = excluded.html, saved_at = excluded.saved_at`, d.Get("id"), p.URL, html, at)
	return html, at
}

var (
	htmlMimeRe = regexp.MustCompile(`(?i)^text\/html\b`)
	htmlNameRe = regexp.MustCompile(`(?i)\.html?$`)
)

// isHTMLFile: an uploaded web page (.html, .htm): shown like a link's copy, cleaned the same way (no scripts, no
// frames, no redirects) and with the same protections. Its relative links (images, styles next to it) have nothing
// to point to.
func isHTMLFile(d *db.Row) bool {
	return d.Truthy("stored") && (htmlMimeRe.MatchString(d.Str("mime")) || htmlNameRe.MatchString(d.Str("filename")))
}

// readUploaded is the uploaded page's text, within the size of a page.
func readUploaded(stored string) string {
	file := filepath.Join(config.UploadDir, stored)
	st, err := os.Stat(file)
	if err != nil {
		util.Fail(404, "File missing on the server")
	}
	if st.Size() > pageMax {
		util.Fail(413, "Page too large (max {mb} MB)", map[string]any{"mb": pageMax / 1048576})
	}
	buf, err := os.ReadFile(file)
	if err != nil {
		panic(err)
	}
	return DecodeHtml(buf, "")
}

// ---------- uploaded .html with its scripts ----------
// An uploaded .html can run its own scripts (tabs, charts, calculators), isolated: the page is served with "sandbox
// allow-scripts" and without allow-same-origin, so it has an origin of its own (opaque): it cannot read the app, its
// storage nor its cookies, and a request of its to /api is a cross-origin one, without the session and refused. It is
// reached through a short-lived read-only token (no session on that address), and talks to the app only through
// messages: a small bridge put at its top says its height and the links clicked (docview.js).
// The app chooses per document "Run scripts" or "Content only" (the cleaned copy above).

// runKey is per process: the tokens die with a restart, they last minutes anyway.
var runKey = func() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}()

const runFor = 5 * time.Minute

func runSig(s string) string {
	m := hmac.New(sha256.New, runKey)
	m.Write([]byte(s))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// RunToken is the token of a document's page with its scripts: <ws>x<doc>x<expiry ms>x<signature>. now in ms (0 =
// now).
func RunToken(wsID, docID, now int64) string {
	if now == 0 {
		now = util.NowMs()
	}
	s := fmt.Sprintf("%dx%dx%d", wsID, docID, now+runFor.Milliseconds())
	return s + "x" + runSig(s)
}

var runTokenRe = regexp.MustCompile(`^(\d+)x(\d+)x(\d+)x([\w-]+)$`)

// ReadRunToken checks a token: the workspace and the document, ok false when it is not valid or expired.
func ReadRunToken(t string) (ws, doc float64, ok bool) {
	m := runTokenRe.FindStringSubmatch(t)
	if m == nil {
		return 0, 0, false
	}
	s := m[1] + "x" + m[2] + "x" + m[3]
	if !hmac.Equal([]byte(runSig(s)), []byte(m[4])) || util.Num(m[3]) < float64(util.NowMs()) {
		return 0, 0, false
	}
	return util.Num(m[1]), util.Num(m[2]), true
}

// bridge: the page's height at every change, and its links (opened by the app in a new tab).
const bridge = `<script>(function () {
  var last = 0;
  function size() {
    var d = document.documentElement, b = document.body;
    var h = Math.max(d.scrollHeight, b ? b.scrollHeight : 0);
    if (h !== last) { last = h; parent.postMessage({ organizer: 'height', h: h }, '*'); }
  }
  addEventListener('load', size);
  addEventListener('DOMContentLoaded', function () {
    size();
    if (window.ResizeObserver) new ResizeObserver(size).observe(document.documentElement);
  });
  setInterval(size, 1000);
  document.addEventListener('click', function (e) {
    var a = e.target && e.target.closest && e.target.closest('a[href]');
    if (!a) return;
    var href = a.getAttribute('href') || '';
    if (href.charAt(0) === '#') return;
    e.preventDefault();
    if (/^https?:/i.test(a.href)) parent.postMessage({ organizer: 'open', url: a.href }, '*');
  }, true);
})();</script>`

var runHeaders = map[string]string{
	"Content-Type":           "text/html; charset=utf-8",
	"X-Content-Type-Options": "nosniff",
	"Referrer-Policy":        "no-referrer",
	// Scripts yes, same origin no; forms may run their handlers but not be sent anywhere; no popups, no navigating
	// the app.
	"Content-Security-Policy": "sandbox allow-scripts allow-forms; default-src 'none'; script-src * 'unsafe-inline' 'unsafe-eval' data: blob:; " +
		"style-src * 'unsafe-inline' data:; img-src * data: blob:; font-src * data:; media-src * data: blob:; connect-src *; worker-src blob:; " +
		"form-action 'none'; frame-ancestors 'self'; base-uri 'none'",
	"Cache-Control": "private, no-store",
}

func init() {
	// The little browser: the page as it is now.
	api.Route("GET", "/api/web", func(c *api.Ctx) any {
		url := util.Str(c.Query["url"], 2000)
		if !httpLinkRe.MatchString(url) {
			util.Fail(400, "The link must start with http:// or https://")
		}
		html, ok := liveGet(url)
		if !ok {
			p := LoadPage(url)
			html = CleanPage(p.HTML, p.URL, p.Sheets, "")
			livePut(url, html)
		}
		send(c, showable(html, func(s string) string { return c.Tr(s) }), "private, max-age=600")
		return nil
	}, api.Area("magazzino"))

	// Link document: its saved copy (made the first time it is opened). An uploaded .html: the file, cleaned.
	api.Route("GET", "/api/docs/:id/page", func(c *api.Ctx) any {
		doc := c.WS.Get("SELECT id, url, stored, mime, filename FROM documents WHERE id = ? AND deleted_at IS NULL", util.Num(c.Params["id"]))
		if doc == nil {
			util.Fail(404, "Document not found")
		}
		if !doc.Truthy("url") {
			if !isHTMLFile(doc) {
				util.Fail(404, "Document not found")
			}
			send(c, CleanPage(readUploaded(doc.Str("stored")), "about:blank", nil, ""), "private, max-age=300")
			return nil
		}
		d := linkDoc(c, c.Params["id"])
		var html string
		if saved := c.WS.Get("SELECT html FROM doc_pages WHERE doc_id = ?", d.Get("id")); saved != nil {
			html = saved.Str("html")
		} else {
			html, _ = savePage(c, d)
		}
		send(c, showable(html, func(s string) string { return c.Tr(s) }), "no-cache")
		return nil
	}, api.Area("documenti"))

	// Update: downloads the page again (the notes stay at the same point of the page).
	api.Route("POST", "/api/docs/:id/page", func(c *api.Ctx) any {
		_, at := savePage(c, linkDoc(c, c.Params["id"]))
		return map[string]any{"saved_at": at}
	}, api.Area("documenti"))

	// A token for the page with its scripts (from the app, with the session).
	api.Route("POST", "/api/docs/:id/run", func(c *api.Ctx) any {
		doc := c.WS.Get("SELECT id, stored, mime, filename FROM documents WHERE id = ? AND deleted_at IS NULL", util.Num(c.Params["id"]))
		if doc == nil || !isHTMLFile(doc) {
			util.Fail(404, "Document not found")
		}
		return map[string]any{"src": "api/run/" + RunToken(c.WS.ID, doc.Int("id"), 0)}
	}, api.Area("documenti"))

	// The page as it is, with the bridge at its top. No session here: the token says the workspace and the document.
	api.Route("GET", "/api/run/:token", func(c *api.Ctx) any {
		wsID, docID, ok := ReadRunToken(c.Params["token"])
		if !ok {
			util.Fail(404, "Link expired: open the document again")
		}
		ws := accounts.WorkspaceByID(wsID)
		if ws == nil {
			util.Fail(404, "Document not found")
		}
		scope := accounts.Scope(ws)
		doc := scope.Get("SELECT id, stored, mime, filename FROM documents WHERE id = ? AND deleted_at IS NULL", docID)
		if doc == nil || !isHTMLFile(doc) {
			util.Fail(404, "Document not found")
		}
		html := readUploaded(doc.Str("stored"))
		// The bridge first, so it runs before the page's own scripts.
		var page string
		if headTagRe.MatchString(html) {
			page = replaceFn(headTagRe, html, false, func(g groups) string { return g.str(0) + `<meta charset="utf-8">` + bridge })
		} else {
			page = `<!DOCTYPE html><meta charset="utf-8">` + bridge + html
		}
		h := c.W.Header()
		for k, v := range runHeaders {
			h.Set(k, v)
		}
		h.Set("Content-Length", strconv.Itoa(len(page)))
		c.W.WriteHeader(200)
		c.W.Write([]byte(page))
		return nil
	}, api.AuthNone)
}
