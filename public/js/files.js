// Connected folders (#/cartelle): the folders of somebody's computer, e.g. a file server mounted there, connected from
// the desktop app (Settings → App → "This computer shares folders", native.js) or with org files connect
// (cli/lib/cmd-files.js, server/folders.js). They are browsed here, their files previewed,
// downloaded and put on the inventory's items (a copy or a link); files are added to them from this device or from an
// item. Nothing there is ever overwritten, renamed or deleted.
import {
  h, icon, S, ui, load, save, api, act, render, toast, fmtSize, fmtTime, can, roClass, askText, askConfirm, shareBox, docName, sendAll,
} from './core.js';
import { kindOf, previewBody } from './docview.js';
import { downloadFrom } from './mail.js';
import { pickItem, modal } from './pickers.js';
import { LANG, tr, trn } from './i18n.js';
import { native, pickFolder, folderDrop, uploadTreeToFolder } from './native.js';

const lists = new Map(); // "folder:path" → { status, entries, cut, error, at }
const files = new Map(); // "folder:path" → { status, blob, url, error } (the preview open now)
let search = null; // { key, q, status, entries, cut, error }
const open = new Set(); // "folder:path" of the folders open in the tree
const listAt = new Map(); // folder → the path last listed: in the tree a file goes back there
let picked = null; // "folder:path" of the file chosen in the columns
const VIEW_KINDS = ['list', 'tree', 'cols'];
let mode = VIEW_KINDS.includes(load('org.fileView', 'list')) ? load('org.fileView', 'list') : 'list';
let sort = { by: 'name', desc: false, ...load('org.fileSort', {}) };
const FRESH = 60e3; // a list read longer ago is read again when one comes back to it
const PREVIEW_MAX = 80 * 1048576;

const folderOf = id => (S.data.folders || []).find(f => f.id === +id);
const href = (id, path = '', file = false) => `#/cartelle/${id}${path ? `?${file ? 'f' : 'p'}=${encodeURIComponent(path)}` : ''}`;
const parentOf = p => p.split('/').slice(0, -1).join('/');
const baseOf = p => p.split('/').at(-1);
const join = (dir, name) => [dir, name].filter(Boolean).join('/');
const fileUrl = (f, path) => `api/folders/${f.id}/file?path=${encodeURIComponent(path)}`;

async function loadList(f, path, done = render) {
  const key = `${f.id}:${path}`;
  const old = lists.get(key);
  const st = { status: 'loading', entries: old?.entries, cut: old?.cut, at: Date.now() };
  lists.set(key, st);
  try {
    const r = await api('GET', `/folders/${f.id}/ls?path=${encodeURIComponent(path)}`);
    Object.assign(st, { status: 'ready', entries: r.entries, cut: r.cut });
  } catch (e) {
    Object.assign(st, { status: 'error', error: e.message, entries: null });
  }
  done();
}
function listOf(f, path, done) {
  const st = lists.get(`${f.id}:${path}`);
  if (!st || (st.status === 'ready' && Date.now() - st.at > FRESH)) loadList(f, path, done);
  return lists.get(`${f.id}:${path}`);
}

// ---------- moving files ----------
// A file of the folder → an item.
export function fileToItem(f, path) {
  const name = baseOf(path);
  const go = link => (it, kind) => act(async () => {
    if (!link) toast(tr('Copying {name}…', { name }));
    const r = await api('POST', `/folders/${f.id}/to-item`, { path, item_id: it.id, kind, link });
    toast(r.pending ? tr('The copy is large and goes on by itself: it appears on {code} when it is done', { code: it.code })
      : link ? tr('{name} linked to {code}', { name, code: it.code }) : tr('{name} copied to {code}', { name, code: it.code }));
  });
  pickItem({
    file: { name }, title: tr('"{name}" on an item', { name }),
    actions: [
      { label: it => tr('Copy to {code}', { code: it.code }), icon: 'copy', fn: go(false) },
      { label: it => tr('Link to {code}', { code: it.code }), icon: 'link', fn: go(true) },
    ],
  });
}

async function uploadTo(f, path, list) {
  await sendAll(list, async x => {
    const r = await act(() => api('POST', `/folders/${f.id}/file?path=${encodeURIComponent(path)}&name=${encodeURIComponent(x.name)}`, x));
    if (r) toast(tr('{name} is in {folder}', { name: baseOf(r.path), folder: f.name }));
  });
  loadList(f, path);
}

