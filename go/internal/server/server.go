// Package server: the HTTP server (port of server/index.js): the API router with authentication, CSRF rule,
// permissions and error answers, the static files of public/, /healthz.
package server

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/devices"
	"organizer/internal/events"
	"organizer/internal/i18n"
	"organizer/internal/perms"
	"organizer/internal/usage"
	"organizer/internal/util"
)

// recorder remembers the status sent (for the API log) and whether the answer has started (headersSent).
type recorder struct {
	http.ResponseWriter
	status int
}

func (w *recorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *recorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(b)
}

func (w *recorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		if w.status == 0 {
			w.status = 200
		}
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the connection (deadlines, hijacking).
func (w *recorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *recorder) sent() bool { return w.status != 0 }

// bearerRe: the same reading of the header as the devices gate's (a token there must be a token here).
var bearerRe = devices.BearerRe
var mailpkgRe = regexp.MustCompile(`^(\d+)x`)

// Handler is the whole server: index.js's http.createServer callback.
func Handler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w := &recorder{ResponseWriter: rw}
		lang := i18n.LangOf(r)
		// Reached over HTTPS (from the tunnel or Caddy): the browser must not try plain HTTP any more.
		if util.IsHTTPS(r) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		u := requestURL(r)
		defer func() {
			if e := recover(); e != nil {
				if e == http.ErrAbortHandler {
					panic(e)
				}
				sendError(w, r, lang, e)
			}
		}()
		if u.Path == "/healthz" {
			util.SendJSON(w, r, 200, map[string]any{"ok": true})
			return
		}
		// Approved devices, before anything else: a device that is not approved reaches only its pairing page and
		// the few endpoints it needs (devices.Check).
		r = devices.Attach(w, r)
		switch devices.Check(r, u.Path) {
		case devices.Page:
			serveStatic(w, r, "/device.html")
			return
		case devices.Deny:
			devices.Refuse(w, r, lang)
			return
		}
		if strings.HasPrefix(u.Path, "/api/") {
			handleAPI(w, r, u, lang)
			return
		}
		if r.Method == "GET" {
			for _, h := range api.StaticHooks() {
				if h(w, r, u) {
					return
				}
			}
		}
		serveStatic(w, r, u.Path)
	})
}

// requestURL is Node's new URL(req.url, 'http://localhost'): the path stays percent-encoded as sent (routes match
// on it and decode their parameters), dot segments resolved, backslashes read as slashes.
func requestURL(r *http.Request) *url.URL {
	raw := r.RequestURI
	if raw == "" || raw == "*" {
		raw = r.URL.RequestURI()
	}
	pathPart, query, _ := strings.Cut(raw, "?")
	if i := strings.IndexByte(pathPart, '#'); i >= 0 {
		pathPart = pathPart[:i]
	}
	if i := strings.IndexByte(query, '#'); i >= 0 {
		query = query[:i]
	}
	// An absolute-form request line (GET http://host/path): only the path counts.
	if strings.HasPrefix(pathPart, "http://") || strings.HasPrefix(pathPart, "https://") {
		if p, err := url.Parse(pathPart); err == nil {
			pathPart = p.EscapedPath()
		}
	}
	pathPart = strings.ReplaceAll(pathPart, "\\", "/")
	return &url.URL{Path: resolveDots(pathPart), RawQuery: query}
}

// resolveDots removes "." and ".." segments (also written %2e) as the URL parser does.
func resolveDots(p string) string {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	segs := strings.Split(p[1:], "/")
	var out []string
	for i, s := range segs {
		last := i == len(segs)-1
		switch strings.ToLower(s) {
		case ".", "%2e":
			if last {
				out = append(out, "")
			}
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, s)
		}
	}
	return "/" + strings.Join(out, "/")
}

