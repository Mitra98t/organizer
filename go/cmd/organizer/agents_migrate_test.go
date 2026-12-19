package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/agents"
	"organizer/internal/apitest"
	"organizer/internal/db"
)

// The bots of a data folder made by the Node server (0.35: bots with settings, access to people's things, a
// scheduled task that ran) become agents when the Go server opens it: owner, policy, links, tasks, the runner's
// file; their tokens keep working, as agents'.
//
// The data folder is a fixture recorded from Node (testdata/node/bots, NODE_GOLDEN=1), with the bot's token and the
// ids in its meta.json.
func TestNodeBotsBecomeAgents(t *testing.T) {
	dir, meta := nodeData(t, "bots", recordNodeBots(t))
	botID, helperID, fedeID, marcoID := meta["bot"].(float64), meta["helper"].(float64), meta["fede"].(float64), meta["marco"].(float64)
	token := meta["token"].(string)
	acc := db.OpenSqlite(filepath.Join(dir, "accounts.db"))
	acc.Exec("UPDATE users SET owner_id = NULL WHERE id = ?", helperID)
	acc.Close()
	// ---------- Go opens it ----------
	srv := apitest.Open(t, dir)
	a := agents.Load(botID)
	if a == nil || a.OwnerID != int64(fedeID) || a.Vendor != "claude" || a.Description != "You check the drawings of the lab." || a.Paused {
		t.Fatalf("claude: %+v", a)
	}
	if p := a.Policy; p.Scope != "owner" || p.MaxPerHour != 50 || !p.NeedsApproval("write") || p.Areas["voci"] != "write" {
		t.Errorf("claude's policy: %+v", p)
	}
	h := agents.Load(helperID)
	if h == nil || h.OwnerID != int64(fedeID) || h.Vendor != "codex-acp" || !h.Paused || h.Policy.NeedsApproval("delete") || h.Policy.Scope != "own" {
		t.Errorf("helper: %+v", h)
	}
	if accounts.Acc.Get("SELECT COUNT(*) AS n FROM users WHERE kind = 'bot'").Int("n") != 0 {
		t.Error("bots left")
	}
	w := accounts.Scope(accounts.WorkspaceByID(1))
	if r := w.Get("SELECT bot, bot_owner FROM users WHERE id = ?", helperID); r.Int("bot_owner") != int64(fedeID) {
		t.Errorf("helper's copy: %v", r)
	}
	// Links: claude ↔ marco (it answered him, and saw his projects: one link), helper ↔ marco (it answered everyone).
	for _, id := range []float64{botID, helperID} {
		l := w.Get("SELECT peer_kind, peer_id, direction, status FROM agent_links WHERE agent_id = ?", id)
		if l == nil || l.Str("peer_kind") != "person" || l.Int("peer_id") != int64(marcoID) || l.Str("status") != "active" || l.Str("direction") != "both" {
			t.Errorf("link of %v: %v", id, l)
		}
		if n := w.Get("SELECT COUNT(*) AS n FROM agent_links WHERE agent_id = ?", id).Int("n"); n != 1 {
			t.Errorf("links of %v: %d", id, n)
		}
	}
	// The task: on fede's board, with its schedule and its run.
	tk := w.Get("SELECT * FROM agent_tasks WHERE agent_id = ?", botID)
	if tk == nil || tk.Int("owner_id") != int64(fedeID) || tk.Str("title") != "Morning check" || tk.Str("description") != "Check the items low in stock" ||
		tk.Str("schedule") != `{"kind":"daily","at":"08:30","days":"12345"}` || tk.Str("last_status") != "ok" {
		t.Errorf("the task: %v", tk)
	}
	if r := w.Get("SELECT status, reason FROM agent_task_runs WHERE task_id = ?", tk.Get("id")); r == nil || r.Str("status") != "ok" {
		t.Errorf("the run: %v", r)
	}
	// The runner's file: the computer's settings, readable by the server's user only.
	fi, err := os.Stat(filepath.Join(dir, accounts.RunnerImport))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("runner import: %v %v", err, fi)
	}
	data, _ := os.ReadFile(filepath.Join(dir, accounts.RunnerImport))
	var imp struct {
		Agents []map[string]any `json:"agents"`
	}
	json.Unmarshal(data, &imp)
	if len(imp.Agents) != 2 || apitest.Path(imp.Agents[0], "dirs", 0) != "~/bots/lab" || apitest.Path(imp.Agents[0], "programs", 0) != "kicad-cli" ||
		imp.Agents[0]["prompt"] != "You check the drawings of the lab.\n\nAnswer briefly." || imp.Agents[1]["engineCommand"] != "codex-acp --fast" {
		t.Errorf("runner import: %s", data)
	}

	// The bot's token is the agent's: it reads what its scope gives, it manages nothing, its task is on the board.
	bot := srv.WithToken(token)
	st, s := bot.Obj("GET", "/api/sync", nil)
	if st != 200 || len(s["agentTasks"].([]any)) != 1 || len(s["entries"].([]any)) != 1 {
		t.Errorf("the agent's sync: %d tasks %v entries %v", st, s["agentTasks"], s["entries"])
	}
	if st, _ := bot.JSON("GET", "/api/tokens", nil); st != 403 {
		t.Errorf("the agent's tokens: %d", st)
	}
	// Every change waits for fede (approvals ask).
	if st, v := bot.Obj("POST", "/api/entries", map[string]any{"text": "a todo of the agent"}); st != 403 || v["status"] != "pending" {
		t.Errorf("a change by an agent that asks: %d %v", st, v)
	}
	// The old endpoints say where to go.
	if st, _ := bot.JSON("GET", "/api/bots/tasks", nil); st != 410 {
		t.Errorf("GET /api/bots/tasks: %d", st)
	}
}