async function newDir(f, path, done) {
  const name = await askText(tr('Name of the new folder'), { ok: tr('Create') });
  if (!name?.trim()) return;
  const r = await act(() => api('POST', `/folders/${f.id}/dir`, { path, name: name.trim() }));
  if (r) loadList(f, path, done);
}

// ---------- picking a place or a file ----------
// what: 'dir' (where to put something) or 'file'. onPick(folder, path).
function pickPath({ title, what, onPick, label }) {
  const all = (S.data.folders || []).filter(f => f.online && (what === 'file' || f.can_write));
  const m = modal(title, 'pk-files');
  let f = all.length === 1 ? all[0] : null;
  let path = '';
  const draw = () => {
    if (!m.dialog.isConnected) return;
    const st = f && listOf(f, path, draw);
    const row = (ic, text, onclick, extra) => h('button.pk-row', { type: 'button', onclick }, icon(ic), h('span.pk-name', text), h('span.grow'), extra && h('span.muted', extra));
    const go = (nf, np) => () => { f = nf; path = np; draw(); };
    m.body.replaceChildren(
      h('div.fs-crumbs', all.length > 1 && [h('button.link', { type: 'button', onclick: go(null, '') }, tr('Folders')), f && ' / '], f && crumbs(f, path, (p, t) => h('button.link', { type: 'button', onclick: go(f, p) }, t))),
      h('div.pk-list', !f
        ? all.length ? all.map(x => row('server', x.name, go(x, ''), x.host)) : h('p.muted.pk-empty', tr('No connected folder available now.'))
        : st.status === 'error' ? h('p.muted.pk-empty', st.error)
          : !st.entries ? h('p.muted.pk-empty', tr('Reading the folder…'))
            : [path && row('back', '..', go(f, parentOf(path))),
              st.entries.filter(e => e.dir || what === 'file').map(e => (e.dir ? row('folder', e.name, go(f, join(path, e.name)))
                : row('file', e.name, () => { m.close(); onPick(f, join(path, e.name)); }, fmtSize(e.size)))),
              !st.entries.some(e => e.dir || what === 'file') && h('p.muted.pk-empty', what === 'file' ? tr('The folder is empty.') : tr('No folders inside.'))]),
      h('div.toolbar.pk-foot',
        what === 'dir' && f && h('button.btn.primary', { type: 'button', onclick: () => { m.close(); onPick(f, path); } }, icon('folder'), label(join(f.name, path))),
        what === 'dir' && f && h('button.btn.ghost', { type: 'button', onclick: () => newDir(f, path, draw) }, icon('plus'), tr('New folder')),
        h('button.btn.ghost', { type: 'button', onclick: m.close }, tr('Cancel'))));
  };
  draw();
}

export const canPickFile = () => can('documenti', 'write') && (S.data.folders || []).some(f => f.online);
export const canSendDoc = () => can('documenti', 'write') && (S.data.folders || []).some(f => f.online && f.can_write);

// From an item's page: a file of a folder on this item, as a copy or as a link.
export function itemFromFolder(it, opts) {
  pickPath({
    title: tr('From a connected folder to {code}', { code: it.code }), what: 'file',
    onPick: async (f, path) => {
      const name = baseOf(path);
      const link = await askCopyOrLink(name);
      if (link == null) return;
      act(async () => {
        if (!link) toast(tr('Copying {name}…', { name }));
        const r = await api('POST', `/folders/${f.id}/to-item`, { path, item_id: it.id, link, ...opts });
        toast(r.pending ? tr('The copy is large and goes on by itself: it appears on {code} when it is done', { code: it.code })
          : link ? tr('{name} linked to {code}', { name, code: it.code }) : tr('{name} copied to {code}', { name, code: it.code }));
      });
    },
  });
}

