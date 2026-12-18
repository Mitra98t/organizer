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
//   - this computer's connected folders (desktop): the app serves them as `org files run` does (Settings → App)
//   - app updates: a dialog when a release is out or this server needs a newer app; channel and Check now in
//     Settings → App (the app checks GitHub Releases, native/src-tauri/src/update.rs)
import { h, icon, api, render, toast, sendAll, S, act, askConfirm, fmtTime, fmtSize } from './core.js';
import { tr, trn } from './i18n.js';

const T = window.__TAURI_INTERNALS__;
const invoke = (cmd, args) => T.invoke(cmd, args);

// The app looks for this mark a few seconds after the page loaded (native/src-tauri/src/notice.js): a server whose
// UI has no native.js (an older one) gets the app's own notice that its native features do not work there yet.
window.__organizerNative = true;

// { version, platform, folders, shares, updates, host } once the app has answered; null in a browser. The page's own
// requests cannot carry the app's version (X-Organizer-App, sent by the app's requests): it is here, native.version.
export let native = null;
export const nativeReady = T?.invoke && /^https?:$/.test(location.protocol)
  ? invoke('info').then(i => {
    native = i;
    try { render(); } catch { /* before the app has drawn */ }
    if (i.updates) startUpdates();
    return i;
  }, () => null)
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

// ---------- app updates ----------
// The app reads the manifest of its channel (stable / preview) at the start and every 6 hours; when the dialog is
// due it calls window.__organizerUpdate, and the page asks for the status. The dialog: version, what's new (the
// release's section of CHANGELOG.md), Update / Later (asked again at the next start, or in 24 hours). Update: the
// desktop app downloads, checks the signature, installs and restarts; on Android the system installer opens. When
// this server needs a newer app (minApp of /api/info) the dialog says *update required* and has no Later.
let upd = null; // the app's last status (update.rs Status)
let updDialog = null;
const ucall = (cmd, args) => call(cmd, args).then(s => { upd = s; drawUpdates(); return s; });

function startUpdates() {
  window.__organizerUpdate = () => ucall('update_status').then(s => { if (s.prompt) showUpdate(); }, () => {});
  window.__organizerUpdate();
}

