// Package mcp: the remote MCP server (docs/design/AGENTS.md, "MCP server"): what an agent (Claude Code, Codex, Qwen
// Code, Gemini CLI, a script) uses to work in Organizer with its token, and what a person's own assistant uses with
// the person's token.
//
// Transport: Streamable HTTP on one endpoint, /mcp (api.MCP_PATH), a route of the API router like the others: the
// Bearer token decides the person or the agent and the workspace, the agents' guard narrows an agent's permissions,
// the request runs in its workspace (c.WS) and the inventory's history is written at its end (api.AfterWrite). No
// cookie: a page of another site cannot make the browser call it (CSRF), and no program needs one.
//
// Written by hand rather than with the official Go SDK: the subset is small (JSON-RPC over POST, an answer as JSON
// or as a short SSE stream), and the SDK's handler owns the HTTP exchange and runs the tools in its own goroutines,
// apart from the request — where this server needs them to run: in the router's request, with its user, its
// workspace and its write lock, so that the tools call the other modules exactly as their routes do.
//
// Both eras of the protocol on the same endpoint (versioning.md, "dual-era"):
//   - modern (2026-07-28): no handshake, no session; every request says its version and the client's capabilities
//     in params._meta, mirrored in the MCP-Protocol-Version, Mcp-Method and Mcp-Name headers (checked against the
//     body: 400 HeaderMismatch); server/discover tells the versions; an unknown method is 404;
//   - legacy (2025-03-26 to 2025-11-25): initialize negotiates the version and opens a session (Mcp-Session-Id, in
//     memory: after a restart the client is told 404 and initializes again; DELETE ends it); GET has no stream to
//     give (405): this server never sends anything on its own.
//
// The tools (tools.go and the tools_*.go files) come from one registry; each has its area and action, so that the
// agent's policy filters tools/list and every call in one place (call in tools.go): the policy (agents.ToolAllowed),
// the requests per hour (agents.Spend), the owner's approval (agents.Approve), the log (agents.Log).
package mcp

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"organizer/internal/api"
	"organizer/internal/i18n"
	"organizer/internal/tokens"
	"organizer/internal/util"
)

// MODERN are the stateless versions served (per-request _meta), LEGACY those with initialize and a session; newest
// first.
var (
	MODERN = []string{"2026-07-28"}
	LEGACY = []string{"2025-11-25", "2025-06-18", "2025-03-26"}
)

// SUPPORTED are all of them, as server/discover and the version errors list them.
var SUPPORTED = append(append([]string{}, MODERN...), LEGACY...)

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// JSON-RPC and MCP error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	codeNoSession      = -32001 // legacy: the session is not (or no longer) known
	codeNoResource     = -32002 // legacy only; modern uses codeInvalidParams
	codeHeaderMismatch = -32020
	codeUnsupported    = -32022
)

// maxBody: a request's body, with room for doc_upload's base64 (see MAX_UPLOAD).
const maxBody = 24 << 20

// rpcError is a JSON-RPC error with the HTTP status it goes with (modern requests: 400, 404; legacy: 200).
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
	status  int
}

func (e *rpcError) Error() string { return e.Message }

func fail(status, code int, msg string, data ...any) *rpcError {
	e := &rpcError{Code: code, Message: msg, status: status}
	if len(data) > 0 {
		e.Data = data[0]
	}
	return e
}

// message is a JSON-RPC message from the client.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

func (m *message) isRequest() bool { return len(m.ID) > 0 && m.Method != "" }

// params is the message's params as an object (an absent or non-object params reads as empty).
func (m *message) params() util.Obj {
	var p map[string]any
	if len(m.Params) > 0 {
		json.Unmarshal(m.Params, &p)
	}
	if p == nil {
		p = map[string]any{}
	}
	return util.Obj(p)
}

// meta is params._meta.
func meta(p util.Obj) util.Obj {
	if m, ok := p["_meta"].(map[string]any); ok {
		return util.Obj(m)
	}
	return util.Obj{}
}

const metaVersion = "io.modelcontextprotocol/protocolVersion"

