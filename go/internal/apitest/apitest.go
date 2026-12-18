// Package apitest: a server on a temporary data folder for the tests, and clients that call it like the app (cookie,
// X-Requested-With) or like the CLI (Bearer token). The routes are those of the packages the test imports: a test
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
	"organizer/internal/server"
)

// Server is a running test server.
type Server struct {
	URL string
	Dir string // DATA_DIR
	t   testing.TB
	srv *httptest.Server
}

// Start opens a new data folder (removed at the end of the test) and serves it.
func Start(t testing.TB) *Server {
	t.Helper()
	return Open(t, filepath.Join(t.TempDir(), "data"))
}

// Open serves an existing data folder (or a new one at dir), until the end of the test.
func Open(t testing.TB, dir string) *Server {
	t.Helper()
	t.Setenv("DATA_DIR", dir)
	config.Load()
	accounts.Open()
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		db.CloseAll()
		accounts.Close()
	})
	return &Server{URL: srv.URL, Dir: config.DataDir, t: t, srv: srv}
}

// Client calls the server as someone: Cookie (the app) or Token (the CLI), or nobody.
type Client struct {
	s       *Server
	Cookie  string            // "sid=..."
	Token   string            // "org_..."
	Headers map[string]string // added to every request (X-Workspace, X-Lang…)
}

// Anon is a client without login.
func (s *Server) Anon() *Client { return &Client{s: s, Headers: map[string]string{}} }

// Do sends a request; body is JSON-encoded unless it is a []byte or a string (sent as it is).
func (c *Client) Do(method, path string, body any, headers ...map[string]string) *http.Response {
	c.s.t.Helper()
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
		c.s.t.Fatal(err)
	}
	req.Header.Set("X-Requested-With", "organizer")
	req.Header.Set("Content-Type", "application/json")
	if c.Cookie != "" {
		req.Header.Set("Cookie", c.Cookie)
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
		c.s.t.Fatal(err)
	}
	return res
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

// sessionOf takes the session cookie from a login answer.
func sessionOf(res *http.Response) string {
	for _, c := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "sid=") {
			return strings.SplitN(c, ";", 2)[0]
		}
	}
	return ""
}

// Setup creates the first account (POST /api/setup) and returns it signed in.
func (s *Server) Setup(username, password string) *Client {
	s.t.Helper()
	res := s.Anon().Do("POST", "/api/setup", map[string]any{"username": username, "password": password})
	res.Body.Close()
	if res.StatusCode != 200 {
		s.t.Fatalf("setup: %d", res.StatusCode)
	}
	return &Client{s: s, Cookie: sessionOf(res), Headers: map[string]string{}}
}

// Login signs in (POST /api/login): the client, or nil with the status when it fails.
func (s *Server) Login(username, password string) (*Client, int) {
	s.t.Helper()
	res := s.Anon().Do("POST", "/api/login", map[string]any{"username": username, "password": password})
	res.Body.Close()
	if res.StatusCode != 200 {
		return nil, res.StatusCode
	}
	return &Client{s: s, Cookie: sessionOf(res), Headers: map[string]string{}}, 200
}

// Register makes an account with an invite code and returns it signed in.
func (s *Server) Register(code, username, password string) *Client {
	s.t.Helper()
	res := s.Anon().Do("POST", "/api/register", map[string]any{"code": code, "username": username, "password": password})
	res.Body.Close()
	if res.StatusCode != 200 {
		s.t.Fatalf("register: %d", res.StatusCode)
	}
	return &Client{s: s, Cookie: sessionOf(res), Headers: map[string]string{}}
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
