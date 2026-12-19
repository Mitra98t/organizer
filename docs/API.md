# Organizer API

The same REST API the app uses, open to external programs: the CLI (`cli/`), bots (Telegram, Matrix…), scripts, integrations. Everything is JSON over HTTP, with no client-side dependencies.

API version: **1** (`GET /api/info`). The number changes only if an existing client would stop working; new fields in the responses can arrive at any time, so ignore those you do not know.

Some identifiers are Italian words, kept for compatibility with existing data: the permission areas (`voci`, `progetti`…), the link kinds (`[[voce:ID]]`, `[[progetto:ID]]`…) and the built-in document kinds (`schema`, `manuale`, `foto`, `altro`). Their meaning is given where they appear.

**Language**: error messages and notifications are in English, or in Italian when the request says so: the `X-Lang: it` header (the app and the CLI send it), otherwise the browser's `Accept-Language`.

## Authentication

Each program uses a **personal token**: it has the same permissions as the person who created it, in all their workspaces, or in one only if it was created bound to it. A program that should act under its own name uses a **bot** (below).

- **From the app**: Settings → *CLI and tokens* → **Create token**, choosing where it works (only the current workspace, or all of yours). The token (`org_…`) is shown only once; from there you see when it was last used and revoke it. **Connect a computer** makes one for the CLI and shows the `org login … --token …` command to paste.
- **With user and password** (this is what `org login` does):
  ```bash
  curl -X POST http://localhost:8080/api/auth/token \
    -H 'X-Requested-With: organizer' -H 'Content-Type: application/json' \
    -d '{"username":"fede","password":"…","name":"backup script"}'
  # → {"id":3,"name":"backup script","token":"org_…","user":{…}}
  ```
  Same attempts limit as the login (10 errors in 15 minutes).

Then on every request:

```
Authorization: Bearer org_…
X-Workspace: 2          (optional)
```

- **Workspace**: each workspace has its own data. `X-Workspace` says which one to work on (the ids from `GET /api/workspaces`); without it, the one the person last used in the app applies, so it can change. **A program should always send it.** A workspace one is not part of → `403`.
- **Token bound to a workspace** (bots' tokens always; people's when created so): it works only there. Another `X-Workspace` → `403`; the endpoints outside the workspaces (creating or switching workspaces, the account, the personal mail of the Thunderbird extension) → `403`; `GET /api/workspaces`, `GET /api/me` and the notifications show only its workspace. `GET /api/me` says `bound` (the workspace id) for such a token.
- An invalid or revoked token → `401` on any endpoint.
- With the token the `X-Requested-With` header is not needed: it is the CSRF protection of the app, which uses a cookie. Requests without a token (like `/api/auth/token`) must have it.
- Tokens are revoked from the app, with `DELETE /api/tokens/:id`, and all together when an admin resets the person's password. A token cannot create other tokens.

## Permissions

Each member of a workspace has a level per area: `none` (does not see it), `read`, `write`. Areas: `voci` (todos and notes), `mail`, `progetti` (projects), `magazzino` (inventory), `documenti` (documents), `contatti` (contacts), `chat`. Admins always have everything; someone with no settings has write access everywhere. The rules (and the dependencies: writing mails requires reading contacts, documents, inventory and projects, and so on) are in `public/js/perms.js`, shared by app and server.

- `/api/sync` returns `perms` (yours; `null` = everything) and sends only the data of the areas you can read; to admins also `memberPerms` (`{ userId: perms | null }`).
- A request outside the permissions answers `403` with the reason ("You are not allowed to change the Mail area in this workspace"). Entries belong to the area of their kind (mails to `mail`, todos and notes to `voci`).
- Without write access to projects and inventory, `@new` in an entry does not create the project (403) and `#NEW` does not create the item (it stays text).
- `POST /api/usage` `{ page: "agenda" }`: the app says which section was opened (for the usage below; the CLI does not need it).
- `GET /api/admin/usage?days=30` (whoever runs the instance only): per account `{ activeDays, views, writes, perDay, areas: [{ area, views, writes }], lastUse, lastLogin, sessions, tokens, workspaces, involved: [{ user_id, n }] }`.
- `GET /api/admin/requests?limit=300&who=token|anon&errors=1` (whoever runs the instance only): the API requests written (with a token or without login), newest first, with `tokens` (7 days), `anon` (24 hours: `n`, `refused`, `ips`, `routes`) and `dropped`.
- `GET /api/admin/access?limit=200&failed=1` (whoever runs the instance only): the access log, newest first `{ rows: [{ at, event, user_id, username, name, ip, country, agent }], failed24h, ips24h, failed }` (`failed` = the events that count as failed attempts).
- `PATCH /api/admin/users/:id` `{ perms: { mail: "read", chat: "none", canali: "write", … } }` (admins only; `perms: null` = full access, without managing channels): areas not given stay at write and the dependencies are completed by raising what is needed. `canali` (managing chat channels) is `none` if not given.

## Visibility and sharing

Inventory and documents belong to the whole workspace. Entries, projects, contacts and notes on documents are private to whoever creates them (admins included) and are shared:
- in the text: `+user` (they see it too), `++user` (they see it and the entry is assigned to them), `+all` (everyone); they work for `POST /api/entries`, the title in `PATCH /api/entries/:id`, `share: ["user", "all"]` in `POST /api/projects` and the text of notes on documents;
- `PUT /api/shares/:type/:id` `{users: [id…], all: true|false}` replaces the list (only the creator); type: `entry`, `project`, `contact`, `docnote`, `mail` (a mail conversation: only its owner), `mailtopic` (a whole mail topic, all of its conversations also those that join it later: only its owner; `mailTopics[].shared_all` in `/api/sync`), `folder` (a connected folder: only whoever connected it).

`POST /api/entries` also accepts `client_id` (generated by the client: if the entry with that `client_id` already exists, it returns that one instead of creating another) and `done` (`true` or the date: the todo arrives already done), for entries created offline.

`POST /api/refs` `{refs: [["voce", 12], ["progetto", 3]…]}` → `{"voce:12": {status: "ok", kind, title, done} | {status: "hidden"} | {status: "gone"}}`: for the `[[kind:ID]]` links that are not in the data (archived, not shared, deleted). Of those not shared it only says they exist. Kinds: `voce` (entry), `doc`, `progetto` (project), `contatto` (contact), `mail` (a conversation: `ok` with `title` and `topic` only for whoever receives it), `topic` (a whole mail topic: `ok` with `title` and `threads`, how many of its conversations whoever asks sees; `hidden` when they see none). `GET /api/backlinks/topic/:id`: the entries that quote it.

In `/api/sync` each object has `shared_all`, and `shares` lists `{kind, obj_id, user_id}` of what you see. An entry is also seen by its assignee, a subtask by whoever sees the entry above it.

## Conventions

- Request and response bodies in JSON (`Content-Type: application/json`), except file uploads and downloads.
- Errors: HTTP status and `{"error": "readable message"}`. `400` invalid data, `401` not authenticated, `403` not allowed, `404` not found (or not visible to you), `409` conflict (e.g. code already used), `413` too large, `429` too many attempts.
- `204` without a body when there is nothing to return; creations answer `{"id": …}`.
- Dates: due dates are `YYYY-MM-DD`; instants are ISO 8601 UTC (`2026-10-27T14:37:49.124Z`).
- **`today`**: where relative dates are accepted (`!tomorrow`, `"fri"`), pass today's date in your time zone (`"today": "2026-10-27"`), otherwise the server's applies.
- Deleting moves to the **trash** (recoverable for 30 days, see below).
- The HTTP tests (`test/contract-*.test.js` and the other tests that start a server, see `test/README.md`) are the executable version of this page: status codes, JSON shapes (the keys of every object in `/api/sync`) and error texts.

## Reading

| | |
|---|---|
| `GET /api/info` | `{app, version, api, minApp}`, without authentication. `minApp` (Go server): the oldest version of the native app it works with; an older app asks to be updated |
| `GET /api/export` | `.zip` with `organizer-export.json` and `files/`: the workspace's inventory and documents and what the requester created (areas they can read) |
| `POST /api/import` | body: the `.zip` of an export → summary (`articoli` new items, `articoliUniti` items already present, `documenti`, `voci` entries, `progetti`, `progettiUniti`, `contatti`, `contattiUniti`, `note`, `conversazioni`, `saltati` skipped areas); adds without overwriting, only in the areas where they can write |
| `GET /api/me` | account, active workspace (`id`, `name`, `role`) and list of workspaces |
| `PATCH /api/me` | `{name}`, `{password, current}` or `{mailIgnore: [...]}`: the rules for "to save" contacts not to suggest (whole addresses or pieces of address or name; in `/api/sync` as `mailIgnore`) |
| `GET /api/workspaces` | your workspaces: `[{id, name, role}]` |
| `GET /api/sync` | **all the workspace data** in one response (below) |
| `GET /api/entries/:id` | an entry with `projects`, `items`, `logs`, `subtasks`, `attachments`; even if archived |
| `GET /api/archive?q=text` | entries done more than 30 days ago (up to 200), filtered by text |
| `GET /api/trash` | contents of the trash |
| `GET /api/events` | real-time notifications (Server-Sent Events) |