function askCopyOrLink(name) {
  return new Promise(resolve => {
    const m = modal(name, 'pk-choice');
    m.dialog.addEventListener('close', () => resolve(null)); // after a choice it is already resolved
    const pick = v => { resolve(v); m.close(); };
    m.body.append(
      h('button.pk-row', { type: 'button', onclick: () => pick(false) }, icon('copy'), h('span.pk-two', h('b', tr('Copy')), h('span.muted', tr('A document like the others: always there, in the backups too. It does not follow later changes to the file.')))),
      h('button.pk-row', { type: 'button', onclick: () => pick(true) }, icon('link'), h('span.pk-two', h('b', tr('Link')), h('span.muted', tr('Opens the file where it is, always the latest version, when the folder is connected and for who sees it.')))));
  });
}

// A document of the inventory → a folder.
export function docToFolder(d) {
  const name = docName(d);
  pickPath({
    title: tr('"{name}" in a connected folder', { name }), what: 'dir', label: where => tr('Copy to {where}', { where }),
    onPick: (f, path) => act(async () => {
      toast(tr('Copying {name}…', { name }));
      const r = await api('POST', `/folders/${f.id}/from-doc`, { doc_id: d.id, path });
      lists.delete(`${f.id}:${path}`);
      toast(r.pending ? tr('The copy is large and goes on by itself') : tr('{name} is in {folder}', { name: baseOf(r.path), folder: f.name }));
    }),
  });
}

// ---------- pages ----------
function crumbs(f, path, link = (p, t) => h('a', { href: href(f.id, p) }, t)) {
  const parts = path ? path.split('/') : [];
  return [link('', f.name), parts.map((p, i) => [' / ', i === parts.length - 1 ? h('b', p) : link(parts.slice(0, i + 1).join('/'), p)])];
}

// "Connect a folder": on which computer (those of mine where org runs), then its own window opens there to choose it.
function connectFolder() {
  const m = modal(tr('Connect a folder'), 'pk-connect');
  let list = null; // [{ host, pick }]
  let host = null;
  let readOnly = false;
  let wait = null; // { id, host } while the window is open there
  let error = '';
  const open = () => m.dialog.isConnected;

  async function refresh() {
    const before = JSON.stringify(list);
    try { list = await api('GET', '/folders/computers'); } catch (e) { error = e.message; list ??= []; }
    if (JSON.stringify(list) === before) return;
    if (!list.some(c => c.host === host && c.pick)) host = list.find(c => c.pick)?.host ?? null;
    if (open() && !wait) draw();
  }
  async function ask() {
    error = '';
    try {
      wait = { id: (await api('POST', '/folders/pick', { host, read_only: readOnly })).id, host };
      draw();
      while (wait && open()) {
        await new Promise(r => setTimeout(r, 1000));
        if (!wait) return;
        const r = await api('GET', `/folders/pick/${wait.id}`);
        if (r.status === 'waiting') continue;
        wait = null;
        if (r.status === 'error') { error = r.message; break; }
        m.close();
        toast(tr('{name} connected', { name: r.name }));
        if (r.folder) location.hash = '#/cartelle';
        return;
      }
    } catch (e) {
      wait = null;
      error = e.message;
    }
    if (open()) draw();
  }
  const giveUp = () => { const w = wait; wait = null; if (w) api('DELETE', `/folders/pick/${w.id}`).catch(() => {}); };
  m.dialog.addEventListener('close', () => { giveUp(); clearInterval(timer); });

  function draw() {
    const can1 = list?.some(c => c.pick);
    m.body.replaceChildren(...[
      wait ? h('div.empty', icon('wait'), h('p', h('b', tr('Choose the folder on {host}', { host: wait.host }))), h('p', tr('A window has opened on that computer. The folder appears here as soon as you choose it.')))
        : !list ? h('p.muted.pk-empty', tr('Looking for your computers…'))
          : !list.length ? [h('p', tr('No computer of yours is connected now. The first time, on the computer that has the folder:')), setupSteps(), h('p.muted', tr('When it is ready it appears here by itself.'))]
            : [h('div.pk-sub', tr('Computer')),
              h('div.pk-list', list.map(c => h('button.pk-row', { type: 'button', class: c.host === host ? 'on' : null, disabled: !c.pick, onclick: () => { host = c.host; draw(); } },
                icon('server'), h('span.pk-name', c.host), h('span.grow'), !c.pick && h('span.muted', tr('from that computer: the Organizer app (Settings → App) or org files connect'))))),
              can1 && h('label.check-row', h('input', { type: 'checkbox', checked: readOnly, onchange: ev => { readOnly = ev.target.checked; } }), tr('Read only: nobody adds files from here')),
              can1 && h('p.muted', tr('A window opens on that computer to choose the folder: you need to be in front of it. At first only you see the folder.'))],
      error && h('p.err', error),
      h('div.toolbar.pk-foot',
        !wait && can1 && h('button.btn.primary', { type: 'button', onclick: ask }, icon('folder'), tr('Choose the folder')),
        h('button.btn.ghost', { type: 'button', onclick: () => { if (wait) { giveUp(); draw(); } else m.close(); } }, tr('Cancel'))),
    ].flat().filter(Boolean));
  }
  const timer = setInterval(() => { if (!wait) refresh(); }, 3000);
  draw();
  refresh();
}