// ---------- sessions (legacy) ----------

// session is what initialize opened: whose (the token: another token never uses it), which version.
type session struct {
	id      string
	user    int64
	token   int64
	version string
	client  string
	last    time.Time
}

var (
	sessMu   sync.Mutex
	sessions = map[string]*session{}
)

// SESSION_IDLE: a session nobody used for this long is forgotten (the client initializes again).
const SESSION_IDLE = 24 * time.Hour

func newSession(c *api.Ctx, version, client string) *session {
	b := make([]byte, 16)
	rand.Read(b)
	s := &session{id: hex.EncodeToString(b), user: c.User.ID, token: c.User.APIToken, version: version, client: client, last: time.Now()}
	sessMu.Lock()
	defer sessMu.Unlock()
	for id, x := range sessions {
		if time.Since(x.last) > SESSION_IDLE {
			delete(sessions, id)
		}
	}
	sessions[s.id] = s
	return s
}

// sessionOf is the request's session (nil, err when missing, unknown or someone else's).
func sessionOf(c *api.Ctx) (*session, *rpcError) {
	id := c.Header("Mcp-Session-Id")
	if id == "" {
		return nil, nil
	}
	sessMu.Lock()
	defer sessMu.Unlock()
	s := sessions[id]
	if s == nil || s.user != c.User.ID || s.token != c.User.APIToken || time.Since(s.last) > SESSION_IDLE {
		return nil, fail(404, codeNoSession, "Session not found: initialize again")
	}
	s.last = time.Now()
	return s, nil
}

// dropSessions forgets the sessions opened with a token (revoked).
func dropSessions(userID, tokenID int64) {
	sessMu.Lock()
	defer sessMu.Unlock()
	for id, s := range sessions {
		if s.user == userID && s.token == tokenID {
			delete(sessions, id)
		}
	}
}

// ---------- the endpoint ----------

func init() {
	api.Route("POST", api.MCP_PATH, post, api.Quiet)
	// No stream of the server's own (legacy GET): it never sends anything unasked.
	api.Route("GET", api.MCP_PATH, func(c *api.Ctx) any {
		if refuse(c) {
			return nil
		}
		c.W.Header().Set("Allow", "POST, DELETE")
		util.SendJSON(c.W, c.R, 405, rpcBody(nil, fail(405, codeInvalidRequest, "Method not allowed: this server sends nothing on its own (POST only)")))
		return nil
	}, api.Quiet)
	// A legacy client ends its session.
	api.Route("DELETE", api.MCP_PATH, func(c *api.Ctx) any {
		if refuse(c) {
			return nil
		}
		if c.Header("Mcp-Session-Id") == "" {
			c.W.Header().Set("Allow", "POST")
			util.SendJSON(c.W, c.R, 405, rpcBody(nil, fail(405, codeInvalidRequest, "Method not allowed: there is no session to end")))
			return nil
		}
		if _, err := sessionOf(c); err != nil {
			util.SendJSON(c.W, c.R, err.status, rpcBody(nil, err))
			return nil
		}
		sessMu.Lock()
		delete(sessions, c.Header("Mcp-Session-Id"))
		sessMu.Unlock()
		return nil
	}, api.Quiet)
	tokens.OnRevoke(dropSessions)
}

// refuse answers the requests the endpoint does not take: with the session cookie (a token is needed: CSRF), from
// a page of another site (Origin: DNS rebinding).
func refuse(c *api.Ctx) bool {
	if c.Token != "" || c.User.APIToken == 0 {
		util.SendJSON(c.W, c.R, 401, rpcBody(nil, fail(401, codeInvalidRequest, "The MCP server takes a token: Authorization: Bearer org_…")))
		return true
	}
	if o := c.Header("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || !strings.EqualFold(u.Host, c.R.Host) {
			util.SendJSON(c.W, c.R, 403, rpcBody(nil, fail(403, codeInvalidRequest, "Forbidden origin")))
			return true
		}
	}
	return false
}

func rpcBody(id json.RawMessage, err *rpcError) map[string]any {
	out := map[string]any{"jsonrpc": "2.0", "error": err}
	if len(id) > 0 {
		out["id"] = id
	}
	return out
}

