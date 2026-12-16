// Connected folders: a folder of this computer (a file server mounted here, for example) reachable from Organizer.
//   org files connect PATH      on the computer that has it; the service of the bots' agent keeps it connected, or org files run
//   org files ls, find, get…    from anywhere, on the folders one sees: FOLDER/PATH, the folder by name or number
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { createClient } from './client.js';
import { CONFIG_FILE, settings } from './config.js';
import { c, fail, table, fmtSize, fmtTime, localPath, notForBots } from './term.js';
import { itemRef } from './data.js';
import { checkKind, guessKind, safeName, mimeOf, docRef } from './cmd-docs.js';
import { serve, listen, isMounted } from './foldershare.js';
import { canPick, pickFolder } from './folderpick.js';
import { tr } from './i18n.js';

// The folders of this computer: { folders: [{ id, name, path, write, mounted, server, workspace }] }. No token: it is
// the one of org login.
const FILE = path.join(path.dirname(CONFIG_FILE), 'folders.json');
const local = () => { try { return JSON.parse(fs.readFileSync(FILE, 'utf8')).folders || []; } catch { return []; } };
function saveLocal(folders) {
  fs.mkdirSync(path.dirname(FILE), { recursive: true, mode: 0o700 });
  fs.writeFileSync(FILE, `${JSON.stringify({ folders }, null, 2)}\n`, { mode: 0o600 });
}
export const hasFolders = () => local().length > 0;

const HOST = os.hostname().replace(/\.local$/, '');
const tooMuch = real => real === '/' || real === os.homedir() || os.homedir().startsWith(real + path.sep);

// Connects a folder of this computer to a workspace and remembers it here.
async function connectFolder(api, workspace, real, { name, write }) {
  const r = await api.post('/folders', { name, host: HOST, write });
  saveLocal([...local().filter(f => !(f.server === api.base && f.workspace === workspace && f.id === r.id)),
    { id: r.id, name: r.name, path: real, write, mounted: isMounted(real), server: api.base, workspace }]);
  return r;
}

// The app asked for a folder: chosen in a window here, it takes its own name (or "name (2)" when it is taken).
async function choose(s, job, { signal, log }) {
  const api = createClient({ server: s.server, token: s.token, workspace: job.workspace });
  const me = await api.get('/me');
  const ws = me.workspaces.find(w => w.id === job.workspace)?.name ?? '?';
  const dir = await pickFolder(job.write
    ? tr('Folder to connect to Organizer, workspace "{ws}". Only {user} sees it until it is shared; files can be added, never changed or deleted.', { ws, user: me.user.username })
    : tr('Folder to connect to Organizer, workspace "{ws}", read only. Only {user} sees it until it is shared.', { ws, user: me.user.username }), tr('Connect'), { signal });
  if (!dir) return { problem: 'cancelled' };
  const real = fs.realpathSync(dir);
  if (tooMuch(real)) return { problem: 'whole' };
  const here = local().filter(f => f.server === api.base && f.workspace === job.workspace);
  const taken = new Set((await api.get('/folders')).filter(f => f.created_by === me.user.id).map(f => f.name.toLowerCase()));
  const base = path.basename(real);
  let name = here.find(f => f.path === real)?.name; // connected already: only whether it is read only may change
  for (let n = 1; !name; n++) {
    const x = n === 1 ? base : `${base} (${n})`;
    if (!taken.has(x.toLowerCase())) name = x;
  }
  const r = await connectFolder(api, job.workspace, real, { name, write: job.write });
  log(`+ ${r.name}: ${real}`);
  return { folder: r.id, name: r.name };
}

// This computer, ready for the app's "Connect a folder".
function waitForPicks(s, { signal, log }) {
  const api = createClient({ server: s.server, token: s.token });
  let open = null; // { id, stop }: one window at a time
  signal.addEventListener('abort', () => open?.stop.abort(), { once: true });
  listen(api, () => `/folders/computer?${q({ host: HOST, ...(canPick ? { pick: 1 } : {}) })}`, {
    signal, log, optional: true,
    onEvent(type, job) {
      if (type === 'unpick' && open?.id === job.id) open.stop.abort();
      if (type !== 'pick') return;
      open?.stop.abort();
      const mine = open = { id: job.id, stop: new AbortController() };
      choose(s, job, { signal: mine.stop.signal, log })
        .catch(e => { log(e.message); return { problem: 'failed' }; })
        .then(r => api.post(`/folders/pick/${job.id}`, r)).catch(e => { if (e.status !== 404) log(e.message); })
        .finally(() => { if (open === mine) open = null; });
    },
  });
}

