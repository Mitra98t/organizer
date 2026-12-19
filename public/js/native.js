// The native app (native/, Tauri): the same UI, loaded from this server inside the app's window, plus what a browser
// cannot do. Here the UI finds out whether it runs there and uses those features only then: in a browser `native`
// stays null and nothing changes.
//
// The app grants its commands (native/src-tauri/src/lib.rs) to this server's origin only, in its main window: in
// another window of the app, or from another site, `info` is refused and the UI behaves as in a browser.
//   - whole folders: chosen with the system dialog (desktop) or dropped, uploaded with the usual requests, subfolders
//     included where the target has them (connected folders); hidden and system files skipped as when sharing folders
//   - notifications: the system ones for what notifiche.js shows as a toast, while the window is not in view
//   - links to other sites open in the system browser
//   - this computer's connected folders (desktop): the app serves them (Settings → App)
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

// Hidden and system files and folders: the rule of the app's foldershare.rs, so an uploaded folder has what the same
// folder connected from this computer shows.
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

// The app's platform (Rust's std::env::consts::OS) as people write it.
const OS_NAMES = { macos: 'macOS', windows: 'Windows', linux: 'Linux', android: 'Android', ios: 'iOS' };
const osName = () => OS_NAMES[native.platform] || native.platform;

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
  // replaceChildren, unlike h(), would write a false as the text "false".
  updEl.replaceChildren(...[
    h('p', tr('App version {v}, {platform}. The interface comes from the server: it updates with it.', { v: s.version, platform: osName() })),
    s.required && h('p.warn', tr('This server needs the Organizer app {min} or newer.', { min: s.minApp })),
    h('div.toolbar',
      h('label', tr('Updates'), ' ', channel),
      h('button.btn', { disabled: s.checking, onclick: () => act(async () => { const st = await ucall('update_check'); if (st.available || st.required) showUpdate(); }) }, icon('restore'), tr('Check now')),
      s.available && s.canInstall && h('button.btn.primary', { onclick: showUpdate }, icon('download'), tr('Update'))),
    h('p.muted', [state, checked].filter(Boolean).join(' · ')),
  ].filter(Boolean));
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
    native.updates ? updEl : h('p.muted', tr('App version {v}, {platform}. The interface comes from the server: it updates with it.', { v: native.version, platform: osName() })),
  ]), native.shares && sharesCard(card), native.agents && agentsCard(card)];
}

// ---------- this computer's connected folders (desktop) ----------
// "This computer shares folders": the app is the computer's side of the connected folders (native/src-tauri/src/
// computer.rs). Turned on, this computer appears in "Connect a folder", the window to choose the folder opens here,
// and its folders answer while the app runs. The app acts with a token of the person's, made here with the session
// and kept by the app in the system's keychain; turned off, the app forgets it and it is revoked. The folders' paths
// never reach this page: only their names. A computer that still runs the CLI of 0.35 (`org files run`, before the
// app) shows its folders here (s.cli), with "Move them to the app".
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
      h('p.muted', tr('The app makes a token of yours for it ("Organizer app on {host}", in Tokens and API) and keeps it in the system\'s keychain.', { host })),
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

