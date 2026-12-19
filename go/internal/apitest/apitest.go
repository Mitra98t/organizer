// Package apitest: a server on a temporary data folder for the tests, and clients that call it like the app (cookie,
// X-Requested-With) or like a program (Bearer token). The routes are those of the packages the test imports: a test
// of package foo that needs to sign in also imports core (`import _ "organizer/internal/core"`).
//
//	s := apitest.Start(t)
//	fede := s.Setup("fede", "test-password") // first account, admin of the first workspace
//	st, body := fede.JSON("POST", "/api/workspaces", map[string]any{"name": "Lab"})
//
// One server at a time per test binary: the data folder and the databases are global, as in the real server.
package apitest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/devices"
	"organizer/internal/server"
)

// Server is a running test server.
type Server struct {
	URL string
	Dir string // DATA_DIR
	t   testing.TB
	srv *httptest.Server
}

// Start opens a new data folder (removed at the end of the test) and serves it. Approved devices are off
// (DEVICES=off), as everything written before them expects; StartDevices turns them on.
func Start(t testing.TB) *Server {
	t.Helper()
	return Open(t, filepath.Join(t.TempDir(), "data"))
}

// StartDevices is Start with approved devices as a new instance has them: on.
func StartDevices(t testing.TB) *Server {
	t.Helper()
	return open(t, filepath.Join(t.TempDir(), "data"), true)
}

// Open serves an existing data folder (or a new one at dir), until the end of the test, with DEVICES=off.
func Open(t testing.TB, dir string) *Server {
	t.Helper()
	return open(t, dir, false)
}

func open(t testing.TB, dir string, withDevices bool) *Server {
	t.Helper()
	t.Setenv("DATA_DIR", dir)
	if withDevices {
		t.Setenv("DEVICES", "")
	} else {
		t.Setenv("DEVICES", "off")
	}
	config.Load()
	accounts.Open()
	devices.ResetLimits() // every test server comes from 127.0.0.1: the limits of the previous test do not count
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		db.CloseAll()
		accounts.Close()
	})
	return &Server{URL: srv.URL, Dir: config.DataDir, t: t, srv: srv}
}

// Client calls the server as someone: Cookie (the app) or Token (a program), or nobody. Device is the device's
// cookie ("dev=..."), sent with the session's; answers that set it update it (as a browser does).
type Client struct {
	s       *Server
	Cookie  string            // "sid=..."
	Device  string            // "dev=..."
	Token   string            // "org_..."
	Headers map[string]string // added to every request (X-Workspace, X-Lang…)
}

// Anon is a client without login.
func (s *Server) Anon() *Client { return &Client{s: s, Headers: map[string]string{}} }

// Do sends a request; body is JSON-encoded unless it is a []byte or a string (sent as it is). A network error fails
// the test.
func (c *Client) Do(method, path string, body any, headers ...map[string]string) *http.Response {
	c.s.t.Helper()
	res, err := c.Try(method, path, body, headers...)
	if err != nil {
		c.s.t.Fatal(err)
	}
	return res
}