// What a computer needs, once. The desktop app does it all by itself (Settings → App → "This computer shares folders",
// native.js); the CLI still works, for a computer without the app (a server, a Raspberry).
const setupSteps = () => h('ol.steps',
  h('li', tr('With the Organizer app on that computer: Settings → App → "This computer shares folders", turned on. Nothing else to install.')),
  h('li', tr('Or with the terminal: install the org command (Settings → CLI and tokens), sign in as you with'), ' ', h('code.k', `org login ${location.origin}`),
    ', ', tr('then leave running:'), ' ', h('code.k', 'org files run'), '.'));

function howTo(open) {
  return h('details.card.fs-how', { open }, h('summary', tr('How it works')),
    h('p', tr('Any folder of a computer of yours: on its disk, on an external one, or on a file server mounted there. Organizer does not need the address nor the password of the file server; the files are here as long as that computer is on.')),
    h('p', tr('On each computer, only once, one of the two:')),
    setupSteps(),
    h('p', tr('Then "Connect a folder" here: the window to choose it opens on that computer. With the CLI also from its terminal'), ' ', h('code.k', 'org files connect /PATH/OF/THE/FOLDER'), '.'),
    h('p.muted', tr('At first only you see a folder; then "Visible to" shares it with people and bots. Files there are never overwritten, renamed or deleted from here.')));
}

function viewFolders() {
  const D = S.data;
  const list = D.folders || [];
  const remove = async f => {
    if (await askConfirm(tr('Disconnect "{name}"? Its files stay where they are; the documents that link them no longer open.', { name: f.name }), { ok: tr('Disconnect'), danger: true })) act(() => api('DELETE', `/folders/${f.id}`));
  };
  const rename = async f => {
    const name = await askText(tr('Name of the folder in Organizer'), { value: f.name, ok: tr('Rename') });
    if (name?.trim() && name.trim() !== f.name) act(() => api('PATCH', `/folders/${f.id}`, { name: name.trim() }));
  };
  return h('div.view.files',
    can('documenti', 'write') && h('div.head', h('span.grow'), h('button.btn', { disabled: !S.online, onclick: connectFolder }, icon('plus'), tr('Connect a folder'))),
    !list.length && h('div.empty', h('p', tr('No connected folder yet.'))),
    list.length > 0 && h('div.dgroup', list.map(f => h('div.drow.fs-row',
      icon('server'),
      h('a.drow-name', { href: href(f.id) }, f.name),
      h('span.chip', { class: f.online ? 'on' : null, title: f.online ? null : tr('{host} must be on, with the Organizer app or org running', { host: f.host }) }, f.online ? tr('connected') : tr('not connected')),
      !f.can_write && h('span.chip', icon('lock'), tr('read only')),
      h('span.grow'),
      h('span.muted.drow-date', f.host),
      shareBox('folder', f),
      f.created_by === D.me.id && [
        h('button.icon-btn.sm', { title: tr('Rename'), onclick: () => rename(f) }, icon('edit')),
        h('button.icon-btn.sm', { title: tr('Disconnect'), onclick: () => remove(f) }, icon('x'))]))),
    howTo(!list.length));
}

