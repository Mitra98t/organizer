// Connected folders: the files of a folder on somebody's computer (typically a file server, SMB or NFS, mounted there)
// browsed from Organizer and moved to and from the inventory's items.
//
// Organizer never connects to the file server and knows neither its address nor its password: the computer where it is
// mounted runs "org files run" (cli/lib/cmd-files.js), which keeps a connection open towards Organizer, gets the
// requests on it (an event per request) and answers each with one call. So it works wherever Organizer runs, also
// behind the tunnel, while that computer is on. The computer decides what it gives: only what is inside the folder it
// was told to share, and nothing can overwrite, rename or delete a file (there is no such request).
//
// A file is read in pieces (CHUNK), so that a large one neither fills the memory nor hits the size limit of a proxy.
import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { db, tx, UPLOAD_DIR } from './db.js';
import { route, saveUpload, docKind, insertId, downloadName, INLINE_OK } from './api.js';
import { FVIS, links, linkKey, foldersSync } from './folderstate.js';
import { bump } from './events.js';
import { tr } from './i18n.js';
import { fail, now, bool, str, readBody, HttpError } from './util.js';

const CHUNK = 4 * 1048576;
const ANSWER_WAIT = +process.env.FOLDER_WAIT_MS || 25e3; // for an answer (a list, a piece of a file)
const WRITE_WAIT = 15 * 60e3; // for a file to be written there
const REPLY_IN = 80e3; // a copy that takes longer goes on by itself: a proxy closes a request left without an answer
const MAX_JOBS = 40; // requests waiting at the same time, per folder
const MAX_UPLOAD = (+process.env.MAX_UPLOAD_MB || 200) * 1048576;

// What can go wrong on the computer: it answers with one of these words, never with a text of its own.
const PROBLEMS = {
  missing: [404, 'There is no such file or folder'],
  denied: [403, 'The computer that has the folder is not allowed to read it'],
  notdir: [400, 'It is not a folder'],
  notfile: [400, 'It is not a file'],
  readonly: [403, 'The folder is connected read only'],
  unmounted: [409, 'The folder is not there now on {host}: the file server is probably not mounted'],
  changed: [409, 'The file changed while it was being read: try again'],
  full: [409, 'There is no more space on the file server'],
  failed: [409, 'The computer that has the folder could not do it'],
};

const jobs = new Map(); // id → { ws, folder, userId, source, resolve, reject, timer }

const getFolder = (id, user) => db.prepare(`SELECT f.* FROM folders f WHERE f.id = $id AND ${FVIS}`).get({ id: +id, uid: user.id })
  || fail(404, 'Folder not found');
const ownFolder = (id, user) => {
  const f = getFolder(id, user);
  return f.created_by === user.id ? f : fail(403, 'Only whoever connected the folder can do this');
};
const writable = f => (f.can_write ? f : fail(403, 'The folder is connected read only'));