const seen = async ctx => (await ctx.data()).folders || [];

// FOLDER[/PATH] → the folder and the path in it. With only one folder its name can be left out ("/PATH").
async function at(ctx, ref) {
  const list = await seen(ctx);
  if (!list.length) fail(tr('No connected folder here (or none shared with you)'));
  const [head, ...rest] = String(ref ?? fail(tr('Which folder? (org files for the list)'))).split('/');
  const same = !head && list.length === 1 ? list : list.filter(f => f.name.toLowerCase() === head.toLowerCase());
  if (same.length > 1) fail(tr('More than one folder is called {name}: use its number ({ids})', { name: head, ids: same.map(f => f.id).join(', ') }));
  const f = same[0] || list.find(x => String(x.id) === head) || fail(tr('Folder {name} not found (org files for the list)', { name: head || ref }));
  return { f, p: rest.filter(Boolean).join('/') };
}
const q = o => new URLSearchParams(o).toString();

function show(entries, cut, name = e => e.name) {
  table(entries.map(e => [c.dim(e.dir ? '' : fmtSize(e.size)), c.dim(fmtTime(new Date(e.mtime).toISOString())), e.dir ? c.blue(`${name(e)}/`) : name(e)]));
  if (!entries.length) console.log(c.dim(tr('Nothing here')));
  if (cut) console.log(c.dim(tr('(there is more: narrow the search)')));
}

