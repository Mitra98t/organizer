package webpage

// The routes over HTTP, with the documents written straight into the workspace's database (the documents' own routes
// are another package's).

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/apitest"
	"organizer/internal/config"
	"organizer/internal/util"

	_ "organizer/internal/core"
)

func body(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func TestRoutes(t *testing.T) {
	version := "v1"
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<!doctype html><html><head><title>Board X</title><link rel="stylesheet" href="/s.css"><script>alert(1)</script></head>
<body onload="steal()"><h1 style="height:50vh">Board X</h1><p>The board has two connectors and a reset button.</p><p>` + version + `</p></body></html>`))
		case "/s.css":
			w.Header().Set("Content-Type", "text/css")
			w.Write([]byte(".hero{min-height:100vh;background:url(img/bg.png)}.bar{position: fixed;top:0}"))
		case "/moved":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/file.zip":
			w.Header().Set("Content-Type", "application/zip")
			w.Write([]byte("PK"))
		case "/sheet.pdf":
			w.Write([]byte("%PDF-1.4 the datasheet"))
		case "/login":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html>please sign in</html>"))
		case "/blocked":
			w.WriteHeader(403)
		case "/app":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<html><head><title>Rotary encoder</title><meta property="og:title" content="Encoder EC11"></head><body><noscript>Please enable JavaScript</noscript><div id="app"></div></body></html>`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer site.Close()

	s := apitest.Start(t) // reads the environment again: REMOTE_ALLOW_LAN after it
	lan(t, true)
	fede := s.Setup("fede", "test-password")
	ws := accounts.Scope(accounts.WorkspaceByID(1))
	now := util.Now()
	item := ws.Exec("INSERT INTO items (code, name, created_at, updated_at) VALUES ('WEB-1', 'board', ?, ?)", now, now).LastInsertID
	link := func(u string) int64 {
		return ws.Exec("INSERT INTO documents (item_id, url, created_at) VALUES (?, ?, ?)", item, u, now).LastInsertID
	}
	file := func(name, mime, content string) int64 {
		stored := strings.Repeat("ab", 16)[:30] + name[:2]
		os.MkdirAll(config.UploadDir, 0o755)
		os.WriteFile(filepath.Join(config.UploadDir, stored), []byte(content), 0o644)
		return ws.Exec("INSERT INTO documents (item_id, filename, mime, stored, size, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			item, name, mime, stored, len(content), now).LastInsertID
	}
	get := func(p string) (*http.Response, string) {
		res := fede.Do("GET", p, nil)
		return res, body(t, res)
	}
	errOf := func(p string) (int, string) {
		st, v := fede.Obj("GET", p, nil)
		return st, util.JSString(v["error"])
	}

	// A link document: the saved copy, after the redirect, cleaned.
	id := link(site.URL + "/moved")
	res, html := get("/api/docs/" + util.JSString(float64(id)) + "/page")
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Security-Policy"), "sandbox allow-same-origin; default-src 'none'") ||
		res.Header.Get("Referrer-Policy") != "no-referrer" || res.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("%d %v %s", res.StatusCode, res.Header, html)
	}
	for _, want := range []string{`<base href="` + site.URL + `/page">`, `<p>v1</p>`, `data-saved="`,
		`.hero{min-height:900px;background:url("` + site.URL + `/img/bg.png")}.bar{position:absolute;top:0}`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %s in %s", want, html)
		}
	}
	if strings.Contains(html, "<script") || strings.Contains(html, "onload") {
		t.Error("scripts left")
	}
	// The site changes: the copy stays until "Update".
	version = "v2"
	if _, html = get("/api/docs/" + util.JSString(float64(id)) + "/page"); !strings.Contains(html, "<p>v1</p>") {
		t.Error("the saved copy changed")
	}
	st, v := fede.Obj("POST", "/api/docs/"+util.JSString(float64(id))+"/page", nil)
	if st != 200 || !regexp.MustCompile(`^\d{4}-`).MatchString(util.JSString(v["saved_at"])) || len(v) != 1 {
		t.Errorf("update: %d %v", st, v)
	}
	if _, html = get("/api/docs/" + util.JSString(float64(id)) + "/page"); !strings.Contains(html, "<p>v2</p>") {
		t.Error("not updated")
	}

	// The little browser.
	version = "v3"
	res, html = get("/api/web?url=" + url.QueryEscape(site.URL+"/page"))
	if res.StatusCode != 200 || !strings.Contains(html, "<p>v3</p>") || res.Header.Get("Cache-Control") != "private, max-age=600" {
		t.Errorf("web: %d %s", res.StatusCode, html)
	}
	if st, msg := errOf("/api/web?url=ftp%3A%2F%2Fx"); st != 400 || msg != "The link must start with http:// or https://" {
		t.Errorf("ftp: %d %s", st, msg)
	}
	// A page drawn by scripts: the card, in the request's language.
	res = fede.Do("GET", "/api/web?url="+url.QueryEscape(site.URL+"/app"), nil, map[string]string{"X-Lang": "it"})
	if html = body(t, res); !strings.Contains(html, "<h1>Encoder EC11</h1>") || strings.Contains(html, "This site draws") {
		t.Errorf("card: %s", html)
	}

	// Not a page; a site that refuses.
	if st, msg := errOf("/api/docs/" + util.JSString(float64(link(site.URL+"/file.zip"))) + "/page"); st != 415 || msg != "The link does not lead to a web page (application/zip)" {
		t.Errorf("zip: %d %s", st, msg)
	}
	if st, msg := errOf("/api/docs/" + util.JSString(float64(link(site.URL+"/blocked"))) + "/page"); st != 424 || !strings.Contains(msg, "(403)") {
		t.Errorf("blocked: %d %s", st, msg)
	}
	if st, _ := errOf("/api/docs/9999/page"); st != 404 {
		t.Errorf("missing: %d", st)
	}

	// Remote PDFs.
	res, html = get("/api/docs/" + util.JSString(float64(link(site.URL+"/sheet.pdf"))) + "/remote")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/pdf" || html != "%PDF-1.4 the datasheet" {
		t.Errorf("pdf: %d %s", res.StatusCode, html)
	}
	if st, msg := errOf("/api/docs/" + util.JSString(float64(link(site.URL+"/login"))) + "/remote"); st != 415 || msg != "The link does not return a PDF (the site may show a page or an anti-bot protection)" {
		t.Errorf("not a pdf: %d %s", st, msg)
	}
	manual := file("manual.html", "text/html", `<html><head><title>Manual</title><script>steal()</script></head><body onload="x()"><h1>Wiring</h1><a href="javascript:alert(1)">bad</a></body></html>`)
	if st, msg := errOf("/api/docs/" + util.JSString(float64(manual)) + "/remote"); st != 404 || msg != "Document not found" {
		t.Errorf("file remote: %d %s", st, msg)
	}

	// An uploaded .html: cleaned; with its scripts through a token, without the session.
	res, html = get("/api/docs/" + util.JSString(float64(manual)) + "/page")
	if res.StatusCode != 200 || !strings.Contains(html, "<h1>Wiring</h1>") || strings.Contains(html, "<script") || strings.Contains(html, "javascript:") {
		t.Errorf("uploaded page: %d %s", res.StatusCode, html)
	}
	st, v = fede.Obj("POST", "/api/docs/"+util.JSString(float64(manual))+"/run", nil)
	src := util.JSString(v["src"])
	if st != 200 || !regexp.MustCompile(`^api/run/\d+x\d+x\d+x[\w-]+$`).MatchString(src) {
		t.Fatalf("run: %d %v", st, v)
	}
	res, err := http.Get(s.URL + "/" + src)
	if err != nil {
		t.Fatal(err)
	}
	html = body(t, res)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Security-Policy"), "sandbox allow-scripts allow-forms;") ||
		!strings.Contains(html, "steal()") || strings.Index(html, "organizer: 'height'") > strings.Index(html, "steal()") {
		t.Errorf("run page: %d %s", res.StatusCode, html)
	}
	if res, _ := http.Get(s.URL + "/api/run/1x1x1x" + strings.Repeat("a", 43)); res.StatusCode != 404 {
		t.Errorf("bad token: %d", res.StatusCode)
	}
	txt := file("notes.txt", "text/plain", "just text")
	if st, _ := errOf("/api/docs/" + util.JSString(float64(txt)) + "/page"); st != 404 {
		t.Errorf("txt page: %d", st)
	}
	if st, _ := fede.Obj("POST", "/api/docs/"+util.JSString(float64(txt))+"/run", nil); st != 404 {
		t.Errorf("txt run: %d", st)
	}
}
