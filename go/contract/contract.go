// Package contract: the HTTP contract of the server, as Go tests that talk to a real organizer process over HTTP,
// the way the app, the Thunderbird add-on and scripts do. It is the port of the Node suite in test/ (the
// contract-*.test.js files and the older HTTP files: access, deps, history, ids, webpage, folders, and what cli.test.js
// checked through the Node CLI, here as direct HTTP calls), with the same scenarios and the same assertions on
// statuses, JSON key sets and texts.
//
// Why a real process and not apitest (in-process): the contract is what the executable does, start-up included
// (cmd/organizer/main.go: environment, start-up tasks, SIGTERM), with the environment of each scenario (DATA_DIR, PORT,
// REMOTE_ALLOW_LAN, FOLDER_WAIT_MS, DEVICES) given to a fresh process exactly as the JS suite gave it; each scenario
// has its own server, so the packages run in parallel (apitest's databases are global: one server per test binary).
// And it stays a black box: ORGANIZER_SERVER_BIN runs it against another build (the Raspberry's, an older release).
//
// The tests are in the packages under this folder, one per area; each has a TestMain calling contract.Main, which
// builds go/bin/… once into a temporary folder (unless ORGANIZER_SERVER_BIN names an executable).
//
//	func TestMain(m *testing.M) { contract.Main(m) }
//
//	srv := contract.Start(t, contract.Opts{})           // fede / test-password, admin of "Main"
//	anna := srv.AddUser(t, "anna")
//	r := srv.JSON(t, "POST", "/entries", map[string]any{"text": "flash fw #SCH-042"})
//	contract.HasKeys(t, r.Body, []string{"id"})
//	contract.IsError(t, srv.JSON(t, "GET", "/entries/999999", nil, contract.Cookie(anna.Cookie)), 404, "Entry not found")
//	tok := srv.Token(t, "script")
//	srv.JSON(t, "GET", "/sync", nil, contract.Token(tok), contract.WS(1))
//	srv.JSON(t, "POST", "/items/1/docs?name=fw.bin", nil, contract.Raw([]byte("…"), ""))
//
// Invented data only (SCH-042, fede, anna, marco).
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// PASSWORD is everyone's password in the tests.
const PASSWORD = "test-password"

// Root is the repository's root (public/, CHANGELOG.md): the servers run there, as the JS suite ran them.
var Root = func() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}()

// Bin is the executable under test: ORGANIZER_SERVER_BIN (relative to the repository's root), or the one Main built.
var Bin string

// Main builds the server (unless ORGANIZER_SERVER_BIN is set) and runs the package's tests.
func Main(m *testing.M) {
	code := func() int {
		if b := os.Getenv("ORGANIZER_SERVER_BIN"); b != "" {
			if !filepath.IsAbs(b) {
				b = filepath.Join(Root, b)
			}
			Bin = b
			return m.Run()
		}
		dir, err := os.MkdirTemp("", "organizer-contract-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(dir)
		Bin = filepath.Join(dir, "organizer")
		build := exec.Command("go", "build", "-o", Bin, "./cmd/organizer")
		build.Dir = filepath.Join(Root, "go")
		if out, err := build.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "building the server: %v\n%s", err, out)
			return 1
		}
		return m.Run()
	}()
	os.Exit(code)
}

// Opts of Start. Env: extra variables (REMOTE_ALLOW_LAN, FOLDER_WAIT_MS, DEVICES: "" to turn approved devices on…);
// DataDir: where the data goes (default a temporary folder); NoSetup: no first account; Username/Password of the
// first account (fede / test-password).
type Opts struct {
	Env      map[string]string
	DataDir  string
	NoSetup  bool
	Username string
	Password string
}

// Srv is a running server. Cookie and User are the first account's (set up by Start).
type Srv struct {
	URL     string
	Port    int
	DataDir string
	Cookie  string
	User    map[string]any

	cmd    *exec.Cmd
	stderr *tail
	done   chan struct{}
	once   sync.Once
}