// The release notes are CHANGELOG.md's bullets: shown as a list, without the Markdown marks.
const notesOf = text => {
  const plain = s => s.replace(/\*\*(.+?)\*\*/g, '$1').replace(/`([^`]+)`/g, '$1');
  const items = text.split('\n').filter(l => /^\s*[-*] /.test(l)).map(l => h('li', plain(l.replace(/^\s*[-*] /, ''))));
  return items.length ? h('ul', items) : text.trim() && h('p', plain(text.trim()));
};

const progressText = p => (p?.total ? `${fmtSize(p.done)} / ${fmtSize(p.total)}` : fmtSize(p?.done || 0));

function showUpdate() {
  if (updDialog?.isConnected || !upd) return;
  const s = upd;
  const a = s.available;
  const bar = h('progress', { max: 1, value: 0, style: 'width:100%' });
  const line = h('p.muted');
  const err = h('p.err', { hidden: true });
  const working = h('div', { hidden: true }, bar, line);
  const close = () => { updDialog?.close(); updDialog?.remove(); updDialog = null; };
  const buttons = [];
  const update = async () => {
    for (const b of buttons) b.disabled = true;
    err.hidden = true;
    working.hidden = false;
    line.textContent = tr('Downloading…');
    // The progress comes from the app while the download runs; on the desktop the app restarts at the end.
    const poll = setInterval(async () => {
      const st = await call('update_status').catch(() => null);
      if (!st) return;
      if (st.progress?.total) { bar.max = st.progress.total; bar.value = st.progress.done; }
      line.textContent = st.phase === 'install' ? tr('Installing…') : `${tr('Downloading…')} ${progressText(st.progress)}`;
    }, 300);
    try {
      const st = await ucall('update_install');
      if (st.phase === 'installer') line.textContent = tr('Confirm in the system installer: the app opens again updated.');
      else if (st.phase === 'permission') line.textContent = tr('Allow Organizer to install apps (the system settings have just opened), then press Update again.');
      else line.textContent = tr('Restarting…');
    } catch (e) {
      working.hidden = true;
      err.hidden = false;
      err.textContent = e.message;
    } finally {
      clearInterval(poll);
      for (const b of buttons) b.disabled = false;
    }
  };
  if (!s.required) buttons.push(h('button.btn.ghost', { type: 'button', onclick: () => { call('update_later').catch(() => {}); close(); } }, tr('Later')));
  if (s.required && !a) {
    buttons.push(h('button.btn.ghost', { type: 'button', onclick: () => invoke('change_server') }, tr('Change server')));
    buttons.push(h('button.btn', { type: 'button', onclick: () => act(async () => { close(); const st = await ucall('update_check'); if (st.prompt) showUpdate(); }) }, tr('Check again')));
  }
  if (a && s.canInstall) buttons.push(h('button.btn.primary', { type: 'button', onclick: update }, icon('download'), tr('Update')));
  const title = s.required ? tr('Update required') : tr('Organizer app {v} is available', { v: a.version });
  updDialog = h('dialog.mdl', { 'aria-label': title },
    h('div.mdl-f',
      h('h3.mdl-t', title),
      h('p.mdl-m', s.required
        ? tr('This server needs the Organizer app {min} or newer; this is {v}. Until then it works in the browser.', { min: s.minApp, v: s.version })
        : tr('You have version {v}. The interface comes from the server and is already up to date: this updates the app itself.', { v: s.version })),
      a && h('p', h('b', tr('What\'s new in {v}', { v: a.version }))),
      a && h('div', { style: 'max-height:40vh;overflow:auto' }, notesOf(a.notes) || h('p.muted', tr('No notes.'))),
      s.required && !a && h('p.muted', s.error
        ? tr('No newer version found ({why}).', { why: s.error })
        : tr('No newer version on the {channel} channel yet: try the other channel in Settings → App, or see {url}.', { channel: s.channel, url: s.releases })),
      working, err,
      h('div.mdl-b', buttons)));
  // Esc is Later; with an update required the dialog stays.
  updDialog.addEventListener('cancel', ev => { ev.preventDefault(); if (!s.required) { call('update_later').catch(() => {}); close(); } });
  updDialog.addEventListener('keydown', ev => ev.stopPropagation());
  document.body.append(updDialog);
  updDialog.showModal();
}

// The part of the app's card about updates: version, channel, Check now, and an update to install.
let updEl = null;
function drawUpdates() {
  if (!updEl) return;
  const s = upd;
  if (!s) return updEl.replaceChildren(h('p.muted', tr('Loading…')));
  const checked = s.checkedAt ? tr('checked {when}', { when: fmtTime(new Date(s.checkedAt).toISOString()) }) : '';
  const state = s.checking ? tr('Checking…')
    : s.available ? tr('Version {v} is available.', { v: s.available.version })
      : s.error ? tr('Could not check ({why}).', { why: s.error })
        : s.checkedAt ? tr('Up to date.') : '';
  const channel = h('select', {
    value: s.channel,
    'aria-label': tr('Channel'),
    onchange: ev => act(() => ucall('update_channel', { channel: ev.target.value })),
  }, h('option', { value: 'stable' }, tr('stable')), h('option', { value: 'preview' }, tr('preview (release candidates)')));
  updEl.replaceChildren(
    h('p', tr('App version {v}, {platform}. The interface comes from the server: it updates with it.', { v: s.version, platform: native.platform })),
    s.required && h('p.warn', tr('This server needs the Organizer app {min} or newer.', { min: s.minApp })),
    h('div.toolbar',
      h('label', tr('Updates'), ' ', channel),
      h('button.btn', { disabled: s.checking, onclick: () => act(async () => { const st = await ucall('update_check'); if (st.available || st.required) showUpdate(); }) }, icon('restore'), tr('Check now')),
      s.available && s.canInstall && h('button.btn.primary', { onclick: showUpdate }, icon('download'), tr('Update'))),
    h('p.muted', [state, checked].filter(Boolean).join(' · ')),
  );
}

// ---------- the settings cards ----------
// Settings → App: which server the app opens, and changing it (on a phone the only way: there is no menu); the
// app's version and its updates.
export function nativeCard(card) {
  if (!native) return null;
  if (native.updates) {
    updEl ??= h('div');
    drawUpdates();
  }
  return [card('set-native', tr('Organizer app'), [
    h('p', tr('This app opens {url}.', { url: location.origin + location.pathname.replace(/index\.html$/, '') })),
    h('div.toolbar',
      h('button.btn', { onclick: () => invoke('change_server') }, icon('server'), tr('Change server'))),
    native.updates ? updEl : h('p.muted', tr('App version {v}, {platform}. The interface comes from the server: it updates with it.', { v: native.version, platform: native.platform })),
  ]), native.shares && sharesCard(card)];
}

// ---------- this computer's connected folders (desktop) ----------
// "This computer shares folders": the app is the computer's side of the connected folders (native/src-tauri/src/
// computer.rs), in place of `org files run`. Turned on, this computer appears in "Connect a folder", the window to
// choose the folder opens here, and its folders answer while the app runs. The app acts with a token of the person's,
// made here with the session (like "Connect a computer" for the CLI) and kept by the app in the system's keychain;
// turned off, the app forgets it and it is revoked. The folders' paths never reach this page: only their names.
let shares = null; // the app's last answer: { enabled, host, connected, error, folders, cli, elsewhere, log }
const call = (cmd, args) => invoke(cmd, args).catch(e => { throw new Error(String(e?.message ?? e)); });
const mac = () => native?.platform === 'macos';

// The words of foldershare.rs, as the person can act on them.
const PROBLEM = {
  denied: () => (mac()
    ? tr('macOS does not let the app read it: System Settings → Privacy & Security → Files and Folders → Organizer (for a file server "Network Volumes"; or Full Disk Access), then try again.')
    : tr('This computer does not let the app read it (permissions of the folder).')),
  unmounted: () => tr('Not there now: the file server is probably not mounted.'),
  full: () => tr('There is no more space on the file server.'),
  readonly: () => tr('The file server lets nobody write there.'),
};

async function sharesOn() {
  // For all of the person's workspaces, like the CLI's: folders of several workspaces go through one app.
  const t = await api('POST', '/tokens', { name: `Organizer app on ${native.host}`.slice(0, 60) });
  try {
    shares = await call('shares_on', { token: t.token, tokenId: t.id, user: S.me?.username || '' });
  } catch (e) {
    await api('DELETE', `/tokens/${t.id}`).catch(() => {}); // not kept by the app: of no use to anyone
    throw e;
  }
}

async function sharesOff() {
  if (!(await askConfirm(tr('Stop sharing the folders of {host}? They stay connected in Organizer, offline until you turn this on again.', { host: native.host }), { ok: tr('Stop sharing') }))) return;
  const id = await call('shares_off');
  if (id) await api('DELETE', `/tokens/${id}`).catch(() => {});
  shares = await call('shares');
}

function shareRow(f) {
  const disconnect = async () => {
    if (!(await askConfirm(tr('Disconnect "{name}"? Its files stay where they are; the documents that link them no longer open.', { name: f.name }), { ok: tr('Disconnect'), danger: true }))) return;
    act(async () => { shares = await call('shares_disconnect', { id: f.id }); draw(); });
  };
  return [
    h('div.invite',
      icon('folder'),
      h('span', f.name),
      f.place && f.place !== f.name && h('span.muted', f.place),
      !f.write && h('span.chip', tr('read only')),
      h('span.muted', f.online ? tr('connected') : tr('not connected')),
      h('span.grow'),
      h('button.icon-btn', { title: tr('Show on this computer'), onclick: () => call('shares_reveal', { id: f.id }).catch(e => toast(e.message, { err: true })) }, icon('external')),
      h('button.icon-btn', { title: tr('Disconnect'), onclick: disconnect }, icon('x'))),
    f.problem && h('p.warn', PROBLEM[f.problem]?.() ?? f.problem),
  ];
}

// The card, made once and drawn again in place when the app's state changes (asked every few seconds while it is on
// screen). Its content goes straight under its title, like the other cards'.
let sharesEl = null;
let polling = null;
let logOpen = false;
// What h() does with its children (nested lists, false and null left out), which replaceChildren does not.
const fill = (...kids) => sharesEl?.replaceChildren(sharesEl.querySelector('h3'), ...kids.flat(Infinity).filter(k => k != null && typeof k !== 'boolean'));

function draw() {
  const s = shares;
  if (!s) return fill(h('p.muted', tr('Loading…')));
  if (s.err) return fill(h('p.err', s.err));
  const host = s.host;
  const stays = mac()
    ? tr('The folders answer while the app runs, also with its window closed (until you quit it with ⌘Q).')
    : tr('The folders answer while the app is open.');
  if (!s.enabled) {
    return fill(
      h('p', tr('Folders of {host} (on its disk, an external disk, a file server mounted here) reachable from Organizer while the app runs, without the terminal. Each folder is chosen here, on this computer.', { host })),
      h('div.toolbar', h('button.btn.primary', { onclick: () => act(async () => { await sharesOn(); draw(); }) }, icon('folder'), tr('Share folders of this computer'))),
      h('p.muted', tr('The app makes a token of yours for it ("Organizer app on {host}", in CLI and tokens) and keeps it in the system\'s keychain.', { host })),
      s.folders.length > 0 && h('p.muted', trn(s.folders.length, '1 folder connected here before waits to be shared again.', '{n} folders connected here before wait to be shared again.')),
      s.cli.length > 0 && h('p.muted', tr('org files run on this computer serves {names}: once this is on, they can move to the app.', { names: s.cli.join(', ') })),
    );
  }
  const err = s.error && (s.error.status === 401
    ? tr('The app\'s token no longer works (revoked?): stop sharing and turn it on again.')
    : s.error.status === 0 ? tr('The server cannot be reached now ({why}): trying again.', { why: s.error.message }) : s.error.message);
  fill(
    h('p', s.connected
      ? tr('{host} is connected: in Connected folders, "Connect a folder" opens the window to choose the folder here.', { host })
      : tr('{host}: connecting…', { host })),
    err && h('p.warn', err),
    s.folders.length
      ? s.folders.map(shareRow)
      : h('p.muted', tr('No folder of this computer yet.'), ' ', h('a', { href: '#/cartelle' }, tr('Connect a folder'))),
    s.cli.length > 0 && [
      h('p', tr('org files run on this computer also serves {names}. Both work, but each folder answers from the one that connected last: move them here and org files run stops serving them.', { names: s.cli.join(', ') })),
      h('div.toolbar', h('button.btn', { onclick: () => act(async () => { await call('shares_take_cli'); shares = await call('shares'); draw(); }) }, icon('restore'), tr('Move them to the app'))),
    ],
    s.elsewhere.length > 0 && h('p.muted', tr('This computer also shares folders with {servers}.', { servers: s.elsewhere.join(', ') })),
    h('p.muted', stays),
    s.log.length > 0 && h('details', { open: logOpen, ontoggle: ev => { logOpen = ev.target.open; } },
      h('summary.muted', tr('Activity')),
      h('ul.muted', s.log.slice(-15).reverse().map(l => h('li', `${fmtTime(new Date(l.at).toISOString())} ${l.text}`)))),
    h('div.toolbar', h('button.btn.ghost', { onclick: () => act(async () => { await sharesOff(); draw(); }) }, tr('Stop sharing'))),
  );
}

// Drawn again only when something changed: what the person is doing in the card (a button, the open activity) stays.
async function refresh() {
  const before = JSON.stringify(shares);
  try { shares = await call('shares'); } catch (e) { shares = { err: e.message }; }
  if (sharesEl?.isConnected && JSON.stringify(shares) !== before) draw();
}

function sharesCard(card) {
  sharesEl ??= card('set-shares', tr('This computer shares folders'), []);
  draw();
  refresh();
  // While the card is on screen: online or not, the folders the server says gone, the activity.
  polling ??= setInterval(() => {
    if (sharesEl.isConnected) refresh();
    else { clearInterval(polling); polling = null; }
  }, 3000);
  return sharesEl;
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
