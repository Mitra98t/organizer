package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	. "organizer/contract"
)

// env is the file's shared state: the server, and what the CLI kept in its configuration file (cli.json: the token,
// its id, the workspace), which the JS read back with config().
type env struct {
	srv *Srv
	cfg cliConfig
}

// cliConfig is cli.json; token "" = signed out.
type cliConfig struct {
	token     string
	tokenID   float64
	workspace any
}

// call is the JS file's call(): Content-Type application/json always, X-Requested-With without a token (the
// harness's rule), the cookie or the token given.
func (x *env) call(t testing.TB, method, p string, body any, opts ...Opt) Res {
	t.Helper()
	return x.srv.JSON(t, method, p, body, append([]Opt{Header("Content-Type", "application/json")}, opts...)...)
}

// ua is the CLI's User-Agent (cli/lib/client.js).
var ua = Header("User-Agent", "organizer-cli/test")

// api is a request as the CLI's client sent it (cli/lib/client.js): the saved token and workspace, X-Lang (ORG_LANG=en
// in the JS, unless the test set it), its User-Agent. Use Lang("it") among opts for ORG_LANG=it.
func (x *env) api(t testing.TB, method, p string, body any, opts ...Opt) Res {
	t.Helper()
	base := []Opt{Token(x.cfg.token), Lang("en"), ua}
	if x.cfg.workspace != nil {
		base = append(base, WS(x.cfg.workspace))
	}
	return x.srv.JSON(t, method, p, body, append(base, opts...)...)
}

// apiOK is api for a command that must succeed (the CLI exits with the server's error otherwise).
func (x *env) apiOK(t testing.TB, method, p string, body any, opts ...Opt) Res {
	t.Helper()
	r := x.api(t, method, p, body, opts...)
	if r.Status >= 400 {
		t.Fatalf("%s %s: %d %s", method, p, r.Status, r.Bytes)
	}
	return r
}

// sync is ctx.data() of the CLI: GET /api/sync with the CLI's token and workspace.
func (x *env) sync(t testing.TB) Res {
	t.Helper()
	return x.apiOK(t, "GET", "/sync", nil)
}

// login is `org login URL -u USER --password-stdin` (cmd-auth.js): /api/info, a token made with the password
// (/api/auth/token), /api/me with it; a new login replaces the previous token of the same server (revoked). The answer
// of /api/auth/token is returned (its error when the password is wrong: the configuration then stays as it was).
func (x *env) login(t testing.TB, user, pass string) Res {
	t.Helper()
	if r := x.srv.JSON(t, "GET", "/info", nil, NoCookie, Lang("en"), ua); r.Status != 200 {
		t.Fatalf("info: %d", r.Status)
	}
	host, _ := os.Hostname()
	name := "cli " + host
	if len(name) > 60 {
		name = name[:60]
	}
	r := x.srv.JSON(t, "POST", "/auth/token", map[string]any{"username": user, "password": pass, "name": name}, NoCookie, Lang("en"), ua)
	if r.Status != 200 {
		return r
	}
	token, id := r.Str("token"), r.Num("id")
	me := x.srv.JSON(t, "GET", "/me", nil, Token(token), Lang("en"), ua)
	if me.Get("user") == nil {
		t.Fatalf("me with the new token: %s", me.Bytes)
	}
	if x.cfg.tokenID != 0 && x.cfg.token != token {
		x.srv.JSON(t, "DELETE", fmt.Sprintf("/tokens/%v", x.cfg.tokenID), nil, Token(x.cfg.token), Lang("en"), ua)
	}
	x.cfg = cliConfig{token: token, tokenID: id, workspace: me.Get("workspace", "id")}
	return r
}

// cookieOf logs in with a password and returns the session cookie (the JS's login(...).headers.get('set-cookie')).
func (x *env) cookieOf(t testing.TB, user, pass string) string {
	t.Helper()
	res := x.srv.Call(t, "POST", "/login", map[string]any{"username": user, "password": pass}, NoCookie, Header("Content-Type", "application/json"))
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("login %s: %d", user, res.StatusCode)
	}
	return CookieOf(res)
}

// today is the CLI's today(): the local date.
func today() string { return time.Now().Format("2006-01-02") }

// isoAfter is new Date(Date.parse(iso) + d).toISOString().
func isoAfter(t testing.TB, iso string, d time.Duration) string {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		t.Fatal(err)
	}
	return at.Add(d).UTC().Format("2006-01-02T15:04:05.000Z")
}

// ---------- raw HTTP, for what runs while another request waits ----------

type rawRes struct {
	status int
	header http.Header
	body   []byte
	err    error
}

func (r rawRes) json() any {
	var v any
	if json.Unmarshal(r.body, &v) != nil {
		return nil
	}
	return v
}

// do is a request with exactly these headers (fetch(url, { headers })); a []byte body is sent as it is, anything
// else non-nil as JSON. It does not use t: it runs in goroutines too.
func (x *env) do(method, p string, headers map[string]string, body any) rawRes {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		data, _ := json.Marshal(b)
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, x.srv.URLOf(p), rd)
	if err != nil {
		return rawRes{err: err}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return rawRes{err: err}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	return rawRes{status: res.StatusCode, header: res.Header, body: data, err: err}
}

