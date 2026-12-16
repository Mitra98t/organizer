// The side of the connected folders that runs on the computer that has them (server/folders.js is the other one): it
// keeps a connection open towards Organizer, gets its requests and answers them with the files of the folder.
//
// What leaves this computer is decided here, whatever the server asks: only what is really inside the folder (links
// followed and checked), no hidden nor system files, and no request can overwrite, rename or delete anything. A new
// file never takes a name already there. A folder connected read only refuses to write.
import fs from 'node:fs';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { Readable, Transform } from 'node:stream';
import { pipeline } from 'node:stream/promises';

const MAX_LIST = 3000; // entries of one folder
const FIND_MAX = 200;
const FIND_TIME = 18e3; // under the time the server waits
const MAX_READ = 4 * 1048576;
const SILENCE = 75e3; // the server writes at least every 25 s: after this the connection is dead (e.g. after sleep)
const HIDDEN = /^(\.|~\$|@eaDir$|#recycle$|\$RECYCLE\.BIN$|System Volume Information$|Thumbs\.db$|desktop\.ini$)/i;

class Problem extends Error {}
const problem = p => { throw new Problem(p); };
const CODES = { ENOENT: 'missing', EACCES: 'denied', EPERM: 'denied', ENOTDIR: 'notdir', EISDIR: 'notfile', EROFS: 'readonly', ENOSPC: 'full', EDQUOT: 'full' };

// A folder on a mounted disk is on another device than the home: if it is not any more, the disk is gone and what is
// left is the empty place where it was mounted (writing there would fill this computer's disk).
const homeDev = () => fs.statSync(os.homedir()).dev;
export const isMounted = dir => fs.statSync(dir).dev !== homeDev();

async function rootOf(f) {
  try {
    const root = await fsp.realpath(f.path);
    if (f.mounted && (await fsp.stat(root)).dev === homeDev()) problem('unmounted');
    return root;
  } catch (e) {
    if (e instanceof Problem) throw e;
    problem(e.code === 'ENOENT' ? 'unmounted' : CODES[e.code] || 'failed');
  }
}

const inside = (root, p) => p === root || p.startsWith(root.endsWith(path.sep) ? root : root + path.sep);

// The real path of something in the folder: never outside it, also through a link.
async function locate(f, rel) {
  const root = await rootOf(f);
  const parts = String(rel || '').split('/').filter(Boolean);
  if (parts.some(x => x === '..' || x.includes('\0') || HIDDEN.test(x))) problem('missing');
  const real = await fsp.realpath(path.join(root, ...parts));
  if (!inside(root, real)) problem('missing');
  return { root, real };
}

const entry = (name, st) => ({ name, dir: st.isDirectory(), ...(st.isDirectory() ? {} : { size: st.size }), mtime: Math.round(st.mtimeMs),
  ...(st.birthtimeMs > 0 ? { created: Math.round(st.birthtimeMs) } : {}) }); // not every file server keeps it

// What is in a folder, with sizes and dates (a few at a time: on a file server each one is a question).
async function listing(root, dir) {
  const names = (await fsp.readdir(dir)).filter(n => !HIDDEN.test(n));
  const cut = names.length > MAX_LIST;
  names.length = Math.min(names.length, MAX_LIST);
  const out = [];
  for (let i = 0; i < names.length; i += 32) {
    out.push(...await Promise.all(names.slice(i, i + 32).map(async name => {
      try {
        const p = path.join(dir, name);
        const l = await fsp.lstat(p);
        if (l.isSymbolicLink() && !inside(root, await fsp.realpath(p))) return null;
        const st = l.isSymbolicLink() ? await fsp.stat(p) : l;
        return st.isDirectory() || st.isFile() ? entry(name, st) : null;
      } catch {
        return null; // gone meanwhile, or a link to nowhere
      }
    })));
  }
  return { entries: out.filter(Boolean).sort((a, b) => b.dir - a.dir || a.name.localeCompare(b.name, undefined, { numeric: true })), cut };
}

const norm = s => s.normalize('NFC').toLowerCase();

// By name, level by level, within a time limit. Links are not followed (they could go round in circles).
async function find(root, start, rel, q) {
  const words = norm(q).split(/\s+/).filter(Boolean);
  const until = Date.now() + FIND_TIME;
  const entries = [];
  let cut = false;
  let level = [[start, rel]];
  while (level.length && !cut) {
    const next = [];
    for (let i = 0; i < level.length && !cut; i += 8) {
      const lists = await Promise.all(level.slice(i, i + 8).map(async ([dir, at]) => {
        const list = await fsp.readdir(dir, { withFileTypes: true }).catch(() => []);
        return list.filter(d => !HIDDEN.test(d.name) && (d.isDirectory() || d.isFile())).map(d => ({ d, p: path.join(dir, d.name), at: at ? `${at}/${d.name}` : d.name }));
      }));
      for (const { d, p, at } of lists.flat()) {
        if (d.isDirectory()) next.push([p, at]);
        if (!words.every(w => norm(d.name).includes(w))) continue;
        if (entries.length >= FIND_MAX) { cut = true; break; }
        const st = await fsp.stat(p).catch(() => null);
        if (st) entries.push({ ...entry(d.name, st), path: at });
      }
      if (Date.now() > until) cut = true;
    }
    level = next;
  }
  return { entries, cut };
}

async function read(real, { offset, length, size, mtime }) {
  const h = await fsp.open(real, 'r');
  try {
    const st = await h.stat();
    if (!st.isFile()) problem('notfile');
    if (st.size !== size || Math.round(st.mtimeMs) !== mtime) problem('changed');
    const buf = Buffer.alloc(Math.max(0, Math.min(+length || 0, MAX_READ, size - offset)));
    let n = 0;
    while (n < buf.length) {
      const { bytesRead } = await h.read(buf, n, buf.length - n, offset + n);
      if (!bytesRead) problem('changed');
      n += bytesRead;
    }
    return buf;
  } finally {
    await h.close();
  }
}

const badName = n => !n || /[\\/\0]/.test(n) || HIDDEN.test(n);

// A new file, created only if nothing has that name: otherwise "name (2).ext", and so on.
async function write(api, job, dir) {
  if (badName(job.name)) problem('failed');
  const ext = path.extname(job.name);
  let h;
  let name;
  for (let n = 1; !h; n++) {
    name = n === 1 ? job.name : `${path.basename(job.name, ext)} (${n})${ext}`;
    try {
      h = await fsp.open(path.join(dir, name), 'wx');
    } catch (e) {
      if (e.code !== 'EEXIST' || n > 200) throw e;
    }
  }
  const file = path.join(dir, name);
  try {
    const res = await api.request('GET', `/folders/jobs/${job.id}/data`, { raw: true });
    let got = 0;
    await pipeline(Readable.fromWeb(res.body), new Transform({ transform(c, _e, cb) { got += c.length; cb(null, c); } }), h.createWriteStream());
    if (got !== job.size) throw new Error(`${got} bytes of ${job.size}`);
  } catch (e) {
    await h.close().catch(() => {});
    await fsp.rm(file, { force: true }).catch(() => {}); // the half-written file made here, nobody else's
    throw e;
  }
  return name;
}

// One request → an object or a Buffer.
export async function answer(api, f, job) {
  const join = name => [...String(job.path || '').split('/').filter(Boolean), name].join('/');
  const { root, real } = await locate(f, job.path);
  switch (job.op) {
    case 'ls':
      if (!(await fsp.stat(real)).isDirectory()) problem('notdir');
      return listing(root, real);
    case 'stat': {
      const e = entry(path.basename(real), await fsp.stat(real));
      return e;
    }
    case 'find':
      return find(root, real, String(job.path || ''), String(job.q || ''));
    case 'read':
      return read(real, job);
    case 'write':
    case 'mkdir': {
      if (!f.write) problem('readonly');
      if (!(await fsp.stat(real)).isDirectory()) problem('notdir');
      if (job.op === 'write') return { path: join(await write(api, job, real)) };
      if (badName(job.name)) problem('failed');
      await fsp.mkdir(path.join(real, job.name)).catch(async e => {
        if (e.code !== 'EEXIST' || !(await fsp.stat(path.join(real, job.name))).isDirectory()) throw e;
      });
      return { path: join(job.name) };
    }
    default:
      return problem('failed');
  }
}

async function handle(api, f, job, log) {
  let out;
  try {
    out = f ? await answer(api, f, job) : problem('missing');
    if (job.op === 'write' || job.op === 'mkdir') log(`+ ${f.name}/${out.path}`);
  } catch (e) {
    const p = e instanceof Problem ? e.message : CODES[e.code] || 'failed';
    if (p === 'failed' || p === 'denied') log(`${f?.name ?? job.folder}: ${job.op}: ${e.message}`);
    out = { problem: p };
  }
  const reply = Buffer.isBuffer(out) ? { body: out, type: 'application/octet-stream' } : { json: out };
  await api.request('POST', `/folders/jobs/${job.id}`, reply).catch(e => { if (e.status !== 404) log(e.message); }); // 404: too late
}

// Keeps a stream of events open until signal says to stop: onEvent(type, data) for each one; false ends it.
// optional: a server that does not have it yet (older than this CLI) is left alone.
export async function listen(api, url, { signal, log, onState = () => {}, onEvent, optional = false }) {
  let wait = 2000;
  while (!signal.aborted) {
    const lost = new AbortController();
    let timer;
    const alive = () => { clearTimeout(timer); timer = setTimeout(() => lost.abort(), SILENCE); };
    try {
      alive();
      const res = await api.request('GET', url(), { raw: true, signal: AbortSignal.any([signal, lost.signal]) });
      wait = 2000;
      onState(true);
      const decoder = new TextDecoder();
      let buf = '';
      for await (const chunk of res.body) {
        alive();
        buf += decoder.decode(chunk, { stream: true });
        const events = buf.split('\n\n');
        buf = events.pop();
        for (const ev of events) {
          const type = ev.match(/^event: (.*)$/m)?.[1];
          const data = ev.match(/^data: (.*)$/m)?.[1];
          if (type && data && onEvent(type, JSON.parse(data)) === false) return;
        }
      }
    } catch (e) {
      if (signal.aborted || (optional && e.status === 404)) return;
      if (e.status) { log(e.message); wait = 60e3; } // refused: not in a hurry to ask again
    } finally {
      clearTimeout(timer);
    }
    onState(false);
    await new Promise(r => { const t = setTimeout(r, wait); signal.addEventListener('abort', () => { clearTimeout(t); r(); }, { once: true }); });
    wait = Math.min(wait * 2, 30e3);
  }
}

// The folders of one workspace. onGone(id): disconnected from the app.
export function serve(api, folders, { signal, log, onState, onGone = () => {} }) {
  return listen(api, () => `/folders/link?ids=${folders.map(f => f.id).join(',')}`, {
    signal, log, onState,
    onEvent(type, data) {
      if (type === 'job') handle(api, folders.find(f => f.id === data.folder), data, log);
      if (type !== 'gone') return true;
      const i = folders.findIndex(f => f.id === data.folder);
      if (i >= 0) folders.splice(i, 1);
      onGone(data.folder);
      return folders.length > 0;
    },
  });
}