func rpcResult(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

// exchange is one POST: who, which era, and how the answer goes (JSON, or an SSE stream once a tool waits).
type exchange struct {
	c       *api.Ctx
	modern  bool
	version string
	sess    *session
	batch   bool
	sse     bool // the client takes an SSE answer
	started bool // the SSE stream has started (headers sent)
	mu      sync.Mutex
}

func post(c *api.Ctx) any {
	if refuse(c) {
		return nil
	}
	x := &exchange{c: c, sse: strings.Contains(c.Header("Accept"), "text/event-stream")}
	data := api.ReadBody(c.R, maxBody)
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var list []message
		if err := json.Unmarshal(trimmed, &list); err != nil {
			x.reply(400, rpcBody(nil, fail(400, codeParse, "Parse error")))
			return nil
		}
		x.postBatch(list)
		return nil
	}
	var m message
	if err := json.Unmarshal(trimmed, &m); err != nil {
		x.reply(400, rpcBody(nil, fail(400, codeParse, "Parse error")))
		return nil
	}
	if m.JSONRPC != "2.0" || (m.Method == "" && len(m.Result) == 0 && len(m.Error) == 0) {
		x.reply(400, rpcBody(m.ID, fail(400, codeInvalidRequest, "Invalid request: not JSON-RPC 2.0")))
		return nil
	}
	if err := x.era(&m); err != nil {
		x.reply(err.status, rpcBody(m.ID, err))
		return nil
	}
	if !m.isRequest() {
		// A notification (initialized, cancelled…) or a response: taken, nothing to answer.
		c.W.WriteHeader(202)
		return nil
	}
	result, err := x.handle(&m)
	if err != nil {
		status := err.status
		if !x.modern && status != 404 {
			status = 200 // legacy: JSON-RPC errors travel in a 200
		}
		x.reply(status, rpcBody(m.ID, err))
		return nil
	}
	x.reply(200, rpcResult(m.ID, result))
	return nil
}

// postBatch: JSON-RPC batches (legacy sessions only: the 2025-03-26 revision allowed them; later ones did not).
func (x *exchange) postBatch(list []message) {
	if len(list) == 0 {
		x.reply(400, rpcBody(nil, fail(400, codeInvalidRequest, "Invalid request: an empty batch")))
		return
	}
	s, err := sessionOf(x.c)
	if err != nil {
		x.reply(err.status, rpcBody(nil, err))
		return
	}
	if s == nil {
		x.reply(400, rpcBody(nil, fail(400, codeInvalidRequest, "Batches only within a session (protocol 2025-03-26)")))
		return
	}
	x.sess, x.version, x.batch = s, s.version, true
	out := []any{}
	for i := range list {
		m := &list[i]
		if !m.isRequest() {
			continue
		}
		if m.Method == "initialize" {
			out = append(out, rpcBody(m.ID, fail(200, codeInvalidRequest, "initialize cannot be in a batch")))
			continue
		}
		result, err := x.handle(m)
		if err != nil {
			out = append(out, rpcBody(m.ID, err))
		} else {
			out = append(out, rpcResult(m.ID, result))
		}
	}
	if len(out) == 0 {
		x.c.W.WriteHeader(202)
		return
	}
	x.reply(200, out)
}

// era decides how the message is served and checks what that era asks of it.
func (x *exchange) era(m *message) *rpcError {
	c := x.c
	p := m.params()
	bodyV, _ := meta(p)[metaVersion].(string)
	headerV := c.Header("MCP-Protocol-Version")
	if bodyV != "" || has(MODERN, headerV) || m.Method == "server/discover" {
		x.modern = true
		return x.checkModern(m, p, bodyV, headerV)
	}
	if m.Method == "initialize" {
		return nil
	}
	s, err := sessionOf(c)
	if err != nil {
		return err
	}
	if s == nil {
		if !m.isRequest() {
			return nil // a stray notification: nothing to do with it
		}
		// Neither era: name both, so that any client can tell what to send.
		return fail(400, codeHeaderMismatch, fmt.Sprintf("Missing protocol version: send MCP-Protocol-Version and params._meta[%q] (%s), or initialize first (%s)",
			metaVersion, strings.Join(MODERN, ", "), strings.Join(LEGACY, ", ")), map[string]any{"supported": SUPPORTED})
	}
	if headerV != "" && !has(LEGACY, headerV) {
		return fail(400, codeInvalidRequest, "Unsupported protocol version: "+headerV, map[string]any{"supported": LEGACY, "requested": headerV})
	}
	x.sess, x.version = s, s.version
	return nil
}