// must fails the test on a transport error.
func must(t testing.TB, r rawRes) rawRes {
	t.Helper()
	if r.err != nil {
		t.Fatal(r.err)
	}
	return r
}

// async starts a request and gives its answer later (a promise awaited further on in the JS).
func (x *env) async(method, p string, headers map[string]string) <-chan rawRes {
	ch := make(chan rawRes, 1)
	go func() { ch <- x.do(method, p, headers, nil) }()
	return ch
}

func await(t testing.TB, ch <-chan rawRes) rawRes {
	t.Helper()
	select {
	case r := <-ch:
		return must(t, r)
	case <-time.After(15 * time.Second):
		t.Fatal("timeout waiting for an answer")
		return rawRes{}
	}
}

// ---------- event streams (the Thunderbird extension's /api/mail/stream, the app's /api/events) ----------

type stream struct {
	cancel context.CancelFunc
	ch     chan string
	buf    string
}

// open starts a stream with these headers and returns once its answer started.
func (x *env) open(t testing.TB, p string, headers map[string]string) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", x.srv.URLOf(p), nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s := &stream{cancel: cancel, ch: make(chan string, 64)}
	go func() {
		defer res.Body.Close()
		defer close(s.ch)
		b := make([]byte, 4096)
		for {
			n, err := res.Body.Read(b)
			if n > 0 {
				s.ch <- string(b[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(cancel)
	return s
}

// next reads until what came (since the last match) matches re, as `(await reader.read()).value` matched in the JS
// (a chunk may split an event, so the text is gathered); "" takes whatever comes first.
func (s *stream) next(t testing.TB, re string) string {
	t.Helper()
	rx := regexp.MustCompile(re)
	deadline := time.After(10 * time.Second)
	for {
		if re == "" && s.buf != "" {
			got := s.buf
			s.buf = ""
			return got
		}
		if loc := rx.FindStringIndex(s.buf); re != "" && loc != nil {
			got := s.buf[:loc[1]]
			s.buf = s.buf[loc[1]:]
			return got
		}
		select {
		case c, ok := <-s.ch:
			if !ok {
				t.Fatalf("the stream ended before %q (got %q)", re, s.buf)
			}
			s.buf += c
		case <-deadline:
			t.Fatalf("no %q on the stream (got %q)", re, s.buf)
		}
	}
}

func (s *stream) close() { s.cancel() }

// ---------- files ----------

// unzip is a .zip answer as name → content.
func unzip(t testing.TB, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("not a zip: %v", err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = b
	}
	return out
}

func sortedKeys(m map[string][]byte) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

// safeName is the CLI's name for a download (cmd-docs.js safeName): from Content-Disposition, no folders, no hidden
// file.
func safeName(cd, fallback string) string {
	name := fallback
	if m := regexp.MustCompile(`(?i)filename\*=UTF-8''([^;]+)`).FindStringSubmatch(cd); m != nil {
		name, _ = url.PathUnescape(m[1])
	} else if m := regexp.MustCompile(`filename="([^"]+)"`).FindStringSubmatch(cd); m != nil {
		name = m[1]
	}
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = regexp.MustCompile(`[\x00-\x1f]`).ReplaceAllString(name, "")
	name = strings.TrimLeft(name, ".")
	if name == "" || name == "/" {
		return fallback
	}
	return name
}

var b64Line = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)

// b64Lead decodes the base64 lines at the start of a part of a mail (Node's lenient Buffer.from(…, 'base64') read
// the whole part; what follows the base64 body, the next boundary and headers, decoded to noise there).
func b64Lead(part string) string {
	var lines []string
	for _, l := range strings.Split(part, "\r\n") {
		if !b64Line.MatchString(l) {
			break
		}
		lines = append(lines, l)
	}
	s := strings.TrimRight(strings.Join(lines, ""), "=")
	b, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	return string(b)
}

// people of a conversation as `org mail threads` shows them: the names of who wrote the messages received.
func firstName(a string) string {
	n := strings.TrimSpace(strings.ReplaceAll(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(a, ""), `"`, ""))
	if n != "" {
		return n
	}
	if m := regexp.MustCompile(`<([^>]+)>`).FindStringSubmatch(a); m != nil {
		return m[1]
	}
	return ""
}

// num is a JSON number (0 when it is not one).
func num(v any) float64 { n, _ := v.(float64); return n }

// str is a JSON string ("" when it is not one).
func str(v any) string { s, _ := v.(string); return s }

// filter is list.filter(fn).
func filter(list any, fn func(m map[string]any) bool) []map[string]any {
	l, _ := list.([]any)
	var out []map[string]any
	for _, x := range l {
		if m, _ := x.(map[string]any); m != nil && fn(m) {
			out = append(out, m)
		}
	}
	return out
}

// some is list.some(fn).
func some(list any, fn func(m map[string]any) bool) bool { return len(filter(list, fn)) > 0 }

// is tells whether a JSON value is this number (ids compared as in the JS's ===).
func is(v any, n float64) bool { f, ok := v.(float64); return ok && f == n }
