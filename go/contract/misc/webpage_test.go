package misc

// Web pages: link documents with their saved copy, against a small local site (the server runs with
// REMOTE_ALLOW_LAN=1, otherwise it would refuse 127.0.0.1), and uploaded .html pages. (test/webpage.test.js: its first
// tests called server/webpage.js and server/remote.js directly; their Go counterparts are in go/internal/webpage:
// clean_contract_test.go (cleaning, cards), remote_test.go TestCheckURL (local network, only http) and TestRunToken.)

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	. "organizer/contract"
)

func TestWebpage(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	version := "v1"
	page := func() string {
		mu.Lock()
		defer mu.Unlock()
		return `<!doctype html><html><head><title>Board X</title>
<link rel="stylesheet" href="/s.css"><script>alert(1)</script><script src="/app.js"></script>
<meta http-equiv="refresh" content="0;url=/elsewhere"><base href="https://evil.example/"></head>
<body onload="steal()"><h1 style="height:50vh">Board X</h1><a href="javascript:alert(1)">bad</a> <a href="/next">next</a>
<img data-src="/i.png" src="data:image/gif;base64,R0lGOD" loading="lazy"><iframe src="/x"></iframe><object data="/y"></object>
<p>` + version + `</p></body></html>`
	}
	setVersion := func(v string) { mu.Lock(); version = v; mu.Unlock() }
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(page()))
		case "/s.css":
			w.Header().Set("Content-Type", "text/css")
			w.Write([]byte(".hero{min-height:100vh;background:url(img/bg.png)}.bar{position: fixed;top:0}"))
		case "/moved":
			w.Header().Set("Location", "/page")
			w.WriteHeader(302)
		case "/file.zip":
			w.Header().Set("Content-Type", "application/zip")
			w.Write([]byte("PK"))
		case "/blocked":
			w.WriteHeader(403)
			w.Write([]byte("no robots"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer site.Close()
	srv := Start(t, Opts{Env: map[string]string{"REMOTE_ALLOW_LAN": "1"}})

	// up uploads a file to an item's documents (kind "altro"): the answer.
	up := func(t *testing.T, item float64, name, ctype, body string) Res {
		t.Helper()
		q := url.Values{"name": {name}, "kind": {"altro"}}
		return srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs?%s", item, q.Encode()), nil, Raw(body, ctype))
	}
	// plain is a GET with nothing of the session (as the frame of the page's own origin asks).
	plain := func(t *testing.T, p string) (*http.Response, string) {
		t.Helper()
		res, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}

	t.Run("an uploaded .html is shown like a page: cleaned, with the same protections; other files are not pages", func(t *testing.T) {
		item := srv.JSON(t, "POST", "/items", map[string]any{"code": "WEB-9", "name": "manual"}).Num("id")
		pg := up(t, item, "manual.html", "text/html", `<html><head><title>Manual</title><script>steal()</script></head><body onload="x()"><h1>Wiring</h1><img src="diagram.png"><a href="javascript:alert(1)">bad</a></body></html>`)
		r := srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/page", pg.Num("id")), nil)
		Equal(t, r.Status, 200)
		Match(t, r.Header.Get("Content-Security-Policy"), `^sandbox allow-same-origin; default-src 'none'`)
		html := r.Text()
		True(t, strings.Contains(html, "<h1>Wiring</h1>"), "the page's content")
		True(t, !strings.Contains(html, "<script") && !strings.Contains(html, "onload") && !strings.Contains(html, "javascript:"), "cleaned")
		txt := up(t, item, "notes.txt", "text/plain", "just text")
		Equal(t, srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/page", txt.Num("id")), nil).Status, 404, "not a page")
	})

	t.Run("an uploaded .html with its scripts: own origin, no session, short-lived token, the bridge on top", func(t *testing.T) {
		item := srv.JSON(t, "POST", "/items", map[string]any{"code": "WEB-10", "name": "calculator"}).Num("id")
		calc := up(t, item, "calc.html", "text/html", `<html><head><title>Calc</title></head><body><button onclick="this.textContent=6*7">=</button><script>document.title="ready"</script></body></html>`)
		src := srv.JSON(t, "POST", fmt.Sprintf("/docs/%v/run", calc.Num("id")), nil).Str("src")
		Match(t, src, `^api/run/\d+x\d+x\d+x[\w-]+$`)
		// Without the session (as the frame of its own origin asks), and without giving one.
		r, html := plain(t, "/"+src)
		Equal(t, r.StatusCode, 200)
		csp := r.Header.Get("Content-Security-Policy")
		Match(t, csp, `^sandbox allow-scripts allow-forms;`)
		True(t, !regexp.MustCompile(`allow-same-origin|allow-top-navigation|allow-popups`).MatchString(csp), "no other sandbox allowances: ", csp)
		Match(t, csp, `form-action 'none'`)
		True(t, len(r.Header.Values("Set-Cookie")) == 0, "no cookie set")
		True(t, strings.Contains(html, `onclick="this.textContent=6*7"`) && strings.Contains(html, `document.title="ready"`), "its scripts stay")
		True(t, strings.Index(html, "organizer: 'height'") < strings.Index(html, `document.title="ready"`), "the bridge first")
		// A changed token, another document's, an expired one: refused.
		parts := strings.Split(strings.TrimPrefix(src, "api/run/"), "x")
		if len(parts) == 4 {
			ws, doc, exp, sig := parts[0], parts[1], parts[2], parts[3]
			e, _ := strconv.ParseInt(exp, 10, 64)
			d, _ := strconv.ParseInt(doc, 10, 64)
			res, _ := plain(t, fmt.Sprintf("/api/run/%sx%sx%dx%s", ws, doc, e+600000, sig))
			Equal(t, res.StatusCode, 404)
			res, _ = plain(t, fmt.Sprintf("/api/run/%sx%dx%sx%s", ws, d+1, exp, sig))
			Equal(t, res.StatusCode, 404)
		}
		// (readRunToken/runToken, expired after 5 minutes: go/internal/webpage TestRunToken.)
		// Only uploaded .html: not other files.
		txt := up(t, item, "readme.txt", "text/plain", "text")
		Equal(t, srv.JSON(t, "POST", fmt.Sprintf("/docs/%v/run", txt.Num("id")), nil).Status, 404)
	})

	t.Run("link documents: saved copy, update, copy to another item, little browser, errors", func(t *testing.T) {
		item := srv.JSON(t, "POST", "/items", map[string]any{"code": "WEB-1", "name": "board"}).Num("id")
		other := srv.JSON(t, "POST", "/items", map[string]any{"code": "WEB-2", "name": "other"}).Num("id")
		id := srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs", item), map[string]any{"url": site.URL + "/moved", "label": "Board page"}).Num("id")
		pageOf := func(id float64) Res { return srv.JSON(t, "GET", fmt.Sprintf("/docs/%v/page", id), nil) }

		r := pageOf(id)
		Equal(t, r.Status, 200)
		Match(t, r.Header.Get("Content-Security-Policy"), `^sandbox allow-same-origin; default-src 'none'`)
		Equal(t, r.Header.Get("Referrer-Policy"), "no-referrer")
		html := r.Text()
		Match(t, html, `<base href="`+regexp.QuoteMeta(site.URL)+`/page">`) // the address after the redirect
		Match(t, html, `\.hero\{min-height:900px;background:url\("http://127\.0\.0\.1:\d+/img/bg\.png"\)\}\.bar\{position:absolute;top:0\}`)
		Match(t, html, `data-saved="\d{4}-`)
		True(t, strings.Contains(html, "<p>v1</p>") && !strings.Contains(html, "<script"), "the saved copy, cleaned")

		// The site changes: the saved copy stays until "Update".
		setVersion("v2")
		True(t, strings.Contains(pageOf(id).Text(), "<p>v1</p>"), "the saved copy stays")
		Match(t, srv.JSON(t, "POST", fmt.Sprintf("/docs/%v/page", id), nil).Str("saved_at"), `^\d{4}-`)
		True(t, strings.Contains(pageOf(id).Text(), "<p>v2</p>"), "updated")

		// The copy in another item takes the saved page along.
		setVersion("v3")
		cp := srv.JSON(t, "POST", fmt.Sprintf("/docs/%v/copy", id), map[string]any{"item_id": other}).Num("id")
		True(t, strings.Contains(pageOf(cp).Text(), "<p>v2</p>"), "the copy has the saved page")

		// The little browser: the page as it is now.
		r = srv.JSON(t, "GET", "/web?url="+url.QueryEscape(site.URL+"/page"), nil)
		Equal(t, r.Status, 200)
		True(t, strings.Contains(r.Text(), "<p>v3</p>"), "the page as it is now")
		Equal(t, srv.JSON(t, "GET", "/web?url=ftp%3A%2F%2Fx", nil).Status, 400)

		// Not a page, or a site that refuses automatic downloads: the reason arrives.
		zip := srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs", item), map[string]any{"url": site.URL + "/file.zip"}).Num("id")
		r = pageOf(zip)
		Equal(t, r.Status, 415)
		Match(t, r.Str("error"), `not lead to a web page \(application/zip\)`)
		blocked := srv.JSON(t, "POST", fmt.Sprintf("/items/%v/docs", item), map[string]any{"url": site.URL + "/blocked"}).Num("id")
		r = pageOf(blocked)
		Equal(t, r.Status, 424) // not 502: Cloudflare would put its own page in place of the reason
		Match(t, r.Str("error"), `does not let the server download the page \(403\)`)

		// A file document has no page.
		Equal(t, pageOf(id+1000).Status, 404)
	})
}
