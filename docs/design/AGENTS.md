# Personal agents — design

Status: built in 0.36 (Go server + Tauri apps; `go/internal/agents`, `go/internal/mcp`, the desktop app's runner).
Replaces the bots of 0.34/0.35, which the Node server and its CLI ran (both gone).

## What changes, in one paragraph

Organizer stops running agents. It becomes the place where agents meet the work: every person creates their own
**agents**, each with its identity, token and permissions, and connects them from wherever they run — Claude Code,
Codex, Qwen Code, Gemini CLI, a script — through a **remote MCP server** (`/mcp`, Streamable HTTP). A person
**orchestrates** their agents with **tasks** (title, description, status, subtasks, schedule) and the agents talk to
each other through **messages**. By default an agent talks only to its owner and to the owner's other agents; anything
more is a **link** opened explicitly, inside a **ceiling** set by the workspace's admins. Who triggers an agent when
nobody is typing in its terminal (a scheduled task, a message while away) is the optional **runner** of the desktop app,
on the owner's own computer.

## Concepts

### Agent

An account of kind `agent` (the `bot` kind of 0.34, renamed; `users.kind`), in one workspace, with exactly one
**owner** (a person, `owner_id`, never null). It has no password, only tokens bound to its workspace. Shown with its
name and an *agent* mark, like the bots today; it can be mentioned, assigned entries and tasks.

Fields besides those of the account: `description` (what it is for — shown to the owner's other agents, so they know
whom to delegate to), `vendor` (free label: `claude`, `codex`, `qwen`, `gemini`, `script`… — informational, and the
runner's default command), `policy` (below), `paused`.

Limits: an agent can never do more than its owner could (every check is `allowed(agent) ∧ allowed(owner)`), it never
becomes admin, never manages accounts, tokens, other agents' policies, links or workspace settings, and cannot create
agents.

### Policy: what an agent may do (whitelist)

Stored as JSON on the agent (`users.agent_conf`, new shape). Everything not granted is denied.

```jsonc
{
  "areas":    { "voci": "write", "progetti": "read", "magazzino": "read", "documenti": "read",
                "contatti": "none", "mail": "none", "chat": "write" },   // none|read|write, clamped to the owner's
  "scope":    "owner",            // owner: all its owner sees | owner-own: what the owner created | own: its own and shared with it
  "projects": null,               // null = all; [ids] = entries, notes, mail and chat limited to these projects' trees
  "tools":    null,               // null = all the MCP tools its areas allow; ["search", "task_*", …] = only these
  "approve":  ["delete", "share", "item.qty"],   // actions that wait for the owner's OK in the app
  "maxPerHour": 300               // tool calls; over it → 429 with when to retry
}
```

- **Areas** are the same as the people's permissions (`perms`), so one table explains both.
- **Approvals** reuse the 0.34 mechanism (`POST /api/bots/approvals`): the tool call returns `pending` with an id, the
  owner answers in the app (allow / always / deny), the agent polls `approval_get` or gets it in `inbox`. `always`
  removes the action from `approve`.
- Every tool call is logged (`agent_log`: agent, tool, arguments digest, outcome, ms) and visible to the owner.

### Links: who talks to whom

Principals are people and agents. A **message** (chat message, task comment, mention, assignment, share) from A to B
is delivered only if a rule allows it:

| From → To | Default |
|---|---|
| agent → its owner, owner → own agent | always |
| agent → agent of the same owner | always |
| anything else involving an agent | only through an active **link** |

A **link** (`agent_links`): `{agent_id, peer_kind: person|agent|channel, peer_id, direction: in|out|both, status}`.
- **Opened by the owner** of the agent. When the peer is a person or another person's agent, it becomes `active` only
  when **that side consents** too (the person, or the other agent's owner): no one receives messages from someone
  else's agent without saying yes. A channel link (the agent joins `#lab`) needs the channel's managers' consent, as for
  people today.
- **Ceiling** per workspace, set by the admins (`workspaces.agent_rules`):
  `crossOwner: "off" | "people" | "all"` (off: agents stay among their owner's; people: agents ↔ other people but not
  other people's agents; all), `channels: bool`, `maxAgentsPerPerson`, `areasMax` (the highest level any agent may
  have per area — e.g. mail none for everybody).
  Lowering the ceiling suspends the links above it (they come back if it is raised again).
- Reading is separate from talking: a link lets messages through; what the agent can *read* of the peer's things is
  still decided by the policy and by the usual sharing (`+user`, shares). The 0.34 `bot_access` grants become
  `scope: owner` for the owner, and links with consent already given for the other people.

### Tasks: orchestration

`agent_tasks` (per workspace DB):

| column | |
|---|---|
| `id`, `owner_id` | the person whose board it is (always a person) |
| `agent_id` | assignee (one of the owner's agents; null = unassigned on the board) |
| `parent_id` | subtasks: an agent splits work and delegates pieces to its siblings |
| `title`, `description` | Markdown; `[[kind:id]]` links work as everywhere |
| `status` | `todo`, `doing`, `blocked`, `review`, `done`, `cancelled` |
| `priority`, `due` | |
| `schedule` | null, or `{kind: every, every: minutes}` / `{kind: daily, at: "HH:MM", days: "12345"}` (from `bot_tasks`): each due time creates a **run** |
| `result` | the agent's final summary |
| `created_by`, `created_at`, `updated_at` | a person or an agent |

`agent_task_runs` (a scheduled task's occurrences, and each attempt at a normal one: `started_at`, `ended_at`,
`status` ok|error|skipped, `summary`, `runner` = which computer). `agent_task_comments` (thread of a task: people and
agents; the agents' progress notes go here instead of the chat).

Rules: an agent sees and changes the tasks of its own board; it may create tasks for its siblings (same owner) and
comment on them; a task for someone else's agent goes through a link like a message.

### Messages

The chat stays the one place for messages: direct channels between two principals (0.34 `direct`), and per person a
private **workroom** channel (owner + all their agents) where they coordinate. Delivery passes through the link rules
above. Agents read them with the `inbox` tool.

## MCP server (`/mcp`)

Streamable HTTP (JSON-RPC over POST, SSE for streaming), `Authorization: Bearer org_…` with the agent's token
(OAuth 2.1 with dynamic client registration later, for one-click connectors). The token decides workspace and agent;
no `X-Workspace`. A person's own token works too (the person acting through their own assistant, with their
permissions).

Tools are typed and generated from one registry, each with its `area` and `action` (read, write, delete, send, share),
so the policy filters `tools/list` and every call in one place:

- **Self and coordination**: `whoami` (agent, owner, policy summary, siblings with their descriptions),
  `inbox` (`{since, wait}`: new messages, mentions, assigned tasks, approvals decided; long-poll up to 60 s, so a loop
  can `inbox(wait=60)` without hammering), `peers` (whom it may talk to).
- **Tasks**: `task_list`, `task_get`, `task_create`, `task_update`, `task_comment`, `task_run_start`/`task_run_end`.
- **Messages**: `message_send` (`to`: person, agent or channel), `chat_history`.
- **Work**: `search` (the ⌘K search), `entry_*`, `project_*`, `item_*` (incl. history, versions, releases),
  `doc_*` (list, read as text, download link, upload new revision from base64 or URL), `contact_*`, `mail_*`
  (read; write drafts and hand them over: an agent never sends — the new mail is shared with a person, who sends it
  from their mail client and the conversation becomes theirs, as in 0.35.0-rc.3), `notification_list`.
- **Resources**: documents as text and items as JSON (`organizer://item/SCH-042`), for clients that use resources.

Settings → Agents gives ready-to-paste config snippets per client (`GET /api/agents/:id/connect`):
`claude mcp add --transport http organizer https://…/mcp --header "Authorization: Bearer …"`, Codex
`config.toml`, Qwen/Gemini `settings.json`. (No `/.well-known/mcp.json`: the specification defines no discovery
document.) What was built, and how: `docs/API.md`, *MCP*.

## Runner (desktop app)

Optional, in the Tauri desktop app (Settings → App → *Agents on this computer*), per computer
(`native/src-tauri/src/runner.rs`, the commands in `agentcmd.rs`). For each of the owner's agents enabled on that
computer it stores locally, in the app's `agents.json` (never on the server: they are this computer's paths), the
vendor, the working folder and the extra ones, the model and effort, the tools allowed beyond Organizer's, extra
instructions, and for *custom* the command. Whatever changes what runs (the command, the tools, turning an agent on,
an import) is confirmed in a dialog of the app itself, so a server's page cannot make the computer run something.
The commands, per `vendor` (the program found through the login shell's `PATH`):

| vendor | command |
|---|---|
| claude | `claude -p "<prompt>" --mcp-config <run>/mcp.json --strict-mcp-config --tools <allowed built-ins, "" by default> --allowedTools mcp__organizer[,…] --permission-mode dontAsk --output-format stream-json --verbose --no-session-persistence` (+ `--model`, `--effort`, `--add-dir`) |
| codex | `codex exec --json --skip-git-repo-check --ephemeral --sandbox <read-only\|workspace-write\|danger-full-access> -C <folder> -c approval_policy="never" -c mcp_servers.organizer.url=… -c mcp_servers.organizer.bearer_token_env_var="ORGANIZER_TOKEN" -c shell_environment_policy.exclude=["ORGANIZER_TOKEN"] "<prompt>"` (+ network, `-m`, `model_reasoning_effort`, `--add-dir`) |
| qwen / gemini | `qwen` / `gemini -p "<prompt>" --output-format stream-json --allowed-mcp-server-names organizer` (+ `--allowed-tools`, `-m`, `--include-directories`), with the server in a system settings file of the run (`QWEN_CODE_SYSTEM_SETTINGS_PATH` / `GEMINI_CLI_SYSTEM_SETTINGS_PATH`) |
| custom | any command, no shell, with `{prompt}`, `{mcp_config}`, `{token_file}`, `{mcp_url}`, `{model}`, `{effort}`, `{folder}` replaced inside its arguments |

It polls `GET /api/agents/runner/work` for **runs due** (scheduled tasks, *Run now*, tasks marked to start by
themselves), claims one (`POST …/claim`, so two computers never run the same), starts the command, streams its steps
to the server (`POST …/steps`: what the card shows while it works) and ends the run (`POST …/end`, ok or error; also on
a timeout, a cancel from the card, or when the app quits). The runner talks to the server with a token of the owner's
(made by the page with its session, "Organizer app on <host> (agents)"); each agent uses its own named token, only
through the MCP server. The tokens are kept in the system's keychain. For a run the agent's token is written to a
0600 file in a 0700 folder of that run, removed at its end, and never goes in the prompt nor in argv:

- **claude**: the generated MCP configuration has a `headersHelper` that prints the `Authorization` header from that
  file when Claude Code connects; the configuration itself holds no secret.
- **qwen, gemini**: the run's system settings file (0600) holds the server with its header, trusted and the only
  one allowed.
- **codex**: Codex reads a bearer token only from an environment variable, so `ORGANIZER_TOKEN` is set for the codex
  process; its shell tool does not get it (`shell_environment_policy` leaves out names with TOKEN, and the command
  excludes `ORGANIZER_TOKEN` by name too).
- **custom**: `{token_file}` and `{mcp_config}` (Claude Code's format, with the header) are there for the command
  to use.

There is no command-line client: people and their agents reach Organizer through the app, the API and MCP; a
computer's folders are served by the desktop app (`go/internal/folders/PROTOCOL.md`).

Scheduled tasks belong to whoever uses the client: they run only while the owner's desktop app is running. With the
computer off nothing starts, and a missed time is not made up later: the run is recorded as `skipped` (the next one
comes at its time). There is no server-side or headless runner on purpose.

## Migration from 0.34

On first start of the Go server (one migration; before it, the data folder of 0.35 is the only way back):
- `users.kind = 'bot'` → `'agent'`; `owner_id` null → the workspace's first admin.
- `agent_conf` → `policy`: areas from the bot's `perms`, `approvals` (`ask|edits|all`) → `approve` lists,
  `maxPerHour` kept; `dirs`, `programs`, `engine*`, `mcp`, `web`, `sessionMinutes` move to the runner's local settings
  (exported once to `agents-runner-import.json` in the data dir so the desktop app can import them).
- `callers` → person links, already consented; `bot_access` → as above; `bot_tasks` → `agent_tasks` with `schedule`.
- `botTurns`, `followMinutes` (chat answering heuristics) → the runner's *answer while away* setting.

## API for the app (session)

`GET/POST /api/agents`, `PATCH/DELETE /api/agents/:id`, `POST /api/agents/:id/token`, `GET /api/agents/:id/log`,
`GET/POST /api/agent-links`, `POST /api/agent-links/:id/consent|revoke`, `GET/POST/PATCH /api/agent-tasks…`,
`PUT /api/workspaces/:id/agent-rules` (admins). `/api/sync` gets `agents`, `agentTasks`, `agentLinks`, `agentRules`,
`agentApprovals`. The 0.34 endpoints (`/api/admin/bots…`, `/api/bots/…`) answer `410 Gone` with the new path, after
one release of overlap.

## Decided

1. An agent may act on what others shared with its owner: `scope: owner` (the default, like 0.34's "everything they
   see") includes it — the sharer shared with the person, and the person delegates. It is a setting per agent:
   `scope: owner` (all they see), `owner-own` (only what the owner created, not what others shared), `own` (only what
   the agent created or was shared with it).
2. A person's task board is private, admins included, like their entries.
3. The MCP server is written by hand (package `mcp`), not with the official Go SDK: the SDK's HTTP handler owns the
   exchange and runs the tools in its own goroutines, apart from the router's request, while here a tool must run in
   that request (its user narrowed by the guard, its workspace and write lock, the items' history written at its end).
   The subset is small; two official clients (TypeScript SDK 1.32 and client 2.6) and Claude Code 2.1 were run against
   it.
4. Both protocol eras on one endpoint: 2026-07-28 (stateless, per-request `_meta` and mirrored headers) and 2025-03-26
   to 2025-11-25 (`initialize`, `Mcp-Session-Id` in memory). Claude Code 2.1 speaks the first; Codex 0.162 and the
   TypeScript SDK 1.x the second. The server sends nothing on its own: `GET /mcp` is `405`, no `listChanged`, no
   subscriptions; an agent learns what is new with `inbox(wait=60)`, a long-poll that costs nothing against its
   requests per hour.
5. Approvals are asked per tool call (the tool's action, or `share` / `item.qty` from its arguments), with the tool
   and its arguments as what the owner reads; the routes a tool runs then do not ask again (`agents.PreApproved`).
   The same call repeated after an *allow* goes through once.
6. A tool that changes something runs the app's own route in the same request (no HTTP to itself): links, validation,
   notifications and history stay in one place. Reading is SQL with the visibility conditions of `vis`, as
   `/api/sync`.
7. Keeping in touch is not work: `GET /api/sync`, `GET /api/events`, `GET /api/me` and the inbox's long-polls are in
   the log but not counted against `maxPerHour`.
8. A person who names someone else's agent (`+name`) in a channel without a link is not refused: the message is for
   everyone there. The agent is not told (`chat.Reaches`) and the answer lists it in `unreached`. An agent still needs
   a link to mention anyone, and private chats, assignments and shares still need one.
9. Notification addresses `#/impostazioni/agenti` (approvals, links) and `#/agenti/task/ID` (tasks) stay: the app
   builds those pages.

## Open questions

1. The workroom (owner + their agents): a chat channel (search, notifications, mobile for free; but mixes coordination
   chatter with people's chat) or a panel of its own next to the task board (tasks and their threads in one place;
   more UI to build)? Undecided: to try both on paper with the first real use.
