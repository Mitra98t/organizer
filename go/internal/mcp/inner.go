package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"organizer/internal/agents"
	"organizer/internal/api"
	"organizer/internal/perms"
	"organizer/internal/util"
)

// The tools that change something run the API's own route for it, in this request: the handler is called with a
// Ctx built here (never HTTP to itself), after what the router does before a handler (the route's area, the Before
// hooks: who may talk to whom, mentions, assignments, shares). So an agent's tool call is checked, validated and
// notified exactly as the same request from the app or a script, and the modules need nothing for MCP. The owner's
// approval was asked for the tool call as a whole: the route does not ask again (agents.PreApproved).

// capture keeps what a route writes itself (a file, an error it sent) instead of sending it, up to max bytes.
type capture struct {
	h      http.Header
	status int
	buf    bytes.Buffer
	max    int
	cut    bool
}

var errCut = errors.New("mcp: answer cut")

func (w *capture) Header() http.Header { return w.h }
func (w *capture) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}
func (w *capture) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	room := w.max - w.buf.Len()
	if len(b) > room {
		w.buf.Write(b[:max(room, 0)])
		w.cut = true
		return max(room, 0), errCut
	}
	return w.buf.Write(b)
}
func (w *capture) Flush() {}

// answer is what a route gave: the JSON value it returned (Value) or what it wrote itself (Status, Header, Body).
type answer struct {
	Status int
	Header http.Header
	Body   []byte
	Cut    bool
	Value  any
}

// headers copied from the MCP request to the route's: the language, who and where (the access log, devices).
var passHeaders = []string{"User-Agent", "X-Lang", "Accept-Language", "X-Forwarded-For", "X-Forwarded-Proto", "X-Real-Ip",
	"Cf-Connecting-Ip", "Cf-Ipcountry"}

// route runs the API route for method and target (a path with its query, as a client would send it) with a JSON
// body (nil = none) and gives its JSON answer. A refusal or an error of the route stops the tool (util.Fail), with
// the route's message.
func (x *Call) route(method, target string, body any) any {
	var r io.Reader
	ctype := ""
	if body != nil {
		r = strings.NewReader(util.JSON(body))
		ctype = "application/json"
	}
	a := x.routeRaw(method, target, ctype, r, 4<<20)
	return a.Value
}

// routeRaw runs a route with any body (an upload) and keeps up to max bytes of what it writes itself (a file).
func (x *Call) routeRaw(method, target, ctype string, body io.Reader, max int) *answer {
	u, err := url.Parse(target)
	if err != nil {
		panic(err)
	}
	rd, match := api.Find(method, u.EscapedPath())
	if rd == nil {
		panic("mcp: no route " + method + " " + target)
	}
	if rd.Auth == "admin" && !x.U.IsAdmin {
		util.Fail(403, "Workspace admins only")
	}
	if rd.Area != "" {
		level := rd.Level
		if level == "" {
			level = "write"
			if method == "GET" {
				level = "read"
			}
		}
		perms.AssertCan(x.U.Perms, rd.Area, level)
	}
	if body == nil {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(x.ctx, method, "http://organizer.internal"+target, body)
	if err != nil {
		panic(err)
	}
	for _, h := range passHeaders {
		if v := x.C.R.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.RemoteAddr, req.Host = x.C.R.RemoteAddr, x.C.R.Host
	req = agents.PreApproved(req)
	rec := &capture{h: http.Header{}, max: max}
	c := &api.Ctx{R: req, W: rec, URL: &url.URL{Path: u.EscapedPath(), RawQuery: u.RawQuery}, User: x.U, Query: api.ParseQuery(u.RawQuery),
		Params: map[string]string{}, Lang: x.C.Lang, Route: rd, WS: x.W}
	for i, k := range rd.Keys {
		v, err := util.DecodeURIComponent(match[i])
		if err != nil {
			panic(err)
		}
		c.Params[k] = v
	}
	var out any
	answered := false
	for _, h := range api.BeforeHooks() {
		if h(c) {
			answered = true
			break
		}
	}
	if !answered {
		out = rd.Handler(c)
	}
	if method != "GET" && !rd.Quiet {
		x.wrote = true
	}
	if rec.status != 0 {
		// Written by the route itself: an error it sent as JSON stops the tool like a Fail.
		if rec.status >= 400 {
			var e struct {
				Error string `json:"error"`
			}
			json.Unmarshal(rec.buf.Bytes(), &e)
			if e.Error == "" {
				e.Error = http.StatusText(rec.status)
			}
			util.Fail(rec.status, e.Error)
		}
		return &answer{Status: rec.status, Header: rec.h, Body: rec.buf.Bytes(), Cut: rec.cut}
	}
	a := &answer{Status: 200}
	switch {
	case out == nil:
		a.Status = 204
	case out == api.JSONNull:
	default:
		json.Unmarshal([]byte(util.JSON(out)), &a.Value)
	}
	return a
}

// obj is a route's answer as an object (empty when it was not one).
func obj(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}