// ---------- the agents on this computer (desktop) ----------
// "Agents on this computer": the app's runner (native/src-tauri/src/runner.rs) starts the person's agents here when
// a run is due (a scheduled task, Run now, a task marked to start by itself), while the app runs; with the computer
// off nothing starts, and a scheduled time missed is recorded as skipped by the server. Per agent: on or off here,
// its CLI (claude, codex, qwen, gemini or a custom command), its folders (chosen in the system's dialog), model,
// effort, the tools it may use besides Organizer's, its last runs. The app acts with tokens made here with the
// session (the person's, to look for work; the agent's own named one, for its CLI) and kept in the system's keychain;
// whatever changes what runs on the computer is confirmed in a dialog of the app itself.
let runner = null; // the app's last answer (runner::Status)
let agentsEl = null;
let agentsPolling = null;
const drafts = new Map(); // agent id → the fields being edited, not saved yet
const openAgents = new Set();
let importable = null; // the 0.34 settings of my agents (GET /agents/runner/import), once asked
const RVENDORS = { claude: 'Claude Code', codex: 'Codex', qwen: 'Qwen Code', gemini: 'Gemini CLI', custom: tr('Custom command') };
const EFFORTS = { claude: ['low', 'medium', 'high', 'xhigh', 'max'], codex: ['minimal', 'low', 'medium', 'high'] };
const TOOLS_HELP = {
  claude: () => tr('Claude Code rules, one per line: Read, Edit, Bash(git *), WebFetch… Without any, the agent has only the Organizer tools.'),
  codex: () => tr('workspace-write or danger-full-access (the sandbox; read-only without them), network.'),
  gemini: () => tr('Gemini CLI tools allowed without asking, one per line.'),
  qwen: () => tr('Qwen Code tools allowed without asking, one per line.'),
  custom: () => tr('Not used by a custom command.'),
};
// One agent per block, separated like the card's other lists.
const ROW = 'border-top:1px solid var(--line);padding:8px 0';
const myAgentsHere = () => (S.data?.agents || []).filter(a => a.owner_id === S.data.me.id);
const conf = id => runner?.agents?.find(a => a.id === id) || null;
const hostName = () => native.host || 'this computer';
const home = p => (p ? p.replace(/^\/(Users|home)\/[^/]+/, '~') : tr('the home folder'));

async function runnerOn() {
  if (runner?.enabled) return;
  const t = await api('POST', '/tokens', { name: `Organizer app on ${hostName()} (agents)`.slice(0, 60) });
  try {
    runner = await call('runner_on', { token: t.token, tokenId: t.id, user: S.me?.username || '' });
  } catch (e) {
    await api('DELETE', `/tokens/${t.id}`).catch(() => {});
    throw e;
  }
}

// On here: the runner on (the person's token), the agent's own named token, then the app asks the person to allow
// the command in its dialog.
async function agentOn(a) {
  await runnerOn();
  const c = conf(a.id);
  const tok = c?.has_token ? null : await api('POST', `/agents/${a.id}/tokens`, { name: `Organizer app on ${hostName()}`.slice(0, 60) });
  try {
    const r = await call('runner_agent', {
      change: {
        id: a.id, workspace: S.data.workspace.id, username: a.username, name: a.name || '', enabled: true,
        vendor: c ? undefined : (a.vendor in RVENDORS && a.vendor !== 'custom' ? a.vendor : 'claude'),
        token: tok?.token, tokenId: tok?.id,
      },
    });
    runner = r.status;
  } catch (e) {
    if (tok) await api('DELETE', `/agents/${a.id}/tokens/${tok.id}`).catch(() => {});
    throw e;
  }
}

async function agentOff(a) {
  const r = await call('runner_agent', { change: { id: a.id, workspace: S.data.workspace.id, username: a.username, enabled: false } });
  if (r.revoke) await api('DELETE', `/agents/${a.id}/tokens/${r.revoke}`).catch(() => {});
  runner = r.status;
}

async function runnerOff() {
  if (!(await askConfirm(tr('Stop running agents on {host}? Runs in progress are cancelled; the settings stay here for when you turn them on again.', { host: hostName() }), { ok: tr('Turn off') }))) return;
  const ids = await call('runner_off');
  if (ids.person) await api('DELETE', `/tokens/${ids.person}`).catch(() => {});
  for (const x of ids.agents || []) await api('DELETE', `/agents/${x.agent}/tokens/${x.token}`).catch(() => {});
  runner = await call('runner');
}