export default {
  ls: {
    usage: tr('files [ls] [FOLDER[/PATH]]'),
    summary: tr('the connected folders (file servers), or what is in one'),
    async run(ctx, [ref]) {
      if (ref === undefined) {
        const list = await seen(ctx);
        if (ctx.json) return ctx.out(list);
        if (!list.length) return console.log(c.dim(tr('No connected folder here (or none shared with you)')));
        return table(list.map(f => [c.dim(f.id), f.name, f.online ? c.green(tr('connected')) : c.dim(tr('not connected')), c.dim(f.can_write ? '' : tr('read only')), c.dim(f.host)]));
      }
      const { f, p } = await at(ctx, ref);
      const r = await ctx.api().get(`/folders/${f.id}/ls?${q({ path: p })}`);
      if (ctx.json) return ctx.out(r);
      show(r.entries, r.cut);
    },
  },

  find: {
    usage: tr('files find FOLDER[/PATH] WORDS…'),
    summary: tr('files and folders whose name has all the words, from there down'),
    async run(ctx, [ref, ...words]) {
      const { f, p } = await at(ctx, ref);
      if (!words.length) fail(tr('What are you looking for?'));
      const r = await ctx.api().get(`/folders/${f.id}/find?${q({ path: p, q: words.join(' ') })}`);
      if (ctx.json) return ctx.out(r);
      show(r.entries, r.cut, e => `${f.name}/${e.path}`);
    },
  },

  get: {
    usage: tr('files get FOLDER/FILE [-o FILE|FOLDER] [--force]'),
    summary: tr('downloads a file'),
    options: { out: { type: 'string', short: 'o' }, force: { type: 'boolean', short: 'f' } },
    async run(ctx, [ref], o) {
      const { f, p } = await at(ctx, ref);
      let out = path.resolve(o.out || '.');
      const toDir = !o.out || (fs.existsSync(out) && fs.statSync(out).isDirectory());
      if (toDir) out = path.join(out, safeName(null, path.posix.basename(p) || 'file'));
      localPath(out);
      if (fs.existsSync(out) && !o.force) fail(tr('{file} already exists (--force to overwrite it)', { file: out }));
      const res = await ctx.api().request('GET', `/folders/${f.id}/file?${q({ path: p })}`, { raw: true });
      await pipeline(Readable.fromWeb(res.body), fs.createWriteStream(out));
      console.log(`${c.green('↓')} ${out}`);
    },
  },

  put: {
    usage: tr('files put FILE… FOLDER[/PATH]'),
    summary: tr('copies files of this computer there (a name already taken gets a number: nothing is overwritten)'),
    async run(ctx, args) {
      if (args.length < 2) fail(tr('Usage: org files put FILE… FOLDER[/PATH]'));
      const { f, p } = await at(ctx, args.pop());
      for (const file of args) if (!fs.existsSync(localPath(file)) || !fs.statSync(file).isFile()) fail(tr('{file}: no such file', { file }));
      for (const file of args) {
        const blob = await fs.openAsBlob(file, { type: mimeOf(file) });
        const r = await ctx.api().request('POST', `/folders/${f.id}/file?${q({ path: p, name: path.basename(file) })}`, { body: blob, type: blob.type });
        console.log(`${c.green('↑')} ${f.name}/${r.path}`);
      }
    },
  },

  mkdir: {
    usage: tr('files mkdir FOLDER/PATH'),
    summary: tr('a new folder there'),
    async run(ctx, [ref]) {
      const { f, p } = await at(ctx, ref);
      if (!p) fail(tr('Which name?'));
      const dir = path.posix.dirname(p);
      const r = await ctx.api().post(`/folders/${f.id}/dir`, { path: dir === '.' ? '' : dir, name: path.posix.basename(p) });
      console.log(`${c.green('+')} ${f.name}/${r.path}`);
    },
  },

  'to-item': {
    usage: tr('files to-item FOLDER/FILE CODE [--link] [-k KIND] [-V VERSION]'),
    summary: tr('puts a file of a connected folder on an item: a copy, or with --link a link to the file where it is'),
    options: { link: { type: 'boolean' }, kind: { type: 'string', short: 'k' }, version: { type: 'string', short: 'V' } },
    async run(ctx, [ref, code], o) {
      const { f, p } = await at(ctx, ref);
      const it = itemRef(await ctx.data(), code ?? fail(tr('On which item?')));
      const r = await ctx.api().post(`/folders/${f.id}/to-item`, { path: p, item_id: it.id, link: !!o.link, version: o.version, kind: (await checkKind(ctx, o.kind)) ?? guessKind(p) });
      if (ctx.json) return ctx.out(r);
      if (r.pending) return console.log(tr('The copy is large and goes on by itself: it appears on {code} when it is done', { code: it.code }));
      console.log(`${c.green('+')} ${c.dim(r.id)} ${path.posix.basename(p)} → ${c.cyan(it.code)}${o.link ? ` ${c.dim(tr('(link)'))}` : ''}`);
    },
  },

  'from-item': {
    usage: tr('files from-item ID… FOLDER[/PATH]'),
    summary: tr('copies documents of the inventory there (their numbers: org doc CODE)'),
    async run(ctx, refs) {
      if (refs.length < 2) fail(tr('Usage: org files from-item ID… FOLDER[/PATH]'));
      const { f, p } = await at(ctx, refs.pop());
      for (const ref of refs) {
        const d = await docRef(ctx, ref);
        const r = await ctx.api().post(`/folders/${f.id}/from-doc`, { doc_id: d.id, path: p });
        console.log(r.pending ? tr('The copy is large and goes on by itself') : `${c.green('↑')} ${f.name}/${r.path}`);
      }
    },
  },

  connect: {
    usage: tr('files connect PATH [--name NAME] [--read-only]'),
    summary: tr('makes a folder of this computer (e.g. a mounted file server) reachable from Organizer; only you see it until you share it'),
    options: { name: { type: 'string' }, 'read-only': { type: 'boolean' } },
    async run(ctx, [dir], o) {
      notForBots();
      if (!dir) fail(tr('Which folder of this computer?'));
      let real;
      try {
        real = fs.realpathSync(dir.replace(/^~(?=\/|$)/, os.homedir()));
        if (!fs.statSync(real).isDirectory()) throw new Error();
      } catch {
        fail(tr('{dir}: no such folder (is the file server mounted?)', { dir }));
      }
      if (tooMuch(real)) fail(tr('Not the whole computer nor your home: choose a folder inside'));
      const api = ctx.api();
      const ws = (await api.get('/me')).workspace ?? fail(tr('no workspace'));
      const write = !o['read-only'];
      // Another folder of this computer with the same name would be replaced, and the links to its files with it.
      const name = o.name || path.basename(real);
      const same = local().find(f => f.server === api.base && f.workspace === ws.id && f.name.toLowerCase() === name.toLowerCase() && f.path !== real);
      if (same) fail(tr('{name} is already connected, from {path}: give this one another name with --name', { name: same.name, path: same.path }));
      const r = await connectFolder(api, ws.id, real, { name, write });
      console.log(`${c.green('✓')} ${tr('{name} in "{ws}"', { name: c.bold(r.name), ws: ws.name })} ${c.dim(`${real}${write ? '' : ` · ${tr('read only')}`}`)}`);
      console.log(c.dim(`  ${tr('It stays connected while the bots\' agent service is on (make agent-on), or with org files run. Share it from the app: Documents → Connected folders.')}`));
    },
  },

  disconnect: {
    usage: tr('files disconnect NAME'),
    summary: tr('takes a folder of this computer out of Organizer (its files stay where they are)'),
    async run(ctx, [name]) {
      notForBots();
      const f = local().find(x => x.name.toLowerCase() === String(name).toLowerCase() || String(x.id) === name) || fail(tr('No folder of this computer called {name}', { name }));
      const s = settings();
      await createClient({ server: f.server, token: s.token, workspace: f.workspace }).del(`/folders/${f.id}`).catch(e => { if (e.status !== 404) throw e; });
      saveLocal(local().filter(x => x !== f && !(x.id === f.id && x.server === f.server && x.workspace === f.workspace)));
      console.log(`${c.green('✓')} ${tr('{name} disconnected', { name: f.name })}`);
    },
  },

  run: {
    usage: 'files run',
    summary: tr('keeps the folders of this computer connected (the bots\' agent service does it by itself; Ctrl-C to quit)'),
    options: { wait: { type: 'boolean' } }, // used by org agent run: also without folders yet, until the agent stops
    async run(ctx, _pos, o) {
      notForBots();
      const log = text => console.log(`${new Date().toISOString().replace('T', ' ').slice(0, 19)} [${tr('folders')}] ${text}`);
      if (!o.wait && !local().length && !settings().token) fail(tr('Sign in first: org login URL'));
      const parent = process.ppid;
      let stop = null;
      let pc = null;
      let account = '';
      let now = '';
      for (;;) {
        // Folders or sign-in changed (connect, disconnect, login): the connections start again.
        const s = settings();
        // This computer, for the app's button: apart, so that connecting a folder does not interrupt it.
        const who = JSON.stringify([s.server, s.token]);
        if (who !== account) {
          account = who;
          pc?.abort();
          pc = new AbortController();
          if (s.server && s.token) waitForPicks(s, { signal: pc.signal, log });
        }
        const key = JSON.stringify([local(), s.server, s.token]);
        if (key !== now) {
          now = key;
          stop?.abort();
          stop = new AbortController();
          const groups = new Map();
          for (const f of local()) {
            if (!s.token || f.server !== String(s.server).replace(/\/+$/, '')) { log(tr('{name}: sign in again on {server} (org login)', { name: f.name, server: f.server })); continue; }
            groups.set(f.workspace, [...(groups.get(f.workspace) || []), f]);
          }
          const server = String(s.server).replace(/\/+$/, '');
          for (const [workspace, list] of groups) {
            const names = list.map(f => f.name).join(', ');
            serve(createClient({ server: s.server, token: s.token, workspace }), list, {
              signal: stop.signal, log,
              onGone: id => saveLocal(local().filter(f => !(f.id === id && f.workspace === workspace && f.server === server))),
              onState: on => log(on ? tr('{name} connected', { name: names }) : tr('{name}: connection lost, trying again', { name: names })),
            });
          }
        }
        await new Promise(r => setTimeout(r, 4000));
        if (o.wait && process.ppid !== parent) return process.exit(0); // the agent that started it is gone
      }
    },
  },
};