func handleAPI(w *recorder, r *http.Request, u *url.URL, lang string) {
	route, match := api.Find(r.Method, u.Path)
	// Every API request is noted when its answer is over (status and time known): who (if anyone), with what, how
	// it ended. Also the refused ones, those without login and to endpoints that do not exist (see usage).
	started := time.Now()
	var noted *api.User
	bearer := ""
	var dones []func(status int) // the guards' (api.Guard), when the answer is over
	defer func() {
		e := recover()
		if e != nil && e != http.ErrAbortHandler {
			sendError(w, r, lang, e)
		}
		status := w.status
		if status == 0 {
			status = 200
		}
		for _, d := range dones {
			func() {
				defer func() {
					if e := recover(); e != nil {
						log.Printf("Guard's end of request failed: %v", e)
					}
				}()
				d(status)
			}()
		}
		usage.NoteAPICall(r, status, noted, route, u.Path, bearer != "", float64(time.Since(started).Microseconds())/1000)
		if e == http.ErrAbortHandler {
			panic(e)
		}
	}()
	if route == nil {
		util.Fail(404, "No such endpoint")
	}
	// The CLI and external programs authenticate with an API token (Authorization: Bearer ...), the app with the
	// cookie.
	if m := bearerRe.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
		bearer = m[1]
	}
	// With the cookie, calls that change data must come from our app (a form on another site cannot set this
	// header). The browser never sends the token by itself, so the check is not needed there.
	if bearer == "" && r.Method != "GET" && r.Header.Get("X-Requested-With") != "organizer" {
		util.Fail(403, "Invalid request")
	}
	token := ""
	var a *accounts.Auth
	if bearer != "" {
		a = accounts.ResolveAPIToken(bearer, r.Header.Get("X-Workspace"), r.Header.Get("User-Agent"))
		if a == nil {
			access.LogOnce(r, "token_refused", util.ClientIP(r), access.Who{})
			util.Fail(401, "Invalid or revoked token")
		}
	} else {
		token = util.ParseCookies(r.Header.Get("Cookie"))["sid"]
		a = accounts.ResolveAuth(token)
		// With approved devices a session works only on its own device (its person's, approved): elsewhere the
		// request is as without login.
		if a != nil && !devices.SessionOK(r, token, a.Account.Int("id")) {
			a = nil
		}
	}
	// IsAdmin = admin of the active workspace; WorkspaceID = the session's active workspace (or 0).
	var user *api.User
	if a != nil {
		user = &api.User{
			ID: a.Account.Int("id"), Username: a.Account.Str("username"), Name: a.Account.Str("name"),
			IsAdmin: a.Role == "admin", APIToken: a.APIToken, Perms: a.Perms, Bound: a.Bound,
			Bot: a.Account.Str("kind") == "bot" || a.Account.Str("kind") == "agent", Agent: a.Account.Str("kind") == "agent",
			OwnerID: a.Account.Int("owner_id"), Lang: lang,
		}
		if a.WS != nil {
			user.WorkspaceID = a.WS.Int("id")
		}
		// The interface language, kept for what is written to this person later (notifications, see notify).
		if r.Header.Get("X-Lang") != "" && a.Account.Str("lang") != lang {
			accounts.Acc.Exec("UPDATE users SET lang = ? WHERE id = ?", lang, user.ID)
		}
	}
	if route.Auth != "none" && user == nil {
		util.Fail(401, "Login required")
	}
	// Logged when the answer is over (status and time known, errors and long streams included).
	noted = user
	// The guards (agents: an agent's policy) before the route's own checks, which then see the narrowed user.
	if user != nil {
		for _, g := range api.Guards() {
			if d := g(w, r, route, user); d != nil {
				dones = append(dones, d)
			}
		}
	}
	if route.Auth == "admin" && !user.IsAdmin {
		util.Fail(403, "Workspace admins only")
	}
	if route.WS && (user == nil || user.WorkspaceID == 0) {
		util.Fail(409, "You are not in any workspace")
	}
	// A token bound to a workspace: the routes outside the workspaces (account, other workspaces, personal mail…)
	// are closed, except those that limit themselves to its workspace (Bound).
	if user != nil && user.Bound != 0 && !route.WS && route.Auth != "none" && !route.Bound {
		util.Fail(403, "This token works only inside its workspace")
	}
	// The app area the route belongs to: read for GET, write for the rest (unless Level says otherwise).
	if route.Area != "" {
		level := route.Level
		if level == "" {
			level = "write"
			if r.Method == "GET" {
				level = "read"
			}
		}
		var p perms.Perms
		if user != nil {
			p = user.Perms
		}
		perms.AssertCan(p, route.Area, level)
	}

	// Links for the mail helper have no session: the workspace is written in the token (<id>x<random>).
	var ws *db.Row
	if a != nil {
		ws = a.WS
	}
	if strings.HasPrefix(u.Path, "/api/mailpkg/") {
		ws = nil
		if parts := strings.Split(u.Path, "/"); len(parts) > 3 {
			if m := mailpkgRe.FindStringSubmatch(parts[3]); m != nil {
				ws = accounts.WorkspaceByID(m[1])
			}
		}
	}

	c := &api.Ctx{R: r, W: w, URL: u, User: user, Token: token, Query: api.ParseQuery(u.RawQuery), Params: map[string]string{}, Lang: lang, Route: route}
	for i, k := range route.Keys {
		v, err := util.DecodeURIComponent(match[i])
		if err != nil {
			panic(err) // URIError in Node: 500
		}
		c.Params[k] = v
	}
	var out any
	if ws != nil {
		c.WS = accounts.Scope(ws)
		c.WS.Locking = true
		defer c.WS.Release() // after the history (below): its author is this request's
		func() {
			// The inventory's history: what the request changed in the items is written at its end, with its author
			// (history: api.AfterWrite).
			defer func() {
				if r.Method != "GET" {
					for _, h := range api.AfterWriteHooks() {
						func() {
							defer func() {
								if e := recover(); e != nil {
									log.Printf("After-write hook failed: %v", e)
								}
							}()
							h(c)
						}()
					}
				}
			}()
			out = handle(c)
		}()
	} else {
		out = handle(c)
	}
	usage.NoteRequest(r, user, token, route, u.Path, bearer != "") // usage: only what went through
	if r.Method != "GET" && !route.Quiet {
		var by any = events.Omit
		if user != nil {
			by = user.ID
		}
		var wsID int64
		if route.WS && ws != nil {
			wsID = ws.Int("id")
		}
		events.Bump(by, wsID)
	}
	if w.sent() {
		return
	}
	switch {
	case out == nil:
		w.WriteHeader(204)
	case out == api.JSONNull:
		util.SendJSON(w, r, 200, nil)
	default:
		util.SendJSON(w, r, 200, out)
	}
}