`/api/sync` returns: `me`, `users` (`member: 1` for current members), `workspace`, `workspaces`, `projects`, `entries` (open and done in the last 30 days), `logs`, `entryItems`, `entryProjects` (projects besides the main `project_id`), `items`, `itemAliases` (alternative codes: `item_id`, `code`), `itemLinks` (composition `parent_id` → `child_id`), `projectItems`, `docs`, `contacts`, `categoryColors`, `docNotes`, `attachments`, `chat` (last 100 messages), `chatChannels` (with `read_id` and `unread` each), `chatUnread`, `trashCount`, `rev`. It supports `ETag`/`If-None-Match` (→ `304` if nothing changed).

`/api/events` sends a `change` event (`data: {"rev": …, "by": userId}`) on every change in the workspace and a `: ping` comment every 25 seconds. The simple way to react: on each `change`, read `/api/sync` again (with the ETag).

## Links

In any text (titles, notes, updates, mail text, project notes, chat) something is linked with a token:

| token | links |
|---|---|
| `[[voce:ID]]` | an entry (todo, mail or note) |
| `[[doc:ID]]` | a document |
| `[[progetto:ID]]` | a project (without adding the entry to the project, as `@tag` in the title would) |
| `[[nota:ID]]` | a note on a document (also on a piece of a PDF's text); private like the note: whoever cannot see it sees "not enough permissions" |
| `[[contatto:ID]]` | a contact |
| `#CODE` | an inventory item |

The app shows them as links with the current name; in sent mails (`.eml`, Thunderbird) they become the name in plain text. In a mail's text an inventory code written without `#` counts as a link to the item.

`GET /api/backlinks/:kind/:id` (kind: `voce`, `doc`, `progetto`, `contatto`, `articolo` = item): the entries that link the element, archived ones too, with `id`, `kind`, `title`, `due`, `done_at`, `contact`, `mail_subject`, `project_id`, `parent_id`, `updated_at`. A mail with `done_at` is sent, without it is to send. Besides the tokens these count: for an item `#CODE` in the entries; for a document the mail attachments; for a contact the mails to their address.

## Entries (todos, mails, notes)

An entry has `kind` (`todo`, `mail`, `note`), `title`, `notes`, `due`, `done_at`, `project_id` (main), `parent_id` (subtask), `assignee_id`, `contact`, `mail_cc`, `mail_subject`, `pinned`, `private`.

**`POST /api/entries`**: it is created from the text, with the quick bar syntax, which the server interprets:

```json
{ "text": "flash fw 2.3.1 #SCH-042 @rover !fri +marco", "today": "2026-10-27" }
```

| token | meaning |
|---|---|
| `t:` `m:` `n:` at the start | kind (default: the request's `kind`, otherwise `todo`) |
| `!today` `!tomorrow` `!fri` `!3d` `!2w` `!1m` `!eom` `!25/11` `!2026-11-25` | due date (for notes: when it happened); the Italian words work too (`!oggi`, `!domani`, `!ven`, `!3g`, `!2s`, `!fm`) |
| `@tag` | project, created if it does not exist; several `@` = several projects, the first one is the main one |
| `#CODE` | inventory item, created if it does not exist; it stays in the text |
| `+user` | shared with that person (`+all`: everyone) |
| `++user` | shared and assigned to that person |
| `>who` | the mail's recipient (an email, or a name from the address book) |
| `^ID` | waits for entry ID (a todo or mail one can see): until it is done the app shows it under ID instead of by its date |
| `!eventually` (`!primaopoi`) | no date, but it will happen: `eventually = 1`, `due = null` |

Other optional fields: `kind`, `parent_id`, `project_id`, `assignee_id`, `private`, `after_id` (waits for that entry). Response `{"id"}`.

**`PATCH /api/entries/:id`**, all optional:
- `title`: accepts the same tokens (`!mon` moves the due date, `@tag` adds a project);
- `notes`, `kind`, `done` (true/false), `pinned`, `private` (only the creator);
- `due`: `"2026-11-25"`, a quick bar date (`"fri"`, `"3d"`, `"25/11"`), `"none"` or `null` to remove it, `"eventually"`. A postponement leaves a trace in the history; any date (also `null`) sets `eventually = 0`;
- `eventually` (true/false): it will happen, nobody knows when (removes the date);
- `archived` (true/false): only for notes, archives the note (`archived_at`) or brings it back; it is not deleted and stays in `/api/sync`. Becoming another kind removes it;
- `assignee_id` (or `null`), `project_id` (or `null`);
- for mails: `contact` (To), `mail_cc`, `mail_subject` (`null` = follows the title);
- `awaiting` (true/false): the sent mail awaits a reply. Marking a mail as done (`done: true`) automatically sets `awaiting_reply = 1`; `awaiting: false` closes the thread (the history keeps "reply received"). Mails awaiting reply stay in `/api/sync` even after 30 days.

More:

| | |
|---|---|
| `POST /api/entries/:id/log` `{text}` | update in the history; `!date`, `+user` (shares) and `++user` (assigns) in the text change the entry |
| `DELETE /api/logs/:id` | removes an update (one's own, or any if admin) |
| `POST /api/entries/:id/projects` `{project_id}` | adds a project (if there is no main one, it becomes the main one) |
| `DELETE /api/entries/:id/projects/:pid` | removes a project (removing the main one, the next one becomes main) |
| `DELETE /api/entries/:id` | to the trash, with the subtasks |
| `POST /api/entries/:id/after` `{after_id}` | the entry waits for `after_id` (400 if they would wait for each other, also through others, or if one is a note) |
| `DELETE /api/entries/:id/after/:after` | it no longer waits for it |
| `PUT /api/entries/:id/after` `{after_ids}` | replaces everything it waits for (`[]` = nothing) |

In `/api/sync`, `entryDeps` lists the pairs `{entry_id, after_id}` (entry_id waits for after_id); `GET /api/entries/:id` has `after` (what it waits for) and `then` (what waits for it). When an entry is done, whoever has an entry that waited only for it (assignee, otherwise creator) gets a notification.

## Projects

Fields: `name`, `tag` (the one of `@tag`), `status` (`open`, `paused`, `closed`), `notes`, `parent_id`, `hue` (colour 0–359 or `null` = automatic), `private`.

| | |
|---|---|
| `POST /api/projects` `{name, tag?, parent_id?, private?}` | → `{id, tag}`; without `tag` it derives it from the name |
| `PATCH /api/projects/:id` | one or more of the fields above; a project cannot end up inside one of its subprojects |
| `POST /api/projects/:id/items` `{code}` | links an item by hand (created if it does not exist) |
| `DELETE /api/projects/:id/items/:itemId` | unlinks |
| `DELETE /api/projects/:id` | to the trash (only the creator or an admin) |

## Inventory

An item's fields: `code` (unique; letters, digits and `. _ - /`), `name`, `category`, `firmware`, `location`, `qty` (integer or `null`), `url`, `notes`, `status` (`""`, `evaluation` = being evaluated, `outdated`, `discarded`).

| | |
|---|---|
| `POST /api/items` `{code, …fields, project_id?}` | new item |
| `PATCH /api/items/:id` | fields; changing `code` also updates the `#CODE`s in the entries' text |
| `POST /api/items/:id/aliases` `{code}` | adds an alternative code (unique: it cannot be another item's code, main or alternative) |
| `DELETE /api/items/:id/aliases/:code` | removes an alternative code |
| `POST /api/items/:id/children` `{code}` | composition: the item contains `code` (created if it does not exist) |
| `DELETE /api/items/:id/children/:childId` | removes from the composition |
| `PUT /api/categories/color` `{name, hue}` | a category's colour (`hue: null` = automatic) |
| `DELETE /api/items/:id` | to the trash |

**History, versions, releases.** Every change to an item (fields, alternative codes, components, documents and their files) is kept as its whole state, with who and when; edits of the same field by the same person within 3 minutes are one change. A change is `{k}`: `start`, `deleted`, `restored`, `field` `{f, from, to}` (notes only `{f}` in lists), `alias+`/`alias-` `{code}`, `child+`/`child-` `{id, code}`, `doc+`/`doc-` `{id, name}`, `docfile` `{id, name, version, from}` (a new file in the same document), `docmeta` `{id, name, f, from, to}`. In `/api/sync`: `items[].head` (the item's last point of history), `itemVersions` `[{id, item_id, history_id, tag, note, created_by, created_at}]`, `releases` `[{id, item_id, name, notes, …}]` (`item_id` = the tree's root), `releaseItems` `[{release_id, item_id, version_id, tag, code}]`, `projectTrees` `[{project_id, item_id}]`.

| | |
|---|---|
| `GET /api/items/:id/history` | `{history: [{id, user_id, at, note, changes}], versions}`, oldest first |
| `PATCH /api/items/:id/history/:hid` `{note}` | the note on a change (`""` removes it) |
| `GET /api/items/:id/history/:hid` | that point: `{snapshot, prev, changes, user_id, at, note}` (`snapshot`: fields, `aliases`, `children [{id, code}]`, `docs`) |
| `GET /api/items/:id/history/:hid/docs/:doc/file` | a document's file as it was at that point |
| `POST /api/items/:id/versions` `{tag?, bump?, note?, history_id?}` | a version of the state of now (or of a point); without `tag` the next major.minor.patch after the item's highest, `bump` `patch`, `minor` (default) or `major`; the first is `1.0.0` |
| `PATCH /api/item-versions/:id` `{tag, note}` · `DELETE` | rename, delete (`409` when a release uses it) |
| `POST /api/releases` `{item_id, name, notes?, pick?}` | releases the tree of `item_id`: `pick` `{itemId: versionId \| "new"}`, the items not given as they are now (a version is made if they changed) |
| `GET /api/releases/:id` | the release with `links` (the tree's edges) and `items [{item_id, version_id, tag, code, snapshot, changed, exists}]` |
| `PATCH /api/releases/:id` `{name, notes}` · `DELETE` | |
| `GET /api/releases/:id/files.zip` | a folder per item (`CODE tag/`) with its files as released, and `release.txt` |
| `GET /api/releases/:id/items/:item/docs/:doc/file` | one file as released |
| `POST /api/projects/:id/trees` `{code}` · `DELETE /api/projects/:id/trees/:item` | whole trees linked to a project |
| `GET /api/projects/:id/activity?deep=1&limit=60` | `{items, history}`: the latest changes of the items the project follows (by hand and in its trees), newest first |

## Documents

Kinds (`kind`): `firmware`, `datasheet`, `schema` (schematic), `footprint`, `manuale` (manual), `foto` (photo), `altro` (other), plus those added by the workspace (`docKinds` in `/api/sync`, the full list; `customDocKinds` the added ones). `POST /api/doc-kinds` `{name}` adds one (one word, lowercase); `DELETE /api/doc-kinds/:name` deletes it and its documents become `altro`. An unknown kind becomes `altro`.

**Uploading a file**: the request body is the file as it is, the data goes in the query string. The body's `Content-Type` becomes the file's type (`application/pdf` to see it in the viewer).

```bash
curl -X POST "http://localhost:8080/api/items/7/docs?kind=firmware&version=1.1&name=fw_1.1.bin" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/octet-stream' \
  --data-binary @fw_1.1.bin
```

Parameters: `kind`, `name` (file name), `version`, `label` (shown name). A `firmware` with a version updates the item's `firmware` field. Limit: 200 MB (`MAX_UPLOAD_MB`).

**Linking a link** (repo, wiki, online PDF): same endpoint, **without** `name` in the query string, with a JSON body `{"url": "https://…", "kind": "datasheet", "label": "…", "version": "…"}`. `name` is what tells a file from a link: a `.json` file is uploaded with `Content-Type: application/json` and `?name=…` like any other file.

| | |
|---|---|
| `GET /api/docs/:id/file` | downloads; the name in the `Content-Disposition` is `label` plus the original extension (`?inline=1` to see it in the browser) |
| `GET /api/items/:id/docs.zip` | all the item's files in a `.zip` (`CODE-documents.zip`), with the names as in the single download; two equal names become `name (2).ext`; 404 if the item has no files |
| `GET /api/docs/:id/remote` | the PDF of an external link, downloaded by the server (public addresses only, max 60 MB) |
| `GET /api/docs/:id/page` | the web page of a link, cleaned (no scripts, frames or forms; style sheets put inside), from the copy saved the first time; HTML with a `sandbox` CSP, for a frame of the app |
| `POST /api/docs/:id/page` | downloads the page again and replaces the saved copy → `{saved_at}` |
| `GET /api/web?url=…` | the same cleaning for any page, as it is now (the little browser of an item's link; kept 10 minutes) |
| `PATCH /api/docs/:id` `{label?, kind?, version?, item_id?}` | renames, changes kind or version; `item_id` moves it to another item (with the notes) |
| `POST /api/docs/:id/copy` `{item_id}` | copies to another item: new file (or the saved page of a link), without notes → `{id}` |
| `DELETE /api/docs/:id` | to the trash |
| `POST /api/docs/:id/notes` `{text, page?, x?, y?, z?, quote?, marks?}` | note: without `page` it is general, with `page`/`x`/`y` (0..1) it is a pin (`z` in 3D models); `quote` and `marks` (`[[page, x, y, w, h], …]` in 0..1, max 300) for a note on a piece of a PDF's text |
| `PATCH /api/doc-notes/:id` `{text?, resolved?, page?, x?, y?, z?}` · `DELETE /api/doc-notes/:id` | edits, resolves, moves; to the trash |

### Connected folders

Folders of a computer (file servers mounted there), in `folders` of `/api/sync`: `{id, name, host, can_write, created_by, shared_all, online}`, only those one sees (`PUT /api/shares/folder/:id` shares them). A document with `folder_id` is a link to a file of one (`folder_path` only for who sees the folder); `GET /api/docs/:id/file` reads it there. Paths are relative to the folder, with `/`. 409 when the folder is not connected now.

| | |
|---|---|
| `GET /api/folders` | the folders one sees |
| `GET /api/folders/:id/ls?path=…` | `{path, entries: [{name, dir, size, mtime, created?}], cut}` (folders first; `cut`: there are more than 3000) |
| `GET /api/folders/:id/find?path=…&q=…` | files and folders whose name has all the words, from `path` down, with their `path` (at most 200, 18 seconds) |
| `GET /api/folders/:id/file?path=…` | downloads (`&inline=1` to see it in the browser) |
| `POST /api/folders/:id/file?path=…&name=…` | new file in `path` (the body is the file) → `{path}`; a name already taken gets a number |
| `POST /api/folders/:id/dir` `{path, name}` | new folder → `{path}` |
| `POST /api/folders/:id/to-item` `{path, item_id, kind?, version?, link?}` | onto an item, as a copy or (`link: true`) a link → `{id, code}`; `{pending: true}` when a large copy goes on by itself |
| `POST /api/folders/:id/from-doc` `{doc_id, path}` | copies a document there → `{path}` or `{pending: true}` |
| `PATCH /api/folders/:id` `{name}` · `DELETE /api/folders/:id` | renames, disconnects (only whoever connected it; the files stay) |

`POST /api/folders` `{name, host, write}`, `GET /api/folders/link` (events) and `/api/folders/jobs/:id` are for the computer that has the folder: see `cli/lib/foldershare.js`. `GET /api/folders/computer` (events), `GET /api/folders/computers` and `/api/folders/pick` are the app's **Connect a folder**: the request starts from the app only (not with a token) and is answered on the computer.

Go server: two computers may serve the same folder (or the desktop app and `org` the same computer): the newest connection is asked, and when it goes the one before it takes over instead of the folder going offline; what was sent on the connection that went fails at once. Revoking a token (`DELETE /api/tokens/:id`) ends the folder and computer connections opened with it.

## Mail

A mail is an entry with `kind: "mail"`. The server sends nothing: the mail opens already filled in in the mail client.

**Shared conversations**: a conversation is its owner's (`mailThreads[].created_by` in `/api/sync`), who shares it with `PUT /api/shares/mail/:id`, or with its whole topic with `PUT /api/shares/mailtopic/:id`. Links (`POST /api/mail/threads/:id/links`, `POST /api/mail/topics/:id/links` `{kind, id}`) are added by whoever sees the conversation or the topic and may write in the mail area; taking one away (`DELETE …/links/:kind/:target`) is its owner's, or a bot's given access to the owner's mail. Whoever it is shared with gets it in `/api/sync` (with its topic) and reads it with the routes below; for them every message is read (read or not follows the owner's Thunderbird) and `PATCH /api/mail/messages/:id` changes nothing. They may prepare a reply (`POST /api/mail/messages/:id/reply`, `POST /api/mail/threads/:id/draft`): the draft is theirs, shared with the owner, who is notified and sends it. Archive, rename, star, colour, links, moving and deleting stay the owner's (404 for the others). Received attachments are fetched from the owner's Thunderbird.

| | |
|---|---|
| `POST /api/entries/:id/attachments?name=file.pdf` | attaches a file (raw body, like documents) |
| `POST /api/entries/:id/attachments` `{doc_id}` | attaches an inventory document (without `name` in the query string) |
| `DELETE /api/attachments/:id` | removes an attachment |
| `GET /api/attachments/:id/file` | downloads an attachment |
| `GET /api/entries/:id/eml` | the mail as `.eml` (recipients, subject, text, attachments) |
| `POST /api/entries/:id/send` | `{token}` for the Thunderbird helper: `organizer-mail://open?server=…&token=…` (15 minutes) |
| `POST /api/entries/:id/compose` | opens the mail in the connected Thunderbird extension (409 if there is none, or if the mail is a reply in someone else's conversation: its owner sends it; 403 for a bot, which never sends). A new mail (its conversation has no message yet) is sent by whoever it is shared with: when Thunderbird reports it sent (`POST /api/mail/sent`) the conversation becomes the sender's, and its previous owner keeps it shared |
| `GET /api/mail/threads/:id` | a (personal) conversation with the full messages (`direction` `out`/`in`, `message_id`, `in_reply_to`, `refs`, `from_addr`, `to_addr`, `cc`, `subject`, `body`, `attachments`, `date`, `read_at`) and `entries`, the mails written in Organizer that are part of it. In `/api/sync`: `mailTopics`, `mailThreads` (with `topic_id`, `hue`, `starred`, `archived_at`), `mailMsgs` (without the full text) and `threadLinks` |
| `GET /api/mail/topics/:id` | a topic with all its conversations (`threads`, as above); someone else's topic: only the conversations shared with you |
| `PATCH /api/mail/threads/:id` | `{read, archived, subject, starred, hue, topic}`: `archived: true` archives and marks read; `hue` 0..359 or `null` (automatic); `topic` moves to another topic (id) or to a new one (`"new"`) → `{topic}` |
| `PATCH /api/mail/topics/:id` | `{title, starred, hue}` |
| `POST /api/mail/topics/:id/links` | `{kind, id}`: links the whole topic (in `/api/sync`: `topicLinks`); `DELETE /api/mail/topics/:id/links/:kind/:id` unlinks it |
| `POST /api/mail/topics/:id/merge` | `{into}`: all the conversations move to the other topic |
| `POST /api/mail/topics/:id/move` | `{ws}`: the topic goes to another workspace of the user (where they can write mails), with conversations, messages and mails written in Organizer; manual links are lost, automatic ones are recomputed → `{ws, name, topic}` |
| `POST /api/mail/messages/:id/open` | asks the extension (1.7) to open the message in Thunderbird |
| `DELETE /api/mail/topics/:id` | every conversation of the topic to the trash |
| `PATCH /api/mail/messages/:id` | `{read}` |
| `GET /api/mail/search?q=` | ids of the conversations (one's own, the most recent, up to 30) where each word is found in subject, text, addresses or address-book name of the participants |
| `DELETE /api/mail/threads/:id` | to the trash, with the conversation's Organizer mails (type `thread` in `/api/trash`: `POST /api/trash/thread/:id/restore`, `DELETE /api/trash/thread/:id`) |
| `POST /api/mail/threads/:id/links` | `{kind, id}` with `kind` among `articolo` (item), `doc`, `progetto`, `contatto`, `voce`: links the conversation |
| `DELETE /api/mail/threads/:id/links/:kind/:id` | removes a link, automatic ones too: it stays hidden and does not come back |
| `POST /api/mail/threads/:id/draft` | `{id}` of a new mail in the conversation (to whoever wrote last) |
| `POST /api/mail/topics/:id/draft` | `{id}` of an empty mail in a new conversation of the topic |
| `POST /api/mail/messages/:id/reply` | `{all}` (reply all) → `{id}` of the new reply mail to that message, in its thread |
| `POST /api/mail/attachments/save` | `{id, n, item_id, kind}`: saves attachment n of message `id` as a document of the item; if it was just seen in preview it saves it right away (`saved: true`), otherwise it asks the extension for it |
| `GET /api/mail/messages/:id` | a received message: `thread_id`, `topic_id`, subject, sender, date, attachments |
| `GET /api/mail/messages/:id/attachments/:n` | the file of attachment n, for the preview: it asks the extension (1.6 or later) and waits up to a minute; then it stays in memory for 30 minutes |

Mails are personal: entries with `kind: "mail"` are seen only by their creator and their assignee, admins included.

The Thunderbird extension (`thunderbird/` folder) uses these, with a token; they work for all the user's workspaces:

| | |
|---|---|
| `GET /api/mail/stream` | stream of events (`outbox`, `watch`); while it is open the extension counts as connected (`mailExt` in `/api/sync`) |
| `GET /api/mail/outbox` | mails to open: `ws`, `id`, `to`, `cc`, `subject`, `body`, `reply_to` (Message-ID), `files` |
| `POST /api/mail/outbox/:ws/:id/claim` | takes it (409 if another Thunderbird already took it) |
| `GET /api/mail/outbox/:ws/:id/file/:n` | attachment n |
| `POST /api/mail/sent` | `{ws, outbox_id, message_id, from, to, cc, subject, date}`: sent, awaiting reply (the message enters the thread) |
| `GET /api/mail/watch` | Message-IDs of the messages in the person's threads |
| `POST /api/mail/incoming` | `{message_id, in_reply_to, references, from, to, cc, subject, date, body, attachments, direction, inbox, history, import, backfill, thread, ws}` → `{matched, thread, missing}`. It enters the conversation it replies to (references, then `thread`, then same subject and a person in common within 60 days); if there is none, with `inbox`, `import`, `backfill` or `history` it opens a new one in a topic of its own, in workspace `ws` (the mail account's) or in the default one. `direction: "out"` for a mail sent from Thunderbird. `missing`: Message-IDs of the earlier messages the thread does not have; the extension passes them again with `history: true` and `thread` (they enter already read, without reactivating the thread). `import: true` for a thread brought by hand: it enters already read but among the active ones, even without `inbox` and even if the message was in a thread in the trash |
| `GET /api/mail/workspaces` | the workspaces mail can go to: `id`, `name`, `default` (for the extension's options) |
| `GET /api/mail/opens` | the Message-IDs to open in Thunderbird (`open` event on the stream); reading them removes them |
| `GET /api/mail/backfill` | `{since}`: from when to load mail at the first connection (the last month), `null` if already done; mails are sent to `/api/mail/incoming` with `backfill: true` (already read, without notifications) |
| `POST /api/mail/backfill/done` | loading finished |
| `POST /api/mail/identities` | `{addresses}`: one's own addresses, excluded from "reply all" |
| `GET /api/mail/fetches` | attachments to upload: `id`, `ws`, `preview`, `item_id`, `kind`, `message_id`, `part`, `name`; documents are uploaded with `POST /api/items/:id/docs` and the `X-Workspace` header, previews (`preview`, only with the `X-Organizer-Ext` header 1.6 or later) with `POST /api/mail/fetches/:id/file` |
| `POST /api/mail/fetches/:id/claim`, `/done` | taken in charge and finished (even if it failed; `{error}` to tell the preview why) |
| `POST /api/mail/fetches/:id/file` | the file of a preview (raw body, max 60 MB) |
| `GET /api/mail/thunderbird.xpi` | the extension, set up for the server it is downloaded from |

## Contacts

Fields: `name`, `email`, `phone`, `company`, `role`, `timeslot` (time slot), `notes`. `POST /api/contacts`, `PATCH /api/contacts/:id`, `DELETE /api/contacts/:id`. In entries `>name` becomes the contact's email, if the name is unique.

## Chat

One chat per workspace, with channels. A channel: `id`, `name`, `everyone` (all members read and write) or `members` `[{user_id, can_write}]`. In `/api/sync`: `chatChannels` (with `member`, `can_write`, `unread`, `read_id`; whoever manages the channels receives them all), `chat` (the last 100 messages of each channel you are in), `chatUnread`, `canManageChannels`. A message: `id`, `channel_id`, `user_id`, `text`, `created_at`, `edited_at`. Without `channel` the first channel you are in applies.

Links are in the text and the app shows them as links with the current name: `#CODE` (item), `@tag` (project), `+user` (person), `[[doc:ID]]` (document), `[[voce:ID]]` (todo, mail or note), `[[contatto:ID]]` (contact).

| | |
|---|---|
| `GET /api/chat?channel=ID&limit=50` | the channel's latest messages (by id or name), in chronological order (max 500) |
| `GET /api/chat?before=ID` | those before ID (to scroll back) |
| `GET /api/chat?after=ID` | those after ID (for a bot: on each `change` event of `/api/events`) |
| `POST /api/chat` `{text, channel}` | writes (max 4000 characters) → `{id, channel_id}`; 403 where one can only read. Go server: `unreached` (usernames) lists who was mentioned and not told: someone else's agent without a link (the message goes all the same) |
| `PATCH /api/chat/:id` `{text}` | edits one's own message |
| `DELETE /api/chat/:id` | deletes (one's own, or any if admin or channel manager) |
| `POST /api/chat/read` `{id, channel}` | read up to `id` in the channel |
| `POST /api/chat/direct` `{user_id}` | the private chat with that person (or with one's own bot; a bot with its owner), made the first time → `{id, name}`; channels have `direct: 1`, seen only by the two |
| `POST /api/chat/channels` `{name, everyone, members}` | creates a channel (admin or `canali` permission) |
| `PATCH /api/chat/channels/:id` | name, `everyone`, `members` |
| `DELETE /api/chat/channels/:id` | deletes the channel |

## Notifications

In `/api/sync`: `notifications` (the last 40, of all workspaces: `id`, `workspace_id`, `kind` `mention`/`mail`/`chat`, `title`, `body`, `url`, `created_at`, `read_at`), `notifUnread`, `pushDevices`; in the channels `muted`. Titles and texts are in the recipient's language (the one their app last used).

| | |
|---|---|
| `GET /api/notifications?unread=1&limit=40` | the latest notifications (only the unread ones with `unread=1`); a token bound to a workspace sees only those of its workspace |
| `POST /api/notifications/read` | `{ids}`, `{url}` (those that lead there) or `{all: true}` |
| `GET /api/notifications/:id` | where it leads (`url`, `workspace_id`) and marks it read |
| `POST /api/chat/channels/:id/mute` | `{muted}`: in the channel only the notifications of mentions |
| `GET /api/push/key` | public VAPID key for `pushManager.subscribe` |
| `POST /api/push/subscribe` | a device's subscription (`endpoint`, `keys.p256dh`, `keys.auth`) |
| `POST /api/push/unsubscribe` | `{endpoint}` |
| `POST /api/push/test` | a test notification to one's own devices |

## Feedback

| | |
|---|---|
| `POST /api/feedback` `{text, page, version, client}` | → `{id}` |
| `POST /api/feedback/:id/files?name=…` | an image (raw body, PNG/JPEG/GIF/WebP, max 15 MB, 6 per feedback), within an hour |
| `GET /api/feedback?status=open\|all` | list with `files` (only whoever runs the instance) |
| `PATCH /api/feedback/:id` `{status: "open"\|"done"}` | |
| `GET /api/feedback/files/:id` | the image |

A bridge to Telegram: follow `/api/events`, on each `change` read `/api/chat?after=LAST` and forward; in the other direction `POST /api/chat`. From the terminal there is `org chat -f`.

## Trash

| | |
|---|---|
| `GET /api/trash` | `{days, entries, threads, projects, items, docs, contacts, docNotes}` (`threads`: your mail conversations, with `messages`) |
| `POST /api/trash/:type/:id/restore` | restores; type: `entry`, `thread`, `project`, `item`, `doc`, `contact`, `docnote` |
| `DELETE /api/trash/:type/:id` | deletes for good (whoever created or deleted it, or an admin) |

## Tokens

| | |
|---|---|
| `GET /api/tokens` | your tokens: `id`, `name`, `hint` (last 4 characters), `created_at`, `last_used_at`, `last_agent` (the program that last used it: the CLI says `organizer-cli/<version>`), `workspace_id` and `workspace_name` (bound to it; null = all), `current` (the one in use) |
| `POST /api/tokens` `{name, workspace?}` | new token (only from the app, not with a token); `workspace`: it works only there |
| `PATCH /api/tokens/current` `{name}` | renames the token in use (the CLI gives the computer's name to a token made in the app) |
| `POST /api/auth/token` `{username, password, name}` | new token with the credentials (not for bots) |
| `DELETE /api/tokens/:id` | revokes (Go server: the connected-folder streams and MCP sessions opened with it end too) |

## Devices (Go server)

**Approved devices** (only the Go server; the design: [design/DEVICES.md](design/DEVICES.md)). With the feature on, a server answers only the devices its people approved: a password alone is not enough. On for a new instance, off for one already in use until its owner turns it on; `DEVICES=off` in the server's environment turns it off whatever the setting says (a server reachable only at home, or the way back in). `organizer devices [on | off | approve CODE USER]` does the same from the server's terminal.

A **device** (a browser, an app install, the CLI) is known by a secret the server gives it in the cookie `dev` (`HttpOnly; SameSite=Strict`, `Secure` over HTTPS, 400 days, renewed once a day while in use); the server keeps only its hash. A device that is not approved reaches only:

- `GET /healthz`, `GET /api/info`, `POST /api/devices/hello`, `GET /api/devices/state`;
- `POST /api/register` once it said hello (the invite approves it);
- the pairing page: `/` and `/index.html` answer `device.html` (so an invite link `/#/registrati?code=…` lands on it), and its files `device.html`, `js/device.js`, `css/device.css`, `icons/icon.svg`, `icons/icon-192.png`, `icons/apple-touch-icon.png`.

Everything else → `403 {"error": "Device not approved", "device": "pending"}` (`"revoked"` for a revoked device): no login, no setup (after the first account), no invite, no API, not even the app's files. Before the first account nothing is closed (the setup's device becomes the first approved one).

- **Sessions** work only on the approved device of their own person, and only on the device they were made on (a session from before the feature is bound to the first approved device of its person that uses it). Logging in on a device approved for someone else → `403 This device is not approved for this account`.
- **Tokens** (`Authorization: Bearer`) skip the device cookie: the token is the credential. They are made only from an approved device (`POST /api/tokens` from the app; `POST /api/auth/token` from a program that paired itself like a browser: hello, code approved in the app, then the call with its `dev` cookie), are listed under it and stop working when it is revoked. Tokens made before the feature are listed under the first approved device of their person.
- **Throttling**: `hello` 30 per address every 15 minutes; wrong pairing codes (and wrong passwords when approving) 5 per approving device and per address every 15 minutes → `429`.
- **Access log** events: `device_hello`, `device_paired`, `device_refused` (counted as failed), `device_revoked`. **Security notifications** (kind `security`): a device added, a device revoked, many wrong codes, a device waiting for an admin's OK.

| | |
|---|---|
| `POST /api/devices/hello` `{name?, platform?}` | a new device: sets the `dev` cookie and gives a pairing code; a pending one: a new code (the old one stops working); approved or waiting: nothing new. Without `name` the server names it from the User-Agent ("Firefox on macOS"). → the state |
| `GET /api/devices/state` | `{status, required, code, expires, name, platform}`. `status`: `none` (no cookie, or unknown), `pending`, `waiting` (claimed, waiting for an admin's OK), `approved`, `revoked`. `code` (`4F7K-9QX2`, 15 minutes) only while pending, only to the device itself; `required`: the server asks for approved devices now |
| `POST /api/devices/approve` `{code, password?, user?}` | approves a pending device's code (case and dash do not matter) for yourself, or (`user`: id or username) for a person of a workspace you are admin of (the instance owner: anyone). Needs a login of the last 10 minutes, otherwise `password`; without it → `403 {"error": "Confirm with your password", "password": "required"}`. Not with a token. Wrong or expired code → `400`. → `{device}` |
| `GET /api/devices` | your devices (approved and waiting): `id`, `user_id`, `username`, `user_name`, `name`, `platform`, `status`, `created_at`, `approved_at`, `approved_by`, `approved_by_name`, `last_seen`, `last_country` (Cloudflare's `CF-IPCountry`, when behind the tunnel), `current` (the one making the request), `tokens` (made from it: `id`, `name`, `hint`, `created_at`, `last_used_at`, `workspace_id`) |
| `PATCH /api/devices/:id` `{name}` | renames one of yours |
| `DELETE /api/devices/:id` | revokes yours, or (admins) one of their workspaces' people: its sessions end and its tokens stop at once, its open event streams close. The app asks for confirmation before revoking the device in use |
| `POST /api/devices/:id/approve` `{password?}` | an admin's OK for a waiting device (the instance's option below) |
| `GET /api/admin/devices` | admins: `{devices, withoutDevice}` of the active workspace's people; `?all=1`: the instance owner, everyone's. `withoutDevice`: people with no approved device (`id`, `username`, `name`) |
| `GET /api/admin/devices/settings` | the instance owner: `{enabled, forcedOff, required, adminOk, withoutDevice}` |
| `PATCH /api/admin/devices/settings` `{enabled?, adminOk?, password?}` | the instance owner. `enabled: true` approves the device in use for you (a cookie is set if the browser had none) and binds your session to it, so you are not locked out; `withoutDevice` in the answer is the warning: those people cannot sign in until a device of theirs is approved (an admin approves a code for them). `enabled: false` needs a recent login or the password; with `DEVICES=off` turning it on → `409`. `adminOk`: every new device also needs an admin's OK (a member's new device stays `waiting`) |

`GET /api/sync` adds `devices` (yours, as above) and `deviceRequired: true` while the feature is in force; without them it is off.

**Native apps** (Tauri): the app's webview is same-origin with the server, so the cookie works as in a browser. The app also keeps the secret in the system keychain and puts the cookie back when the webview loses it (see `docs/design/DEVICES.md`).

## Agents

The Go server (the `native` branch) has **personal agents** in place of the bots (design: `docs/design/AGENTS.md`); the
Node server 0.35 still has the bots of the next section. When the Go server first opens a data folder its bots become
agents (below, *From the bots*).

An **agent** is an account of kind `agent` in one workspace, with exactly one **owner** (a person, `owner_id`). Like a
bot it has no password, only tokens bound to its workspace, it can be mentioned (`+claude`) and assigned things, and
`/api/sync` marks it in `users` (`bot: 1`, `bot_owner`: its owner). Every person makes their own agents and connects
them from wherever they run (Claude Code, Codex, a script) with the agent's token. What an agent may do is decided in
one place, for every request made with its token:

- its **policy** (set by its owner): `areas` (per area `none`, `read`, `write`), `scope` (`owner`: everything its
  owner sees; `owner-own`: what its owner or the owner's agents created; `own`: only its own and what is shared with
  it), `projects` (null = all; ids = its owner's entries, journal notes and mail only in those projects' trees),
  `tools` (null = all; names of the MCP tools, `task_*` a prefix), `approve` (actions that wait for the owner: `delete`,
  `share`, `write` = every change, `item.qty`…), `maxPerHour` (requests per hour; beyond, `429` with `Retry-After`;
  keeping in touch does not count: `GET /api/sync`, `GET /api/events`, `GET /api/me` and the MCP inbox's long-polls are
  logged, not counted);
- never more than its **owner** may (their permissions in the workspace), nor than the workspace's **ceiling** (below);
- never admin, never a capability (channels, agents), never sending mail (it writes the draft and shares it with a
  person, who sends it), never tokens, accounts, agents, links, rules, imports, push devices nor the mail client's side
  (`403`); paused by its owner, it does nothing (only `GET /api/me`).

Every request of an agent is in its **log**. A change its policy makes wait answers `403`
`{error, approval: ID, status: "pending"}`: the owner answers in the app, and the same request repeated then goes
through once (`always`: the action leaves the policy's `approve`; `deny`: `403` once).

**Links: who talks to whom.** An agent talks to its owner and to its owner's other agents always; with anybody else
(a person, another person's agent, a channel) only through an active **link**, opened by its owner and active once the
other side consents (the person, the other agent's owner, one of the channel's managers; whoever of them opens it
consents at once). It applies to chat messages, private chats, mentions (`+name`), assignments and shares to or from an
agent, and tasks for another person's agent: without a link `403`. One exception: a person who names (`+name`) someone
else's agent in a chat channel without a link is not refused (the message is for everyone there); the agent is not told,
and the answer's `unreached` says so. Reading is separate: a link lets messages through, what an agent reads is its
policy and the usual sharing.

**Ceiling** of a workspace (its admins): `crossOwner` (`off`: agents only among their owner's; `people`, the default:
also other people; `all`: also other people's agents), `channels` (default yes), `maxAgentsPerPerson` (5), `areasMax`
(the highest level any agent has per area). Lowering it suspends the links above it (`status: "suspended"`); raising it
brings them back.

**Tasks.** Each person has a **board** of tasks for their agents, private to them (admins included): `title`,
`description`, `status` (`todo`, `doing`, `blocked`, `review`, `done`, `cancelled`), `priority` 0-3, `due`, `agent_id`
(one of the owner's agents, or none), `parent_id` (subtasks: an agent splits work and delegates pieces to its siblings),
`schedule` (null, `{kind: "every", every: minutes}` 5 to 44640, or `{kind: "daily", at: "HH:MM", days: "12345"}`),
`auto` (the runner starts it by itself once), `active`, `result`, a thread of comments and the runs. An agent works on
its owner's board; a task for another person's agent goes on that person's board, through a link: its author sees it,
comments on it, changes its title and description or cancels it.

From the app (the session; a token, an agent's or a person's, gets `403`):

| | |
|---|---|
| `GET /api/agents` | the workspace's agents: one's own in full (`policy`, `perms`: what it may do in the end, `tokens`), the others brief (`policy`, `perms` null) |
| `POST /api/agents` `{username, name, description, vendor, policy}` | a new agent of one's own: `{agent, token}`, the token shown only now (`409` if a person has that username, or an agent of this workspace; `403` beyond `maxAgentsPerPerson`); `policy` over the defaults |
| `PATCH /api/agents/:id` `{name, description, vendor, paused, policy}` | its owner only; `policy` partial (only the fields given) |
| `DELETE /api/agents/:id` | its owner: account, tokens, links and requests go; its tasks stay, unassigned; what it wrote stays |
| `POST /api/agents/:id/token` | a new token; the previous ones stop working, all of them (named ones too) |
| `GET /api/agents/:id/tokens` | its tokens (`id`, `name`, `hint`, `created_at`, `last_used_at`, `last_agent`) |
| `POST /api/agents/:id/tokens` `{name}` | one more token, named (one per place it runs from: the desktop app makes *Organizer app on <host>*), without stopping the others: `{id, name, token}`, shown only now; at most 10 (`409`) |
| `DELETE /api/agents/:id/tokens/:tid` | revokes that one (its MCP sessions end) |
| `GET /api/agents/:id/log` `?limit=&before=` | what it did, newest first: `at`, `tool` (`POST /api/entries`, or the MCP tool), `args` (a digest), `status`, `ms` |
| `GET /api/agents/:id/connect` | how to connect it: `{url, token_var, clients, snippets}` (`snippets`: one text per client, `claude`, `codex`, `qwen`, `gemini`, `other`, as the Connect tab shows them), the MCP endpoint (this instance's address: `PUBLIC_URL`, else the request's host and scheme) and ready-to-paste configs for Claude Code (`command`, `mcp_json`), Codex (`config.toml`), Gemini CLI and Qwen Code (`settings.json`), the token read from `ORGANIZER_TOKEN` (it is shown only when made) |
| `POST /api/agent-approvals/:id` `{decision: allow\|always\|deny}` | the owner answers a request of their agent |
| `GET /api/agent-links` | the links of one's agents, with oneself, with one's agents (and, for who manages channels, with channels) |
| `POST /api/agent-links` `{agent_id, peer_kind: person\|agent\|channel, peer_id, direction: in\|out\|both}` | its owner opens a link (`pending`, or `active` when they are also the side that consents); `403` above the ceiling, `409` if there |
| `POST /api/agent-links/:id/consent` · `/revoke` | the other side consents; either side ends it |
| `GET /api/workspaces/:id/agent-rules` · `PUT` | the ceiling; `PUT` (partial) by the workspace's admins |
| `GET /api/agent-tasks` · `POST` · `GET/PATCH/DELETE /api/agent-tasks/:id` | the tasks one sees; `GET :id` adds `comments`, `runs`, `subtasks` |
| `POST /api/agent-tasks/:id/comments` `{text}` · `POST /api/agent-tasks/:id/run` | a comment; Run now |

**Runner** (the desktop app, on the owner's computer: `native/README.md`, *Agents on this computer*), with the owner's
session or a token of the owner's own (the app's runner works with one kept in the system's keychain); an agent's
token gets `403`: `GET /api/agents/runner/work` `?tz=Europe/Rome&runner=lab-pc` → the runs due for the owner's
agents not paused (`task_id`, `agent_id`, `agent`, `vendor`, `title`, `description`, `channel_id`, `reason`:
`schedule`, `run_now`, `auto`); `POST /api/agents/runner/claim` `{task_id, runner, tz}` → `{run_id, …}` (`409` when it
is already running: two computers never run the same); `POST /api/agents/runner/steps` `{run_id, kind:
run|say|error|ask, text}`; `POST /api/agents/runner/end` `{run_id, status: ok|error|skipped, summary}` (`409` when the
run is over: the agent ended it itself with `task_run_end`). A run still running after 30 minutes is over.

Scheduled tasks run only while their owner's app runs. A scheduled time starts a run only while it is not too late:
a daily one within an hour, one every N minutes within half its period (at most an hour); earlier times are never
made up. When the owner's runner looks for work, each scheduled time that went by without a run is recorded first as
a run `skipped` (started at the missed time, its `runner` the computer that looked, its summary how many times were
missed in the last week), and the task waits for its next time.

`GET /api/agents/runner/import` → `{agents}`: the settings that 0.34 kept for the computer that ran the caller's bots
(folders `dirs`, `programs`, `engine`, `engineCommand`, `model`, `effort`, `web`, `sessionMinutes`, `prompt`…), from
`agents-runner-import.json` in the data folder, only for the caller's agents still theirs in this workspace; the app's
runner imports them.

`/api/sync` has `agents` (as `GET /api/agents`, without tokens), `agentTasks` (the tasks one sees, `schedule` as an
object), `agentLinks` (`status`: `pending`, `active`, `suspended`; `owner_id`: the agent's owner), `agentRules` and
`agentApprovals` (the requests waiting for one's answer; for an agent, its own).

**From the bots.** On its first start the Go server turns every bot into an agent: its owner (who made it, otherwise
the workspace's first admin), its policy (areas from its permissions; approvals `ask` → `approve: [write, delete,
share]`, `edits` → `[delete]`, `all` → `[]`; `maxPerHour` kept; scope from its access to its owner's things: `sees` →
`owner`, `created` → `owner-own`, none → `own`), links already consented with the people it answered (`callers`) and
whose things it saw (`bot_access`), its scheduled tasks as tasks with a schedule on its owner's board, its description
from the first paragraph of its instructions, its tokens kept. What concerned only the computer that ran it (folders,
programs, engine, MCP servers, web, sessions, chat settings, instructions) goes to `agents-runner-import.json` in the
data folder (readable by the server's user only), for the desktop app's runner. The bots' endpoints answer `410` with
the new path.

## MCP (Go server)

The Go server is a remote **MCP server** at `/mcp` (Streamable HTTP), for agents (Claude Code, Codex, Qwen Code, Gemini
CLI, a script) and for a person's own assistant. Authentication: `Authorization: Bearer org_…`, an agent's token (it
acts as the agent: its policy, links, approvals, limits, log) or a person's own token (they act with their own
permissions: no approvals, no limit). `X-Workspace` as for the API when a person's token is not bound. No cookie: with
the app's session the answer is `401` (CSRF); an `Origin` that is not the server's own is `403`. Approved devices do not
apply (the token is the credential).

```bash
claude mcp add --transport http organizer https://organizer.example.com/mcp --header "Authorization: Bearer $ORGANIZER_TOKEN"
```

`GET /api/agents/:id/connect` gives the same for each client (above, *Agents*).

**Protocol.** Both eras of MCP on the same endpoint:

- **2026-07-28** (stateless): every request carries `params._meta["io.modelcontextprotocol/protocolVersion"]` and
  `…/clientCapabilities`, mirrored in the headers `MCP-Protocol-Version`, `Mcp-Method` and, for `tools/call` and
  `resources/read`, `Mcp-Name` (`=?base64?…?=` for values that are not plain ASCII). Missing or different from the body
  → `400` `-32020` (HeaderMismatch); a version the server does not have → `400` `-32022` with `data.supported`; missing
  `_meta` fields → `400` `-32602`; an unknown method → `404` `-32601`. `server/discover` gives `supportedVersions`,
  `capabilities` (tools, resources) and `instructions`. Results have `resultType: "complete"` and
  `_meta["io.modelcontextprotocol/serverInfo"]`; lists `ttlMs` (60 s) and `cacheScope: "private"`. No session.
- **2025-11-25, 2025-06-18, 2025-03-26**: `initialize` negotiates the version (the one asked, or `2025-11-25`) and opens a
  session: `Mcp-Session-Id` in the answer, to send on every request (bound to the token; missing → `400`, unknown or
  expired after a day unused or a restart → `404`: initialize again). `DELETE /mcp` ends it. JSON-RPC errors travel in a
  `200`. Batches are accepted within a session.
- Notifications and client responses → `202`. `GET /mcp` → `405`: the server sends nothing on its own (no
  `listChanged`, no subscriptions).
- Answers are JSON, except a call that waits (`inbox` with `wait`) when the client accepts `text/event-stream`: after
  10 s the answer becomes an SSE stream with `notifications/progress` (when the request has `_meta.progressToken`; a
  comment otherwise) every 10 s, then the result. Closing the stream ends the wait.

**Tools.** One registry; each tool has an area and an action (`read`, `write`, `delete`, `share`; `send` would be
sending mail, which no tool does: a chat message is a `write` in `chat`). `tools/list` lists only what the caller may
call: for an agent, its policy's areas and `tools` within its owner's permissions and the ceiling
(`agents.ToolAllowed`); for a person, their permissions. Each call, for an agent:

1. allowed by the policy (otherwise an error result; paused: only `whoami` works);
2. within `maxPerHour` (otherwise an error result with `retry_after_seconds`; `whoami` and `inbox` with `wait` are not
   counted);
3. the owner's approval when the call's action is in `approve` (`share` for a text with `+name`/`++name` or an
   assignee, `item.qty` for an item's quantity): the result is `{status: "pending", approval: ID, next}`, nothing done;
   `approval_get` (or `inbox`) tells when the owner decided; the same call with the same arguments then goes through
   once;
4. in the agent's log under the tool's name (`inbox (wait)` for the long-polls), with a digest of the arguments.

A failure of the tool (not allowed, not found, invalid) is a result with `isError: true` and `{error}`, for the model
to read; an unknown tool is the JSON-RPC error `-32602`. Results are compact JSON (`structuredContent` and the same as
text), with `link` fields ready to paste in texts (`[[voce:12]]`, `[[doc:31]]`, `#SCH-042`…). Changes run the same
routes as the app, so links, validation, notifications and the items' history are the same.

| tool | |
|---|---|
| `whoami` | who the caller is, owner, workspace, permissions, scope, what waits for approval, requests used this hour, sibling agents, how links are written |
| `inbox` `{since, wait, limit}` | what is new since the cursor: chat `messages` that reach the caller (private chats, mentions, channels an agent takes part in), `notifications`, `tasks` assigned (an agent) or on the board (a person) that changed, `comments` on them, `approvals` (decided for an agent, waiting for a person), and `cursor`; without `since` the last 24 hours; `wait` up to 60 s for something new |
| `peers` | whom an agent may talk to: owner, siblings, links (kind, direction) |
| `approval_get` `{id}` | a request's state: pending, allow, always, deny (and whether it was used) |
| `notification_list` `{unread_only, limit}` | the latest notifications in the workspace |
| `task_list` `{status, mine}` · `task_get` `{id}` | the board: open tasks by default; one with comments, runs, subtasks |
| `task_create` · `task_update` | title, description, `agent` (username) or `agent_id`, `parent_id`, priority, due, status, result |
| `task_comment` `{id, text}` · `task_run_start` `{id, runner}` · `task_run_end` `{run_id, status, summary}` | the thread and the runs |
| `message_send` `{to, text}` | `to` a username (a private chat) or `#channel`; the links decide; `unreached` as in the chat |
| `chat_history` `{channel or with, before, after, limit}` | a channel's or a private chat's messages |
| `search` `{q, kinds}` | the ⌘K search: entries, mail conversations (full text, as `GET /api/mail/search`), items, documents, projects, contacts |
| `entry_list` · `entry_get` · `entry_create` · `entry_update` | todos, notes, mails written here; create with the quick bar text; update with `log` for a history line |
| `project_list` · `project_get` `{id or tag}` | with subprojects, open entries, items |
| `item_list` · `item_get` `{code, include: [history]}` · `item_create` · `item_update` | with alternative codes, components, where used, documents, versions, releases |
| `release_get` `{id}` | a release with each item's version and whether it changed since |
| `contact_list` · `contact_get` | the address book |
| `doc_list` `{item, kind, q}` · `doc_read` `{id, offset, max_chars}` · `doc_upload` | text, Markdown, code, CSV, JSON as they are, HTML and saved web pages as text; a PDF or binary: `download` (GET with the same token); upload `content_base64` or `content_text` (16 MB at most) as a new document of an item or a new revision (`doc_id`) |
| `mail_thread_list` `{q, archived}` · `mail_thread_get` `{id}` | conversations, messages with their text |
| `mail_draft_create` `{to, cc, subject, body}` or `{thread_id}` / `{message_id, all}` | a draft, never sent: an agent's is shared with its owner (notified), who sends it from their mail client |

**Resources** (templates only, nothing listed): `organizer://item/{code}` (the item as JSON, as `item_get`) and
`organizer://doc/{id}` (its text, as `doc_read`), with the same policy, limits and log. Not found → `-32602` (modern) or
`-32002` (legacy).


## Bots (Node server 0.35)

The Node server's bots; the Go server replaces them with the agents above (`410` there).

A **bot** is an account used by a program (an AI assistant, a script) that takes part in the workspace like a person: it can be mentioned (`+claude`) and assigned things, it writes in the chat, its entries and messages show its name with a **bot** mark. It belongs to **one workspace** (`workspace_id`): it has no password, only tokens bound to that workspace, so a bot of workspace A cannot read nor write B; another workspace can have a bot with the same username, a different account. The workspace's admins manage it and see everything it creates, even when not shared. In `/api/sync` the users have `bot` (1 for bots).

With the CLI a program acts as the bot through the variables, without touching the login of the computer: `ORGANIZER_URL=https://… ORGANIZER_TOKEN=org_… org notifications`.

Admins of the workspace and the members with the **Manage the agents** permission (`perms.agenti = 'write'`, set in Settings → Permissions; never a bot; `/api/sync` says `canManageBots`), from the app only (not with a token):

| | |
|---|---|
| `GET /api/admin/bots` | the workspace's bots: `id`, `username`, `name`, `owner_id` (who added it), `agent_dir`, `agent_model`, `agent_effort`, `conf` (the agent's settings, below), `agent` (its last heartbeat: `at`, `host`, `version`, `programs` {name: found}, `mcp`; null if never), `created_at`, `tokens` |
| `POST /api/admin/bots` `{username, name}` | new bot in the workspace: `{bot, token}`, the token shown only now (`409` if a person has that username, or a bot of this workspace) |
| `POST /api/admin/bots/:id/token` | new token; the previous ones stop working |
| `PATCH /api/admin/bots/:id` `{name, agent_dir, agent_model, agent_effort}` | renames it; `agent_dir`: the folder where its agent works (an absolute path on the computer that runs it, or `~/…`; empty = its own); `agent_model`: the Claude model it answers with (an alias, `fable`, `opus`, `sonnet`, `haiku`, or a model's full name); `agent_effort`: `low`, `medium`, `high`, `xhigh` or `max`; empty = the agent's default. The agent reads them in `GET /api/me` → `user` |
| `PATCH /api/admin/bots/:id` `{name, dirs, programs, web, mcp, maxPerHour, followMinutes, botTurns, paused, prompt, engine, engineCommand}` | the agent's settings, only those given change: `dirs` up to 10 absolute folders on the agent's computer (the first is its working folder, the others it may also read and write; none = its own); `programs` the commands it may run besides `org` (default `kicad-cli`, `python3`, `node`); `web` WebSearch and WebFetch (default yes); `mcp` the MCP servers it may use among those set up there (null = all); `maxPerHour` 1-2000 (200); `followMinutes` 0-120 (10; 0 = always the tag); `botTurns` 0-50 (3): messages in a row it sends to other bots in a channel before a person writes there (0 = it never answers bots); `name` the name shown (the username stays); `paused` it answers nothing; `sessionMinutes` 0-240 (30): how long a conversation stays open after the last message (0 = each answer from scratch); `approvals` `ask` (every change in Organizer asks; reads and its answers in the chat and on entries never), `edits` (the default: deletions and programs not in the list ask) or `all` (nothing asks); `always` what was allowed for good (keys like `org item rm`, `run uname`); `engine` `claude` (Claude Code through ACP, the default) or `acp` (another ACP agent, started with `engineCommand`, one line); `prompt` who the bot is and how it behaves, given to Claude with each request (text, at most 4000 characters; empty = none). The agent reads them in `GET /api/me` → `user.agent_conf` (JSON) before each answer |
| `DELETE /api/admin/bots/:id` | removes it from the workspace: its account and token go; what it wrote stays (admins: `DELETE /api/admin/users/:id` too) |

The bot itself (with its token): `POST /api/bots/heartbeat` `{host, version, programs, mcp}` once a minute (Settings → Agents shows the agent connected for 2½ minutes after the last one); `POST /api/bots/working` `{working: true, where: "#channel"}` or `{working: true, entry: ID}` (and `for`: who asked) when it starts answering, `{step: {kind: "run"|"say"|"error", text}}` for each step, `{working: false}` when done. `/api/sync` has `botsWorking` (`user_id`, `where`, `entry`, `for`, `started`, `done`, `steps`: only for who asked and the admins, otherwise null); the app shows a ring around the connection dot and the steps on a click. A finished answer stays 2 minutes; without news it is forgotten after 6.

**Uploaded .html with its scripts.** `POST /api/docs/:id/run` (session) → `{src: "api/run/TOKEN"}`; `GET /api/run/:token` (no session: the token, valid 5 minutes, says workspace and document) gives the file as it is, with a bridge script at its top that sends `{organizer: "height", h}` and `{organizer: "open", url}` to the parent with `postMessage`, and the headers `sandbox allow-scripts allow-forms` (no `allow-same-origin`: an origin of its own), `form-action 'none'`, `frame-ancestors 'self'`. `GET /api/docs/:id/page` gives an uploaded .html cleaned, without scripts.

**Access to people's things.** `PUT /api/bots/:id/access/:person` `{areas: ["todo"|"note"|"mail"|"projects"|"contacts"|"docnotes"…], scope: "created"|"sees"}` replaces what the bot sees of that person (`areas: []` takes it away): what they create, or everything they see. Who manages the agents, for anyone; the owner of a bot (permission `bot`, "Create their own bots"), for their own things only; from the app. The person is notified (`security`). `/api/sync` has `botAccess` (`bot_id`, `person_id`, `area`, `scope`, `granted_by`, `granted_at`): all of it for who manages the agents, otherwise those about oneself and one's own bots; `canOwnBots`; `users[].bot_owner`. `/api/admin/bots` lists only one's own bots to who is not a manager.

**Approvals and stop.** What the agent may not do by itself it asks: `POST /api/bots/approvals` `{what, key, for?, channel?, entry?}` (bot; who asked and where default to the answer in progress; that person is notified) → `{id}`. `/api/sync` has `botApprovals` (`id`, `bot`, `for`, `channel`, `entry`, `what`, `key`, `created`) for whoever asked the bot and whoever manages the agents, who answer with `POST /api/bots/approvals/:id` `{decision: "allow"|"always"|"deny"}` (`always`, only by who manages the agents, adds `key` to the bot's `always`). `POST /api/bots/:id/stop` (whoever asked, or manages the agents) stops the answer in progress (`botsWorking[].stopped`). The agent reads both with `GET /api/bots/control` → `{stop, decisions: {id: decision}}`, every few seconds while it answers, and `DELETE /api/bots/approvals/:id` when it stops waiting (4 minutes: then it is a no). The end of an answer (`working: false`) takes its requests away.

**Who may call it.** `conf.callers`: `"all"`, or the ids of the people who may call the bot besides its owner (`[]` = its owner only, what a new bot starts with; bots made before 0.34 have `"all"`). `PATCH /api/admin/bots/:id` `{callers}`. The agent does not answer the others.

**Scheduled tasks.** A prompt the bot runs by itself: `kind: "every"` with `every` (minutes, 5 to 44640) or `kind: "daily"` with `at` (`HH:MM`) and `days` (`"12345"`: 1 Monday … 7 Sunday); `channel_id` where it reports (`null` = its private chat with whoever made the task). The bot's agent decides when, with its computer's clock (`cli/lib/schedule.js`). In `GET /api/admin/bots` each bot has `tasks`.

| | |
|---|---|
| `POST /api/admin/bots/:id/tasks` `{title, prompt, kind, every?, at?, days?, channel_id?, active?}` | new task |
| `PATCH /api/admin/bot-tasks/:id` · `DELETE` | change, delete |
| `POST /api/admin/bot-tasks/:id/run` | run it once now (also when switched off) |
| `GET /api/bots/tasks` | (the bot) its tasks, with `channel` (name) and `direct` |
| `POST /api/bots/tasks/:id/ran` `{status}` | (the bot) `running` when it starts, then `ok`, `error` or `skipped` |

A bot cannot become admin nor get a password; permissions per area apply to it like to anyone.

## Example: a bot that answers "what is due today?"

```js
// Node 22, no dependencies. ORGANIZER_URL, ORGANIZER_TOKEN, ORGANIZER_WS in the environment.
const { ORGANIZER_URL: url, ORGANIZER_TOKEN: token, ORGANIZER_WS: ws } = process.env;
const headers = { Authorization: `Bearer ${token}`, 'X-Workspace': ws };

async function dueToday() {
  const today = new Date().toLocaleDateString('sv'); // YYYY-MM-DD in the local time zone
  const d = await (await fetch(`${url}/api/sync`, { headers })).json();
  return d.entries.filter(e => !e.done_at && e.kind !== 'note' && e.due && e.due <= today).map(e => `• ${e.title}`);
}

async function add(text) {
  const r = await fetch(`${url}/api/entries`, {
    method: 'POST', headers: { ...headers, 'Content-Type': 'application/json' },
    body: JSON.stringify({ text, today: new Date().toLocaleDateString('sv') }),
  });
  if (!r.ok) throw new Error((await r.json()).error);
  return (await r.json()).id;
}
```

For everything else the CLI is a complete example: `cli/lib/client.js` (requests) and `cli/lib/data.js` (reading `/api/sync`). With `org api METHOD PATH [JSON]` you can try any endpoint from the terminal.
