// The native app (native/, Tauri): the same UI, loaded from this server inside the app's window, plus what a browser
// cannot do. Here the UI finds out whether it runs there and uses those features only then: in a browser `native`
// stays null and nothing changes.
//
// The app grants its commands (native/src-tauri/src/lib.rs) to this server's origin only, in its main window: in
// another window of the app, or from another site, `info` is refused and the UI behaves as in a browser.
//   - whole folders: chosen with the system dialog (desktop) or dropped, uploaded with the usual requests, subfolders
//     included where the target has them (connected folders); hidden and system files skipped like `org files`
//   - notifications: the system ones for what notifiche.js shows as a toast, while the window is not in view
//   - links to other sites open in the system browser
import { h, icon, api, render, toast, sendAll } from './core.js';
import { tr, trn } from './i18n.js';

const T = window.__TAURI_INTERNALS__;
const invoke = (cmd, args) => T.invoke(cmd, args);

// { version, platform, folders } once the app has answered; null in a browser.
export let native = null;
export const nativeReady = T?.invoke && /^https?:$/.test(location.protocol)
  ? invoke('info').then(i => { native = i; try { render(); } catch { /* before the app has drawn */ } return i; }, () => null)
  : Promise.resolve(null);

// Hidden and system files and folders: the rule of cli/lib/foldershare.js, so an uploaded folder has what the same
// folder connected with `org files connect` shows.
const HIDDEN = /^(\.|~\$|@eaDir$|#recycle$|\$RECYCLE\.BIN$|System Volume Information$|Thumbs\.db$|desktop\.ini$)/i;
const MAX_FILES = 5000;
const CHUNK = 8 * 1048576; // what one read_file gives (folders::CHUNK)

const dirOf = rel => rel.split('/').slice(0, -1).join('/');
const baseOf = rel => rel.split('/').at(-1);

// ---------- a folder: { name, dirs: ['A', 'A/sub'], files: [{ rel, name, size, file | root }], skipped } ----------
// dirs parents first; rel with "/" from the folder that contains what was chosen or dropped (its name included).

// Chosen with the system dialog (desktop app): Rust walks it, the files are read when their turn comes.
export async function pickFolder() {
  const t = await invoke('pick_folder').catch(e => { toast(String(e), { err: true }); return null; });
  if (!t) return null;
  return {
    name: t.name,
    dirs: [t.name, ...t.dirs.map(d => `${t.name}/${d}`)],
    files: t.files.map(x => ({ rel: `${t.name}/${x.rel}`, src: x.rel, root: t.root, name: baseOf(x.rel), size: x.size })),
    skipped: t.skipped,
  };
}

// Dropped: the browser's entries of the drop (they must be taken during the event). The files are the disk's,
// read only while uploading.
const readAll = dir => new Promise((resolve, reject) => {
  const reader = dir.createReader();
  const out = [];
  const next = () => reader.readEntries(batch => { if (!batch.length) return resolve(out); out.push(...batch); next(); }, reject);
  next();
});
const fileOf = entry => new Promise((resolve, reject) => entry.file(resolve, reject));

async function walkDrop(entries) {
  const tree = { name: entries.length === 1 ? entries[0].name : trn(entries.length, '1 item', '{n} items'), dirs: [], files: [], skipped: 0 };
  let level = entries.map(e => [e, '']);
  while (level.length) {
    const next = [];
    for (const [e, at] of level) {
      if (HIDDEN.test(e.name)) { tree.skipped++; continue; }
      const rel = at ? `${at}/${e.name}` : e.name;
      if (e.isDirectory) {
        tree.dirs.push(rel);
        const kids = await readAll(e).catch(() => { tree.skipped++; return []; });
        kids.sort((a, b) => a.name.localeCompare(b.name));
        for (const k of kids) next.push([k, rel]);
      } else if (e.isFile) {
        if (tree.files.length >= MAX_FILES) throw new Error(tr('More than {n} files: drop a smaller folder', { n: MAX_FILES }));
        const file = await fileOf(e).catch(() => null);
        if (file) tree.files.push({ rel, name: e.name, size: file.size, file });
        else tree.skipped++;
      }
    }
    level = next;
  }
  return tree;
}

// In the app, a drop with at least one folder in it: taken here (true), its files walked and given to onTree. A
// drop of files only is left to the page (false), as in a browser.
export function folderDrop(ev, onTree) {
  if (!native) return false;
  const entries = [...(ev.dataTransfer?.items || [])].filter(i => i.kind === 'file').map(i => i.webkitGetAsEntry?.()).filter(Boolean);
  if (!entries.some(e => e.isDirectory)) return false;
  ev.preventDefault();
  walkDrop(entries).then(onTree, e => toast(e.message, { err: true }));
  return true;
}

// The bytes come as base64. Raw would be faster through the IPC's custom protocol (ipc://localhost), but when the
// page's Content-Security-Policy does not allow connecting there (connect-src, as this server's) Tauri falls back to
// postMessage, where raw bytes travel as an array of numbers: about 3 s for 8 MB, against 0.35 s in base64.
const fromB64 = s => (Uint8Array.fromBase64 ? Uint8Array.fromBase64(s) : Uint8Array.from(atob(s), c => c.charCodeAt(0)));

// The File to send: a dropped one as it is, one of a chosen folder read from the app in pieces. standsFor: the row
// waiting in the upload bar that this file is (core.js sendFile).
async function load(x) {
  if (x.file) return x.file;
  const parts = [];
  for (let at = 0; ;) {
    const buf = fromB64(await invoke('read_file', { root: x.root, rel: x.src, offset: at, b64: true }));
    parts.push(buf);
    at += buf.byteLength;
    if (buf.byteLength < CHUNK) break;
  }
  return Object.assign(new File(parts, x.name), { standsFor: x });
}

// Sends the files with send(x, file), at most 3 at once with the usual upload bar. Empty files do not go (the server
// refuses them). The paths of those that failed.
async function sendTree(tree, send) {
  const files = tree.files.filter(x => x.size > 0);
  tree.skipped += tree.files.length - files.length;
  const items = files.map(x => x.file || x);
  const of = new Map(files.map((x, i) => [items[i], x]));
  const failed = [];
  await sendAll(items, async it => {
    const x = of.get(it);
    try {
      return await send(x, await load(x));
    } catch (e) {
      failed.push(`${x.rel}: ${e.message}`);
      return undefined;
    }
  });
  return { sent: files.length - failed.length, failed };
}

function report(tree, { sent, failed }, where) {
  const extra = tree.skipped ? ` ${trn(tree.skipped, '(1 hidden, empty or system file left out)', '({n} hidden, empty or system files left out)')}` : '';
  toast(`${trn(sent, '{name}: 1 file uploaded to {where}', '{name}: {n} files uploaded to {where}', { name: tree.name, where })}${extra}`);
  if (failed.length) toast(`${trn(failed.length, '1 file not uploaded', '{n} files not uploaded')}: ${failed.slice(0, 3).join('; ')}${failed.length > 3 ? '…' : ''}`, { err: true });
}

// Into a connected folder (files.js), at path: the subfolders are made there first (one already there is used as it
// is), then each file goes into its own. Nothing is overwritten: a name already taken gets a number (server side).
export async function uploadTreeToFolder(f, path, tree) {
  const where = new Map([['', path]]); // folder of the tree → its path in the connected folder (names may be cleaned)
  try {
    for (const d of tree.dirs) {
      const base = where.get(dirOf(d));
      if (base === undefined) continue;
      const r = await api('POST', `/folders/${f.id}/dir`, { path: base, name: baseOf(d) });
      where.set(d, r.path);
    }
  } catch (e) {
    toast(e.message, { err: true });
    return;
  }
  const res = await sendTree(tree, (x, file) => {
    const dir = where.get(dirOf(x.rel));
    if (dir === undefined) throw new Error(tr('folder not created'));
    return api('POST', `/folders/${f.id}/file?path=${encodeURIComponent(dir)}&name=${encodeURIComponent(x.name)}`, file);
  });
  report(tree, res, path ? `${f.name}/${path}` : f.name);
}

// Where there are no subfolders (an item's documents): all the files side by side, each with its own name. The
// toast says so. send(files) is the page's usual upload.
export async function flatFiles(tree) {
  const files = tree.files.filter(x => x.size > 0);
  tree.skipped += tree.files.length - files.length;
  if (tree.dirs.length > 1 || files.some(x => x.rel.split('/').length > 2)) {
    toast(tr('Documents have no folders: the files of {name} are added one next to the other', { name: tree.name }));
  }
  return Promise.all(files.map(load));
}

// ---------- notifications ----------
// The new ones that notifiche.js shows as a toast: with the window not in view (hidden, minimized, behind another
// one) a system notification too. A click on it opens the notification (#/n/ID, the app does it).
export function notifyNative(fresh) {
  if (!native || (document.visibilityState === 'visible' && document.hasFocus())) return;
  const list = fresh.length > 3 ? [{ title: trn(fresh.length, '1 new notification', '{n} new notifications'), body: fresh.map(n => n.title).slice(0, 4).join(' · ') }] : fresh;
  for (const n of list) invoke('notify', { title: n.title, body: n.body || null, id: n.id ?? null }).catch(() => {});
}

// ---------- the settings card ----------
// Settings → App: which server the app opens, and changing it (on a phone the only way: there is no menu).
export function nativeCard(card) {
  if (!native) return null;
  return card('set-native', tr('Organizer app'), [
    h('p', tr('This app opens {url}.', { url: location.origin + location.pathname.replace(/index\.html$/, '') })),
    h('div.toolbar',
      h('button.btn', { onclick: () => invoke('change_server') }, icon('server'), tr('Change server'))),
    h('p.muted', tr('App version {v}, {platform}. The interface comes from the server: it updates with it.', { v: native.version, platform: native.platform })),
  ]);
}

// ---------- links ----------
// A plain link to another site (no target): in the system browser, not in the app's window (which would leave the
// app with no way back). Links with target=_blank and window.open get there through the app (on_new_window).
document.addEventListener('click', ev => {
  if (!native || ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
  const a = ev.target.closest?.('a[href]');
  if (!a || a.hasAttribute('download') || (a.target && a.target !== '_self')) return;
  const url = new URL(a.href, location.href);
  if (!/^https?:$/.test(url.protocol) || url.origin === location.origin) return;
  ev.preventDefault();
  window.open(url.href, '_blank', 'noopener,noreferrer');
});
