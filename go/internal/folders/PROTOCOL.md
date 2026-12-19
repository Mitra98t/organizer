# Connected folders: the computer's side

What a program on the computer that has a folder must do to serve it to Organizer. Today that program is the desktop
app (`native/src-tauri/src/foldershare.rs`, `computer.rs`; before it, the CLI of 0.35 did the same); this is the
contract it follows with the server (`go/internal/folders`), for writing another one.

Organizer never reaches the computer: the computer opens the connections, the server sends requests on them, the
computer answers each with an HTTP call. Everything is under `/api`, with the user's token
(`Authorization: Bearer org_…`) and, for the workspace routes, `X-Workspace: <id>`. A token bound to a workspace
works only there.

## Registering a folder

`POST /api/folders` `{"name": "Archive", "host": "lab-pc", "write": true}` → `{"id": 1, "name": "Archive"}`

- `name`: cleaned by the server (no `\ / : * ? " < > |`, no control characters, no dots or spaces at the ends), at
  most 60 characters. The answer has the name kept.
- `host`: the computer's name (max 100), shown in errors ("lab-pc must be on").
- The same name (case-insensitive) from the same `host` is the same folder: it comes back (with its links to
  documents), its `write` updated. The same name from another host: 409.
- Bots cannot (403). The computer keeps `{id, name, path, write, server, workspace}` itself: the path never leaves it.
- `DELETE /api/folders/:id` disconnects it (only its owner); `GET /api/folders` lists what the user sees, with
  `online`.

## The stream of a workspace's folders

`GET /api/folders/link?ids=1,2` (with `X-Workspace`) → `text/event-stream`. Only folders of this user, not deleted;
none → 404. One connection per workspace serves all its folders; a newer connection for a folder takes it over.

Events (`event: <type>\ndata: <JSON>\n\n`), and a comment `: ping` every 25 s:

| event | data | meaning |
|---|---|---|
| `hello` | `{"ids": [1, 2]}` | the folders this connection serves |
| `job` | `{"id": "<24 hex>", "folder": 1, "op": "…", …}` | a request (below) |
| `gone` | `{"folder": 1}` | disconnected from the app: forget it; with no folder left, close the stream |

No data for 75 s means the connection is dead (after a sleep, say): reconnect, waiting 2 s, doubling up to 30 s.
A refusal (4xx) waits 60 s before trying again.

## Requests and answers

Each `job` is answered once with `POST /api/folders/jobs/<id>`:

- an object: `Content-Type: application/json`;
- bytes (the `read` op): `Content-Type: application/octet-stream`, at most 4 MiB + 64 KiB;
- a failure: `{"problem": "<word>"}` (below), never a text of its own.

404 "Request expired" means the server gave up (time limit, or the person left): drop the answer. The server waits
25 s for an answer (`FOLDER_WAIT_MS`), 15 minutes for a `write`; at most 40 requests per folder wait at once.

Paths are relative to the folder, `/`-separated, never with `..`, without control characters, at most 2000
characters, `""` = the folder itself. The server cleans them; **the computer must check them again on the real
files**: resolve links and refuse anything whose real path is outside the folder (answer `missing`), and anything
hidden or of the system (`.name`, `~$name`, `@eaDir`, `#recycle`, `$RECYCLE.BIN`, `System Volume Information`,
`Thumbs.db`, `desktop.ini`).

| op | fields | answer |
|---|---|---|
| `ls` | `path` | `{"entries": [entry…], "cut": false}` at most 3000 entries (`cut`: there were more); folders first, then by name (numeric order); no hidden files, no links leading outside |
| `find` | `path`, `q` | `{"entries": [entry + "path"…], "cut": bool}`: names containing every word of `q` (ignoring case: both NFC, lower case), breadth first from `path`, links not followed, at most 200, within 18 s |
| `stat` | `path` | an entry (`dir: true` makes the server answer "It is not a file") |
| `read` | `path`, `offset`, `length`, `size`, `mtime` | the bytes `[offset, offset+length)`; `changed` if the file's size or mtime (ms, rounded) are no longer those given |
| `write` | `path` (a folder), `name`, `size` | `{"path": "<folder>/<name used>"}`: a new file, never overwriting: `name (2).ext`, `name (3).ext`… The bytes come from `GET /api/folders/jobs/<id>/data` (once; `Content-Length` = `size`); fewer bytes than `size`: remove the half-written file, answer `failed` |
| `mkdir` | `path` (a folder), `name` | `{"path": "<folder>/<name>"}`; a folder already there is fine |

An entry: `{"name": "a.pdf", "dir": false, "size": 1234, "mtime": 1700000000000, "created": 1690000000000}` (`size`
only for files, `created` only when the file system keeps it; times in ms).

`write` and `mkdir` on a folder connected read only: `readonly`. Unknown op: `failed`. A `name` with `/`, `\`, NUL
or hidden: `failed`.

Problems and what the person reads:

| problem | status | text |
|---|---|---|
| `missing` | 404 | There is no such file or folder |
| `denied` | 403 | The computer that has the folder is not allowed to read it |
| `notdir` | 400 | It is not a folder |
| `notfile` | 400 | It is not a file |
| `readonly` | 403 | The folder is connected read only |
| `unmounted` | 409 | The folder is not there now on {host}: the file server is probably not mounted |
| `changed` | 409 | The file changed while it was being read: try again |
| `full` | 409 | There is no more space on the file server |
| `failed` (and any other word) | 409 | The computer that has the folder could not do it |

`unmounted`: the folder's path is missing, or a folder registered on a mounted disk is now on the home's disk (the
empty mount point: writing there would fill the computer's own disk).

## "Connect a folder" from the app

The computer says it is there, apart from the folders' streams (connecting a folder does not interrupt it):

`GET /api/folders/computer?host=lab-pc&pick=1` (no workspace needed) → `text/event-stream`. `pick=1` only if it can
open a window to choose a folder. The latest connection for (user, host) wins.

| event | data | meaning |
|---|---|---|
| `hello` | `{}` | |
| `pick` | `{"id": "<24 hex>", "workspace": 1, "write": true}` | open the window to choose a folder (one at a time: a new one replaces it) |
| `unpick` | `{"id": "…"}` | close that window (cancelled in the app, or 5 minutes passed) |

The answer: `POST /api/folders/pick/<id>` with `{"folder": 3, "name": "Archive"}` once the chosen folder is
registered (`POST /api/folders` in that workspace; a name taken by another folder of the user gets ` (2)`, ` (3)`…;
the same path connected again keeps its name), or `{"problem": "cancelled" | "whole" | "failed"}` (`whole`: the root,
the home or a folder containing the home, refused). 404: too late.

The app's side (session only, not tokens or bots): `GET /api/folders/computers` → `[{"host", "pick"}]`,
`POST /api/folders/pick {"host", "read_only"}` → `{"id"}`, `GET /api/folders/pick/<id>` →
`{"status": "waiting" | "done" | "error", "name", "folder", "message"}`, `DELETE /api/folders/pick/<id>`.
