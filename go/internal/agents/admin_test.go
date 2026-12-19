package agents_test

import (
	"fmt"
	"strings"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/agents"
)

// accessBy is the latest access log event of the account (by username: it stays when the account goes): the event
// and who did it (0 = the account itself).
func accessBy(t *testing.T, username string) (string, int64) {
	t.Helper()
	r := accounts.Acc.Get("SELECT event, by_id FROM access_log WHERE username = ? ORDER BY id DESC LIMIT 1", username)
	return r.Str("event"), r.Int("by_id")
}

// notes are the titles of the person's notifications, newest first.
func notes(uid int64) []string {
	var out []string
	for _, r := range accounts.Acc.All("SELECT title FROM notifications WHERE user_id = ? ORDER BY id DESC", uid) {
		out = append(out, r.Str("title"))
	}
	return out
}

func agentIn(list any, id int64) map[string]any {
	for _, a := range list.([]any) {
		if m := a.(map[string]any); m["id"] == float64(id) {
			return m
		}
	}
	return nil
}

// All agents: a workspace admin sees every agent with its tokens and owner, pauses it, revokes its tokens, reads its
// log, deletes it; never makes a token for it, changes what it may do or sees its owner's board.
func TestAdminWatchesEveryAgent(t *testing.T) {
	w := newWorld(t)
	fbID, _ := w.agent(t, w.fede, "fedebot", nil)
	mbID, mb := w.agent(t, w.marco, "marcobot", nil)
	_, named := w.marco.Obj("POST", fmt.Sprintf("/api/agents/%d/tokens", mbID), map[string]any{"name": "Organizer app on lab-pc"})
	runner := w.s.WithToken(named["token"].(string))
	expect(t, "marcobot works", status(t, mb, "GET", "/api/me", nil), 200)

	// The list: the admin has everyone's tokens and owners, not their policies; a member's list stays as it was.
	_, list := w.fede.JSON("GET", "/api/agents", nil)
	m := agentIn(list, mbID)
	if m == nil || len(m["tokens"].([]any)) != 2 || m["policy"] != nil || m["perms"] != nil {
		t.Errorf("marcobot for the admin: %v", m)
	}
	if o, _ := m["owner"].(map[string]any); o == nil || o["username"] != "marco" || o["member"] != true {
		t.Errorf("marcobot's owner: %v", m["owner"])
	}
	_, list = w.marco.JSON("GET", "/api/agents", nil)
	if f := agentIn(list, fbID); f == nil || f["tokens"] != nil || f["owner"] != nil || f["policy"] != nil {
		t.Errorf("fedebot for a member: %v", f)
	}

	// A member: none of it on someone else's agent.
	for _, r := range [][2]string{
		{"GET", fmt.Sprintf("/api/agents/%d/tokens", fbID)}, {"GET", fmt.Sprintf("/api/agents/%d/log", fbID)},
		{"DELETE", fmt.Sprintf("/api/agents/%d/tokens/1", fbID)}, {"DELETE", fmt.Sprintf("/api/agents/%d", fbID)},
	} {
		expect(t, "a member: "+r[0]+" "+r[1], status(t, w.marco, r[0], r[1], nil), 403)
	}
	expect(t, "a member pauses", status(t, w.marco, "PATCH", fmt.Sprintf("/api/agents/%d", fbID), map[string]any{"paused": true}), 403)

	// The admin reads its tokens and its log.
	st, toks := w.fede.JSON("GET", fmt.Sprintf("/api/agents/%d/tokens", mbID), nil)
	if st != 200 || len(toks.([]any)) != 2 {
		t.Errorf("its tokens for the admin: %d %v", st, toks)
	}
	expect(t, "its log for the admin", status(t, w.fede, "GET", fmt.Sprintf("/api/agents/%d/log", mbID), nil), 200)

	// Never what would let the admin act as it, or change what it may do.
	path := fmt.Sprintf("/api/agents/%d", mbID)
	expect(t, "a named token", status(t, w.fede, "POST", path+"/tokens", map[string]any{"name": "x"}), 403)
	expect(t, "a new token", status(t, w.fede, "POST", path+"/token", nil), 403)
	for _, b := range []map[string]any{
		{"policy": map[string]any{"scope": "own"}}, {"name": "x"}, {"description": "x"}, {"vendor": "codex"}, {"paused": true, "name": "x"},
	} {
		expect(t, fmt.Sprintf("the admin patches %v", b), status(t, w.fede, "PATCH", path, b), 403)
	}
	expect(t, "a link for it", status(t, w.fede, "POST", "/api/agent-links", map[string]any{"agent_id": mbID, "peer_kind": "person", "peer_id": w.fedeID}), 403)
	if a := agents.Load(mbID); a.Name != "Marcobot" || a.Paused || a.Policy.Scope != "owner" {
		t.Errorf("marcobot changed: %+v", a)
	}
	// Nor its owner's board.
	_, mt := w.marco.Obj("POST", "/api/agent-tasks", map[string]any{"title": "sort the drawings", "agent_id": mbID})
	expect(t, "marco's task for the admin", status(t, w.fede, "GET", fmt.Sprintf("/api/agent-tasks/%v", mt["id"]), nil), 404)
	_, board := w.fede.JSON("GET", "/api/agent-tasks", nil)
	if l, _ := board.([]any); len(l) != 0 {
		t.Errorf("the admin's board: %v", board)
	}

	// Pause: done, in the access log with the admin, told to its owner; the answer without its policy.
	st, v := w.fede.Obj("PATCH", path, map[string]any{"paused": true})
	if st != 200 || v["paused"] != true || v["policy"] != nil {
		t.Errorf("the admin pauses: %d %v", st, v)
	}
	if !agents.Load(mbID).Paused {
		t.Error("not paused")
	}
	if ev, by := accessBy(t, "marcobot"); ev != "agent_paused" || by != w.fedeID {
		t.Errorf("access log: %s by %d", ev, by)
	}
	if n := notes(w.marcoID); len(n) == 0 || !strings.Contains(n[0], "paused your agent Marcobot") {
		t.Errorf("marco's notifications: %v", n)
	}
	// Its owner resumes it: logged without by, nobody told.
	before := len(notes(w.marcoID))
	expect(t, "marco resumes", status(t, w.marco, "PATCH", path, map[string]any{"paused": false}), 200)
	if ev, by := accessBy(t, "marcobot"); ev != "agent_resumed" || by != 0 {
		t.Errorf("access log: %s by %d", ev, by)
	}
	if len(notes(w.marcoID)) != before {
		t.Error("marco told of his own resume")
	}

	// Revoke one token: it stops, the other works.
	expect(t, "the admin revokes", status(t, w.fede, "DELETE", fmt.Sprintf("%s/tokens/%v", path, named["id"]), nil), 204)
	expect(t, "the revoked token", status(t, runner, "GET", "/api/me", nil), 401)
	expect(t, "the other token", status(t, mb, "GET", "/api/me", nil), 200)
	if ev, by := accessBy(t, "marcobot"); ev != "token_revoked" || by != w.fedeID {
		t.Errorf("access log: %s by %d", ev, by)
	}
	if n := notes(w.marcoID); !strings.Contains(n[0], `revoked the token "Organizer app on lab-pc" of your agent Marcobot`) {
		t.Errorf("marco's notifications: %v", n)
	}

	// Delete: its tokens stop, its owner is told.
	m2ID, m2 := w.agent(t, w.marco, "marcobot2", nil)
	expect(t, "the admin deletes marcobot", status(t, w.fede, "DELETE", path, nil), 204)
	expect(t, "marcobot's token", status(t, mb, "GET", "/api/me", nil), 401)
	if ev, by := accessBy(t, "marcobot"); ev != "agent_deleted" || by != w.fedeID {
		t.Errorf("access log: %s by %d", ev, by)
	}
	if n := notes(w.marcoID); !strings.Contains(n[0], "deleted your agent Marcobot") {
		t.Errorf("marco's notifications: %v", n)
	}

	// An agent whose owner left: still listed (owner not a member), the admin deletes it, nobody is told.
	expect(t, "marco leaves", status(t, w.marco, "POST", "/api/workspaces/1/leave", nil), 204)
	_, list = w.fede.JSON("GET", "/api/agents", nil)
	if o, _ := agentIn(list, m2ID)["owner"].(map[string]any); o == nil || o["member"] != false || o["username"] != "marco" {
		t.Errorf("the owner who left: %v", agentIn(list, m2ID))
	}
	before = len(notes(w.marcoID))
	expect(t, "the admin deletes it", status(t, w.fede, "DELETE", fmt.Sprintf("/api/agents/%d", m2ID), nil), 204)
	expect(t, "its token", status(t, m2, "GET", "/api/me", nil), 401)
	if len(notes(w.marcoID)) != before {
		t.Error("told after leaving")
	}
	if ev, by := accessBy(t, "marcobot2"); ev != "agent_deleted" || by != w.fedeID {
		t.Errorf("access log: %s by %d", ev, by)
	}
}