// Try is Do that gives back the network error instead of failing the test: for a fake client that, like the real one,
// may be cut off by the server (an answer the server no longer waits for).
func (c *Client) Try(method, path string, body any, headers ...map[string]string) (*http.Response, error) {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case string:
		rd = strings.NewReader(b)
	default:
		data, _ := json.Marshal(b)
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.s.URL+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Requested-With", "organizer")
	req.Header.Set("Content-Type", "application/json")
	var cookies []string
	for _, k := range []string{c.Cookie, c.Device} {
		if k != "" {
			cookies = append(cookies, k)
		}
	}
	if len(cookies) > 0 {
		req.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	for _, h := range headers {
		for k, v := range h {
			if v == "" {
				req.Header.Del(k)
			} else {
				req.Header.Set(k, v)
			}
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if d := cookieOf(res, "dev"); d != "" {
		c.Device = d
	}
	return res, nil
}

// JSON sends a request and decodes the answer (nil for an empty body): status and value.
func (c *Client) JSON(method, path string, body any, headers ...map[string]string) (int, any) {
	c.s.t.Helper()
	res := c.Do(method, path, body, headers...)
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if len(data) == 0 {
		return res.StatusCode, nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		c.s.t.Fatalf("%s %s: not JSON (%d): %s", method, path, res.StatusCode, data)
	}
	return res.StatusCode, v
}

// Obj is JSON for an answer that must be an object.
func (c *Client) Obj(method, path string, body any, headers ...map[string]string) (int, map[string]any) {
	c.s.t.Helper()
	st, v := c.JSON(method, path, body, headers...)
	m, _ := v.(map[string]any)
	return st, m
}

// cookieOf takes a cookie ("name=value") from an answer ("" when it sets none, or clears it).
func cookieOf(res *http.Response, name string) string {
	for _, c := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, name+"=") {
			v := strings.SplitN(c, ";", 2)[0]
			if v == name+"=" {
				return ""
			}
			return v
		}
	}
	return ""
}

// sessionOf takes the session cookie from a login answer.
func sessionOf(res *http.Response) string { return cookieOf(res, "sid") }

// Setup creates the first account (POST /api/setup) and returns it signed in.
func (s *Server) Setup(username, password string) *Client {
	s.t.Helper()
	c := s.Anon()
	res := c.Do("POST", "/api/setup", map[string]any{"username": username, "password": password})
	res.Body.Close()
	if res.StatusCode != 200 {
		s.t.Fatalf("setup: %d", res.StatusCode)
	}
	c.Cookie = sessionOf(res)
	return c
}

// Login signs in (POST /api/login): the client, or nil with the status when it fails.
func (s *Server) Login(username, password string) (*Client, int) {
	s.t.Helper()
	return s.Anon().Login(username, password)
}

// Login signs in on this client's device (POST /api/login): the client, or nil with the status when it fails.
func (c *Client) Login(username, password string) (*Client, int) {
	c.s.t.Helper()
	res := c.Do("POST", "/api/login", map[string]any{"username": username, "password": password})
	res.Body.Close()
	if res.StatusCode != 200 {
		return nil, res.StatusCode
	}
	c.Cookie = sessionOf(res)
	return c, 200
}

// Register makes an account with an invite code and returns it signed in.
func (s *Server) Register(code, username, password string) *Client {
	s.t.Helper()
	c := s.Anon()
	if st := c.Register(code, username, password); st != 200 {
		s.t.Fatalf("register: %d", st)
	}
	return c
}

// Register makes an account with an invite code on this client's device and signs in: the status.
func (c *Client) Register(code, username, password string) int {
	c.s.t.Helper()
	res := c.Do("POST", "/api/register", map[string]any{"code": code, "username": username, "password": password})
	res.Body.Close()
	if res.StatusCode == 200 {
		c.Cookie = sessionOf(res)
	}
	return res.StatusCode
}

// NewDevice is a client on a new device: it said hello (its cookie kept); the answer is the device's state.
func (s *Server) NewDevice(name string) (*Client, map[string]any) {
	s.t.Helper()
	c := s.Anon()
	st, v := c.Obj("POST", "/api/devices/hello", map[string]any{"name": name, "platform": "test"})
	if st != 200 || c.Device == "" {
		s.t.Fatalf("hello: %d %v", st, v)
	}
	return c, v
}

// WithToken is a client that uses an API token.
func (s *Server) WithToken(token string) *Client {
	return &Client{s: s, Token: token, Headers: map[string]string{}}
}

// Path reads a value in decoded JSON: Path(v, "user", "id"), Path(v, "rows", 0, "event").
func Path(v any, keys ...any) any {
	for _, k := range keys {
		switch kk := k.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[kk]
		case int:
			a, _ := v.([]any)
			if kk >= len(a) {
				return nil
			}
			v = a[kk]
		}
	}
	return v
}
