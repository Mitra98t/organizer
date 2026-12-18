package mcp_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"

	_ "organizer/internal/agents"
	"organizer/internal/apitest"
	_ "organizer/internal/chat"
	_ "organizer/internal/contacts"
	_ "organizer/internal/core"
	_ "organizer/internal/documents"
	_ "organizer/internal/entries"
	_ "organizer/internal/history"
	_ "organizer/internal/mail"
	_ "organizer/internal/mcp"
	_ "organizer/internal/notifications"
	_ "organizer/internal/thunderbird"
	_ "organizer/internal/tokens"
	_ "organizer/internal/workspaces"
)

// ---------- a small MCP client over apitest ----------

// mc speaks MCP to the test server: legacy (initialize, a session) or modern (per-request _meta and headers).
type mc struct {
	t      *testing.T
	c      *apitest.Client
	modern bool
	sess   string
	ver    string
	n      int
}

// send posts one JSON-RPC message with the headers its era needs: the HTTP status, the response (a JSON object, or
// the last message of an SSE stream) and the headers.
func (m *mc) send(msg map[string]any, extra ...map[string]string) (int, map[string]any, http.Header) {
	m.t.Helper()
	h := map[string]string{"Accept": "application/json, text/event-stream", "X-Requested-With": ""}
	if m.modern {
		params, _ := msg["params"].(map[string]any)
		if params == nil {
			params = map[string]any{}
			msg["params"] = params
		}
		meta, _ := params["_meta"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			params["_meta"] = meta
		}
		meta["io.modelcontextprotocol/protocolVersion"] = m.ver
		meta["io.modelcontextprotocol/clientCapabilities"] = map[string]any{}
		h["MCP-Protocol-Version"] = m.ver
		h["Mcp-Method"], _ = msg["method"].(string)
		if n, ok := params["name"].(string); ok {
			h["Mcp-Name"] = n
		} else if u, ok := params["uri"].(string); ok {
			h["Mcp-Name"] = u
		}
	} else if m.sess != "" {
		h["Mcp-Session-Id"] = m.sess
		h["MCP-Protocol-Version"] = m.ver
	}
	for _, e := range extra {
		for k, v := range e {
			h[k] = v
		}
	}
	res := m.c.Do("POST", "/mcp", msg, h)
	defer res.Body.Close()
	return res.StatusCode, readAnswer(m.t, res), res.Header
}

func readAnswer(t *testing.T, res *http.Response) map[string]any {
	t.Helper()
	var out map[string]any
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var v map[string]any
				json.Unmarshal([]byte(d), &v)
				if _, isResp := v["id"]; isResp {
					out = v
				}
			}
		}
		return out
	}
	data, _ := io.ReadAll(res.Body)
	if len(data) > 0 {
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("not JSON (%d): %s", res.StatusCode, data)
		}
	}
	return out
}

// rpc sends a request and expects a result.
func (m *mc) rpc(method string, params map[string]any) map[string]any {
	m.t.Helper()
	m.n++
	msg := map[string]any{"jsonrpc": "2.0", "id": m.n, "method": method}
	if params != nil {
		msg["params"] = params
	}
	st, v, _ := m.send(msg)
	if st != 200 || v["error"] != nil {
		m.t.Fatalf("%s: %d %v", method, st, v)
	}
	r, _ := v["result"].(map[string]any)
	return r
}

// tool calls a tool: its structured result (or the JSON of its text) and whether it is an error.
func (m *mc) tool(name string, args map[string]any) (map[string]any, bool) {
	m.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	r := m.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	var out map[string]any
	if sc, ok := r["structuredContent"].(map[string]any); ok {
		out = sc
	} else {
		text := apitest.Path(r, "content", 0, "text").(string)
		json.Unmarshal([]byte(text), &out)
	}
	return out, r["isError"] == true
}

// ok calls a tool that must work.
func (m *mc) ok(name string, args map[string]any) map[string]any {
	m.t.Helper()
	out, isErr := m.tool(name, args)
	if isErr {
		m.t.Fatalf("%s %v: %v", name, args, out)
	}
	return out
}

// refused calls a tool that must fail: its error.
func (m *mc) refused(name string, args map[string]any) string {
	m.t.Helper()
	out, isErr := m.tool(name, args)
	if !isErr {
		m.t.Fatalf("%s %v went through: %v", name, args, out)
	}
	s, _ := out["error"].(string)
	return s
}

func (m *mc) toolNames() []string {
	m.t.Helper()
	var out []string
	for _, x := range m.rpc("tools/list", nil)["tools"].([]any) {
		out = append(out, x.(map[string]any)["name"].(string))
	}
	sort.Strings(out)
	return out
}