// The settings being edited (the draft over what the app has), and saving them: the app may ask in its dialog.
const field = (c, k) => (drafts.get(c.id)?.[k] ?? c[k]);
const setDraft = (id, k, v) => drafts.set(id, { ...drafts.get(id), [k]: v });
async function saveAgent(a, c) {
  const d = drafts.get(a.id) || {};
  const change = { id: a.id, workspace: S.data.workspace.id, username: a.username, name: a.name || '' };
  for (const k of ['vendor', 'command', 'model', 'effort', 'instructions']) if (k in d) change[k] = d[k];
  if ('tools' in d) change.tools = d.tools.split('\n').map(s => s.trim()).filter(Boolean);
  if ('timeout' in d) change.timeout = Math.max(1, Math.min(30, Number(d.timeout) || c.timeout));
  const r = await call('runner_agent', { change });
  drafts.delete(a.id);
  runner = r.status;
}

async function runNow(a, taskId) {
  await api('POST', `/agent-tasks/${taskId}/run`);
  await call('runner_poke');
  toast(tr('{name} starts on {host} in a moment', { name: a.name || a.username, host: hostName() }));
}

async function importOld() {
  importable ??= (await api('GET', '/agents/runner/import')).agents || [];
  if (!importable.length) return toast(tr('No settings of Organizer 0.34 for your agents of this workspace.'));
  const ids = await call('runner_import', { agents: importable });
  runner = await call('runner');
  toast(trn(ids.length, 'Settings of 1 agent imported: turn it on to run it here.', 'Settings of {n} agents imported: turn them on to run them here.'));
}

const STATUS = { ok: () => tr('done'), error: () => tr('error'), running: () => tr('running'), skipped: () => tr('skipped') };
const runLine = (r, a) => h('li',
  h('span', `${fmtTime(new Date(r.started).toISOString())} · `),
  h('a', { href: `#/agenti/task/${r.task_id}` }, r.title || `#${r.task_id}`),
  h(r.status === 'error' ? 'b.err' : 'span', ` · ${STATUS[r.status]?.() ?? r.status}`),
  r.summary && h('span.muted', ` · ${r.summary.split('\n')[0].slice(0, 200)}`),
  r.steps?.length > 0 && h('details',
    h('summary.muted', trn(r.steps.length, '1 step', '{n} steps')),
    h('ul.muted', r.steps.slice(-20).map(s => h('li', `${s.kind === 'error' ? '⚠ ' : s.kind === 'run' ? '› ' : ''}${s.text}`)))),
  a && r.status === 'running' && h('button.btn.sm', { onclick: () => act(() => call('runner_cancel', { id: a.id })) }, icon('x'), tr('Stop')));