// checkModern: the per-request metadata and its headers (streamable-http.md, "Server Validation").
func (x *exchange) checkModern(m *message, p util.Obj, bodyV, headerV string) *rpcError {
	if !m.isRequest() {
		return nil
	}
	mt := meta(p)
	if bodyV == "" {
		return fail(400, codeInvalidParams, fmt.Sprintf("Invalid params: _meta[%q] is required", metaVersion))
	}
	if _, ok := mt["io.modelcontextprotocol/clientCapabilities"].(map[string]any); !ok {
		return fail(400, codeInvalidParams, `Invalid params: _meta["io.modelcontextprotocol/clientCapabilities"] is required`)
	}
	if headerV == "" {
		return fail(400, codeHeaderMismatch, "Header mismatch: MCP-Protocol-Version is missing")
	}
	if headerV != bodyV {
		return fail(400, codeHeaderMismatch, fmt.Sprintf("Header mismatch: MCP-Protocol-Version %q does not match the body's %q", headerV, bodyV))
	}
	if !has(MODERN, bodyV) {
		return fail(400, codeUnsupported, "Unsupported protocol version", map[string]any{"supported": SUPPORTED, "requested": bodyV})
	}
	if h := x.c.Header("Mcp-Method"); h != m.Method {
		return fail(400, codeHeaderMismatch, fmt.Sprintf("Header mismatch: Mcp-Method %q does not match the body's %q", h, m.Method))
	}
	name := ""
	switch m.Method {
	case "tools/call", "prompts/get":
		name, _ = p["name"].(string)
	case "resources/read":
		name, _ = p["uri"].(string)
	default:
		x.version = bodyV
		return nil
	}
	h, ok := headerValue(x.c.Header("Mcp-Name"))
	if !ok || h != name {
		return fail(400, codeHeaderMismatch, fmt.Sprintf("Header mismatch: Mcp-Name does not match the body's %q", name))
	}
	x.version = bodyV
	return nil
}

// headerValue decodes a mirrored header value (=?base64?…?= for what is not plain ASCII).
func headerValue(h string) (string, bool) {
	if strings.HasPrefix(h, "=?base64?") && strings.HasSuffix(h, "?=") && len(h) >= 11 {
		b, err := base64.StdEncoding.DecodeString(h[9 : len(h)-2])
		if err != nil {
			return "", false
		}
		return string(b), true
	}
	return h, h != ""
}

