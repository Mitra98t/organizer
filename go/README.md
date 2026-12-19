# Organizer server in Go

Organizer's server: one Go program, SQLite inside (pure Go, no cgo), serving the API and the app (`public/`, as it
is), with the data in one folder (`DATA_DIR`: `accounts.db`, one SQLite file per workspace, `uploads/`,
`vapid.json`).

```
make go-build      # go/bin/organizer (this computer) and go/bin/organizer-linux-arm64 (Raspberry Pi, no cgo)
make go-test       # go vet + go test ./... (make test)
make dev           # builds go/bin/organizer and runs it on ./data, port 8080
DATA_DIR=data PORT=8080 go/bin/organizer
DATA_DIR=data go/bin/organizer users   # a maintenance command (cmd/organizer/cli.go)
make up            # the Docker image (../Dockerfile), PREBUILT=1 with the binary compiled here
```

The binary finds `public/`, `VERSION` and `CHANGELOG.md` in the folder that contains `public/index.html`, looking
from the executable's folder upwards, then from the working directory; `ORGANIZER_ROOT` forces it. The version is
that `VERSION` file, else the one stamped at build (`-ldflags "-X organizer/internal/tokens.BuildVersion=…"`, as
make go-build and the Dockerfile do); `cmd/release-tool set-version` changes it everywhere (`docs/DEPLOY.md`). The
other settings are environment variables (`internal/config`).

## Layout

```
cmd/organizer/main.go      start-up: accounts.db, start-up tasks, listen, SIGINT/SIGTERM
cmd/organizer/cli.go       `organizer <command>`: the maintenance commands; no command = the server
cmd/organizer/modules.go   one blank import per module package: what is not imported there does not exist
internal/config            environment variables (PORT, HOST, DATA_DIR, CLIENT_IP_HEADER, MAX_UPLOAD_MB, …)
internal/util              helpers, and the JavaScript conversions the server shares with the app (below)
internal/i18n              translations of the server's texts; it.json is the Italian catalog
internal/db                open, schema and migrations, Row, Q, WS (the request's workspace), transactions, item states
internal/perms             the permissions per area (the same rules as public/js/perms.js)
internal/auth              scrypt hashes, cookie, validation, random codes
internal/accounts          accounts.db (Acc): accounts, workspaces, memberships, sessions, tokens
internal/events            SSE (/api/events), Bump, Rev, DropUser, the Thunderbird extension's streams
internal/notify            Notify, PushTo (push via the notify.SendPush hook), MentionedIn, NotificationsOf
internal/access            the access log
internal/usage             usage per person and day, the API requests (+ POST /api/usage)
internal/vis               the visibility SQL (VIS, PVIS_ANY, TVIS_ANY, …, FVIS for folders)
internal/zip               zip files
internal/api               the registry: Route, Ctx, User, Sync, AfterWrite, Static, Startup
internal/server            the router (auth, CSRF, permissions, errors), static files, /healthz
internal/core              setup, login, register, invites, logout, me, events, sync (core), admin invites/users/backup
internal/workspaces        workspaces
internal/tokens            API tokens (+ /api/info, /api/changelog)
internal/devices           approved devices (docs/design/DEVICES.md), the router's gate, `organizer devices`
internal/accessapi         the access log and usage for whoever runs the instance
internal/apitest           test server and clients
internal/parse             the quick bar's parser, as public/js/parse.js (shared vectors: internal/parse/testdata/vectors.json)
internal/entries           entries, projects, inventory, shares, refs, backlinks, archive, categories
internal/documents         documents, uploads, revisions, doc kinds, notes on documents
internal/contacts          contacts
internal/trash             the trash
internal/mail              mails written in the app, conversations and topics (data, links, sync)
internal/thunderbird       the conversations' routes and the Thunderbird extension's side
internal/folders           connected folders (PROTOCOL.md: what the computer that has a folder does)
internal/history           item history, notes on changes, versions, releases, project trees
internal/transfer          export and import of one's data
internal/tour              the Organizer tour's workspace
internal/demo              the demo data (`organizer demo`)
internal/agents            personal agents (docs/design/AGENTS.md)
internal/agents/policy     an agent's policy and a workspace's ceiling, as data
internal/mcp               the MCP server (/mcp, docs/API.md "MCP") for agents and people's assistants
```

