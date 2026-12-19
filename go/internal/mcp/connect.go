package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"organizer/internal/agents"
	"organizer/internal/api"
	"organizer/internal/util"
)

// Connecting an agent (Settings → Agents): ready-to-paste configurations of the MCP clients, with this instance's
// public address and a placeholder for the token (shown only once, when the agent or its new token was made: the
// server keeps only its hash). There is no discovery document to serve: the MCP specification defines none.

// TOKEN_VAR is the environment variable the snippets read the token from, so that it stays out of the files.
const TOKEN_VAR = "ORGANIZER_TOKEN"

// publicBase is the instance's address as its clients reach it: PUBLIC_URL when set, otherwise the request's host and
// scheme (X-Forwarded-Proto behind the tunnel or a proxy).
func publicBase(c *api.Ctx) string {
	if u := strings.TrimRight(os.Getenv("PUBLIC_URL"), "/"); u != "" {
		return u
	}
	scheme := "http"
	if util.IsHTTPS(c.R) {
		scheme = "https"
	}
	return scheme + "://" + c.R.Host
}

// Snippets are the configurations for an MCP endpoint: url, and the name the server gets in the client.
func Snippets(url, name string) map[string]any {
	bearer := "Bearer ${" + TOKEN_VAR + "}"
	return map[string]any{
		"claude_code": map[string]any{
			"command": fmt.Sprintf(`claude mcp add -s user --transport http %s %s --header "Authorization: Bearer $%s"`, name, url, TOKEN_VAR),
			"mcp_json": map[string]any{"mcpServers": map[string]any{name: map[string]any{"type": "http", "url": url,
				"headers": map[string]any{"Authorization": bearer}}}},
			"note": "Run the command where " + TOKEN_VAR + " holds the token (the shell puts it in), or use mcp_json as .mcp.json / --mcp-config: Claude Code reads ${" + TOKEN_VAR + "} from the environment.",
		},
		"codex": map[string]any{
			"file": "~/.codex/config.toml",
			"text": fmt.Sprintf("[mcp_servers.%s]\nurl = %q\nbearer_token_env_var = %q\n", name, url, TOKEN_VAR),
			"note": "Codex reads the token from " + TOKEN_VAR + " in its environment.",
		},
		"gemini": map[string]any{
			"file": "~/.gemini/settings.json",
			"json": map[string]any{"mcpServers": map[string]any{name: map[string]any{"httpUrl": url, "headers": map[string]any{"Authorization": bearer}}}},
			"note": "Merge into mcpServers; Gemini CLI replaces ${" + TOKEN_VAR + "} with the environment variable.",
		},
		"qwen": map[string]any{
			"file": "~/.qwen/settings.json",
			"json": map[string]any{"mcpServers": map[string]any{name: map[string]any{"httpUrl": url, "headers": map[string]any{"Authorization": bearer}}}},
			"note": "Merge into mcpServers; Qwen Code replaces ${" + TOKEN_VAR + "} with the environment variable.",
		},
	}
}

// PasteSnippets are the same as one text per client (the app's Connect tab shows them as they are): claude, codex,
// qwen, gemini, other.
func PasteSnippets(url, name string) map[string]string {
	s := Snippets(url, name)
	pretty := func(v any) string {
		b, _ := json.MarshalIndent(v, "", "  ")
		return string(b)
	}
	get := func(client, key string) any { return s[client].(map[string]any)[key] }
	return map[string]string{
		"claude": get("claude_code", "command").(string),
		"codex":  "# " + get("codex", "file").(string) + "\n" + get("codex", "text").(string),
		"qwen":   pretty(get("qwen", "json")),
		"gemini": pretty(get("gemini", "json")),
		"other":  fmt.Sprintf("URL:    %s  (MCP, Streamable HTTP)\nHeader: Authorization: Bearer $%s", url, TOKEN_VAR),
	}
}

func init() {
	// The agent's owner only, from the app (the session): the same rule as the agents' other routes.
	api.Route("GET", "/api/agents/:id/connect", func(c *api.Ctx) any {
		if c.User.APIToken != 0 || c.User.Agent {
			util.Fail(403, "Agents are managed from the app")
		}
		a := agents.InWorkspace(c.WS.ID, util.Num(c.Params["id"]))
		if a == nil {
			util.Fail(404, "Agent not found")
		}
		if a.OwnerID != c.User.ID {
			util.Fail(403, "Only its owner manages this agent")
		}
		url := publicBase(c) + api.MCP_PATH
		// One server per agent in the client (organizer-helper, organizer-lab…): several agents side by side.
		name := "organizer-" + a.Username
		return map[string]any{
			"url": url, "token_var": TOKEN_VAR, "agent": a.Username,
			"token_note": "The token was shown when the agent was made (or its token renewed): put it in " + TOKEN_VAR + ". Lost? Make a new one (the old one stops working).",
			"clients":    Snippets(url, name),
			"snippets":   PasteSnippets(url, name),
		}
	})
}