// handle runs one request: its result, or a JSON-RPC error.
func (x *exchange) handle(m *message) (result any, rerr *rpcError) {
	p := m.params()
	defer func() {
		if e := recover(); e != nil {
			if e == http.ErrAbortHandler {
				panic(e)
			}
			if he, ok := e.(*util.HttpError); ok {
				result, rerr = nil, fail(400, codeInvalidParams, i18n.TrIn(x.c.Lang, he.Message, he.Vars))
				return
			}
			log.Printf("MCP %s: %v\n%s", m.Method, e, debug.Stack())
			result, rerr = nil, fail(500, codeInternal, "Internal error")
		}
	}()
	var out map[string]any
	switch m.Method {
	case "initialize":
		if x.modern {
			return nil, fail(400, codeInvalidRequest, "initialize is for the legacy protocol versions ("+strings.Join(LEGACY, ", ")+"): with "+x.version+" there is no handshake")
		}
		out = x.initialize(p)
	case "server/discover":
		out = map[string]any{"supportedVersions": SUPPORTED, "capabilities": capabilities(), "instructions": instructions(x.c)}
	case "ping":
		out = map[string]any{}
	case "tools/list":
		out = map[string]any{"tools": listTools(x.c)}
	case "tools/call":
		out = x.callTool(p)
	case "resources/list":
		out = map[string]any{"resources": []any{}}
	case "resources/templates/list":
		out = map[string]any{"resourceTemplates": resourceTemplates(x.c)}
	case "resources/read":
		uri, _ := p["uri"].(string)
		contents, err := readResource(x, uri)
		if err != nil {
			return nil, err
		}
		out = map[string]any{"contents": contents}
	default:
		status := 200
		if x.modern {
			status = 404
		}
		return nil, fail(status, codeNoMethod, "Method not found: "+m.Method)
	}
	if x.modern {
		out["resultType"] = "complete"
		// Caching hints, required on these (caching.md): always private (what is listed is the caller's, by their
		// policy or permissions); a minute for the lists, so that a change of policy shows soon; reads not at all.
		if ttl, ok := TTL[m.Method]; ok {
			out["ttlMs"], out["cacheScope"] = ttl, "private"
		}
		mt, _ := out["_meta"].(map[string]any)
		if mt == nil {
			mt = map[string]any{}
		}
		mt["io.modelcontextprotocol/serverInfo"] = serverInfo()
		out["_meta"] = mt
	}
	return out, nil
}

// TTL: the caching hints of the modern results that must have them (milliseconds).
var TTL = map[string]int{"server/discover": 3600000, "tools/list": 60000, "resources/list": 60000, "resources/templates/list": 60000, "resources/read": 0}

func serverInfo() map[string]any {
	return map[string]any{"name": "organizer", "title": "Organizer", "version": tokens.Version()}
}

func capabilities() map[string]any {
	return map[string]any{"tools": map[string]any{"listChanged": false}, "resources": map[string]any{}}
}

// initialize (legacy): the version asked for when this server has it, otherwise its newest legacy one; a session.
func (x *exchange) initialize(p util.Obj) map[string]any {
	asked, _ := p["protocolVersion"].(string)
	version := LEGACY[0]
	if has(LEGACY, asked) {
		version = asked
	}
	client := ""
	if ci, ok := p["clientInfo"].(map[string]any); ok {
		client = util.JSString(ci["name"])
	}
	s := newSession(x.c, version, client)
	x.sess, x.version = s, version
	x.c.W.Header().Set("Mcp-Session-Id", s.id)
	return map[string]any{"protocolVersion": version, "capabilities": capabilities(), "serverInfo": serverInfo(), "instructions": instructions(x.c)}
}

// ---------- answering ----------

// reply sends the answer: JSON, or the last event of the SSE stream when one started.
func (x *exchange) reply(status int, body any) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.started {
		x.event(body)
		return
	}
	util.SendJSON(x.c.W, x.c.R, status, body)
}

// event writes one SSE message (called with mu held, the stream started).
func (x *exchange) event(body any) {
	fmt.Fprintf(x.c.W, "event: message\ndata: %s\n\n", util.JSON(body))
	if f, ok := x.c.W.(http.Flusher); ok {
		f.Flush()
	}
}

// keepAlive: a tool still waiting (the inbox's long-poll). With an SSE answer the stream starts (once) and gets a
// progress notification when the client asked for them (progressToken: some clients reset their time limit on
// it), otherwise a comment, so that neither the client nor a proxy takes the silence for a dead connection. With a
// JSON answer there is nothing to send.
func (x *exchange) keepAlive(token any, progress float64, msg string) {
	if !x.sse || x.batch {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.started {
		h := x.c.W.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("X-Accel-Buffering", "no")
		x.c.W.WriteHeader(200)
		x.started = true
	}
	if token != nil {
		x.event(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress",
			"params": map[string]any{"progressToken": token, "progress": progress, "message": msg}})
		return
	}
	fmt.Fprint(x.c.W, ": waiting\n\n")
	if f, ok := x.c.W.(http.Flusher); ok {
		f.Flush()
	}
}