### Packages

Exported names are what other modules call, so modules can be worked on apart:

| Package | Notes |
|---|---|
| `entries` | `api.Sync("entries", …)`; mail hooks below |
| `documents` | `SaveUpload`, `SendStored`, `DownloadName` used by mail/history; `SendLinked` hook |
| `history` | item states are `db.ItemSnapshot` / `db.StateKey`; `FlushHistory` is an `api.AfterWrite` (it also empties item_dirty) |
| `folders` | sets `documents.SendLinked`; `FoldersSync(w, ws, uid)`, `Online(ws, id)`, `MimeOfName`. The computer's side (the desktop app) is described in `internal/folders/PROTOCOL.md`. A stack of live connections per folder and per computer (the newest is asked, the previous one takes over), and a revoked token ends the streams opened with it |
| `webpage` | `FetchPublic` pins the checked IPs for the connection; `ParseURL`/`Abs` are JavaScript's URL class (WHATWG), so the server reads links as the app does |
| `mail` | sets the entries hooks (below); `MailParts`, `OwnerSends`, `SendFile`, `NewThread`, `TouchThread`, `HandOverThread`, `FindThread`, `AutoLink`, `RelinkThread`, `ThreadsSync`…; the text functions are checked against `testdata/vectors.json` |
| `thunderbird` | streams: `events.OpenMailExtStream`, `events.NotifyMailExt`; `RelinkAllActive` is an `api.Startup` (`thunderbird-relink`, 1.5 s after the start) |
| `chat` | `core.ReadKey` is the sync ETag's part; `DirectChannel(w, a, b)` (inside `w.Tx`), `MyChannels`, `ChannelReaders`, `CanManageChannels`, `ChatSync` |
| `notifications` | also /api/push/*; the helpers are in `notify` |
| `push` | sets `notify.SendPush`; `VapidPublic()`, `SendPush(Sub, data)`, `Encrypt`/`Decrypt` (RFC 8291), keys in vapid.json |
| `feedback` | `Export(out, all)`: `organizer feedback-export [DIR] [--all]` (`make feedback`) |
| `trash` | cleaning the trash (start-up + every 6 hours) is an `api.Startup` |
| `tour` | its sync part, `onboarded`/`tourWs`, is the core's; mail sets `tour.NewThread` (below) |
| `demo` | `organizer demo [--force] [--workspace N]` (registered in `commands` by `cmd/organizer/demo.go`); `make seed` / `make demo` / `make dev-demo` |
| `backup` | the download is core's. `db.Migrate(d)` brings a restored file to the latest schema; `Snapshot` is `organizer snapshot DIR`, which `scripts/backup.sh` runs in the container |
| `appicons` | an `api.Static`; `icons.json` comes from public/js/appicons.js (`go generate ./internal/appicons`, read with goja) |
| subcommands | `cmd/organizer/cli.go` (`organizer users`, `reset-password NAME`, `make-admin NAME [WS]`, `invite [WS]`, `workspaces`, `access`, `requests`, `snapshot DIR`, `feedback-export [DIR] [--all]`); `make users` and the others run them in the container. A module's own subcommand goes in a file of `cmd/organizer` that registers it in `commands` from its `init` (the demo data: `commands["demo"]` in `cmd/organizer/demo.go`, run by `make seed` with `[--force]`) |

### Calls across modules (entries, documents, contacts, trash)

The functions take the workspace (`*db.WS`, inside the caller's transaction when it opened one) and who acts
(`*api.User`; texts written in the data, such as "reply received", are in `user.Lang`, the request's language: a
module that acts for someone else, like the tour, builds a `User` with the request's `Lang`). Bodies are `util.Obj`.

- `entries`: `GetEntry(w, id, uid)`, `EntryFor(w, id, user, level…)` (default "write"), `GetProject`, `GetItem`,
  `CreateEntry(w, b, user) int64`, `UpdateEntry(w, e, b, user)`, `AddLog(w, entryID, userID, text, system)`,
  `SyncEntryItems(w, entryID, user)`, `SyncEntryLinks(w, entryID)`, `ShareTargets(w, names) Targets{IDs, All,
  Unknown}`, `AddShares(w, kind, id, ids, all)`, `InsertId(res)`, `ActorName(user)`, `Plain(text)` (a text for a
  notification), `CleanSubject`, `SHARE_TABLES`, `LINK_KINDS`, `KINDS`, `ARCHIVE_DAYS`.
- `documents`: `SaveUpload(r) Upload{Stored, Size, Sha256, Mime}`, `SendStored(w, d, inline)`, `DownloadName(d)`,
  `Disposition(name, inline)`, `DocKind(w, k)`, `DocKinds(w)`, `IsJsonRequest(c)`, `INLINE_OK`, `MIME_EXT`,
  `Extname` (the extension, dot included), `RandomName()`, `FileOf(stored)`, `MaxUpload()`.
- `trash`: `Purge(w, cond, only)`, `PurgeExpired(w)`, `FileKept(w, stored)`.
- `parse`: `ParseQuick`, `ParseDate`, `ExtractCodes`, `ParseShares`, `ShareToken`, `IsYmd`, `Today`, `AddDays`,
  `CODE_OK`, `ALL`, `EVENTUALLY`.
- `history`: `FlushHistory(w, userID)` (0 = nobody; runs in the caller's transaction when one is open), `DiffStates(a,
  b)`, `HistoryOf(w, itemID)`, `RecentHistory(w, ids, limit)`, `TreeItems(w, root)`, `ProjectItemIds(w, project,
  deep)`, `VersionsOf`, `NextTag(w, item, bump)`, `BumpTag(tags, bump)` (as public/js/semver.js), `MakeVersion(w, item,
  user, VersionOpts{…})`, `CreateRelease(w, root, user, name, notes, pick)`.

Hooks, because the module that has the code imports the one that needs it (Go has no import cycles):

- `mail` sets, in its `init`, `entries.EnsureEntryThread = func(w, e *db.Row) int64` (returns the mail's conversation),
  `entries.AutoLink = func(w, threadID, uid, text)`, `entries.RelinkItem = func(w, itemID)`,
  `entries.EnsureTopic = func(w, threadID)`. A server (or test) that does not import `mail` has mail entries without
  conversation and nothing linked. The hooks have no request: a topic they create without subject is "(no subject)"
  in its owner's language (users.lang, which the router keeps from X-Lang).
  (`public/js/mailtext.js`, the quoting of received mails, is the app's only: the server never imports it.)
- `folders` sets `documents.SendLinked = func(c *api.Ctx, d *db.Row, inline bool, name string)`: without that package a
  document in a connected folder answers 404.
- `mail` also sets `tour.NewThread = func(w, ownerID int64, subject, at string) int64`. Without the mail package the
  tour's workspace has no mail conversations (its delivery messages and the received mail are left out, `ids.thread`
  is null).

`TestRoutesAreNotAmbiguous` (`cmd/organizer`) fails if two routes of one method can match the same path: routes are
registered in package init order, so the order must never matter.

## A route

```go
package workspaces

func init() {
	api.Route("PATCH", "/api/workspaces/:id", func(c *api.Ctx) any {
		b := c.Body()                       // util.Obj, the JSON object ({} when empty)
		ws := accounts.WorkspaceByID(c.Params["id"]) // params are URI-decoded strings
		if ws == nil {
			util.Fail(404, "Workspace not found") // panics, the router answers {"error": …}
		}
		name := b.Str("name", 80)           // trimmed, at most 80 characters
		if name == "" {
			util.Fail(400, "The name cannot be empty")
		}
		accounts.Acc.Exec("UPDATE workspaces SET name = ? WHERE id = ?", name, ws.Get("id"))
		return nil                          // nil → 204; anything else → 200 JSON
	}, api.NoWS)
}
```

- Options: `api.AuthNone`, `api.AuthAdmin` (default: signed in), `api.NoWS` (no workspace needed; the default is
  a workspace for every route with authentication), `api.Quiet`, `api.Bound`, `api.Area("magazzino")`,
  `api.Level("read")`.
- Patterns: `:name` is one segment, the rest a regexp anchored at both ends (a `.` matches any character). Matching
  is on the path as sent (percent-encoded); params are decoded.
- `Ctx`: `R`, `W` (the response, a Flusher for streams), `URL`, `User` (nil only on `AuthNone` routes), `Token`
  (the session cookie, '' with an API token), `Query` (last value wins), `Params`, `Lang`, `Route`, `WS`.
  `c.Tr("text", vars)` translates; `c.Perms()`; `c.Header(name)`.
- `User`: `ID`, `Username`, `Name`, `IsAdmin` (of the active workspace), `WorkspaceID` (0 = none), `APIToken`
  (0 = the app), `Perms` (nil = everything), `Bound` (0 = not bound), `Agent`, `OwnerID`, `Lang`.
- Return values: `nil` → 204; `api.JSONNull` → `null`; maps, slices, `*db.Row`, `[]*db.Row` → JSON (no HTML
  escaping). A handler that writes the response itself (a file, a stream, a 304) returns `nil` after writing:
  the router sees the answer started and adds nothing.
- Raw bodies (uploads): `api.ReadBody(c.R, limit)` (413 beyond), or stream `c.R.Body`; `api.MaxJSON` is the JSON
  limit (1 MB). `c.BodyValue()` is the decoded body when it is not an object.
- The router, in order: 404 without a route; CSRF (`X-Requested-With: organizer` for non-GET without a token); Bearer
  token + `X-Workspace`, or the `sid` cookie; `users.lang` from `X-Lang`; 401/403/409 by the options; `Area`
  permission; `/api/mailpkg/<ws>x…` picks its workspace from the token; the handler in the workspace's scope; after a
  non-GET the `AfterWrite` hooks (even when it failed); usage; `events.Bump` for non-GET non-quiet routes; every API
  request is logged when its answer is over.

## Errors and texts

- `util.Fail(status, "English text {name}", map[string]any{"name": v})` stops the request. The message is
  translated when sent, in the request's language (`X-Lang`, else `Accept-Language`). A placeholder starting with
  `_` is translated too (`{_area}`).
- Any other panic is a 500 "Internal server error", logged with its stack; a SQLite constraint failure is 409
  "Conflict with existing data".
- New texts: add the English → Italian pair to `internal/i18n/it.json` (keys in English, `"Open||project status"`
  for a context). it.json is the catalog, edited by hand.
- Notifications are in the recipient's language: `notify.Notify(ids, notify.Note{WS: c.WS.ID, Kind: "mention",
  Title: notify.T("{actor} mentioned you", vars), Body: notify.Plain(text), URL: "#/v/12", Actor: c.User.ID})`.

## Database

- `accounts.Acc` is accounts.db; `c.WS` is the request's workspace (nil without one, and using it then panics "No
  active workspace for this operation"); `c.WS.ID` is its id. Background work: `accounts.Scope(wsRow)` or
  `db.Workspace(id, file)`.
- `Exec(sql, args...) db.Result{Changes, LastInsertID}`, `Get(...) *db.Row` (nil = no row), `All(...) []*db.Row`
  (never nil). Errors panic. Positional `?` or named: `c.WS.All("… WHERE x = $uid", db.P{"uid": id})`. Arguments:
  float64 integers are bound as integers, NaN as NULL, bools as 1/0, `*int64`/`*string` nil as NULL.
- Ids from the URL: pass `util.Num(c.Params["id"])` to the query (a non-number is NaN → NULL → no row → your 404);
  use `row.Int("id")` once the row is found.
- `*db.Row` keeps the column order (the JSON is written in that order): `Get`, `Int`, `IntP`, `Str`, `Float`,
  `Truthy`, `IsNull`, `Has`; `Set(k, v)` adds or replaces, `Delete`, `Clone`, `Map`. `db.NewRow("id", 1, "name", "x")`
  builds one. `db.Ints(rows, "id")`, `db.Strs(rows, "code")` pick one column.
- Transactions: `c.WS.Tx(func() { … })`: everything through `c.WS` inside it is in the transaction (helpers that take
  a `*db.WS` just work), committed at the end, rolled back on panic. `accounts.Atx(func(q db.Q) { … })`: inside, use
  `q`, not `accounts.Acc` (helpers that read accounts.db inside take an optional `q`, e.g. `accounts.RoleIn(ws, user,
  q)`). Each file has a pool of connections, so requests run in parallel: a write through the pool while the same
  request holds a transaction waits for itself and fails after 5 s. Keep it inside `q`/`c.WS`.
- JSON kept in the database: write it with `util.JSON(v)` (no HTML escaping), read it with `db.ParseJSON` when it will
  be written again or compared as text (it keeps the order of the keys); plain `encoding/json` into structs is fine
  otherwise.
- Times: `util.Now()` is the ISO time in UTC with milliseconds (`2026-01-02T03:04:05.678Z`); `util.ISO(t)`,
  `util.NowMs()`, `util.ParseISO`.

### Schema and migrations

`db.WorkspaceSchema` (workspaces, `internal/db/schema.go`) and `accounts.Schema` (`internal/accounts/schema.go`): the
version of a file is `PRAGMA user_version`. A new file gets the schema's `Baseline`, which makes version 37 (workspaces)
or 20 (accounts.db), the schema of Organizer 0.36; a file older than its baseline (0 < version < baseline) is refused
("database from before 1.0: open it once with 0.36 first"), and so is a backup to restore. A change to the schema is a
`db.Migration{SQL: "…"}` at the end of the schema's `Migrations` (`Step: func(q db.Q)` for Go code in the same
transaction), never a change to the baseline or to a released migration. Keep migrations additive (new tables, new
nullable or defaulted columns). `TestSchema` (`internal/db`, `internal/accounts`) compares a new file's schema with
`testdata/schema.txt`: a migration updates it (`UPDATE_SCHEMA=1 go test ./internal/db ./internal/accounts`), and its
diff is reviewed with the migration.

`c.WS.FreshID("mail_topics")`: new mail topics and conversations take an explicit id that is never reused (id_floor);
call it in the inserting transaction.

## /api/sync

The core (`internal/core/sync.go`) answers the ETag/304 and builds an `api.SyncReq` once: `C`, `UID`, `Cutoff`,
`P` (binds `$uid`, `$cutoff`), `Kinds` (SQL list of the readable entry kinds), `Where` (the entries sent, alias
`e`), `OwnBots` (the agents the user owns), `Can(area)`, `All(area, sql, args...)` (`[]` when the area cannot be
read). Each module adds its keys from its `init`:

```go
api.Sync("entries", func(s *api.SyncReq) map[string]any {
	return map[string]any{
		"entries": s.C.WS.All("SELECT e.* FROM entries e WHERE "+s.Where+" ORDER BY e.id", s.P),
		"items":   s.All("magazzino", "SELECT …"),
		"trashCount": int64(n), // summed with the other areas' counts
		"shares":  rows,        // []*db.Row, joined with the other areas' shares
	}
})
```

A key may come from two contributions only to add up: `int64` values are summed, `[]*db.Row` (or `[]any`) lists
joined; anything else given twice panics. The core gives `perms`, `memberPerms`, `rev`, `me`, `users`,
`workspace`, `workspaces`, `mailExt`, `mailExtVersion`, `myAddresses`, `mailIgnore`, `feedbackOpen`,
`accessFailed`, `onboarded`, `tourWs`, `notifications`, `notifUnread`, `pushDevices`, and `shares: []`,
`trashCount: 0` to add to. The rest belongs to the modules: entries (`projects`, `entries`, `logs`, `entryDeps`,
`entryItems`, `items`, `itemAliases`, `itemLinks`, `entryProjects`, `projectItems`, `categoryColors`, `attachments`,
the shares of entries/projects, trash counts of entries/projects/items), history (`itemVersions`, `releases`,
`releaseItems`, `projectTrees`), documents (`docs`, `docKinds`, `customDocKinds`, `docNotes`, docnote shares, trash
counts of documents and notes), contacts (`contacts`, contact shares and trash), folders (`folders`, folder shares),
mail (`mailTopics`, `topicLinks`, `mailThreads`, `mailMsgs`, `threadLinks`, mail/mailtopic shares, mail trash count),
chat (`chatChannels`, `chat`, `chatUnread`, `canManageChannels`), agents (`agents`, `agentTasks`, `agentLinks`,
`agentRules`, `agentApprovals`). Each returns its empty values when the area cannot be read.

## Other hooks

- `api.AfterWrite(func(c *api.Ctx))`: after every non-GET request with a workspace, in its scope (history).
- `api.Guard(func(w, r, route, user) (done func(status int)))`: every request with a user, before the route's own
  checks (admin, workspace, area), which then see the user as the guard left it; `done` is called when the answer is
  over (agents: an agent's permissions narrowed by its policy, refusals, rate limit, log).
- `api.Before(func(c *api.Ctx) (answered bool))`: right before the handler, in the request's workspace; it may read
  the body (kept for the handler), refuse, or answer (agents: links on messages, mentions, assignments and shares;
  the owner's approvals).
- `chat.MayDirect = func(w, me, other int64) bool`: who may open a private chat with whom (agents: the links).
- `api.Startup(name, func())`: once before listening, in name order; start a goroutine for what repeats.
- `api.Static(func(w, r, u) bool)`: answers a GET outside `/api/` before the files of `public/` (app icons).
- `notify.SendPush = func(sub, data *db.Row) (status int, err error)`: the push package's sender.
- `chat.Reaches = func(w, from, to, channel, mentioned) bool`: whom a chat message reaches (agents: the links).
- `tokens.OnRevoke(func(userID, tokenID))`: what ends with a revoked token (folders: the computers' streams; mcp: its
  sessions).
- `events.Listen(wsID) (ch, stop)`: a signal at each change of a workspace, for code that waits (the MCP inbox).
- `events.Bump(by, wsID)` (0 = everyone; `events.Omit` = no `by`), `events.DropUser(id, wsID)`,
  `events.OpenStream`, `events.OpenMailExtStream`, `events.NotifyMailExt`, `events.MailExtOn`.

## Agents

`internal/agents` (design: `docs/design/AGENTS.md`; the API: `docs/API.md`, *Agents*). An agent is a user of kind
`agent` (`api.User.Agent`, `OwnerID`; in the workspace's copy of the members `bot = 1`, `bot_owner`); its token goes
through the router as anybody's, and the guard (`guard.go`) makes `user.Perms` what its policy, its owner and the
ceiling allow, so the other modules' handlers need nothing for agents. The visibility SQL (`vis`) reads its scope from
`agent_scope`. For the MCP server (and any module acting for an agent), with `w` the workspace and `u` the request's
user:

- `Load(id)`, `InWorkspace(wsID, id)`, `OfUser(u)`, `OfOwner(wsID, owner)`, `Siblings(a)`; `a.Perms()`, `a.View(full)`.
- `Allowed(a, area, action)` (read, write, delete, share, send: never), `ToolAllowed(a, tool, area, action)` (and the
  policy's tools), `Check(a, area, action)` (403).
- `Approve(w, a, action, key, what) Approval{Status: ok|pending|denied, ID}`, `ApprovalOf(w, a, id)`,
  `PendingFor(w, owner)`, `Decide(w, u, id, decision)`.
- `Spend(w, a)` (seconds to wait, 0 = go on), `Log(w, agentID, tool, args, status, ms)`, `LogOf`.
- `Talk(w, from, to)`, `TalkChannel(w, agent, channel)`, `HearsIn(w, agent, channel)`, `Peers(w, a)`,
  `LinksFor(w, uid, agent, managesChannels)`, `RulesOf(wsID)`.
- Tasks: `Board(u)`, `TasksOf(w, u)`, `TaskFor(w, u, id)`, `TaskView`, `CreateTask(w, u, b)`, `UpdateTask`,
  `DeleteTask`, `CommentTask`, `RunNow`, `StartRun(w, u, task, runner, reason)`, `RunStep`, `EndRun`, `RunsOf`,
  `DueWork(w, owner, now)`, `DueReason(t, now)`, `NextRun` (public/js/schedule.js shows the same).
- Answering by itself (`inbox.go`): `Cursor` (the inbox's, `ParseCursor`, `Ends(w)`), `PendingOf(w, a, now)` (what is
  addressed to it, held by the loop guard, the cursors to read it), `MessageWork(w, owner, ids, now)`,
  `ClaimMessages`, `Handled(w, agent)`, `AgentRuns(w, agent, limit)`; `EndRun` of a run without a task moves the
  handled cursor.
- `SyncScope(w, a)` after a change of policy or owner.
- `Reaches(w, from, to, channel, mentioned)` (whom a chat message reaches: `chat.Reaches`), `Free(tool)` (not counted by
  `Spend`), `PreApproved(r)` (a request whose approval was asked as a whole).

### The MCP server

`internal/mcp`: `/mcp` (`api.MCP_PATH`) is a route of the API router (`api.IsAPI`), so authentication, the agents'
guard (which leaves the per-call checks to the MCP server), the workspace and the history hook are the router's.
`mcp.go` is the transport (both protocol eras, sessions, SSE answers), `tools.go` the registry and the call path
(policy, `Spend`, `Approve`, `Log`), `inner.go` runs an API route inside a tool call (`x.route("PATCH", "/api/items/3",
body)`: the route's area, the Before hooks, the handler; its refusal stops the tool like `util.Fail`), the
`tools_*.go` files the tools, `connect.go` `GET /api/agents/:id/connect`. A new tool: a `Tool` with `Name`, a
`Description` written for a model (what, when, an example), `Area`, `Action`, `Props` (JSON schema), `Run`, registered
from an `init`; reading with `vis`, changing through `x.route` (or a function of the module that takes the user, inside
`x.W.Tx` and with `x.wrote = true`). `go test ./internal/mcp` has a small MCP client of both eras.

## JavaScript semantics

The server and the app check the same limits and read the same texts, and the app is JavaScript: `util` has
JavaScript's conversions so both agree. `util.Str(v, max)` (String, trim, cut), `util.JSString` (String()),
`util.JSNumber`/`util.Num` (Number(), unary +), `util.Truthy`, `util.Trim` (String.prototype.trim),
`util.Len16`/`util.Slice16` (`.length`/`.slice` count UTF-16 units: emoji are 2), `util.NumberToString`,
`util.DecodeURIComponent`, `util.EncodeURIComponent`, `util.CanonRefs`. On `util.Obj` (bodies): `Has` (present, even
null), `Str`, `Num`, `Truthy`, `IsNull`, `Obj`, `Array`.
Regexps: Go's `\s` is ASCII only, use `util.JSSpace` where JavaScript's `\s` would meet user text; avoid `(?i)` on
`[a-z]` where it matters (Go folds `k` with the Kelvin sign, JavaScript without `/u` does not); `\w`, `\d`, `\b` are
ASCII in both.

## Tests

`make test` (= `make go-test`: `go vet ./...` + `go test ./...`). Nothing but Go is needed: the browser's
JavaScript is tested in goja and the expected answers are files (below). Three kinds of tests:

- **Unit and module tests** in each package (`internal/…`, `cmd/organizer`), with `apitest` (below).
- **The HTTP contract**, `contract/`: each scenario runs the real executable on a fresh data folder and free port, and
  talks HTTP to it as the app, the Thunderbird add-on, the desktop app and scripts do: statuses, the keys of every JSON
  object, texts. One package per area (`accounts`, `entries`, `inventory`, `mail`, `misc`, `scripts`: longer
  sequences of requests, as a program with a token sends them); each builds the server once
  (`ORGANIZER_SERVER_BIN=path` tests another build). `contract.Start(t, contract.Opts{})`, `srv.JSON(t, method, path,
  body, opts…)`, `HasKeys`, `IsError`, `Equal` (`contract/contract.go`). A change of behaviour visible over HTTP gets
  its assertion there.
- **The browser's JavaScript**, in goja (`internal/jsmod` loads public/js's ES modules): the quick bar's parser
  against the vectors it shares with `internal/parse`, mailtext.js, schedule.js against the agents' schedule and
  semver.js against the history's (`internal/webjs`).

### Recorded answers

Some tests compare with answers kept in `testdata` files, read with `internal/golden`: the differential scenario
(`internal/entries/testdata/answers.json`: the answers, notifications and tables of a long sequence of requests
covering entries, documents, mail, the history, versions, releases, export/import and the tour; blanked: instants,
random names, today's date), the visibility SQL (`internal/vis/testdata/vis.json`), the maintenance commands' tables
(`cmd/organizer/testdata`), a password hash (`internal/auth/testdata`), the cleaning of web pages
(`internal/webpage/testdata`), the mail text functions (`internal/mail/testdata/vectors.json`), the app icons
(`internal/appicons/testdata`), and the schemas (`testdata/schema.txt` of `internal/db` and `internal/accounts`).

Except the schemas, these files are written by hand. When a change on purpose makes one of these tests fail (a text, a
JSON key, a rule of the visibility SQL), change the file, only where the change is meant to reach, and say so in the
commit: its diff is reviewed like code. A new case is added the same way, its expected answer worked out from the rules
(not copied from what the server answers, or the test proves nothing). An app icon whose description changes is no
longer compared (look at the new picture).

`apitest` runs a server on a temporary data folder, in the test's process:

```go
s := apitest.Start(t)
fede := s.Setup("fede", "test-password")          // first account, admin of workspace 1
st, v := fede.JSON("POST", "/api/workspaces", map[string]any{"name": "Lab"})
_, inv := fede.Obj("POST", "/api/admin/invites", nil)
marco := s.Register(inv["code"].(string), "marco", "marco-password")
script := s.WithToken(token); script.Headers["X-Workspace"] = "1"
apitest.Path(v, "rows", 0, "event")
```

A test in a module's package imports the packages whose routes it needs (`_ "organizer/internal/core"` for
setup and login). Tests in `cmd/organizer` see every module. One `apitest` server at a time per test binary (the
databases are global, as in the server): the contract's packages, with a process per scenario, run in parallel.
Examples in tests and docs are invented (`SCH-042`, `fede`, `test-password`), never real data.

### Approved devices in tests

A new instance has approved devices on (package `devices`), most tests do not expect it: `apitest.Start`/`Open` run
with `DEVICES=off`, and so does `contract.Start` (`Opts{Env: {"DEVICES": ""}}` turns them on). A test of devices uses
`apitest.StartDevices(t)`: `Setup` then keeps the device cookie in `Client.Device` (answers that set `dev` update it,
like a browser), `s.NewDevice(name)` is a client that said hello (its state, with the code, is the second value),
`c.Login`/`c.Register` sign in on that client's device. `contract/accounts/devices_test.go` is the HTTP flow end to
end.

## Approved devices

`docs/design/DEVICES.md`, the endpoints in `docs/API.md`. The router calls `devices.Attach` (the request's device from
the `dev` cookie, in the request's context: `devices.Of(r)`) and `devices.Check` before anything else but `/healthz`;
with a session it also asks `devices.SessionOK`. Routes that open sessions or make tokens ask the device to bind them
to: `devices.ForLogin(c, uid)` (login, `/api/auth/token`), `devices.AtSetup`, `devices.CheckRegister` +
`devices.AtRegister` (invites), `devices.ForToken` (`POST /api/tokens`); with the feature off they give 0 (no device)
or the request's approved device, and never fail. The switch is `instance_settings` (`devices`, `devices_admin_ok`) in
accounts.db; `DEVICES=off` (`config.DevicesOff`) overrides it.