function agentRow(a) {
  const c = conf(a.id);
  const on = !!c?.enabled;
  const vendor = c ? field(c, 'vendor') : null;
  const name = a.name || a.username;
  const state = !on ? tr('off on this computer')
    : c.running ? tr('working on "{title}"', { title: c.running.title })
      : c.problem ? c.problem
        : !c.installed ? tr('{program} is not installed on this computer', { program: c.program || vendor })
          : tr('on: it starts here when a task of its is due');
  const head = h('div.invite',
    icon('bot'),
    h('b', name),
    h('span.muted', `+${a.username}`),
    c && h('span.chip', RVENDORS[c.vendor] || c.vendor),
    h('span.muted', state),
    h('span.grow'),
    on
      ? h('button.btn.ghost', { onclick: () => act(async () => { await agentOff(a); drawAgents(); }) }, tr('Turn off here'))
      : h('button.btn.primary', { onclick: () => act(async () => { await agentOn(a); openAgents.add(a.id); drawAgents(); }) }, icon('play'), tr('Run on this computer')));
  if (!c) return h('div.agent-here', { style: ROW }, head);
  const tasks = (S.data.agentTasks || []).filter(t => t.agent_id === a.id && !['done', 'cancelled'].includes(t.status));
  const input = (k, attrs = {}) => h('input', { value: field(c, k) ?? '', oninput: ev => setDraft(a.id, k, ev.target.value), ...attrs });
  const efforts = EFFORTS[vendor];
  const runs = (runner.runs || []).filter(r => r.agent === a.id).slice(0, 8);
  const folders = [c.folder, ...c.extra_folders];
  const body = h('div',
    h('label.f', h('span', tr('Program')),
      h('select', { value: vendor, onchange: ev => { setDraft(a.id, 'vendor', ev.target.value); drawAgents(true); } },
        Object.entries(RVENDORS).map(([v, l]) => h('option', { value: v }, l)))),
    vendor === 'custom' && h('label.f', h('span', tr('Command')),
      input('command', { placeholder: 'my-agent --mcp-config {mcp_config} {prompt}', spellcheck: false }),
      h('span.muted', tr('No shell: {prompt}, {mcp_config} (MCP configuration with the token), {token_file} (the token alone), {mcp_url}, {model}, {effort} and {folder} are replaced inside the arguments.'))),
    c.vendor === vendor && h('p.muted', h('code', c.preview)),
    c.vendor === vendor && (c.installed
      ? h('p.muted', tr('Found: {path}', { path: home(c.installed) }))
      : h('p.warn', tr('{program} is not in the PATH of this computer\'s terminal: install it, or write the full path in a custom command.', { program: c.program || vendor }))),
    h('div.f', h('span', tr('Folders')),
      h('ul', folders.map((f, i) => (i === 0 || f) && h('li',
        i === 0 ? tr('Works in {folder}', { folder: home(f) }) : home(f),
        (i > 0 || f) && h('button.icon-btn', { title: tr('Leave out'), onclick: () => act(async () => { runner = await call('runner_folder_remove', { id: a.id, index: i }); drawAgents(); }) }, icon('x'))))),
      h('div.toolbar',
        h('button.btn.sm', { onclick: () => act(async () => { runner = await call('runner_folder', { id: a.id, extra: false }); drawAgents(); }) }, icon('folder'), tr('Working folder…')),
        h('button.btn.sm', { onclick: () => act(async () => { runner = await call('runner_folder', { id: a.id, extra: true }); drawAgents(); }) }, icon('plus'), tr('Another folder…')))),
    vendor !== 'custom' && h('label.f', h('span', tr('Model')), input('model', { placeholder: tr('the CLI\'s default'), spellcheck: false })),
    efforts && h('label.f', h('span', tr('Effort')),
      h('select', { value: field(c, 'effort') || '', onchange: ev => setDraft(a.id, 'effort', ev.target.value) },
        h('option', { value: '' }, tr('the CLI\'s default')), efforts.map(e => h('option', { value: e }, e)))),
    vendor !== 'custom' && h('label.f', h('span', tr('More tools it may use')),
      h('textarea', { rows: 3, spellcheck: false, value: drafts.get(a.id)?.tools ?? c.tools.join('\n'), oninput: ev => setDraft(a.id, 'tools', ev.target.value) }),
      h('span.muted', TOOLS_HELP[vendor]?.() || '')),
    h('label.f', h('span', tr('Instructions for every run')),
      h('textarea', { rows: 3, value: field(c, 'instructions') || '', oninput: ev => setDraft(a.id, 'instructions', ev.target.value) })),
    h('label.f', h('span', tr('Longest run (minutes)')), input('timeout', { type: 'number', min: 1, max: 30 })),
    h('div.toolbar',
      h('button.btn.primary', { onclick: () => act(async () => { await saveAgent(a, c); drawAgents(); }, tr('Saved')) }, icon('check'), tr('Save')),
      drafts.has(a.id) && h('button.btn.ghost', { onclick: () => { drafts.delete(a.id); drawAgents(true); } }, tr('Cancel'))),
    on && (tasks.length
      ? h('div.toolbar',
        h('select', { id: `run-now-${a.id}`, 'aria-label': tr('Task') }, tasks.map(t => h('option', { value: t.id }, t.title))),
        h('button.btn', { disabled: !c.installed || !!c.running, onclick: () => act(() => runNow(a, document.getElementById(`run-now-${a.id}`).value)) }, icon('play'), tr('Run now')))
      : h('p.muted', tr('No open task for {name}: give it one in Agents.', { name }), ' ', h('a', { href: '#/agenti' }, tr('Agents')))),
    c.running && h('ul', runLine(c.running, a)),
    runs.length > 0 && [h('p', h('b', tr('Last runs here'))), h('ul.muted', runs.map(r => runLine(r)))],
  );
  return h('div.agent-here', { style: ROW }, head, h('details', {
    open: openAgents.has(a.id),
    ontoggle: ev => { if (ev.target.open) openAgents.add(a.id); else openAgents.delete(a.id); },
  }, h('summary.muted', tr('Settings and runs')), body));
}

