// Package api: the registry of the HTTP API (what api.js route() and the routes array were) and the request context
// the handlers receive. Each module package registers its routes from an init function:
//
//	func init() {
//		api.Route("GET", "/api/workspaces", listWorkspaces, api.NoWS, api.Bound)
//	}
//
// The router itself (authentication, CSRF, errors, logging) is in package server.
package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"organizer/internal/db"
	"organizer/internal/i18n"
	"organizer/internal/perms"
	"organizer/internal/util"
)

// Handler handles a request. What it returns is sent as JSON with status 200; nil answers 204 without a body (Node's
// undefined). A handler that writes the response itself (files, streams, 304) returns nil after writing. Errors
// are util.Fail (an HttpError) or any panic (500).
type Handler func(c *Ctx) any

// JSONNull is returned to answer the JSON `null` (200), when nil would mean 204.
var JSONNull = &struct{}{}

// RouteDef is a registered route. Auth: "none", "user" (default) or "admin" (admin of the active workspace).
// WS: the route uses a workspace's data (default: Auth != "none"); without one the request is refused (409). Quiet:
// the change only concerns whoever makes it, so the other clients are not told to read the data again. Area: the
// permission area (see perms) the route reads (GET) or writes; Level forces it (e.g. "read" for a POST that changes
// nothing). Entries have their area by kind: those routes check it themselves. Bound: a route without workspace
// (WS false) that a token bound to one workspace can still use, because it limits itself to that workspace
// (User.Bound); the others are refused to such tokens.
type RouteDef struct {
	Method  string
	Pattern string
	Re      *regexp.Regexp
	Keys    []string
	Handler Handler
	Auth    string
	WS      bool
	Quiet   bool
	Area    string
	Level   string
	Bound   bool
	wsSet   bool
}

// Option changes a route's settings: AuthNone, AuthAdmin, NoWS, Quiet, Bound, Area("magazzino"), Level("read").
type Option func(r *RouteDef)

var (
	AuthNone  Option = func(r *RouteDef) { r.Auth = "none" }
	AuthAdmin Option = func(r *RouteDef) { r.Auth = "admin" }
	NoWS      Option = func(r *RouteDef) { r.WS, r.wsSet = false, true }
	Quiet     Option = func(r *RouteDef) { r.Quiet = true }
	Bound     Option = func(r *RouteDef) { r.Bound = true }
)

func Area(a string) Option  { return func(r *RouteDef) { r.Area = a } }
func Level(l string) Option { return func(r *RouteDef) { r.Level = l } }

var (
	mu     sync.Mutex
	routes []*RouteDef
	keyRe  = regexp.MustCompile(`:(\w+)`)
)

// Route registers a route. The pattern is Node's: ":name" matches one path segment (in params, URI-decoded), the
// rest is a regular expression anchored at both ends, as api.js built it (a "." in a pattern matches any
// character, as it did there).
func Route(method, pattern string, h Handler, opts ...Option) {
	r := &RouteDef{Method: method, Pattern: pattern, Handler: h, Auth: "user"}
	for _, o := range opts {
		o(r)
	}
	if !r.wsSet {
		r.WS = r.Auth != "none"
	}
	re := keyRe.ReplaceAllStringFunc(pattern, func(m string) string {
		r.Keys = append(r.Keys, m[1:])
		return "([^/]+)"
	})
	r.Re = regexp.MustCompile("^" + re + "$")
	mu.Lock()
	routes = append(routes, r)
	mu.Unlock()
}

// Routes are the registered routes, in registration order.
func Routes() []*RouteDef {
	mu.Lock()
	defer mu.Unlock()
	return append([]*RouteDef(nil), routes...)
}

// MCP_PATH is the MCP server's endpoint (package mcp). MCP clients expect it outside /api/, but it is an API route
// like the others: the same authentication, guards and workspace.
const MCP_PATH = "/mcp"

// IsAPI: the path goes to the API router (authentication, routes, JSON errors) rather than to the app's files.
func IsAPI(path string) bool { return strings.HasPrefix(path, "/api/") || path == MCP_PATH }

// Find is the first route of method whose pattern matches path (the path as the client sent it, percent-encoded):
// the route and the values of its keys (still encoded).
func Find(method, path string) (*RouteDef, []string) {
	mu.Lock()
	defer mu.Unlock()
	for _, r := range routes {
		if r.Method != method {
			continue
		}
		if m := r.Re.FindStringSubmatch(path); m != nil {
			return r, m[1:]
		}
	}
	return nil, nil
}