// recordNodeBots is the Node side (NODE_GOLDEN=1): fede's bots on the Node server of 0.35.
func recordNodeBots(t *testing.T) func(dir string) map[string]any {
	return func(dir string) map[string]any {
		n := startNode(t, dir)
		defer n.stop()
		must := func(what string, st int, v map[string]any) map[string]any {
			t.Helper()
			if st >= 300 {
				t.Fatalf("node, %s: %d %v", what, st, v)
			}
			return v
		}
		_, _, fedeCookie := n.call(t, "POST", "/api/setup", map[string]any{"username": "fede", "password": "test-password"}, nil)
		F := map[string]string{"Cookie": fedeCookie}
		st, inv, _ := n.call(t, "POST", "/api/admin/invites", nil, F)
		must("invite", st, inv)
		_, _, marcoCookie := n.call(t, "POST", "/api/register", map[string]any{"code": inv["code"], "username": "marco", "password": "marco-password"}, nil)
		_, me, _ := n.call(t, "GET", "/api/me", nil, map[string]string{"Cookie": marcoCookie})
		marcoID := apitest.Path(me, "user", "id").(float64)
		_, me, _ = n.call(t, "GET", "/api/me", nil, F)
		fedeID := apitest.Path(me, "user", "id").(float64)

		// claude: fede's bot asking before every change, answering marco, seeing all fede sees and what marco makes in
		// projects, with a daily task that ran once.
		st, made, _ := n.call(t, "POST", "/api/admin/bots", map[string]any{"username": "claude", "name": "Claude"}, F)
		must("bot", st, made)
		botID := apitest.Path(made, "bot", "id").(float64)
		token := made["token"].(string)
		B := map[string]string{"Authorization": "Bearer " + token}
		st, v, _ := n.call(t, "PATCH", fmt.Sprintf("/api/admin/bots/%v", botID), map[string]any{
			"approvals": "ask", "maxPerHour": 50, "callers": []any{marcoID}, "dirs": []any{"~/bots/lab"}, "programs": []any{"kicad-cli"},
			"prompt": "You check the drawings of the lab.\n\nAnswer briefly.",
		}, F)
		must("bot settings", st, v)
		st, v, _ = n.call(t, "PUT", fmt.Sprintf("/api/bots/%v/access/%v", botID, fedeID), map[string]any{"areas": []any{"todo", "note"}, "scope": "sees"}, F)
		must("access to fede's", st, v)
		st, v, _ = n.call(t, "PUT", fmt.Sprintf("/api/bots/%v/access/%v", botID, marcoID), map[string]any{"areas": []any{"projects"}, "scope": "created"}, F)
		must("access to marco's", st, v)
		st, task, _ := n.call(t, "POST", fmt.Sprintf("/api/admin/bots/%v/tasks", botID), map[string]any{
			"title": "Morning check", "prompt": "Check the items low in stock", "kind": "daily", "at": "08:30", "days": "12345"}, F)
		must("task", st, task)
		st, v, _ = n.call(t, "POST", fmt.Sprintf("/api/bots/tasks/%v/ran", task["id"]), map[string]any{"status": "running"}, B)
		must("ran", st, v)
		st, v, _ = n.call(t, "POST", fmt.Sprintf("/api/bots/tasks/%v/ran", task["id"]), map[string]any{"status": "ok"}, B)
		must("ran ok", st, v)
		st, v, _ = n.call(t, "POST", "/api/entries", map[string]any{"text": "order the enclosure screws"}, F)
		must("entry", st, v)
		// helper: an older bot, answering everyone, through another agent program; its owner is cleared below (the
		// bots of before 0.34 had none).
		st, made2, _ := n.call(t, "POST", "/api/admin/bots", map[string]any{"username": "helper"}, F)
		must("bot 2", st, made2)
		helperID := apitest.Path(made2, "bot", "id").(float64)
		st, v, _ = n.call(t, "PATCH", fmt.Sprintf("/api/admin/bots/%v", helperID), map[string]any{"callers": "all", "approvals": "all", "engine": "acp", "engineCommand": "codex-acp --fast", "paused": true}, F)
		must("bot 2 settings", st, v)
		return map[string]any{"bot": botID, "helper": helperID, "fede": fedeID, "marco": marcoID, "token": token}

	}
}