// legacy opens a session as a 2025 client does.
func legacy(t *testing.T, c *apitest.Client, version string) *mc {
	t.Helper()
	m := &mc{t: t, c: c, ver: version}
	st, v, h := m.send(map[string]any{"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": map[string]any{
		"protocolVersion": version, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"}}})
	if st != 200 || h.Get("Mcp-Session-Id") == "" {
		t.Fatalf("initialize: %d %v", st, v)
	}
	m.sess, m.ver = h.Get("Mcp-Session-Id"), apitest.Path(v, "result", "protocolVersion").(string)
	if st, _, _ := m.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); st != 202 {
		t.Fatalf("initialized: %d", st)
	}
	return m
}

func modern(t *testing.T, c *apitest.Client) *mc {
	return &mc{t: t, c: c, modern: true, ver: "2026-07-28"}
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---------- the world ----------

type world struct {
	s              *apitest.Server
	fede, marco    *apitest.Client
	fedeID, marcoI int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	marco := s.Register(inv["code"].(string), "marco", "marco-password")
	w := &world{s: s, fede: fede, marco: marco}
	_, me := fede.Obj("GET", "/api/me", nil)
	w.fedeID = int64(apitest.Path(me, "user", "id").(float64))
	_, me = marco.Obj("GET", "/api/me", nil)
	w.marcoI = int64(apitest.Path(me, "user", "id").(float64))
	return w
}

// agent makes an agent of c's: its id and a client with its token.
func (w *world) agent(t *testing.T, c *apitest.Client, username string, policy map[string]any) (int64, *apitest.Client) {
	t.Helper()
	body := map[string]any{"username": username, "name": username, "description": "helps with " + username, "vendor": "claude"}
	if policy != nil {
		body["policy"] = policy
	}
	st, v := c.Obj("POST", "/api/agents", body)
	if st != 200 {
		t.Fatalf("new agent %s: %d %v", username, st, v)
	}
	return int64(apitest.Path(v, "agent", "id").(float64)), w.s.WithToken(v["token"].(string))
}

// token is a person's own API token.
func (w *world) token(t *testing.T, c *apitest.Client) *apitest.Client {
	t.Helper()
	_, v := c.Obj("POST", "/api/tokens", map[string]any{"name": "assistant"})
	return w.s.WithToken(v["token"].(string))
}

// ---------- the transport ----------

func TestLegacySession(t *testing.T) {
	w := newWorld(t)
	tok := w.token(t, w.fede)
	m := legacy(t, tok, "2025-06-18")
	if m.ver != "2025-06-18" {
		t.Errorf("negotiated %s", m.ver)
	}
	if r := m.rpc("ping", nil); len(r) != 0 {
		t.Errorf("ping: %v", r)
	}
	// An unknown version: the server's newest legacy one.
	if o := legacy(t, tok, "2024-01-01"); o.ver != "2025-11-25" {
		t.Errorf("unknown version → %s", o.ver)
	}
	// Without a session, with someone else's, unknown: refused.
	bare := &mc{t: t, c: tok}
	if st, v, _ := bare.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); st != 400 || apitest.Path(v, "error", "code") != -32020.0 {
		t.Errorf("no session, no version: %d %v", st, v)
	}
	if st, _, _ := (&mc{t: t, c: tok, sess: "nope", ver: "2025-06-18"}).send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); st != 404 {
		t.Errorf("unknown session: %d", st)
	}
	marcoTok := w.token(t, w.marco)
	if st, _, _ := (&mc{t: t, c: marcoTok, sess: m.sess, ver: m.ver}).send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); st != 404 {
		t.Errorf("someone else's session: %d", st)
	}
	// Errors travel in a 200: an unknown method, an unknown tool.
	if st, v, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "prompts/list"}); st != 200 || apitest.Path(v, "error", "code") != -32601.0 {
		t.Errorf("unknown method: %d %v", st, v)
	}
	if st, v, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/call", "params": map[string]any{"name": "nope"}}); st != 200 || apitest.Path(v, "error", "code") != -32602.0 {
		t.Errorf("unknown tool: %d %v", st, v)
	}
	if st, _, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "ping"}, map[string]string{"MCP-Protocol-Version": "1999-01-01"}); st != 400 {
		t.Errorf("a version header the server does not have: %d", st)
	}
	// Not JSON-RPC, not JSON.
	if res := tok.Do("POST", "/mcp", "{nope", map[string]string{"Mcp-Session-Id": m.sess}); res.StatusCode != 400 {
		t.Errorf("parse error: %d", res.StatusCode)
	}
	// A batch (2025-03-26).
	res := tok.Do("POST", "/mcp", []map[string]any{{"jsonrpc": "2.0", "id": 1, "method": "ping"}, {"jsonrpc": "2.0", "id": 2, "method": "tools/list"}},
		map[string]string{"Mcp-Session-Id": m.sess})
	var batch []any
	json.NewDecoder(res.Body).Decode(&batch)
	res.Body.Close()
	if len(batch) != 2 {
		t.Errorf("batch: %v", batch)
	}
	// No stream of the server's own; the session ends with DELETE.
	if res := tok.Do("GET", "/mcp", nil, map[string]string{"Accept": "text/event-stream", "Mcp-Session-Id": m.sess}); res.StatusCode != 405 {
		t.Errorf("GET: %d", res.StatusCode)
	}
	if res := tok.Do("DELETE", "/mcp", nil, map[string]string{"Mcp-Session-Id": m.sess}); res.StatusCode != 204 {
		t.Errorf("DELETE: %d", res.StatusCode)
	}
	if st, _, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); st != 404 {
		t.Errorf("after DELETE: %d", st)
	}
}