// The card, made once and drawn again in place (asked every few seconds while it is on screen). force: drawn also
// while the person is typing in it (a choice of theirs changed the form).
const fillAgents = (...kids) => agentsEl?.replaceChildren(agentsEl.querySelector('h3'), ...kids.flat(Infinity).filter(k => k != null && typeof k !== 'boolean'));

function drawAgents(force = false) {
  if (!agentsEl) return;
  const typing = agentsEl.contains(document.activeElement) && /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName);
  if (typing && !force) return;
  const s = runner;
  if (!s) return fillAgents(h('p.muted', tr('Loading…')));
  if (s.err) return fillAgents(h('p.err', s.err));
  const mine = myAgentsHere();
  const others = s.agents.filter(c => c.enabled && c.workspace !== S.data.workspace.id).length;
  const err = s.error && (s.error.status === 401
    ? tr('The app\'s token no longer works (revoked?): turn the agents off on this computer and on again.')
    : s.error.status === 0 ? tr('The server cannot be reached now ({why}): trying again.', { why: s.error.message }) : s.error.message);
  fillAgents(
    h('p', tr('Your agents can start on {host} by themselves when a task of theirs is due: at its scheduled time, with Run now, or when it is marked to start by itself. Only while this app runs: with the computer off nothing starts, and a scheduled time that went by is recorded as skipped, not made up.', { host: hostName() })),
    err && h('p.warn', err),
    mine.length ? mine.map(agentRow) : h('p.muted', tr('You have no agents in this workspace.'), ' ', h('a', { href: '#/agenti' }, tr('Make one in Agents'))),
    others > 0 && h('p.muted', trn(others, '1 agent of another workspace also runs here.', '{n} agents of other workspaces also run here.')),
    s.enabled && s.looked && h('p.muted', tr('Last look for work: {when}.', { when: fmtTime(new Date(s.looked).toISOString()) })),
    h('p.muted', mac()
      ? tr('Each agent uses a token of its own made for this computer ("Organizer app on {host}"), kept in the system\'s keychain. The agents run while the app runs, also with its window closed (until you quit it with ⌘Q).', { host: hostName() })
      : tr('Each agent uses a token of its own made for this computer ("Organizer app on {host}"), kept in the system\'s keychain. The agents run while the app is open.', { host: hostName() })),
    s.log.length > 0 && h('details', h('summary.muted', tr('Activity')),
      h('ul.muted', s.log.slice(-15).reverse().map(l => h('li', `${fmtTime(new Date(l.at).toISOString())} ${l.text}`)))),
    h('div.toolbar',
      mine.length > 0 && h('button.btn', { onclick: () => act(async () => { await importOld(); drawAgents(); }) }, icon('restore'), tr('Import the old settings')),
      s.enabled && h('button.btn.ghost', { onclick: () => act(async () => { await runnerOff(); drawAgents(); }) }, tr('Turn off on this computer'))),
  );
}

async function refreshAgents() {
  const before = JSON.stringify(runner);
  try { runner = await call('runner'); } catch (e) { runner = { err: e.message }; }
  if (agentsEl?.isConnected && JSON.stringify(runner) !== before) drawAgents();
}

function agentsCard(card) {
  if (!Array.isArray(S.data?.agents)) return null; // a server without agents (Node)
  agentsEl ??= card('set-agents-here', tr('Agents on this computer'), []);
  drawAgents();
  refreshAgents();
  agentsPolling ??= setInterval(() => {
    if (agentsEl.isConnected) refreshAgents();
    else { clearInterval(agentsPolling); agentsPolling = null; }
  }, 3000);
  return agentsEl;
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
