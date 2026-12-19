package main

import (
	"encoding/json"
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
// The data folder is a fixture recorded from Node 0.35 (testdata/node/bots, see fixtures_test.go), with the bot's
// token and the ids in its meta.json. What Node was asked to make: fede set up the instance and invited marco. fede's
// bot "claude" (name Claude): approvals "ask", maxPerHour 50, callers [marco], dirs ["~/bots/lab"], programs
// ["kicad-cli"], prompt "You check the drawings of the lab.\n\nAnswer briefly."; access to fede's todo and note
// (scope "sees") and to marco's projects (scope "created"); a daily task "Morning check" at 08:30 on days 12345 (prompt
// "Check the items low in stock") that the bot reported running, then ok; fede's entry "order the enclosure screws".
// A second bot "helper": callers "all", approvals "all", engine "acp" with "codex-acp --fast", paused (its owner is
// cleared below: the bots of before 0.34 had none).
func TestNodeBotsBecomeAgents(t *testing.T) {
	dir, meta := nodeData(t, "bots")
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
