package accounts

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"organizer/internal/agents/policy"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/perms"
	"organizer/internal/util"
)

// IsAgentKind: an account that is not a person: an agent (kind 'agent'), or a bot of 0.34 not migrated yet.
func IsAgentKind(kind string) bool { return kind == "agent" || kind == "bot" }

// RunnerImport is the file, in DATA_DIR, where the migration of the bots of 0.34 leaves what was only about the
// computer that ran them (their folders, programs, engine, MCP servers, web, session and chat settings): the
// desktop app's runner imports it, since the server no longer runs agents.
const RunnerImport = "agents-runner-import.json"

// agentDefaults: server/bots.js AGENT_DEFAULTS, what a bot's settings were when not set.
var agentDefaults = map[string]any{
	"dirs": []any{}, "programs": []any{"kicad-cli", "python3", "node"}, "web": true, "mcp": nil, "maxPerHour": 200.0,
	"followMinutes": 10.0, "botTurns": 3.0, "paused": false, "prompt": "", "engine": "claude", "engineCommand": "",
	"approvals": "edits", "always": []any{}, "sessionMinutes": 30.0, "callers": "all",
}

var vendorRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

// botConf is server/bots.js agentConf(): the stored settings over the defaults.
func botConf(b *db.Row) map[string]any {
	stored := map[string]any{}
	if s := b.Str("agent_conf"); s != "" {
		if json.Unmarshal([]byte(s), &stored) != nil || stored == nil {
			stored = map[string]any{}
		}
	}
	conf := map[string]any{}
	for k, v := range agentDefaults {
		conf[k] = v
	}
	for k, v := range stored {
		conf[k] = v
	}
	if _, ok := stored["dirs"]; !ok && b.Truthy("agent_dir") {
		conf["dirs"] = []any{b.Str("agent_dir")}
	}
	if e, _ := conf["engine"].(string); e != "claude" && e != "acp" {
		conf["engine"] = "claude"
	}
	return conf
}

// vendorOf: the label of what ran the bot (claude, or the first word of the ACP command: codex, qwen, gemini…).
func vendorOf(conf map[string]any) string {
	if conf["engine"] == "acp" {
		cmd, _ := conf["engineCommand"].(string)
		if f := strings.Fields(cmd); len(f) > 0 {
			v := strings.ToLower(filepath.Base(f[0]))
			if vendorRe.MatchString(v) {
				return v
			}
		}
		return "custom"
	}
	return "claude"
}

// descriptionOf: the first paragraph of the bot's instructions (what it is for), at most 500 characters; the whole
// instructions go to the runner's file.
func descriptionOf(conf map[string]any) string {
	prompt, _ := conf["prompt"].(string)
	first, _, _ := strings.Cut(util.Trim(prompt), "\n\n")
	return util.Slice16(util.Trim(first), 0, 500)
}

func permsOfMembership(m *db.Row) perms.Perms {
	if m == nil || m.Str("role") == "admin" || !m.Truthy("perms") {
		return nil
	}
	v, err := db.ParseJSON([]byte(m.Str("perms")))
	if err != nil {
		return nil
	}
	if r, ok := v.(*db.Row); ok {
		return perms.Normalize(r.Map())
	}
	return perms.Normalize(nil)
}

