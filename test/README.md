# Tests (the old Node suite: moved to Go)

**The tests are now in Go**: `make test` (go/README.md, *Tests*). The HTTP contract below is `go/contract/` (one
package per area, the same scenarios and assertions, against the real `organizer` executable), the unit tests of the
browser's JavaScript run in goja (`go/internal/parse`, `go/internal/webjs`), and what the Go tests compared with
Node is recorded in `testdata` files. This folder, `server/`, `cli/` and `package.json` are deleted with Node; until
then the old suite still runs with `make legacy-test-js` (Node server) and `make legacy-test-js-go` (Go binary).
New tests go in Go, not here.

| here | in Go |
|---|---|
| `contract-auth`, `contract-sync`, `contract-devices`, `access`, the HTTP test of `bots` | `go/contract/accounts` |
| `contract-entries`, `contract-sharing`, `deps` | `go/contract/entries` |
| `contract-inventory`, `history` (its HTTP tests) | `go/contract/inventory` |
| `contract-mail`, `contract-chat` | `go/contract/mail` |
| `contract-misc`, `webpage`, `folders` (a Go fake computer in place of the CLI), `ids` | `go/contract/misc` |
| `cli` (what the CLI's commands did, as their HTTP requests) | `go/contract/cli` |
| `parse`, `parse-vectors` (vectors now in `go/internal/parse/testdata/vectors.json`) | `go/internal/parse` (goja) |
| `mailtext`, the schedule tests of `history` | `go/internal/webjs` (goja) |
| `names`, `workspaces`, `push` | `go/internal/documents`, `go/internal/accounts`, `go/internal/push` |
| `bots` (Node only), `acp` (the CLI's agent) | gone with the bots and the CLI: `go/internal/agents` |

What follows describes the old suite.

`npm test` (or `make legacy-test-js`, or plain `node --test`) runs everything in this folder with Node's test runner. About 20 seconds: each file starts its own server once and its tests share it, and the files run in parallel.

## The HTTP tests are the server's contract

Most files start a real server on a free port with an empty data folder and talk to it over HTTP, as the app, the CLI and the Thunderbird extension do. Together they are the **contract of the server**: another implementation (the Go port) must pass them unchanged, with the same routes, status codes, JSON shapes and error texts.

- `contract-*.test.js`: one file per area, written for this purpose. They assert the status, the keys of every object (`hasKeys`), the important values and, for errors, `{"error": "…"}` with the text the app shows. Volatile values (ids, timestamps, random codes) only by type or format.
  - `contract-sync.test.js`: **`GET /api/sync`**, the answer the app reads everything from: the full set of top-level keys and the keys of each kind of object, for an admin and for a member with restricted permissions (same keys, empty lists for the areas they cannot read); the ETag; `GET /api/events` (Server-Sent Events) bumped by a write.
  - `contract-auth.test.js`: setup, login, logout, invites, the account, the CSRF header, error answers and their language, tokens, workspaces, admin of people.
  - `contract-entries.test.js`: entries from the quick-bar text (`#CODE @project !date +person ++person +all >contact ^ID t: m: n:`), changes, updates, projects, dependencies, `client_id`, the archive, `[[links]]`, refs and backlinks.
  - `contract-inventory.test.js`: items, alternative codes, assemblies, categories, projects, history, versions, releases, documents (upload, download names, links, revisions, copies, zip, kinds) and notes on documents.
  - `contract-sharing.test.js`: private by default, sharing, permissions per area (the 403 texts), the trash.
  - `contract-chat.test.js`: channels, messages, read markers, private chats, notifications, push subscriptions.
  - `contract-mail.test.js`: mails written in the app (attachments, `.eml`, the helper's package) and the Thunderbird extension's side (`thunderbird/background.js`: stream, outbox, sent, incoming, queues).
  - `contract-misc.test.js`: contacts, feedback, tour, usage, backup and restore, connected folders (server side), remote PDFs, bots' approvals and tasks.
- The other files that start a server (`access`, `bots`, `cli`, `deps`, `folders`, `history`, `webpage`) came before and test behaviours in depth; they count as contract too. Some drive the Node CLI (`cli/bin/org.js`), which talks to whichever server is running.
- Unit tests that import Node modules directly (`parse`, `mailtext`, `names`, `push`, `workspaces`, `acp` and the first tests of `webpage`) test Node internals and say so at their top: they are not part of the contract (they still pass, they do not touch the server).

Every route registered in `server/` is called by at least one of these tests.

## Against another server

`test/helpers/server.js` starts the server: `node server/index.js`, or the executable in `ORGANIZER_SERVER_BIN` when set (a relative path is from the repository's root). It is started from the repository's root with the same environment as the Node server:

| variable | |
|---|---|
| `DATA_DIR` | an empty temporary folder (accounts, workspaces, uploads, feedback all go in it) |
| `PORT`, `HOST` | a free port on `127.0.0.1`; the tests wait for `GET /healthz` → `{"ok": true}` |
| `REMOTE_ALLOW_LAN=1` | (some files) the server may download pages and PDFs from `127.0.0.1` (a local test site) |
| `FOLDER_WAIT_MS` | (folders) how long to wait for the computer that has a folder |

```bash
make legacy-test-js-go                         # ORGANIZER_SERVER_BIN=go/bin/organizer npm test
GO_SERVER=path/to/organizer make legacy-test-js-go
ORGANIZER_SERVER_BIN=go/bin/organizer node --test test/contract-sync.test.js   # one file
```

It is stopped with SIGTERM. With the Go server the feedback export is its `organizer feedback-export` command (`make feedback GO=1`); the test of the Node tool that reads the data folder directly runs only with the Node server.

## Writing a test

```js
import { startServer, hasKeys, isError } from './helpers/server.js';

let srv;
before(async () => { srv = await startServer(); });  // fede / test-password, admin of "Main"
after(() => srv?.stop());

test('…', async () => {
  const anna = await srv.addUser('anna');               // invited and registered: { id, cookie, user }
  const r = await srv.json('POST', '/entries', { text: 'flash fw #SCH-042' });           // as fede (cookie)
  hasKeys(r.body, ['id']);
  isError(await srv.json('GET', `/entries/${r.body.id}`, undefined, { cookie: anna.cookie }), 404, 'Entry not found');
  const token = await srv.token('script');
  await srv.json('GET', '/sync', undefined, { token, ws: 1 });                           // Bearer, X-Workspace
  await srv.json('POST', '/items/1/docs?name=fw.bin', undefined, { raw: Buffer.from('…') }); // a raw body
});
```

Invented data only (codes like `SCH-042`, people like fede, anna, marco). A test that pins down a behaviour of the Node server that looks wrong keeps it (the contract is what the server does) with a `// NOTE node behaviour:` comment.