// tail keeps the last 4000 bytes the server wrote: to explain a server that does not start.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (w *tail) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	if len(w.buf) > 4000 {
		w.buf = w.buf[len(w.buf)-4000:]
	}
	return len(p), nil
}

func (w *tail) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf)
}

func freePort(t testing.TB) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// Start runs a server on a free port with an empty data folder (or o.DataDir), waits for GET /healthz and, unless
// o.NoSetup, creates the first account. It is stopped (SIGTERM) at the end of the test.
func Start(t testing.TB, o Opts) *Srv {
	t.Helper()
	if o.Username == "" {
		o.Username = "fede"
	}
	if o.Password == "" {
		o.Password = PASSWORD
	}
	data := o.DataDir
	if data == "" {
		data = filepath.Join(t.TempDir(), "data")
	}
	// The port is free when asked, another process may take it before the server listens: a few tries.
	var srv *Srv
	var why string
	for try := 0; try < 3 && srv == nil; try++ {
		srv, why = launch(t, data, o.Env)
	}
	if srv == nil {
		t.Fatalf("the server (%s) did not start:\n%s", Bin, why)
	}
	t.Cleanup(srv.Stop)
	if !o.NoSetup {
		res := srv.Call(t, "POST", "/setup", map[string]any{"username": o.Username, "password": o.Password}, NoCookie)
		body := readJSON(res)
		if res.StatusCode != 200 {
			t.Fatalf("setup: %d %v", res.StatusCode, body)
		}
		srv.Cookie = CookieOf(res)
		srv.User, _ = Path(body, "user").(map[string]any)
	}
	return srv
}

func launch(t testing.TB, data string, env map[string]string) (*Srv, string) {
	port := freePort(t)
	cmd := exec.Command(Bin)
	cmd.Dir = Root
	// DEVICES=off: a new Go instance has approved devices on (docs/design/DEVICES.md); the contract is written
	// without them, the devices' scenario turns them on (Env: {"DEVICES": ""}).
	cmd.Env = append(os.Environ(), "DATA_DIR="+data, fmt.Sprintf("PORT=%d", port), "HOST=127.0.0.1", "DEVICES=off")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	st := &tail{}
	cmd.Stdout, cmd.Stderr = io.Discard, st
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := &Srv{URL: fmt.Sprintf("http://127.0.0.1:%d", port), Port: port, DataDir: data, cmd: cmd, stderr: st, done: make(chan struct{})}
	go func() { cmd.Wait(); close(s.done) }()
	for i := 0; i < 150; i++ {
		select {
		case <-s.done:
			return nil, st.String()
		default:
		}
		if res, err := http.Get(s.URL + "/healthz"); err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				return s, ""
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.Stop()
	return nil, "no answer from /healthz in 15 s\n" + st.String()
}

// Stop ends the server with SIGTERM (as a deploy does), waiting for it a few seconds.
func (s *Srv) Stop() {
	s.once.Do(func() {
		s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
			s.cmd.Process.Kill()
			<-s.done
		}
	})
}

// Stderr is what the server wrote last on stderr.
func (s *Srv) Stderr() string { return s.stderr.String() }

// ---------- requests ----------

type reqOpts struct {
	cookie  *string
	token   string
	ws      string
	lang    string
	headers [][2]string
	raw     []byte
	hasRaw  bool
	ctype   string
	noCSRF  bool
}

// Opt changes one request.
type Opt func(*reqOpts)

// Cookie sends this session cookie instead of the first account's ("" = none).
func Cookie(c string) Opt { return func(o *reqOpts) { o.cookie = &c } }

// NoCookie sends no session.
var NoCookie Opt = Cookie("")

// Token sends a Bearer token instead of the cookie (and no X-Requested-With).
func Token(tok string) Opt { return func(o *reqOpts) { o.token = tok } }

// WS sends X-Workspace.
func WS(id any) Opt { return func(o *reqOpts) { o.ws = fmt.Sprint(id) } }