// ---------- what a folder looks like: list, tree, columns ----------
const extOf = e => (e.dir || !/.\.[^.]+$/.test(e.name) ? '' : e.name.split('.').at(-1).toLowerCase());
const kindOfFile = e => (e.dir ? tr('Folder') : extOf(e).toUpperCase() || tr('File'));
const fmtWhen = ms => (ms ? new Date(ms).toLocaleString(LANG, { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' }) : '');

// The information shown of each file, also what they are sorted by.
const FIELDS = [
  { by: 'name', label: tr('Name'), val: e => e.path ?? e.name },
  { by: 'kind', label: tr('Kind'), val: extOf },
  { by: 'size', label: tr('Size'), val: e => e.size ?? -1, down: true },
  { by: 'mtime', label: tr('Modified'), val: e => e.mtime ?? 0, down: true },
  { by: 'created', label: tr('Created'), val: e => e.created ?? 0, down: true },
];
const cmp = (a, b) => (typeof a === 'string' ? a.localeCompare(b, LANG, { numeric: true, sensitivity: 'base' }) : a - b);
// Folders always first; what is equal goes by name.
function sorted(entries) {
  const { val } = FIELDS.find(x => x.by === sort.by) || FIELDS[0];
  return [...entries].sort((a, b) => b.dir - a.dir || (sort.desc ? -1 : 1) * cmp(val(a), val(b)) || cmp(a.name, b.name));
}
// The first click on a size or a date shows the largest and the latest first.
function sortBy(by, desc = by === sort.by ? !sort.desc : !!FIELDS.find(x => x.by === by).down) {
  sort = { by, desc };
  save('org.fileSort', sort);
  render();
}
function setMode(m) {
  mode = m;
  save('org.fileView', m);
  render();
}

const actions = (f, p, e, write) => h('span.fs-act', !e.dir && [
  h('button.icon-btn.sm.keep', { title: tr('Download'), onclick: ev => downloadFrom(fileUrl(f, p), e.name, ev.currentTarget) }, icon('download')),
  write && h('button.icon-btn.sm', { title: tr('Copy or link it to an inventory item'), onclick: () => fileToItem(f, p) }, icon('box'))]);

// A line of the list or of the tree. depth: how far in; toggle: opens and closes the folder in place.
function fileRow(f, path, e, write, { depth = 0, toggle = null } = {}) {
  const p = e.path ?? join(path, e.name);
  const isOpen = open.has(`${f.id}:${p}`);
  return h('div.fs-line', { style: depth ? `--d:${depth}` : null },
    h('span.fs-name',
      toggle && (e.dir ? h('button.icon-btn.sm.keep.fs-chev', { class: isOpen ? 'open' : null, 'aria-expanded': String(isOpen), title: isOpen ? tr('Close the folder') : tr('Open the folder here'), onclick: () => toggle(p) }, icon('back')) : h('span.fs-chev')),
      icon(e.dir ? 'folder' : 'file'),
      h('a.drow-name', { href: href(f.id, p, !e.dir), title: p, onclick: toggle && e.dir ? ev => { ev.preventDefault(); toggle(p); } : null }, e.path ?? e.name)),
    h('span.muted.fs-kind', kindOfFile(e)),
    h('span.muted.fs-size', e.dir ? '' : fmtSize(e.size)),
    h('span.muted.fs-when', fmtWhen(e.mtime)),
    h('span.muted.fs-when.fs-born', fmtWhen(e.created)),
    actions(f, p, e, write));
}
const headRow = () => h('div.fs-line.fs-head', FIELDS.map(x => h('button.keep', {
  type: 'button', class: `fs-h-${x.by}${sort.by === x.by ? ' on' : ''}`, title: tr('Sort by this'), onclick: () => sortBy(x.by),
}, x.label, sort.by === x.by && h('span', { 'aria-hidden': 'true' }, sort.desc ? ' ↓' : ' ↑'))), h('span'));

function toggleDir(f, p) {
  const key = `${f.id}:${p}`;
  if (!open.delete(key)) open.add(key);
  render();
}
// The lines of the tree from a folder down; with a filter, also the folders that lead to what matches.
function treeRows(f, path, entries, write, match, depth = 0) {
  return sorted(entries).flatMap(e => {
    const p = join(path, e.name);
    let inside = [];
    if (e.dir && open.has(`${f.id}:${p}`)) {
      const st = listOf(f, p);
      const note = text => [h('div.fs-line.fs-note', { style: `--d:${depth + 1}` }, h('span.muted', text))];
      inside = st.status === 'error' ? note(st.error) : !st.entries ? note(tr('Reading the folder…'))
        : st.entries.length ? treeRows(f, p, st.entries, write, match, depth + 1) : match ? [] : note(tr('The folder is empty.'));
    }
    if (match && !match(e) && !inside.length) return [];
    return [fileRow(f, path, e, write, { depth, toggle: x => toggleDir(f, x) }), ...inside];
  });
}

// Side by side: the folder one started from, each folder opened inside it, and what is known of the file chosen.
const scrolls = new Map(); // column → how far down it was
function columns(f, path, write, match) {
  const parts = path ? path.split('/') : [];
  const dirs = ['', ...parts.map((_, i) => parts.slice(0, i + 1).join('/'))];
  const file = picked?.startsWith(`${f.id}:`) && parentOf(picked.slice(`${f.id}:`.length)) === path ? picked.slice(`${f.id}:`.length) : null;
  const cols = dirs.map((dir, i) => {
    const st = listOf(f, dir);
    const last = i === dirs.length - 1;
    const on = last ? file : dirs[i + 1];
    const shown = st.entries && sorted(last && match ? st.entries.filter(match) : st.entries);
    const col = h('div.fs-col', { onscroll: ev => scrolls.set(`${f.id}:${dir}`, ev.target.scrollTop) },
      st.status === 'error' ? h('p.muted.pk-empty', st.error) : !shown ? h('p.muted.pk-empty', tr('Reading the folder…'))
        : !shown.length ? h('p.muted.pk-empty', last && match ? tr('No file matches.') : tr('The folder is empty.'))
          : shown.map(e => {
            const p = join(dir, e.name);
            return h('a.fs-item', {
              href: href(f.id, p, !e.dir), class: p === on ? 'on' : null, title: e.name,
              // A click on a file says what it is; another one opens it, as "Open" does.
              onclick: e.dir ? null : ev => {
                if (ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
                if (picked === `${f.id}:${p}`) return;
                ev.preventDefault();
                picked = `${f.id}:${p}`;
                if (dir === path) render(); else location.hash = href(f.id, dir);
              },
            }, icon(e.dir ? 'folder' : 'file'), h('span', e.name), e.dir && h('span.fs-more', '›'));
          }));
    queueMicrotask(() => { col.scrollTop = scrolls.get(`${f.id}:${dir}`) || 0; });
    return col;
  });
  const e = file && lists.get(`${f.id}:${path}`)?.entries?.find(x => join(path, x.name) === file);
  const row = (k, v) => v && [h('dt', k), h('dd', v)];
  const el = h('div.fs-cols', cols, e && h('div.fs-col.fs-info',
    h('b', e.name),
    h('dl', row(tr('Kind'), kindOfFile(e)), row(tr('Size'), fmtSize(e.size)), row(tr('Modified'), fmtWhen(e.mtime)), row(tr('Created'), fmtWhen(e.created)), row(tr('Folder'), join(f.name, path))),
    h('div.toolbar', h('a.btn.sm.primary', { href: href(f.id, file, true) }, tr('Open')), actions(f, file, e, write))));
  queueMicrotask(() => { el.scrollLeft = el.scrollWidth; });
  return el;
}

async function runSearch(f, path, q) {
  const s = { key: `${f.id}:${path}`, q, status: 'loading' };
  search = s;
  render();
  try {
    const r = await api('GET', `/folders/${f.id}/find?path=${encodeURIComponent(path)}&q=${encodeURIComponent(q)}`);
    Object.assign(s, { status: 'ready', entries: r.entries, cut: r.cut });
  } catch (e) {
    Object.assign(s, { status: 'error', error: e.message });
  }
  if (search === s) render();
}

function viewList(f, path) {
  const write = can('documenti', 'write');
  const st = f.online ? listOf(f, path) : { status: 'error', error: tr('The folder is not connected now: {host} must be on, with the Organizer app or org running.', { host: f.host }) };
  const found = search?.key === `${f.id}:${path}` ? search : null;
  const q = ui.fileFilter || '';
  const word = q.trim().toLowerCase();
  const match = word ? e => e.name.toLowerCase().includes(word) : null;
  const m = found ? 'list' : mode; // what a search finds comes from different folders
  listAt.set(f.id, path);
  const all = found ? found.entries : st.entries;
  const lines = all && m !== 'cols' && (m === 'tree' ? treeRows(f, path, all, write, match) : sorted(found || !match ? all : all.filter(match)).map(e => fileRow(f, path, e, write)));
  const add = write && f.can_write && f.online;
  const input = h('input', { type: 'file', multiple: true, hidden: true, onchange: ev => { const l = [...ev.target.files]; ev.target.value = ''; uploadTo(f, path, l); } });
  const cur = found || st;
  const el = h('div.view.files', { class: roClass(write) },
    h('div.head',
      h('a.icon-btn', { href: path ? href(f.id, parentOf(path)) : '#/cartelle', title: tr('Up') }, icon('back')),
      h('div.fs-crumbs', crumbs(f, path)), h('span.grow'),
      h('button.icon-btn.keep', { title: tr('Read the folder again'), onclick: () => { search = null; for (const k of [...lists.keys()]) if (k.startsWith(`${f.id}:`)) lists.delete(k); render(); } }, icon('restore')),
      add && h('button.btn.ghost.sm', { onclick: () => newDir(f, path) }, icon('plus'), tr('New folder')),
      add && h('button.btn.sm', { onclick: () => input.click() }, icon('upload'), tr('File')), input,
      // The native app: a whole folder, with its subfolders (native.js).
      add && native?.folders && h('button.btn.sm', { onclick: async () => { const t = await pickFolder(); if (t) { await uploadTreeToFolder(f, path, t); loadList(f, path); } } }, icon('folder'), tr('Folder'))),
    h('div.toolbar', h('input.filter', {
      type: 'search', value: q, 'data-fk': 'filefilter', placeholder: tr('Filter here; Enter searches the folders inside too'),
      oninput: ev => { ui.fileFilter = ev.target.value; search = null; render(); },
      onkeydown: ev => { if (ev.key === 'Enter' && ev.target.value.trim().length > 1) runSearch(f, path, ev.target.value.trim()); },
    }),
      !found && h('div.seg', [['list', tr('List'), 'list'], ['tree', tr('Tree'), 'tree'], ['cols', tr('Columns'), 'cols']].map(([k, label, ic]) =>
        h('button', { class: mode === k ? 'on' : null, 'aria-pressed': String(mode === k), title: label, onclick: () => setMode(k) }, icon(ic)))),
      h('select.sm.fs-sort', { title: tr('Sort by'), 'aria-label': tr('Sort by'), onchange: ev => sortBy(ev.target.value, !!FIELDS.find(x => x.by === ev.target.value).down) },
        FIELDS.map(x => h('option', { value: x.by, selected: sort.by === x.by }, x.label))),
      h('button.icon-btn', { title: sort.desc ? tr('Descending: click for ascending') : tr('Ascending: click for descending'), onclick: () => sortBy(sort.by, !sort.desc) }, h('span', { 'aria-hidden': 'true' }, sort.desc ? '↓' : '↑'))),
    found?.status === 'ready' && h('p.muted', trn(found.entries.length, '1 result in this folder and inside it', '{n} results in this folder and inside it')),
    cur.status === 'error' ? h('div.empty', h('p', cur.error), f.online && h('button.btn.keep', { onclick: () => { if (found) runSearch(f, path, found.q); else { loadList(f, path); render(); } } }, tr('Try again')))
      : !all ? h('div.empty', icon('wait'), h('p', found ? tr('Searching…') : tr('Reading the folder…')))
        : m === 'cols' ? columns(f, path, write, match)
          : !lines.length ? h('div.empty', h('p', found || q ? tr('No file matches.') : tr('The folder is empty.')))
            : h('div.dgroup.fs-table', headRow(), lines),
    all && cur.cut && h('p.muted', found ? tr('There is more: write another word, or search from a folder further in.') : tr('The folder has too many files: only the first ones are shown.')));
  if (add) {
    el.addEventListener('dragover', ev => { if (ev.dataTransfer.types.includes('Files')) { ev.preventDefault(); el.classList.add('drag'); } });
    el.addEventListener('dragleave', ev => { if (!el.contains(ev.relatedTarget)) el.classList.remove('drag'); });
    el.addEventListener('drop', ev => {
      ev.preventDefault();
      el.classList.remove('drag');
      if (folderDrop(ev, t => uploadTreeToFolder(f, path, t).then(() => loadList(f, path)))) return; // folders, in the native app
      if (ev.dataTransfer.files.length) uploadTo(f, path, [...ev.dataTransfer.files]);
    });
  }
  return el;
}

// ---------- a file ----------
async function loadFile(f, path) {
  const key = `${f.id}:${path}`;
  const st = { status: 'loading' };
  files.set(key, st);
  try {
    const r = await fetch(fileUrl(f, path), { credentials: 'same-origin', headers: { 'X-Lang': LANG } })
      .catch(() => { throw new Error(tr('Connection interrupted: try again')); });
    if (!r.ok) throw new Error((await r.json().catch(() => null))?.error || tr('Error {status}', { status: r.status }));
    if (+r.headers.get('content-length') > PREVIEW_MAX) { await r.body?.cancel(); throw new Error(tr('The file is too large for the preview: download it.')); }
    const raw = await r.blob();
    const blob = new Blob([raw], { type: typeOf(path) });
    if (files.get(key) !== st) return; // page already closed
    Object.assign(st, { status: 'ready', blob, url: URL.createObjectURL(blob) });
  } catch (e) {
    Object.assign(st, { status: 'error', error: e.message });
  }
  render();
}
const TYPES = { pdf: 'application/pdf', png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif', webp: 'image/webp', csv: 'text/csv', tsv: 'text/tab-separated-values' };
const typeOf = p => TYPES[p.split('.').at(-1).toLowerCase()] || 'application/octet-stream';

window.addEventListener('hashchange', () => {
  ui.fileFilter = '';
  search = null;
  for (const [key, st] of files) {
    const i = key.indexOf(':');
    if (location.hash === href(key.slice(0, i), key.slice(i + 1), true)) continue;
    if (st.url) URL.revokeObjectURL(st.url);
    files.delete(key);
  }
});

function viewFile(f, path) {
  const name = baseOf(path);
  const key = `${f.id}:${path}`;
  const d0 = { id: `file:${key}`, filename: name, mime: typeOf(path), blob: true, src: 'x' };
  const none = kindOf(d0) === 'none';
  if (!none && !files.has(key)) loadFile(f, path);
  const st = files.get(key);
  const d = st?.status === 'ready' && { ...d0, size: st.blob.size, src: st.url, blob: st.blob };
  const down = big => h(big ? 'button.btn.keep' : 'button.icon-btn.keep', { title: tr('Download'), onclick: ev => downloadFrom(fileUrl(f, path), name, ev.currentTarget) }, icon('download'), big && tr('Download {name}', { name }));
  return h('div.view.docview.attview',
    h('div.head',
      h('a.icon-btn', { href: href(f.id, backFrom(f.id, path)), title: tr('Back to the folder (Esc)') }, icon('back')),
      h('h2.dv-title', name),
      h('span.muted.att-from', join(f.name, parentOf(path))),
      h('span.grow'),
      d && h('span.muted', fmtSize(d.size)),
      can('documenti', 'write') && h('button.btn.sm', { title: tr('Copy or link it to an inventory item'), onclick: () => fileToItem(f, path) }, icon('box'), tr('→ inventory')),
      down(false)),
    none ? h('div.empty', h('p', tr('No preview for this kind of file.')), down(true))
      : st.status === 'loading' ? h('div.empty', icon('wait'), h('p', tr('Reading the file…')))
        : st.status === 'error' ? h('div.empty', h('p', st.error), h('button.btn.keep', { onclick: () => { files.delete(key); render(); } }, tr('Try again')), ' ', down(true))
          : previewBody(d));
}

// From a file to where one was looking at it: its folder, or the one whose tree was open.
function backFrom(id, path) {
  const at = listAt.get(id);
  return mode === 'tree' && at != null && (at === '' || path.startsWith(`${at}/`)) ? at : parentOf(path);
}

// Esc: from a file to its folder, from a folder to the one above.
export function filesBack(id, query) {
  const p = query.f ?? query.p;
  location.hash = query.f ? href(id, backFrom(+id, p)) : p ? href(id, parentOf(p)) : id ? '#/cartelle' : '#/documenti';
}

export function viewFiles(id, query = {}) {
  if (!id) return viewFolders();
  const f = folderOf(id);
  if (!f) return h('div.empty', h('p', tr('Folder not found: it is no longer connected, or not shared with you.')), h('a', { href: '#/cartelle' }, tr('Connected folders')));
  return query.f ? viewFile(f, query.f) : viewList(f, query.p || '');
}