// agentsFrom034 (v10): the bots of 0.34 become agents (docs/design/AGENTS.md, Migration). Every bot gets an owner (the
// one who made it, otherwise its workspace's first admin), a policy (from its permissions, approvals and limits, its
// scope from its access to its owner's things: see db step37, which ran when its workspace's file was opened here),
// links with the people it answered (callers: consented already) and its description from its instructions. What
// concerned only the computer that ran it goes to agents-runner-import.json for the desktop app's runner.
func agentsFrom034(q db.Q) {
	bots := q.All("SELECT id, username, name, owner_id, workspace_id, agent_dir, agent_model, agent_effort, agent_conf FROM users WHERE kind = 'bot' ORDER BY id")
	q.Exec("UPDATE users SET kind = 'agent' WHERE kind = 'bot'")
	var export []map[string]any
	t := util.Now()
	for _, b := range bots {
		id := b.Int("id")
		conf := botConf(b)
		ws := q.Get("SELECT id, file, created_by FROM workspaces WHERE id = ? AND deleted_at IS NULL", b.Get("workspace_id"))
		owner := b.Int("owner_id")
		if owner == 0 && ws != nil {
			owner = q.Get(`SELECT user_id FROM memberships WHERE workspace_id = ? AND role = 'admin' AND user_id != ?
        ORDER BY created_at, user_id LIMIT 1`, ws.Get("id"), id).Int("user_id")
			if owner == 0 {
				owner = ws.Int("created_by")
			}
		}
		scope := "own"
		if ws != nil && owner != 0 {
			// Opening the file migrates it (db step37: scope, links of bot_access, tasks); then what accounts.db knows.
			data := db.OpenDataDB(ws.Str("file"))
			data.Exec("UPDATE users SET bot = 1, bot_owner = ? WHERE id = ?", owner, id)
			if s := data.Get("SELECT scope FROM agent_scope WHERE agent_id = ?", id); s != nil {
				scope = s.Str("scope")
			}
			data.Exec(`INSERT INTO agent_scope (agent_id, owner_id, scope, limited) VALUES (?, ?, ?, 0)
        ON CONFLICT (agent_id) DO UPDATE SET owner_id = excluded.owner_id`, id, owner, scope)
			data.Exec("UPDATE agent_tasks SET owner_id = ? WHERE agent_id = ? AND owner_id != ?", owner, id, owner)
			// Whom it answered: "all" (bots made before 0.34) = every person of the workspace, or a list.
			var callers []int64
			switch c := conf["callers"].(type) {
			case string:
				if c == "all" {
					callers = db.Ints(data.All("SELECT id FROM users WHERE member = 1 AND bot = 0 AND id != ?", owner), "id")
				}
			case []any:
				for _, v := range c {
					n := util.JSNumber(v)
					if p := data.Get("SELECT id FROM users WHERE id = ? AND member = 1 AND bot = 0", n); p != nil && p.Int("id") != owner {
						callers = append(callers, p.Int("id"))
					}
				}
			}
			for _, p := range callers {
				data.Exec(`INSERT OR IGNORE INTO agent_links (agent_id, peer_kind, peer_id, direction, status, created_by, created_at, consent_by, consent_at)
          VALUES (?, 'person', ?, 'both', 'active', ?, ?, ?, ?)`, id, p, owner, t, p, t)
			}
		}
		var member perms.Perms
		if ws != nil {
			member = permsOfMembership(q.Get("SELECT role, perms FROM memberships WHERE workspace_id = ? AND user_id = ?", ws.Get("id"), id))
		}
		p := policy.FromBot(conf, member, scope)
		var ownerArg any
		if owner != 0 {
			ownerArg = owner
		}
		q.Exec("UPDATE users SET owner_id = ?, policy = ?, description = ?, vendor = ?, paused = ? WHERE id = ?",
			ownerArg, p.JSON(), descriptionOf(conf), vendorOf(conf), util.Bool(conf["paused"]), id)
		export = append(export, map[string]any{
			"id": id, "workspace_id": b.Get("workspace_id"), "username": b.Get("username"), "name": b.Get("name"), "owner_id": ownerArg,
			"vendor": vendorOf(conf), "dirs": conf["dirs"], "programs": conf["programs"], "web": conf["web"], "mcp": conf["mcp"],
			"engine": conf["engine"], "engineCommand": conf["engineCommand"], "model": b.Get("agent_model"), "effort": b.Get("agent_effort"),
			"sessionMinutes": conf["sessionMinutes"], "followMinutes": conf["followMinutes"], "botTurns": conf["botTurns"],
			"prompt": conf["prompt"], "always": conf["always"],
		})
	}
	if len(export) == 0 {
		return
	}
	data := util.JSON(map[string]any{
		"version": 1, "exported_at": t,
		"about":  "Settings of the bots of Organizer 0.34 that concern the computer that ran them: the desktop app's runner imports them.",
		"agents": export,
	})
	// Folders and commands of someone's computer: readable by the server's user only. A failure leaves the
	// migration done: these settings can be set again in the runner.
	if err := os.WriteFile(filepath.Join(config.DataDir, RunnerImport), []byte(data+"\n"), 0o600); err != nil {
		log.Printf("agents: %s not written: %v", RunnerImport, err)
	}
}
