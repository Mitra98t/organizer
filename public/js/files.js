// Connected folders (#/cartelle): the folders of somebody's computer, e.g. a file server mounted there, connected with
// org files connect (cli/lib/cmd-files.js, server/folders.js). They are browsed here, their files previewed,
// downloaded and put on the inventory's items (a copy or a link); files are added to them from this device or from an
// item. Nothing there is ever overwritten, renamed or deleted.
import {
  h, icon, S, ui, api, act, render, toast, fmtSize, fmtTime, can, roClass, askText, askConfirm, shareBox, docName,
} from './core.js';
import { kindOf, previewBody } from './docview.js';
import { downloadFrom } from './mail.js';
import { pickItem, modal } from './pickers.js';
import { LANG, tr, trn } from './i18n.js';

const lists = new Map(); // "folder:path" → { status, entries, cut, error, at }
const files = new Map(); // "folder:path" → { status, blob, url, error } (the preview open now)
let search = null; // { key, q, status, entries, cut, error }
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
  for (const x of list) {
    toast(tr('Uploading {name}…', { name: x.name }));
    const r = await act(() => api('POST', `/folders/${f.id}/file?path=${encodeURIComponent(path)}&name=${encodeURIComponent(x.name)}`, x));
    if (r) toast(tr('{name} is in {folder}', { name: baseOf(r.path), folder: f.name }));
  }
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

const CONNECT = 'org files connect /PATH/OF/THE/FOLDER';
function howTo(open) {
  return h('details.card.fs-how', { open }, h('summary', tr('Connect a folder or a file server')),
    h('p', tr('Organizer does not need the address nor the password of the file server: it goes through a computer where it is already mounted, as long as that computer is on.')),
    h('ol.steps',
      h('li', tr('On that computer mount the file server as usual (on a Mac: Finder → Go → Connect to Server).')),
      h('li', tr('In its terminal, with the org command installed (Settings → CLI and tokens) and signed in as you:'), ' ', h('code.k', CONNECT)),
      h('li', tr('It stays connected while the bots\' agent service is on, or with'), ' ', h('code.k', 'org files run'), '.')),
    h('p.muted', tr('At first only you see it; then "Visible to" shares it with people and bots. With --read-only nothing can be added. Files there are never overwritten, renamed or deleted from here.')));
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
    list.length > 0 && h('div.dgroup', list.map(f => h('div.drow.fs-row',
      icon('server'),
      h('a.drow-name', { href: href(f.id) }, f.name),
      h('span.chip', { class: f.online ? 'on' : null, title: f.online ? null : tr('{host} must be on, with org running', { host: f.host }) }, f.online ? tr('connected') : tr('not connected')),
      !f.can_write && h('span.chip', icon('lock'), tr('read only')),
      h('span.grow'),
      h('span.muted.drow-date', f.host),
      shareBox('folder', f),
      f.created_by === D.me.id && [
        h('button.icon-btn.sm', { title: tr('Rename'), onclick: () => rename(f) }, icon('edit')),
        h('button.icon-btn.sm', { title: tr('Disconnect'), onclick: () => remove(f) }, icon('x'))]))),
    howTo(!list.length));
}