// User is who makes the request (api.js/index.js `user`). IsAdmin: admin of the active workspace. WorkspaceID: the
// active workspace (0 = none). APIToken: the token in use (0 = the app's session). Perms: per area, nil =
// everything. Bound: the workspace a token is bound to (0 = not bound): nothing outside it. Bot: not a person (an
// agent, the bot of 0.34). Agent: an agent (users.kind 'agent', see package agents) and OwnerID its owner; for an
// agent the router's guard (Guard) has already narrowed Perms to what its policy, its owner and the workspace allow.
type User struct {
	ID          int64
	Username    string
	Name        string
	IsAdmin     bool
	WorkspaceID int64
	APIToken    int64
	Perms       perms.Perms
	Bound       int64
	Bot         bool
	Agent       bool
	OwnerID     int64
	Lang        string
}

// Ctx is a request: what Node's handlers got as { req, res, url, user, token, query, params, body }, plus the
// workspace the request runs in (Node's `db`, see db.WS) and its language.
type Ctx struct {
	R      *http.Request
	W      http.ResponseWriter
	URL    *url.URL
	User   *User  // nil when not signed in (only on AuthNone routes)
	Token  string // the session cookie ('' with an API token)
	Query  map[string]string
	Params map[string]string
	Lang   string
	Route  *RouteDef
	// WS is the active workspace's database (nil when the request has none: using it then fails as in Node).
	WS *db.WS

	bodyRead bool
	body     any
	bodyErr  any
}

// MaxJSON is the largest JSON body accepted (util.js readBody: 1 MB).
const MaxJSON = 1 << 20

// ReadBody reads the request body up to limit bytes (413 "Request too large" beyond).
func ReadBody(r *http.Request, limit int64) []byte {
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if int64(len(data)) > limit {
		util.Fail(413, "Request too large")
	}
	if err != nil {
		panic(err)
	}
	return data
}

// BodyValue is the request's JSON body as decoded (read once): an empty body is {}, broken JSON fails with 400.
func (c *Ctx) BodyValue() any {
	if !c.bodyRead {
		c.bodyRead = true
		func() {
			defer func() { c.bodyErr = recover() }()
			data := ReadBody(c.R, MaxJSON)
			if len(data) == 0 {
				c.body = map[string]any{}
				return
			}
			var v any
			if err := json.Unmarshal(data, &v); err != nil {
				util.Fail(400, "Invalid JSON")
			}
			c.body = v
		}()
	}
	if c.bodyErr != nil {
		panic(c.bodyErr)
	}
	return c.body
}

// Body is the request's JSON body as an object (Node's `await body()`): a body that is not an object reads as an
// empty one (its fields are undefined), as in JavaScript.
func (c *Ctx) Body() util.Obj {
	if m, ok := c.BodyValue().(map[string]any); ok {
		return util.Obj(m)
	}
	return util.Obj{}
}

// Tr translates a text into the request's language (Node's tr()).
func (c *Ctx) Tr(s string, vars ...map[string]any) string {
	var v map[string]any
	if len(vars) > 0 {
		v = vars[0]
	}
	return i18n.TrIn(c.Lang, s, v)
}

// Perms are the user's permissions (nil = everything, also without a user).
func (c *Ctx) Perms() perms.Perms {
	if c.User == nil {
		return nil
	}
	return c.User.Perms
}

// Header is a request header (” when missing).
func (c *Ctx) Header(name string) string { return c.R.Header.Get(name) }

// ParseQuery is Object.fromEntries(url.searchParams): '+' is a space, percent sequences decoded (broken ones left
// as they are), the last of repeated names wins.
func ParseQuery(raw string) map[string]string {
	out := map[string]string{}
	if raw == "" {
		return out
	}
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		out[formDecode(k)] = formDecode(v)
	}
	return out
}

// formDecode is application/x-www-form-urlencoded decoding as the URL standard does it: invalid percent sequences
// stay as text, invalid UTF-8 becomes U+FFFD.
func formDecode(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	if !strings.Contains(s, "%") {
		return s
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			b = append(b, unhex(s[i+1])<<4|unhex(s[i+2]))
			i += 2
			continue
		}
		b = append(b, s[i])
	}
	return strings.ToValidUTF8(string(b), "�")
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}