// Lang sends X-Lang.
func Lang(l string) Opt { return func(o *reqOpts) { o.lang = l } }

// Header adds a header.
func Header(k, v string) Opt {
	return func(o *reqOpts) { o.headers = append(o.headers, [2]string{k, v}) }
}

// Raw sends this body as it is ([]byte or string), with ctype as Content-Type (default application/octet-stream).
func Raw(body any, ctype string) Opt {
	return func(o *reqOpts) {
		switch b := body.(type) {
		case []byte:
			o.raw = b
		case string:
			o.raw = []byte(b)
		default:
			panic("contract.Raw: []byte or string")
		}
		o.hasRaw, o.ctype = true, ctype
	}
}

// NoCSRF leaves out X-Requested-With (a form of another site).
var NoCSRF Opt = func(o *reqOpts) { o.noCSRF = true }

// URLOf is the full address of an API path: "/sync" is "/api/sync"; "/api/…" and "/healthz" stay.
func (s *Srv) URLOf(p string) string {
	if strings.HasPrefix(p, "/api/") || p == "/healthz" || !strings.HasPrefix(p, "/") {
		if !strings.HasPrefix(p, "/") {
			return p // a full URL
		}
		return s.URL + p
	}
	return s.URL + "/api" + p
}

// Call is a raw request (the caller closes the body). body is sent as JSON unless nil or a Raw option is given.
func (s *Srv) Call(t testing.TB, method, p string, body any, opts ...Opt) *http.Response {
	t.Helper()
	o := reqOpts{}
	for _, f := range opts {
		f(&o)
	}
	cookie := s.Cookie
	if o.cookie != nil {
		cookie = *o.cookie
	}
	var rd io.Reader
	h := http.Header{}
	switch {
	case o.hasRaw:
		rd = bytes.NewReader(o.raw)
		h.Set("Content-Type", "application/octet-stream")
		if o.ctype != "" {
			h.Set("Content-Type", o.ctype)
		}
	case body != nil:
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(data)
		h.Set("Content-Type", "application/json")
	}
	if !o.noCSRF && o.token == "" {
		h.Set("X-Requested-With", "organizer")
	}
	if o.token != "" {
		h.Set("Authorization", "Bearer "+o.token)
	} else if cookie != "" {
		h.Set("Cookie", cookie)
	}
	if o.ws != "" {
		h.Set("X-Workspace", o.ws)
	}
	if o.lang != "" {
		h.Set("X-Lang", o.lang)
	}
	for _, kv := range o.headers {
		h.Set(kv[0], kv[1])
	}
	req, err := http.NewRequest(method, s.URLOf(p), rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = h
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, p, err)
	}
	return res
}

// Res is an answer: the status, the body (decoded JSON; the text when it is not JSON; nil when empty), its bytes
// and the headers.
type Res struct {
	Status int
	Body   any
	Bytes  []byte
	Header http.Header
}

// JSON is a request whose answer is read whole (Res).
func (s *Srv) JSON(t testing.TB, method, p string, body any, opts ...Opt) Res {
	t.Helper()
	res := s.Call(t, method, p, body, opts...)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, p, err)
	}
	return Res{Status: res.StatusCode, Body: decode(data), Bytes: data, Header: res.Header}
}

// decode is the JS suite's parse: JSON, or the text when it is not JSON, nil when empty.
func decode(data []byte) any {
	if len(data) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return string(data)
	}
	return v
}

func readJSON(res *http.Response) any {
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return decode(data)
}

// Get reads a value in the body: r.Get("user", "id"), r.Get("rows", 0, "event").
func (r Res) Get(keys ...any) any { return Path(r.Body, keys...) }

// Obj is the body (or the value at keys) as an object (nil when it is not one).
func (r Res) Obj(keys ...any) map[string]any {
	m, _ := Path(r.Body, keys...).(map[string]any)
	return m
}