// handle runs the route's handler after the Before hooks (agents: links, approvals), unless one of them answered.
func handle(c *api.Ctx) any {
	for _, h := range api.BeforeHooks() {
		if h(c) {
			return nil
		}
	}
	return c.Route.Handler(c)
}

// sendError answers a failed request: an HttpError with its status and message, a constraint failure of SQLite as
// 409, anything else as 500 (logged, not described to the client). Messages are translated into the request's
// language.
func sendError(w *recorder, r *http.Request, lang string, e any) {
	status, message := 500, ""
	var vars map[string]any
	known := false
	err, _ := e.(error)
	var he *util.HttpError
	if errors.As(err, &he) {
		status, message, vars, known = he.Status, he.Message, he.Vars, true
	} else if err != nil && db.IsConstraint(err) {
		status, message = 409, "Conflict with existing data"
	}
	// Unexpected errors (not an HttpError) are logged and not described to the client; the 5xx thrown on purpose
	// (e.g. 502 for a site that does not answer) keep their message.
	if status >= 500 && !known {
		log.Printf("%s %s %v\n%s", r.Method, r.RequestURI, e, debug.Stack())
		message = "Internal server error"
	}
	if w.sent() {
		// The answer had started: Node destroys the connection.
		panic(http.ErrAbortHandler)
	}
	// Headers the handler had already set stay (Node's writeHead merges them), as Set-Cookie does.
	util.SendJSON(w, r, status, map[string]any{"error": i18n.TrIn(lang, message, vars)})
}
