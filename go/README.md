# Organizer server in Go

Organizer's server: one Go program, SQLite inside (pure Go, no cgo), serving the API and the app (`public/`, as it
is), with the data in one folder (`DATA_DIR`: `accounts.db`, one SQLite file per workspace, `uploads/`,
`vapid.json`). It began as the port of the Node server of 0.35, which is gone from the repository (0.36): the
package names, the notes below and the frozen test files (*Node's answers, recorded*) still say where each piece came
from, and the data folders of 0.35 migrate by themselves at the first start.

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
cmd/organizer/main.go      start-up (index.js): accounts.db, start-up tasks, listen, SIGINT/SIGTERM
cmd/organizer/cli.go       `organizer <command>`: the maintenance commands (cli.js, snapshot.js); no command = the server
cmd/organizer/modules.go   one blank import per module package: what is not imported there does not exist
internal/config            environment variables (PORT, HOST, DATA_DIR, CLIENT_IP_HEADER, MAX_UPLOAD_MB, …)
internal/util              util.js + the JavaScript semantics the Node code relied on (below)
internal/i18n              i18n.js; it.json is the Italian catalog
internal/db                db.js: open, migrations, Row, Q, WS (the request's workspace), transactions, itemstate.js
internal/perms             public/js/perms.js + the Node server's perms.js
internal/auth              auth.js: scrypt hashes, cookie, validation, random codes
internal/accounts          accounts.js (Acc = accounts.db)
internal/events            events.js: SSE (/api/events), Bump, Rev, DropUser, the Thunderbird extension's streams
internal/notify            notify.js: Notify, PushTo (push via the notify.SendPush hook), MentionedIn, NotificationsOf
internal/access            access.js: the access log
internal/usage             usage.js (+ POST /api/usage)
internal/vis               the visibility SQL of api.js (VIS, PVIS_ANY, TVIS_ANY, …) and FVIS of folderstate.js
internal/zip               zip.js
internal/api               the registry: Route, Ctx, User, Sync, AfterWrite, Static, Startup
internal/server            index.js: the router (auth, CSRF, permissions, errors), static files, /healthz
internal/core              api.js: setup, login, register, invites, logout, me, events, sync (core), admin invites/users/backup
internal/workspaces        workspaces.js
internal/tokens            tokens.js (+ /api/info, /api/changelog)
internal/devices           Go only: approved devices (docs/design/DEVICES.md), the router's gate, `organizer devices`
internal/accessapi         access-api.js
internal/apitest           test server and clients
internal/parse             public/js/parse.js, the quick bar's parser (vectors shared with the JS one: internal/parse/testdata/vectors.json)
internal/entries           api.js: entries, projects, inventory, shares, refs, backlinks, archive, categories
internal/documents         api.js: documents, uploads, revisions, doc kinds, notes on documents
internal/contacts          contacts.js
internal/trash             trash.js
internal/mail              mail.js, maildata.js: mails written in the app, conversations and topics (data, links, sync)
internal/thunderbird       thunderbird.js: the conversations' routes and the Thunderbird extension's side
internal/folders           folders.js, folderstate.js (PROTOCOL.md: what the computer that has a folder does)
internal/history           history.js (+ public/js/semver.js): item history, notes on changes, versions, releases, project trees
internal/transfer          transfer.js: export and import of one's data
internal/tour              tour.js: the Organizer tour's workspace
internal/demo              demo.js: the demo data (`organizer demo`)
internal/agents            personal agents (docs/design/AGENTS.md), in place of bots.js and botstate.js
internal/agents/policy     an agent's policy and a workspace's ceiling, as data (also used by the accounts migration)
internal/mcp               Go only: the MCP server (/mcp, docs/API.md "MCP") for agents and people's assistants
```

### Packages for the rest

One package per Node file (or pair), named after it, under `internal/`. Exported Go names are the Node names
capitalised (`shareTargets` → `ShareTargets`, `ensureEntryThread` → `EnsureEntryThread`), so modules ported at
the same time can call each other by a name known in advance.

| Node | Go package | notes |
|---|---|---|
| api.js (entries, projects, items, shares, refs, backlinks, archive, categories) | `entries` | done; `api.Sync("entries", …)`; mail hooks below |
| api.js (documents, uploads, doc notes, doc kinds) | `documents` | done; `SaveUpload`, `SendStored`, `DownloadName` used by mail/history; `SendLinked` hook |
| contacts.js | `contacts` | done |
| history.js | `history` | done; itemstate.js is `db.ItemSnapshot` / `db.StateKey`; `FlushHistory` is an `api.AfterWrite` (it also empties item_dirty) |
| folders.js, folderstate.js | `folders` | done; sets `documents.SendLinked`; `FoldersSync(w, ws, uid)`, `Online(ws, id)`, `MimeOfName`. The computer's side (the desktop app) is described in `internal/folders/PROTOCOL.md`. Go only: a stack of live connections per folder and per computer (the newest is asked, the previous one takes over), and a revoked token ends the streams opened with it |
| transfer.js | `transfer` | done |
| webpage.js, remote.js | `webpage` | done. `FetchPublic` (fetchPublic) pins the checked IPs for the connection; `ParseURL`/`Abs` are JavaScript's URL class (WHATWG); `TestSameAsNode` compares the cleaning with Node's (recorded: `testdata/node.json`) |
| mail.js, maildata.js | `mail` | done; sets the entries hooks (below); `MailParts`, `OwnerSends`, `SendFile`, `NewThread`, `TouchThread`, `HandOverThread`, `FindThread`, `AutoLink`, `RelinkThread`, `ThreadsSync`…; the text functions are checked against Node's own answers (`testdata/vectors.json`, recorded from the Node functions) |
| thunderbird.js | `thunderbird` | done; streams: `events.OpenMailExtStream`, `events.NotifyMailExt`; `MigrateInbox`/`RelinkAllActive` are `api.Startup` (`thunderbird-inbox`, `thunderbird-relink` 1.5 s later) |
| chat.js, chatdata.js | `chat` | done. `core.ReadKey` is chatdata's readKey (the sync ETag); `DirectChannel(w, a, b)` (inside `w.Tx`), `MyChannels`, `ChannelReaders`, `CanManageChannels`, `ChatSync` |
| notifications.js | `notifications` | done (also /api/push/*); the helpers of notify.js are in `notify` |
| push.js | `push` | done: sets `notify.SendPush`; `VapidPublic()`, `SendPush(Sub, data)`, `Encrypt`/`Decrypt` (RFC 8291), the same vapid.json as Node |
| feedback.js, feedback-export.js | `feedback` | done; `Export(out, all)` is feedback-export.js: `organizer feedback-export [DIR] [--all]` (`make feedback`) |
| trash.js | `trash` | done; cleanTrash (start-up + every 6 hours) is an `api.Startup` |
| tour.js | `tour` | done (its sync part, `onboarded`/`tourWs`, is the core's); mail sets `tour.NewThread` (below) |
| demo.js | `demo` | done: `organizer demo [--force] [--workspace N]` (registered in `commands` by `cmd/organizer/demo.go`); `make seed` / `make demo` / `make dev-demo` |
| backup.js, snapshot.js | `backup` | done (the download is core's). `db.Migrate(d)` brings a restored file to the latest schema; a local `saveUpload` until `documents.SaveUpload` exists (TODO(documents)); `Snapshot` is `organizer snapshot DIR`, which `scripts/backup.sh` runs in the container |
| bots.js, botstate.js | `agents` | not ported: replaced by the personal agents (below, *Agents*); their endpoints answer 410 |
| appicons.js | `appicons` | done: an `api.Static`; `icons.json` comes from public/js/appicons.js (`go generate ./internal/appicons`, read with goja: no Node) |
| cli.js | subcommands of the binary | done: `cmd/organizer/cli.go` (`organizer users`, `reset-password NAME`, `make-admin NAME [WS]`, `invite [WS]`, `workspaces`, `access`, `requests`, `snapshot DIR`, `feedback-export [DIR] [--all]`); `make users` and the others run them in the container. A module's own subcommand goes in a file of `cmd/organizer` that registers it in `commands` from its `init` (the demo data: `commands["demo"]` in `cmd/organizer/demo.go`, run by `make seed` with `[--force]`) |

### Calls across modules (entries, documents, contacts, trash)

The functions take the workspace (`*db.WS`, inside the caller's transaction when it opened one) and who acts
(`*api.User`; texts written in the data, such as "reply received", are in `user.Lang`, the request's language: a
module that acts for someone else, like the tour, builds a `User` with the request's `Lang`). Bodies are `util.Obj`.

- `entries`: `GetEntry(w, id, uid)`, `EntryFor(w, id, user, level…)` (default "write"), `GetProject`, `GetItem`,
  `CreateEntry(w, b, user) int64`, `UpdateEntry(w, e, b, user)`, `AddLog(w, entryID, userID, text, system)`,
  `SyncEntryItems(w, entryID, user)`, `SyncEntryLinks(w, entryID)`, `BackfillLinks(w)`, `ShareTargets(w, names)
  Targets{IDs, All, Unknown}`, `AddShares(w, kind, id, ids, all)`, `InsertId(res)`, `ActorName(user)`, `Plain(text)`
  (a text for a notification), `CleanSubject`, `SHARE_TABLES`, `LINK_KINDS`, `KINDS`, `ARCHIVE_DAYS`.
- `documents`: `SaveUpload(r) Upload{Stored, Size, Sha256, Mime}`, `SendStored(w, d, inline)`, `DownloadName(d)`,
  `Disposition(name, inline)`, `DocKind(w, k)`, `DocKinds(w)`, `IsJsonRequest(c)`, `INLINE_OK`, `MIME_EXT`,
  `Extname` (Node's path.extname), `RandomName()`, `FileOf(stored)`, `MaxUpload()`.
- `trash`: `Purge(w, cond, only)`, `PurgeExpired(w)`, `FileKept(w, stored)` (history.js fileKept, needed here).
- `parse`: `ParseQuick`, `ParseDate`, `ExtractCodes`, `ParseShares`, `ShareToken`, `IsYmd`, `Today`, `AddDays`,
  `CODE_OK`, `ALL`, `EVENTUALLY`.
- `history`: `FlushHistory(w, userID)` (0 = nobody; runs in the caller's transaction when one is open), `DiffStates(a,
  b)`, `HistoryOf(w, itemID)`, `RecentHistory(w, ids, limit)`, `TreeItems(w, root)`, `ProjectItemIds(w, project,
  deep)`, `VersionsOf`, `NextTag(w, item, bump)`, `BumpTag(tags, bump)` (semver.js), `MakeVersion(w, item, user,
  VersionOpts{…})`, `CreateRelease(w, root, user, name, notes, pick)`.

Hooks, because the module that has the code imports the one that needs it (Go has no import cycles):

- `mail` sets, in its `init`, `entries.EnsureEntryThread = func(w, e *db.Row) int64` (maildata ensureEntryThread:
  returns the thread id), `entries.AutoLink = func(w, threadID, uid, text)`, `entries.RelinkItem = func(w, itemID)`,
  `entries.EnsureTopic = func(w, threadID)`. A server (or test) that does not import `mail` has mail entries without
  conversation and nothing linked. The hooks have no request: a topic they create without subject is "(no subject)"
  in its owner's language (users.lang, which the router keeps from X-Lang), where Node used the request's.
  (`public/js/mailtext.js`, the quoting of received mails, is the app's only: the server never imported it.)
- `folders` sets `documents.SendLinked = func(c *api.Ctx, d *db.Row, inline bool, name string)` (folders.js
  sendLinked): without that package a document in a connected folder answers 404.
- `mail` also sets `tour.NewThread = func(w, ownerID int64, subject, at string) int64` (maildata newThread with
  its `at`). Without the mail package the tour's workspace has no mail conversations (its delivery messages and
  the received mail are left out, `ids.thread` is null).

`internal/entries/differential_test.go` sends to this server the requests the Node server answered and compares the
answers, the notifications and the tables with Node's, recorded in `internal/entries/testdata/node-answers.json`
(blanked: instants, random names, today's date; the tour's due dates only as present or not). It covers entries,
documents, mail, the history, versions, releases, export/import and the tour (zip answers compared by their files).
A new step, or an answer changed on purpose, needs its key in that file, written by hand (*Node's answers, recorded*).

`cmd/organizer/testdata/node-routes.txt` lists every route the Node server had, with its file; `go test -v -run
TestRoutesAsInNode ./cmd/organizer` prints those Go does not have. `TestRoutesAreNotAmbiguous` fails if two routes of one method can
match the same path (Node took the first registered; Go's registration order is not Node's, so it must never
matter).

## A route

```go
package workspaces

func init() {
	// Node: route('PATCH', '/api/workspaces/:id', handler, { ws: false })
	api.Route("PATCH", "/api/workspaces/:id", func(c *api.Ctx) any {
		b := c.Body()                       // await body(): util.Obj, the JSON object ({} when empty)
		ws := accounts.WorkspaceByID(c.Params["id"]) // params are URI-decoded strings
		if ws == nil {
			util.Fail(404, "Workspace not found") // fail(): panics, the router answers {"error": …}
		}
		name := b.Str("name", 80)           // str(b.name, 80)
		if name == "" {
			util.Fail(400, "The name cannot be empty")
		}
		accounts.Acc.Exec("UPDATE workspaces SET name = ? WHERE id = ?", name, ws.Get("id"))
		return nil                          // undefined → 204; anything else → 200 JSON
	}, api.NoWS)
}
```

- Options (Node's route options): `api.AuthNone`, `api.AuthAdmin` (default: signed in), `api.NoWS` (`ws: false`;
  the default is `auth != "none"`), `api.Quiet`, `api.Bound`, `api.Area("magazzino")`, `api.Level("read")`.
- Patterns are Node's: `:name` is one segment, the rest a regexp anchored at both ends (a `.` matches any
  character, as it did). Matching is on the path as sent (percent-encoded); params are decoded.
- `Ctx`: `R`, `W` (the response, a Flusher for streams), `URL`, `User` (nil only on `AuthNone` routes), `Token`
  (the session cookie, '' with an API token), `Query` (last value wins), `Params`, `Lang`, `Route`, `WS`.
  `c.Tr("text", vars)` is `tr()`; `c.Perms()`; `c.Header(name)`.
- `User`: `ID`, `Username`, `Name`, `IsAdmin` (of the active workspace), `WorkspaceID` (0 = none), `APIToken`
  (0 = the app), `Perms` (nil = everything), `Bound` (0 = not bound), `Bot`, `Lang`.
- Return values: `nil` → 204; `api.JSONNull` → `null`; maps, slices, `*db.Row`, `[]*db.Row` → JSON (no HTML
  escaping). A handler that writes the response itself (a file, a stream, a 304) returns `nil` after writing:
  the router sees the answer started and adds nothing.
- Raw bodies (uploads): `api.ReadBody(c.R, limit)` (413 beyond), or stream `c.R.Body`; `api.MaxJSON` is the JSON
  limit (1 MB). `c.BodyValue()` is the decoded body when it is not an object.
- The router does what `handleApi` did, in the same order: 404 without a route; CSRF (`X-Requested-With:
  organizer` for non-GET without a token); Bearer token + `X-Workspace`, or the `sid` cookie; `users.lang` from
  `X-Lang`; 401/403/409 by the options; `Area` permission; `/api/mailpkg/<ws>x…` picks its workspace from the
  token; the handler in the workspace's scope; after a non-GET the `AfterWrite` hooks (even when it failed); usage;
  `events.Bump` for non-GET non-quiet routes; every API request is logged when its answer is over.

## Errors and texts

- `util.Fail(status, "English text {name}", map[string]any{"name": v})` stops the request. The message is
  translated when sent, in the request's language (`X-Lang`, else `Accept-Language`). A placeholder starting with
  `_` is translated too (`{_area}`).
- Any other panic is a 500 "Internal server error", logged with its stack; a SQLite constraint failure is 409
  "Conflict with existing data" (as index.js did).
- New texts: add the English → Italian pair to `internal/i18n/it.json` (keys in English, `"Open||project status"`
  for a context). it.json is the catalog, edited by hand (it began as the Node server's locales/it.js).
- Notifications are in the recipient's language: `notify.Notify(ids, notify.Note{WS: c.WS.ID, Kind: "mention",
  Title: notify.T("{actor} mentioned you", vars), Body: notify.Plain(text), URL: "#/v/12", Actor: c.User.ID})`.

## Database

- `accounts.Acc` is accounts.db (Node's `acc`); `c.WS` is the request's workspace (Node's `db`: nil without one,
  and using it then panics "No active workspace for this operation"); `c.WS.ID` is `currentWorkspace()`.
  Background work: `accounts.Scope(wsRow)` or `db.Workspace(id, file)` (Node's `withWorkspace`).
- `Exec(sql, args...) db.Result{Changes, LastInsertID}`, `Get(...) *db.Row` (nil = no row), `All(...) []*db.Row`
  (never nil). Errors panic. Positional `?` or named: `c.WS.All("… WHERE x = $uid", db.P{"uid": id})` (`$uid`, the
  same SQL as Node). Arguments are bound as Node's SQLite module bound them: float64 integers as integers, NaN as NULL,
  bools as 1/0, `*int64`/`*string` nil as NULL.
- Ids from the URL: pass `util.Num(c.Params["id"])` to the query, as Node passed `+params.id` (a non-number is NaN
  → NULL → no row → your 404); use `row.Int("id")` once the row is found.
- `*db.Row` keeps the column order (the JSON is written in that order): `Get`, `Int`, `IntP`, `Str`, `Float`,
  `Truthy`, `IsNull`, `Has`; `Set(k, v)` adds or replaces (`{...row, k: v}`), `Delete`, `Clone`, `Map`.
  `db.NewRow("id", 1, "name", "x")` builds one. `db.Ints(rows, "id")`, `db.Strs(rows, "code")` are `.map(r => r.x)`.
- Transactions: `c.WS.Tx(func() { … })` is `tx()`: everything through `c.WS` inside it is in the transaction
  (helpers that take a `*db.WS` just work), committed at the end, rolled back on panic. `accounts.Atx(func(q db.Q)
  { … })` is `atx()`: inside, use `q`, not `accounts.Acc` (helpers that read accounts.db inside take an optional
  `q`, e.g. `accounts.RoleIn(ws, user, q)`).
  Each file has a pool of connections, so requests run in parallel (Node ran one at a time): a write through the
  pool while the same request holds a transaction waits for itself and fails after 5 s. Keep it inside `q`/`c.WS`.
- JSON kept in the database: write it with `util.JSON(v)` (JSON.stringify: no HTML escaping), read it with
  `db.ParseJSON` when it will be written again or compared as text (it keeps the order of the keys, as JSON.parse
  does); plain `encoding/json` into structs is fine otherwise.
- Times: `util.Now()` is `new Date().toISOString()`; `util.ISO(t)`, `util.NowMs()` (`Date.now()`),
  `util.ParseISO`.

### Migrations

`db.MIGRATIONS` (workspaces) and `accounts.MIGRATIONS` begin with the Node server's lists (its db.js and accounts.js),
verbatim; the version is `PRAGMA user_version` = how many ran. Never change one that was released: add a
`db.Migration{SQL: "…"}` at the end (`Step: func(q db.Q)` for Go code in the same transaction; `Own` for one that
needs pragmas outside a transaction and sets user_version itself). Keep them additive (new tables, new nullable or
defaulted columns). The first Go-only ones are the agents' (accounts v10: `agentsFrom034` in
`internal/accounts/agents_migrate.go`; workspaces v37: `step37`): the bots become agents. The Node server of 0.35
refuses the backups of a newer version, so going back to it means the data folder of before the upgrade. The
compatibility tests (`cmd/organizer`) check that Go migrates the data Node made (frozen fixtures) as it migrates old
data.

`c.WS.FreshID("mail_topics")` is db.js `freshId()` (v36): new mail topics and conversations take an explicit
id that is never reused (maildata.js newTopic/newThread, thunderbird.js topic move); call it in the inserting
transaction.

## /api/sync

The core (`internal/core/sync.go`) answers the ETag/304 and builds an `api.SyncReq` once: `C`, `UID`, `Cutoff`,
`P` (binds `$uid`, `$cutoff`), `Kinds` (SQL list of the readable entry kinds), `Where` (the entries sent, alias
`e`), `OwnBots`, `Can(area)`, `All(area, sql, args...)` (Node's `all()`: `[]` when the area cannot be read). Each
module adds its keys from its `init`:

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
`trashCount: 0` to add to. The rest of api.js's sync object belongs to the modules: entries (`projects`, `entries`,
`logs`, `entryDeps`, `entryItems`, `items`, `itemAliases`, `itemLinks`, `entryProjects`, `projectItems`,
`categoryColors`, `attachments`, the shares of entries/projects, trash counts of entries/projects/items), history
(`itemVersions`, `releases`, `releaseItems`, `projectTrees`), documents (`docs`, `docKinds`, `customDocKinds`,
`docNotes`, docnote shares, trash counts of documents and notes), contacts (`contacts`, contact shares and trash),
folders (`folders`, folder shares), mail (`mailTopics`, `topicLinks`, `mailThreads`, `mailMsgs`, `threadLinks`,
mail/mailtopic shares, mail trash count), chat (`chatChannels`, `chat`, `chatUnread`, `canManageChannels`), agents
(`agents`, `agentTasks`, `agentLinks`, `agentRules`, `agentApprovals`: Node's bots' keys are not there). Each returns
its empty values when the area cannot be read, as api.js did.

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
`agent` (`api.User.Agent`, `OwnerID`; `Bot` too, so the checks of 0.34's bots apply to it); its token goes through the
router as anybody's, and the guard (`guard.go`) makes `user.Perms` what its policy, its owner and the ceiling allow, so
the other modules' handlers need nothing for agents. The visibility SQL (`vis`) reads its scope from `agent_scope`.
For the MCP server (and any module acting for an agent), with `w` the workspace and `u` the request's user:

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

The Node code leans on JavaScript conversions; `util` has them so the port behaves the same:
`util.Str(v, max)` (`str()`: String, trim, cut), `util.JSString` (String()), `util.JSNumber`/`util.Num` (Number(),
unary +), `util.Truthy`, `util.Trim` (String.prototype.trim), `util.Len16`/`util.Slice16` (`.length`/`.slice`
count UTF-16 units: emoji are 2), `util.NumberToString`, `util.DecodeURIComponent`,
`util.EncodeURIComponent`, `util.CanonRefs`. On `util.Obj` (bodies): `Has` (`!== undefined`), `Str`, `Num`,
`Truthy`, `IsNull`, `Obj`, `Array`.
Regexps: Go's `\s` is ASCII only, use `util.JSSpace` where Node's `\s` met user text; avoid `(?i)` on `[a-z]`
where it matters (Go folds `k` with the Kelvin sign, JavaScript without `/u` does not); `\w`, `\d`, `\b` are ASCII
in both.

## Tests

`make test` (= `make go-test`: `go vet ./...` + `go test ./...`). Nothing but Go is needed: the browser's
JavaScript is tested in goja and Node's answers are frozen files (below). Three kinds of tests:

- **Unit and module tests** in each package (`internal/…`, `cmd/organizer`), with `apitest` (below).
- **The HTTP contract**, `contract/` (it began as the port of the JavaScript suite of 0.35): each scenario runs the
  real executable on a fresh data folder and free port, and talks HTTP to it as the app, the Thunderbird add-on,
  the desktop app and scripts do: statuses, the keys of every JSON object, texts. One package per area (`accounts`,
  `entries`, `inventory`, `mail`, `misc`, `cli`: the sequences of requests the CLI of 0.35 sent, which scripts
  may still send); each builds the server once (`ORGANIZER_SERVER_BIN=path` tests another build).
  `contract.Start(t, contract.Opts{})`, `srv.JSON(t, method, path, body, opts…)`, `HasKeys`, `IsError`, `Equal`
  (`contract/contract.go`). A change of behaviour visible over HTTP gets its assertion there.
- **The browser's JavaScript**, in goja (`internal/jsmod` loads public/js's ES modules): the quick bar's parser
  against the vectors it shares with the Go port (`internal/parse`), mailtext.js, schedule.js against the agents'
  schedule and semver.js against the history's (`internal/webjs`).

### Node's answers, recorded

The tests that compared Go with Node read what Node answered from `testdata` files, recorded while it was in the
repository: the differential scenario (`internal/entries/testdata/node-answers.json`), data folders Node made and
migrated, its backup, the visibility SQL and console.table (`cmd/organizer/testdata/node/`, databases gzipped, read by
`fixtures_test.go`), a Go password hash Node verified (`internal/auth/testdata`), the cleaning of pages
(`internal/webpage/testdata/node.json`), the mail text functions (`internal/mail/testdata/vectors.json`), the app
icons drawn by Node (`internal/appicons/testdata`). `internal/golden` reads them.

Node is gone, so they are never recorded again: they are frozen, and they document how Node behaved. When a change on
purpose makes one of these tests fail (a text, a JSON key, a rule of the visibility SQL), change the file by hand,
only where the change is meant to reach, and say so in the commit: the diff of the file is reviewed like code, since
nothing checks it against Node any more. A new case is added the same way, its expected answer worked out from the
rules (not copied from what Go answers, or the test proves nothing). An app icon whose description changes is no
longer compared (look at the new picture). The data-folder fixtures are not edited: a test that needs other data
makes it with Go.

`apitest` runs a server on a temporary data folder, in the test's process:

```go
s := apitest.Start(t)
fede := s.Setup("fede", "test-password")          // first account, admin of workspace 1
st, v := fede.JSON("POST", "/api/workspaces", map[string]any{"name": "Lab"})
_, inv := fede.Obj("POST", "/api/admin/invites", nil)
marco := s.Register(inv["code"].(string), "marco", "marco-password")
bot := s.WithToken(token); bot.Headers["X-Workspace"] = "1"
apitest.Path(v, "rows", 0, "event")
```

A test in a module's package imports the packages whose routes it needs (`_ "organizer/internal/core"` for
setup and login). Tests in `cmd/organizer` see every module. One `apitest` server at a time per test binary (the
databases are global, as in the server): the contract's packages, with a process per scenario, run in parallel.
Examples in tests and docs are invented (`SCH-042`, `fede`, `test-password`), never real data.

### Approved devices in tests

A new instance has approved devices on (package `devices`), the tests written before them do not expect it:
`apitest.Start`/`Open` run with `DEVICES=off`, and so does `contract.Start` (`Opts{Env: {"DEVICES": ""}}` turns
them on). A test of
devices uses `apitest.StartDevices(t)`: `Setup` then keeps the device cookie in `Client.Device` (answers that set
`dev` update it, like a browser), `s.NewDevice(name)` is a client that said hello (its state, with the code, is the
second value), `c.Login`/`c.Register` sign in on that client's device. `contract/accounts/devices_test.go` is the
HTTP flow end to end.

## Approved devices

Go only, not in Node (`docs/design/DEVICES.md`, the endpoints in `docs/API.md`). The router calls
`devices.Attach` (the request's device from the `dev` cookie, in the request's context: `devices.Of(r)`) and
`devices.Check` before anything else but `/healthz`; with a session it also asks `devices.SessionOK`. Routes that
open sessions or make tokens ask the device to bind them to: `devices.ForLogin(c, uid)` (login, `/api/auth/token`),
`devices.AtSetup`, `devices.CheckRegister` + `devices.AtRegister` (invites), `devices.ForToken` (`POST
/api/tokens`); with the feature off they give 0 (no device) or the request's approved device, and never fail.
The switch is `instance_settings` (`devices`, `devices_admin_ok`) in accounts.db; `DEVICES=off` (`config.DevicesOff`)
overrides it.