// A path inside the folder, always with "/": the computer checks it again on the real files.
function cleanPath(p, { empty = true } = {}) {
  const parts = String(p ?? '').replace(/\\/g, '/').split('/').filter(x => x && x !== '.');
  if (parts.includes('..') || /[\x00-\x1f]/.test(parts.join('/')) || parts.join('/').length > 2000) fail(400, 'Invalid path');
  if (!parts.length && !empty) fail(400, 'The file is missing');
  return parts.join('/');
}
// A name for a new file or folder: without the characters that file servers refuse.
function cleanName(n) {
  const name = String(n ?? '').replace(/[\\/:*?"<>|\x00-\x1f]+/g, ' ').replace(/\s+/g, ' ').replace(/^[.\s]+|[.\s]+$/g, '').slice(0, 200);
  return name || fail(400, 'The name is missing');
}

// Asks the computer that has the folder; the answer is a Buffer (a piece of a file) or an object.
function ask(ws, f, op, args = {}, { wait = ANSWER_WAIT, source = null } = {}) {
  const link = links.get(linkKey(ws, f.id));
  if (!link || link.res.writableEnded) fail(409, 'The folder is not connected now: {host} must be on, with org running', { host: f.host || '?' });
  if ([...jobs.values()].filter(j => j.ws === ws && j.folder === f.id).length >= MAX_JOBS) fail(429, 'Too many requests to the folder: try again shortly');
  return new Promise((resolve, reject) => {
    const id = crypto.randomBytes(12).toString('hex');
    const end = fn => v => { clearTimeout(job.timer); jobs.delete(id); fn(v); };
    const job = { ws, folder: f.id, host: f.host, userId: link.userId, source, resolve: end(resolve), reject: end(reject) };
    job.timer = setTimeout(() => job.reject(new HttpError(409, '{host} does not answer: the file server may be slow or not reachable', { host: f.host || '?' })), wait);
    jobs.set(id, job);
    link.res.write(`event: job\ndata: ${JSON.stringify({ id, folder: f.id, op, ...args })}\n\n`);
  });
}

const statOf = async (ws, f, p) => {
  const st = await ask(ws, f, 'stat', { path: p });
  if (st.dir) fail(400, 'It is not a file');
  return { size: +st.size || 0, mtime: +st.mtime || 0 };
};

// The file in pieces, the next one asked while this one goes out.
async function* pieces(ws, f, p, st) {
  const get = at => {
    const r = ask(ws, f, 'read', { path: p, offset: at, length: Math.min(CHUNK, st.size - at), size: st.size, mtime: st.mtime });
    r.catch(() => {}); // when the reader leaves before it
    return r;
  };
  let next = st.size ? get(0) : null;
  for (let at = 0; at < st.size;) {
    const buf = await next;
    const want = Math.min(CHUNK, st.size - at);
    if (!Buffer.isBuffer(buf) || buf.length !== want) fail(...PROBLEMS.changed);
    at += want;
    next = at < st.size ? get(at) : null;
    yield buf;
  }
}

// The type of a file from its name (the file server does not say it).
const MIME = {
  pdf: 'application/pdf', png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif', webp: 'image/webp', svg: 'image/svg+xml',
  txt: 'text/plain', log: 'text/plain', md: 'text/plain', csv: 'text/csv', tsv: 'text/tab-separated-values', html: 'text/html', htm: 'text/html',
  json: 'application/json', xml: 'application/xml', zip: 'application/zip',
};
export const mimeOfName = name => MIME[path.extname(name).slice(1).toLowerCase()] || 'application/octet-stream';

async function sendFile(res, ws, f, p, { inline = false, name = path.basename(p) } = {}) {
  const st = await statOf(ws, f, p);
  const mime = mimeOfName(p);
  const safe = INLINE_OK.test(mime);
  const it = pieces(ws, f, p, st);
  const first = await it.next(); // an error on the first piece is still an answer with its reason
  res.writeHead(200, {
    'Content-Type': safe ? mime : 'application/octet-stream',
    'Content-Length': st.size,
    'Content-Disposition': `${inline && safe ? 'inline' : 'attachment'}; filename="${name.replace(/[^\x20-\x7e]|"/g, '_')}"; filename*=UTF-8''${encodeURIComponent(name)}`,
    'X-Content-Type-Options': 'nosniff',
    'Cache-Control': 'private, no-cache',
    ...(mime === 'application/pdf' ? {} : { 'Content-Security-Policy': "sandbox; default-src 'none'; img-src 'self'" }),
  });
  async function* all() {
    if (!first.done) yield first.value;
    yield* it;
  }
  await pipeline(Readable.from(all()), res).catch(() => res.destroy()); // whoever was reading left, or the computer did
}

// A document that is a link to a file of a folder (GET /api/docs/:id/file): only for who sees the folder.
export async function sendLinked(res, user, d, { inline, name }) {
  const f = db.prepare(`SELECT f.* FROM folders f WHERE f.id = $id AND ${FVIS}`).get({ id: d.folder_id, uid: user.id })
    || fail(403, 'This document is in a connected folder that is not shared with you, or no longer connected');
  await sendFile(res, user.workspace_id, f, d.folder_path, { inline, name });
}

// ---------- the folders ----------
route('GET', '/api/folders', ({ user }) => foldersSync(user.workspace_id, user.id), { area: 'documenti' });

// From the CLI (org files connect). One connected before with the same name comes back, with its links and shares.
route('POST', '/api/folders', async ({ user, body }) => {
  if (user.bot) fail(403, 'Bots cannot connect folders');
  const b = await body();
  const name = cleanName(b.name).slice(0, 60);
  const host = str(b.host, 100);
  const old = db.prepare('SELECT id, host, deleted_at FROM folders WHERE created_by = ? AND name = ? COLLATE NOCASE').get(user.id, name);
  if (old && !old.deleted_at && old.host !== host) fail(409, 'You already have a folder with this name, on {host}: choose another name', { host: old.host || '?' });
  if (old) {
    db.prepare('UPDATE folders SET name = ?, host = ?, can_write = ?, deleted_at = NULL WHERE id = ?').run(name, host, bool(b.write), old.id);
    return { id: old.id, name };
  }
  return {
    id: insertId(db.prepare('INSERT INTO folders (name, host, can_write, created_by, created_at) VALUES (?, ?, ?, ?, ?)').run(name, host, bool(b.write), user.id, now())),
    name,
  };
}, { area: 'documenti' });

route('PATCH', '/api/folders/:id', async ({ params, user, body }) => {
  const f = ownFolder(params.id, user);
  const name = cleanName((await body()).name).slice(0, 60);
  if (db.prepare('SELECT 1 FROM folders WHERE created_by = ? AND name = ? COLLATE NOCASE AND id != ?').get(user.id, name, f.id)) fail(409, 'You already have a folder with this name');
  db.prepare('UPDATE folders SET name = ? WHERE id = ?').run(name, f.id);
}, { area: 'documenti' });

// Disconnected: nobody sees it any more; the files stay where they are. Shared with nobody if it comes back.
route('DELETE', '/api/folders/:id', ({ params, user }) => {
  const f = ownFolder(params.id, user);
  tx(() => {
    db.prepare('UPDATE folders SET deleted_at = ?, shared_all = 0 WHERE id = ?').run(now(), f.id);
    db.prepare("DELETE FROM shares WHERE kind = 'folder' AND obj_id = ?").run(f.id);
  });
  const key = linkKey(user.workspace_id, f.id);
  links.get(key)?.res.write(`event: gone\ndata: ${JSON.stringify({ folder: f.id })}\n\n`);
  links.delete(key);
}, { area: 'documenti' });

// ---------- the computer that has them ----------
// Its connection: ?ids= the folders it has here. The latest one wins (a connection lost and not noticed yet).
route('GET', '/api/folders/link', ({ req, res, user, query }) => {
  if (user.bot) fail(403, 'Bots cannot connect folders');
  const ws = user.workspace_id;
  const mine = String(query.ids || '').split(',').map(Number)
    .filter(id => db.prepare('SELECT 1 FROM folders WHERE id = ? AND created_by = ? AND deleted_at IS NULL').get(id, user.id));
  if (!mine.length) fail(404, 'Folder not found');
  res.writeHead(200, { 'Content-Type': 'text/event-stream; charset=utf-8', 'Cache-Control': 'no-cache, no-transform', Connection: 'keep-alive', 'X-Accel-Buffering': 'no' });
  res.write(`event: hello\ndata: ${JSON.stringify({ ids: mine })}\n\n`);
  const link = { res, userId: user.id };
  for (const id of mine) links.set(linkKey(ws, id), link);
  bump(user.id, ws);
  const heartbeat = setInterval(() => { if (!res.writableEnded) res.write(': ping\n\n'); }, 25e3);
  req.on('close', () => {
    clearInterval(heartbeat);
    let lost = false;
    for (const id of mine) if (links.get(linkKey(ws, id)) === link) { links.delete(linkKey(ws, id)); lost = true; }
    if (!lost) return;
    // What was waiting for it is told now, not after the time limit.
    for (const j of [...jobs.values()]) if (j.ws === ws && mine.includes(j.folder)) j.reject(new HttpError(409, 'The folder is not connected now: {host} must be on, with org running', { host: j.host || '?' }));
    bump(user.id, ws);
  });
}, { quiet: true, area: 'documenti' });

const jobOf = (id, user) => {
  const j = jobs.get(id);
  return j && j.userId === user.id && j.ws === user.workspace_id ? j : fail(404, 'Request expired');
};

// The answer to a request: an object, a piece of a file (octet-stream), or what went wrong ({ problem }).
route('POST', '/api/folders/jobs/:id', async ({ req, params, user }) => {
  const j = jobOf(params.id, user);
  const buf = await readBody(req, CHUNK + 65536);
  if (!/json/.test(req.headers['content-type'] || '')) return void j.resolve(buf);
  let b;
  try { b = JSON.parse(buf.toString('utf8')); } catch { fail(400, 'Invalid JSON'); }
  if (!b?.problem) return void j.resolve(b);
  const [status, message] = PROBLEMS[b.problem] || PROBLEMS.failed;
  j.reject(new HttpError(status, message, { host: j.host || '?' }));
}, { quiet: true, area: 'documenti', level: 'read' });

// The file to write there.
route('GET', '/api/folders/jobs/:id/data', async ({ res, params, user }) => {
  const j = jobOf(params.id, user);
  const { stream, size } = j.source || fail(404, 'Request expired');
  j.source = null; // only once
  res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': size, 'Cache-Control': 'no-store' });
  await pipeline(stream, res).catch(() => res.destroy());
}, { quiet: true, area: 'documenti' });

// ---------- connecting one from the app ----------
// The computers of a person where org runs (org files run, started by the agent's service too), and the folder asked
// for on one of them: the window to choose it opens there, on its screen, and only who is in front of it can answer.
// So whoever got into an account from far away cannot connect a folder by themselves, and the browser never says
// which folder to take.
const computers = new Map(); // "user:host" → { res, userId, host, pick, bound }
const picks = new Map(); // id → { userId, ws, key, host, status: waiting | done | error, name, folder, message, vars }
const PICK_WAIT = 5 * 60e3;

const PICK_PROBLEMS = {
  cancelled: 'No folder chosen on {host}',
  whole: 'Not the whole computer nor your home: choose a folder inside',
  failed: 'The folder could not be connected: see the log of org on {host}',
};

route('GET', '/api/folders/computer', ({ req, res, user, query }) => {
  if (user.bot) fail(403, 'Bots cannot connect folders');
  const host = str(query.host, 100) || fail(400, 'The name is missing');
  const key = `${user.id}:${host}`;
  res.writeHead(200, { 'Content-Type': 'text/event-stream; charset=utf-8', 'Cache-Control': 'no-cache, no-transform', Connection: 'keep-alive', 'X-Accel-Buffering': 'no' });
  res.write('event: hello\ndata: {}\n\n');
  const pc = { res, userId: user.id, host, pick: !!query.pick, bound: user.bound };
  computers.set(key, pc);
  const heartbeat = setInterval(() => { if (!res.writableEnded) res.write(': ping\n\n'); }, 25e3);
  req.on('close', () => {
    clearInterval(heartbeat);
    if (computers.get(key) !== pc) return;
    computers.delete(key);
    for (const p of picks.values()) if (p.key === key && p.status === 'waiting') endPick(p, { status: 'error', message: '{host} is no longer connected' });
  });
}, { ws: false, quiet: true, bound: true });

const myComputers = user => [...computers.values()].filter(c => c.userId === user.id && (!c.bound || c.bound === user.workspace_id) && !c.res.writableEnded);

function endPick(p, result) {
  clearTimeout(p.timer);
  Object.assign(p, result);
  setTimeout(() => picks.delete(p.id), 60e3).unref(); // the app reads how it ended
}

route('GET', '/api/folders/computers', ({ user }) => myComputers(user).map(c => ({ host: c.host, pick: c.pick })), { area: 'documenti' });

route('POST', '/api/folders/pick', async ({ user, body }) => {
  if (user.bot || user.api_token) fail(403, 'A folder is chosen from the app');
  const b = await body();
  const c = myComputers(user).find(x => x.host === b.host) || fail(409, '{host} is no longer connected', { host: str(b.host, 100) || '?' });
  if (!c.pick) fail(400, 'The folder cannot be chosen from the app on {host}: use org files connect there', { host: c.host });
  const key = `${user.id}:${c.host}`;
  if ([...picks.values()].some(p => p.key === key && p.status === 'waiting')) fail(409, 'The window to choose the folder is already open on {host}', { host: c.host });
  const p = { id: crypto.randomBytes(12).toString('hex'), userId: user.id, ws: user.workspace_id, key, host: c.host, status: 'waiting' };
  p.timer = setTimeout(() => {
    c.res.write(`event: unpick\ndata: ${JSON.stringify({ id: p.id })}\n\n`);
    endPick(p, { status: 'error', message: PICK_PROBLEMS.cancelled });
  }, PICK_WAIT);
  picks.set(p.id, p);
  c.res.write(`event: pick\ndata: ${JSON.stringify({ id: p.id, workspace: user.workspace_id, write: !b.read_only })}\n\n`);
  return { id: p.id };
}, { quiet: true, area: 'documenti' });

const pickOf = (id, user) => {
  const p = picks.get(id);
  return p && p.userId === user.id ? p : fail(404, 'Request expired');
};

route('GET', '/api/folders/pick/:id', ({ params, user }) => {
  const p = pickOf(params.id, user);
  return { status: p.status, name: p.name, folder: p.folder, message: p.message && tr(p.message, { host: p.host }) };
}, { area: 'documenti' });

// From the app: no longer wanted, the window there closes.
route('DELETE', '/api/folders/pick/:id', ({ params, user }) => {
  const p = pickOf(params.id, user);
  if (p.status !== 'waiting') return;
  computers.get(p.key)?.res.write(`event: unpick\ndata: ${JSON.stringify({ id: p.id })}\n\n`);
  endPick(p, { status: 'error', message: PICK_PROBLEMS.cancelled });
}, { quiet: true, area: 'documenti' });

// From the computer: how it ended.
route('POST', '/api/folders/pick/:id', async ({ params, user, body }) => {
  const p = pickOf(params.id, user);
  const b = await body();
  if (p.status !== 'waiting') return;
  if (b.problem) return endPick(p, { status: 'error', message: PICK_PROBLEMS[b.problem] || PICK_PROBLEMS.failed });
  endPick(p, { status: 'done', name: str(b.name, 100), folder: +b.folder || null });
}, { ws: false, quiet: true, bound: true });

// ---------- files ----------
// The content of a folder: folders first. The computer leaves out hidden and system files.
route('GET', '/api/folders/:id/ls', async ({ params, user, query }) => {
  const f = getFolder(params.id, user);
  const p = cleanPath(query.path);
  const r = await ask(user.workspace_id, f, 'ls', { path: p });
  return { path: p, entries: r.entries || [], cut: !!r.cut };
}, { area: 'documenti' });

// Files and folders whose name has all the words, from a folder down.
route('GET', '/api/folders/:id/find', async ({ params, user, query }) => {
  const f = getFolder(params.id, user);
  const q = str(query.q, 200);
  if (q.length < 2) fail(400, 'Write at least two characters');
  const r = await ask(user.workspace_id, f, 'find', { path: cleanPath(query.path), q });
  return { entries: r.entries || [], cut: !!r.cut };
}, { area: 'documenti' });

route('GET', '/api/folders/:id/file', async ({ res, params, user, query }) => {
  await sendFile(res, user.workspace_id, getFolder(params.id, user), cleanPath(query.path, { empty: false }), { inline: !!query.inline });
}, { area: 'documenti' });

const write = (ws, f, dir, name, stream, size) => ask(ws, f, 'write', { path: dir, name, size }, { wait: WRITE_WAIT, source: { stream, size } });

// A new file in a folder (?path=), from this device: the request body is the file. A name already there gets a number.
route('POST', '/api/folders/:id/file', async ({ req, params, user, query }) => {
  const f = writable(getFolder(params.id, user));
  const size = +req.headers['content-length'];
  if (!size) fail(400, 'Empty file');
  if (size > MAX_UPLOAD) fail(413, 'File too large (max {mb} MB)', { mb: MAX_UPLOAD >> 20 });
  const r = await write(user.workspace_id, f, cleanPath(query.path), cleanName(query.name), req, size);
  return { path: cleanPath(r.path, { empty: false }) };
}, { quiet: true, area: 'documenti' });

route('POST', '/api/folders/:id/dir', async ({ params, user, body }) => {
  const f = writable(getFolder(params.id, user));
  const b = await body();
  const r = await ask(user.workspace_id, f, 'mkdir', { path: cleanPath(b.path), name: cleanName(b.name) });
  return { path: cleanPath(r.path, { empty: false }) };
}, { quiet: true, area: 'documenti' });

// The answer of a copy, or "still copying" when it takes long: it goes on and shows up by itself when it is done.
const within = (work, what) => Promise.race([work, new Promise(r => setTimeout(r, REPLY_IN, { pending: true }).unref())])
  .then(r => { if (r.pending) work.catch(e => console.error(`${what}:`, e.message)); return r; });

// A file of the folder on an item: a copy (a document like the others) or a link (it opens the file there, as it is
// then, for who sees the folder).
route('POST', '/api/folders/:id/to-item', async ({ params, user, body }) => {
  const f = getFolder(params.id, user);
  const b = await body();
  const p = cleanPath(b.path, { empty: false });
  const it = db.prepare('SELECT id, code FROM items WHERE id = ? AND deleted_at IS NULL').get(+b.item_id) || fail(404, 'Item not found');
  const ws = user.workspace_id;
  const name = path.posix.basename(p).slice(0, 255);
  const kind = docKind(b.kind);
  const version = str(b.version, 60);
  const st = await statOf(ws, f, p);
  const add = x => tx(() => {
    const id = insertId(db.prepare(`INSERT INTO documents (item_id, kind, label, version, filename, mime, size, sha256, stored, folder_id, folder_path, created_by, created_at)
      VALUES (?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`).run(it.id, kind, version, name, mimeOfName(p), st.size, x.sha256 || null, x.stored || null, x.folder || null, x.path || null, user.id, now()));
    if (kind === 'firmware' && version) db.prepare('UPDATE items SET firmware = ?, updated_at = ? WHERE id = ?').run(version, now(), it.id);
    return id;
  });
  if (b.link) {
    const id = add({ folder: f.id, path: p });
    bump(user.id, ws);
    return { id, code: it.code };
  }
  if (st.size > MAX_UPLOAD) fail(413, 'File too large (max {mb} MB)', { mb: MAX_UPLOAD >> 20 });
  return within((async () => {
    const req = Object.assign(Readable.from(pieces(ws, f, p, st)), { headers: { 'content-length': String(st.size), 'content-type': mimeOfName(p) } });
    const id = add(await saveUpload(req));
    bump(user.id, ws);
    return { id, code: it.code };
  })(), 'Copy from a connected folder');
}, { quiet: true, area: 'documenti' });

// A document of the inventory into a folder, with the name it has in the app.
route('POST', '/api/folders/:id/from-doc', async ({ params, user, body }) => {
  const f = writable(getFolder(params.id, user));
  const b = await body();
  const d = db.prepare('SELECT * FROM documents WHERE id = ? AND deleted_at IS NULL').get(+b.doc_id) || fail(404, 'Document not found');
  if (!d.stored) fail(400, 'This document is a link: there is no file to copy');
  const file = path.join(UPLOAD_DIR, d.stored);
  if (!fs.existsSync(file)) fail(404, 'File missing on the server');
  return within(write(user.workspace_id, f, cleanPath(b.path), cleanName(downloadName(d)), fs.createReadStream(file), fs.statSync(file).size)
    .then(r => ({ path: cleanPath(r.path, { empty: false }) })), 'Copy to a connected folder');
}, { quiet: true, area: 'documenti' });