function fileRow(f, path, e, write) {
  const p = e.path ?? join(path, e.name);
  return h('div.drow.fs-row',
    icon(e.dir ? 'folder' : 'file'),
    h('a.drow-name', { href: href(f.id, p, !e.dir), title: p }, e.path ?? e.name),
    h('span.grow'),
    !e.dir && h('span.muted.drow-size', fmtSize(e.size)),
    h('span.muted.drow-date', fmtTime(new Date(e.mtime).toISOString())),
    !e.dir && h('button.icon-btn.sm.keep', { title: tr('Download'), onclick: ev => downloadFrom(fileUrl(f, p), e.name, ev.currentTarget) }, icon('download')),
    !e.dir && write && h('button.chip.fs-inv', { title: tr('Copy or link it to an inventory item'), onclick: () => fileToItem(f, p) }, icon('box'), h('span.fs-inv-t', tr('→ inventory'))));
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
  const st = f.online ? listOf(f, path) : { status: 'error', error: tr('The folder is not connected now: {host} must be on, with org running.', { host: f.host }) };
  const found = search?.key === `${f.id}:${path}` ? search : null;
  const q = ui.fileFilter || '';
  const shown = found ? found.entries : st.entries?.filter(e => e.name.toLowerCase().includes(q.trim().toLowerCase()));
  const add = write && f.can_write && f.online;
  const input = h('input', { type: 'file', multiple: true, hidden: true, onchange: ev => { const l = [...ev.target.files]; ev.target.value = ''; uploadTo(f, path, l); } });
  const cur = found || st;
  const el = h('div.view.files', { class: roClass(write) },
    h('div.head',
      h('a.icon-btn', { href: path ? href(f.id, parentOf(path)) : '#/cartelle', title: tr('Up') }, icon('back')),
      h('div.fs-crumbs', crumbs(f, path)), h('span.grow'),
      h('button.icon-btn.keep', { title: tr('Read the folder again'), onclick: () => { search = null; loadList(f, path); render(); } }, icon('restore')),
      add && h('button.btn.ghost.sm', { onclick: () => newDir(f, path) }, icon('plus'), tr('New folder')),
      add && h('button.btn.sm', { onclick: () => input.click() }, icon('upload'), tr('File')), input),
    h('div.toolbar', h('input.filter', {
      type: 'search', value: q, 'data-fk': 'filefilter', placeholder: tr('Filter here; Enter searches the folders inside too'),
      oninput: ev => { ui.fileFilter = ev.target.value; search = null; render(); },
      onkeydown: ev => { if (ev.key === 'Enter' && ev.target.value.trim().length > 1) runSearch(f, path, ev.target.value.trim()); },
    })),
    found?.status === 'ready' && h('p.muted', trn(found.entries.length, '1 result in this folder and inside it', '{n} results in this folder and inside it')),
    cur.status === 'error' ? h('div.empty', h('p', cur.error), f.online && h('button.btn.keep', { onclick: () => { if (found) runSearch(f, path, found.q); else { loadList(f, path); render(); } } }, tr('Try again')))
      : !shown ? h('div.empty', icon('wait'), h('p', found ? tr('Searching…') : tr('Reading the folder…')))
        : !shown.length ? h('div.empty', h('p', found || q ? tr('No file matches.') : tr('The folder is empty.')))
          : h('div.dgroup', shown.map(e => fileRow(f, path, e, write))),
    shown && cur.cut && h('p.muted', found ? tr('There is more: write another word, or search from a folder further in.') : tr('The folder has too many files: only the first ones are shown.')));
  if (add) {
    el.addEventListener('dragover', ev => { if (ev.dataTransfer.types.includes('Files')) { ev.preventDefault(); el.classList.add('drag'); } });
    el.addEventListener('dragleave', ev => { if (!el.contains(ev.relatedTarget)) el.classList.remove('drag'); });
    el.addEventListener('drop', ev => { ev.preventDefault(); el.classList.remove('drag'); if (ev.dataTransfer.files.length) uploadTo(f, path, [...ev.dataTransfer.files]); });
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
      h('a.icon-btn', { href: href(f.id, parentOf(path)), title: tr('Back to the folder (Esc)') }, icon('back')),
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

// Esc: from a file to its folder, from a folder to the one above.
export function filesBack(id, query) {
  const p = query.f ?? query.p;
  location.hash = p ? href(id, parentOf(p)) : id ? '#/cartelle' : '#/documenti';
}

export function viewFiles(id, query = {}) {
  if (!id) return viewFolders();
  const f = folderOf(id);
  if (!f) return h('div.empty', h('p', tr('Folder not found: it is no longer connected, or not shared with you.')), h('a', { href: '#/cartelle' }, tr('Connected folders')));
  return query.f ? viewFile(f, query.f) : viewList(f, query.p || '');
}