// List is the body (or the value at keys) as a list (nil when it is not one).
func (r Res) List(keys ...any) []any { l, _ := Path(r.Body, keys...).([]any); return l }

// Num is the number at keys (0 when it is not one).
func (r Res) Num(keys ...any) float64 { n, _ := Path(r.Body, keys...).(float64); return n }

// Str is the string at keys ("" when it is not one).
func (r Res) Str(keys ...any) string { s, _ := Path(r.Body, keys...).(string); return s }

// Text is the body as text.
func (r Res) Text() string { return string(r.Bytes) }

// Path reads a value in decoded JSON: Path(v, "user", "id"), Path(v, "rows", 0, "event"). nil when missing.
func Path(v any, keys ...any) any {
	for _, k := range keys {
		switch kk := k.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[kk]
		case int:
			a, _ := v.([]any)
			if kk < 0 || kk >= len(a) {
				return nil
			}
			v = a[kk]
		default:
			panic(fmt.Sprintf("contract.Path: key %T", k))
		}
	}
	return v
}

// CookieOf is the session cookie a login / setup / register answer sets ("sid=…"), "" when none.
func CookieOf(res *http.Response) string {
	for _, c := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "sid=") {
			return strings.SplitN(c, ";", 2)[0]
		}
	}
	return ""
}

// Login signs in with a password: the session cookie.
func (s *Srv) Login(t testing.TB, name, pass string) string {
	t.Helper()
	res := s.Call(t, "POST", "/login", map[string]any{"username": name, "password": pass}, NoCookie)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("login %s: %d", name, res.StatusCode)
	}
	return CookieOf(res)
}

// Person is someone added by AddUser.
type Person struct {
	Cookie string
	ID     float64
	User   map[string]any
}

// AddUser invites and registers a new person in the active workspace of as (default the first account).
func (s *Srv) AddUser(t testing.TB, name string, as ...string) Person {
	t.Helper()
	cookie := s.Cookie
	if len(as) > 0 {
		cookie = as[0]
	}
	inv := s.JSON(t, "POST", "/admin/invites", nil, Cookie(cookie))
	if inv.Status != 200 {
		t.Fatalf("invite for %s: %d %v", name, inv.Status, inv.Body)
	}
	res := s.Call(t, "POST", "/register", map[string]any{"code": inv.Str("code"), "username": name, "password": PASSWORD}, NoCookie)
	body := readJSON(res)
	if res.StatusCode != 200 {
		t.Fatalf("register %s: %d %v", name, res.StatusCode, body)
	}
	user, _ := Path(body, "user").(map[string]any)
	id, _ := user["id"].(float64)
	return Person{Cookie: CookieOf(res), ID: id, User: user}
}

// Token is a personal token made from the app (session as, default the first account's); workspace binds it to
// one (nil: not bound).
func (s *Srv) Token(t testing.TB, name string, as string, workspace any) string {
	t.Helper()
	if as == "" {
		as = s.Cookie
	}
	body := map[string]any{"name": name}
	if workspace != nil {
		body["workspace"] = workspace
	}
	r := s.JSON(t, "POST", "/tokens", body, Cookie(as))
	if r.Status != 200 {
		t.Fatalf("token %s: %d %v", name, r.Status, r.Body)
	}
	return r.Str("token")
}

// ---------- shapes and assertions ----------