func TestOnlyWithAToken(t *testing.T) {
	w := newWorld(t)
	// The app's session (even with the app's header): no.
	res := w.fede.Do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "server/discover"})
	if res.StatusCode != 401 {
		t.Errorf("with the cookie: %d", res.StatusCode)
	}
	res.Body.Close()
	if res := w.s.Anon().Do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, map[string]string{"X-Requested-With": ""}); res.StatusCode != 403 && res.StatusCode != 401 {
		t.Errorf("anonymous: %d", res.StatusCode)
	}
	if res := w.s.WithToken("org_nope").Do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); res.StatusCode != 401 {
		t.Errorf("a wrong token: %d", res.StatusCode)
	}
	// A page of another site.
	m := modern(t, w.token(t, w.fede))
	if st, _, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, map[string]string{"Origin": "https://evil.example"}); st != 403 {
		t.Errorf("foreign origin: %d", st)
	}
}

func TestModern(t *testing.T) {
	w := newWorld(t)
	tok := w.token(t, w.fede)
	m := modern(t, tok)
	d := m.rpc("server/discover", nil)
	if d["resultType"] != "complete" || !strings.Contains(fmt.Sprint(d["supportedVersions"]), "2026-07-28") || apitest.Path(d, "_meta", "io.modelcontextprotocol/serverInfo", "name") != "organizer" {
		t.Errorf("discover: %v", d)
	}
	if r := m.rpc("tools/list", nil); r["resultType"] != "complete" || len(r["tools"].([]any)) < 20 || r["cacheScope"] != "private" || r["ttlMs"] == nil {
		t.Errorf("tools/list: %d tools", len(r["tools"].([]any)))
	}
	out := m.ok("whoami", nil)
	if apitest.Path(out, "you", "username") != "fede" || apitest.Path(out, "you", "kind") != "person" {
		t.Errorf("whoami: %v", out)
	}
	call := map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "whoami", "arguments": map[string]any{}}}
	for what, h := range map[string]map[string]string{
		"version header missing":  {"MCP-Protocol-Version": ""},
		"version header mismatch": {"MCP-Protocol-Version": "2025-11-25"},
		"method header mismatch":  {"Mcp-Method": "tools/list"},
		"name header mismatch":    {"Mcp-Name": "inbox"},
		"name header missing":     {"Mcp-Name": ""},
	} {
		if st, v, _ := m.send(call, h); st != 400 || apitest.Path(v, "error", "code") != -32020.0 {
			t.Errorf("%s: %d %v", what, st, v)
		}
	}
	if st, _, _ := m.send(call, map[string]string{"Mcp-Name": "=?base64?d2hvYW1p?="}); st != 200 {
		t.Errorf("a base64 name: %d", st)
	}
	old := &mc{t: t, c: tok, modern: true, ver: "2099-01-01"}
	if st, v, _ := old.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); st != 400 || apitest.Path(v, "error", "code") != -32022.0 ||
		!strings.Contains(fmt.Sprint(apitest.Path(v, "error", "data", "supported")), "2025-11-25") {
		t.Errorf("unsupported version: %d %v", st, v)
	}
	if st, v, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "nope/nope"}); st != 404 || apitest.Path(v, "error", "code") != -32601.0 {
		t.Errorf("unknown method: %d %v", st, v)
	}
	if st, v, _ := m.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}}); st != 400 {
		t.Errorf("initialize with modern metadata: %d %v", st, v)
	}
	// Without the client's capabilities: invalid params.
	res := tok.Do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping", "params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"}}},
		map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "ping"})
	if v := readAnswer(t, res); res.StatusCode != 400 || apitest.Path(v, "error", "code") != -32602.0 {
		t.Errorf("no capabilities: %d %v", res.StatusCode, v)
	}
	res.Body.Close()
	// A notification: 202.
	if st, _, _ := m.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{}}); st != 202 {
		t.Errorf("notification: %d", st)
	}
	// No session: none given, none asked for.
	if _, _, h := m.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); h.Get("Mcp-Session-Id") != "" {
		t.Error("a session id in the modern protocol")
	}
}