// Keys of an object, sorted.
func Keys(o any) []string {
	m, _ := o.(map[string]any)
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

// HasKeys asserts that o is an object with exactly these keys (order does not matter).
func HasKeys(t testing.TB, o any, want []string, what ...string) {
	t.Helper()
	name := "object"
	if len(what) > 0 {
		name = what[0]
	}
	if _, ok := o.(map[string]any); !ok {
		t.Errorf("%s is not an object: %v", name, o)
		return
	}
	w := append([]string{}, want...)
	sort.Strings(w)
	if got := Keys(o); !reflect.DeepEqual(got, w) {
		t.Errorf("keys of %s:\n got  %v\n want %v", name, got, w)
	}
}

// ISO is an ISO 8601 UTC instant, as the server writes them (2026-10-27T14:37:49.124Z).
var ISO = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?Z$`)

// IsISO tells whether v is such an instant.
func IsISO(v any) bool { s, ok := v.(string); return ok && ISO.MatchString(s) }

// IsError asserts the error answer: the status and {"error": "message"}; message is a string, a *regexp.Regexp or
// nil (not checked).
func IsError(t testing.TB, r Res, status int, message any) {
	t.Helper()
	if r.Status != status {
		t.Errorf("status %d (expected %d): %s", r.Status, status, r.Bytes)
		return
	}
	m, ok := r.Body.(map[string]any)
	if !ok || len(m) != 1 {
		t.Errorf("an error is {error}: %s", r.Bytes)
		return
	}
	text, ok := m["error"].(string)
	if !ok {
		t.Errorf("an error is {error: string}: %s", r.Bytes)
		return
	}
	switch w := message.(type) {
	case nil:
	case string:
		if text != w {
			t.Errorf("error %q, expected %q", text, w)
		}
	case *regexp.Regexp:
		if !w.MatchString(text) {
			t.Errorf("error %q does not match %s", text, w)
		}
	default:
		t.Fatalf("IsError: message %T", message)
	}
}

// Norm is v as decoded JSON (numbers float64, structs and typed maps/slices as generic ones): what Equal compares.
func Norm(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	json.Unmarshal(data, &out)
	return out
}

// Equal asserts deep equality as JSON values (3 and 3.0 are the same, []string and []any too): assert.deepEqual.
func Equal(t testing.TB, got, want any, what ...any) bool {
	t.Helper()
	if g, w := Norm(got), Norm(want); !reflect.DeepEqual(g, w) {
		gj, _ := json.Marshal(g)
		wj, _ := json.Marshal(w)
		t.Errorf("%s\n got  %s\n want %s", fmt.Sprint(what...), gj, wj)
		return false
	}
	return true
}

// True asserts a condition: assert.ok.
func True(t testing.TB, ok bool, what ...any) bool {
	t.Helper()
	if !ok {
		t.Errorf("not true: %s", fmt.Sprint(what...))
	}
	return ok
}

// Match asserts that s matches the regular expression: assert.match.
func Match(t testing.TB, s, re string, what ...any) bool {
	t.Helper()
	if !regexp.MustCompile(re).MatchString(s) {
		t.Errorf("%s: %q does not match %s", fmt.Sprint(what...), s, re)
		return false
	}
	return true
}

// Until waits until fn is true (polling every 50 ms), failing after 10 s (or ms).
func Until(t testing.TB, fn func() bool, what string, ms ...int) {
	t.Helper()
	wait := 10000
	if len(ms) > 0 {
		wait = ms[0]
	}
	for end := time.Now().Add(time.Duration(wait) * time.Millisecond); time.Now().Before(end); {
		if fn() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", what)
}

// Find is the first object of a list whose key equals v (as JSON values), nil when none: list.find(x => x.k === v).
func Find(list any, key string, v any) map[string]any {
	l, _ := list.([]any)
	nv := Norm(v)
	for _, x := range l {
		m, _ := x.(map[string]any)
		if m != nil && reflect.DeepEqual(m[key], nv) {
			return m
		}
	}
	return nil
}

// Pluck is list.map(x => x[key]).
func Pluck(list any, key string) []any {
	l, _ := list.([]any)
	out := make([]any, 0, len(l))
	for _, x := range l {
		m, _ := x.(map[string]any)
		out = append(out, m[key])
	}
	return out
}

// Version is the app's version, as /api/info gives it: the VERSION file at the repository's root.
func Version(t testing.TB) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(Root, "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	v := strings.TrimSpace(string(data))
	if v == "" {
		t.Fatal("VERSION is empty")
	}
	return v
}
