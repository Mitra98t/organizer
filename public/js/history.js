// The inventory's history (server/history.js): every change to an item is kept by itself, with who and when; a version
// names a point of it; a release freezes a tree with one version per item. Here: the history page of an item (a
// timeline to go through, with the whole state at each point), the versions on the item's page, the release of a
// tree (choosing the versions) and its page, and the parts of a project's page that follow its items.
import {
  h, icon, S, ui, api, act, render, fmtTime, fmtDay, fmtSize, userName, botTag, askFields, askConfirm, copy, itemAttrs, catStyle,
  mdText, richField, lastVersion, changedSince, treeOf, kindLabel, dkAttrs, localDay, fmtLongDay, filterChip, can, roClass,
} from './core.js';
import { section } from './views.js';
import { bumpTag, topSemver, BUMPS } from './semver.js';
import { tr, trn, LOCALE } from './i18n.js';

const empty = (...msg) => h('div.empty', ...msg);
const docLabel = d => d.label || d.filename || d.url || `#${d.id}`;

// ---------- changes in words ----------
const FIELD = {
  code: () => tr('Code'), name: () => tr('Description'), category: () => tr('Category'), firmware: () => tr('Firmware'), location: () => tr('Location'),
  qty: () => tr('Quantity'), url: () => tr('Link'), status: () => tr('Status||of an item'), notes: () => tr('Notes'),
};
const STATUS = { '': () => tr('active'), evaluation: () => tr('being evaluated'), outdated: () => tr('outdated'), discarded: () => tr('discarded') };
const DOC_FIELD = { label: () => tr('name'), kind: () => tr('kind'), version: () => tr('version') };
const val = (f, v) => (f === 'status' ? (STATUS[v] || (() => v))() : f === 'kind' ? kindLabel(v) : v === '' || v == null ? '—' : String(v));
const fromTo = (f, a, b) => [h('s.muted', val(f, a)), ' → ', h('b', val(f, b))];

// One change as a line: what (in words) and a mark for added / removed / changed.
export function changeLine(ch) {
  const code = c => h('span.code', c);
  const [cls, body] = {
    start: () => ['', tr('History starts')],
    deleted: () => ['del', tr('Moved to the trash')],
    restored: () => ['add', tr('Restored from the trash')],
    field: () => ['mod', ch.f === 'notes' ? tr('Notes changed') : [`${FIELD[ch.f]?.() ?? ch.f}: `, fromTo(ch.f, ch.from, ch.to)]],
    'alias+': () => ['add', [tr('Alternative code'), ' ', code(ch.code)]],
    'alias-': () => ['del', [tr('Alternative code'), ' ', code(ch.code)]],
    'child+': () => ['add', [tr('Component'), ' ', code(ch.code)]],
    'child-': () => ['del', [tr('Component'), ' ', code(ch.code)]],
    'doc+': () => ['add', [tr('Document'), ' ', h('b', ch.name)]],
    'doc-': () => ['del', [tr('Document'), ' ', h('b', ch.name)]],
    docfile: () => ['mod', [tr('New file for {name}', { name: ch.name }), ch.version && h('span.muted', ` (${ch.from && ch.from !== ch.version ? `${ch.from} → ` : ''}${ch.version})`)]],
    docmeta: () => ['mod', [`${ch.name}, ${DOC_FIELD[ch.f]?.() ?? ch.f}: `, fromTo(ch.f, ch.from, ch.to)]],
  }[ch.k]?.() || ['', ch.k];
  return h('li.hc', { class: cls ? `hc-${cls}` : null }, body);
}

// ---------- versions ----------
// The name the next version gets (as the server's nextTag): major.minor.patch, the highest one of the item with the
// part chosen up by one; the first one is 1.0.0.
export const nextTag = (itemId, bump = 'minor') => bumpTag((S.data.versionsOf.get(itemId) || []).map(v => v.tag), bump);

// New version: of its state of now, or of a point of its history (historyId). Patch, minor or major proposes the name.
export async function makeVersion(it, historyId = null) {
  const tags = (S.data.versionsOf.get(it.id) || []).map(v => v.tag);
  const f = await askFields([
    { name: 'tag', label: tr('Version'), value: nextTag(it.id) },
    topSemver(tags) && {
      name: 'bump', type: 'choice', label: tr('Kind of change'), value: 'minor',
      options: BUMPS.map(b => ({ value: b, label: `${BUMP_LABEL[b]()} ${bumpTag(tags, b)}` })),
      onPick: (b, [tag]) => { tag.value = bumpTag(tags, b); },
    },
    { name: 'note', label: tr('Note'), placeholder: tr('optional: what is in this version') },
  ].filter(Boolean), {
    title: tr('New version of {code}', { code: it.code }),
    message: historyId ? tr('The version names that point of the history.') : tr('The version names the item as it is now: fields, components and documents with their files. It shows in the history and can be chosen in a release.'),
    ok: tr('Make the version'),
  });
  if (!f) return;
  const tag = f.tag.trim() || nextTag(it.id, f.bump);
  act(() => api('POST', `/items/${it.id}/versions`, { tag, note: f.note.trim(), history_id: historyId }), tr('Version {tag} made', { tag }));
}

const BUMP_LABEL = {
  patch: () => tr('Patch||version'),
  minor: () => tr('Minor||version'),
  major: () => tr('Major||version'),
};

async function editVersion(v) {
  const f = await askFields([
    { name: 'tag', label: tr('Version'), value: v.tag },
    { name: 'note', label: tr('Note'), value: v.note },
  ], { title: tr('Version {tag}', { tag: v.tag }), ok: tr('Save') });
  if (f) act(() => api('PATCH', `/item-versions/${v.id}`, { tag: f.tag.trim(), note: f.note.trim() }));
}

async function deleteVersion(v) {
  if (await askConfirm(tr('Delete version {tag}? The history stays as it is: only the name goes.', { tag: v.tag }), { ok: tr('Delete'), danger: true })) {
    act(() => api('DELETE', `/item-versions/${v.id}`));
  }
}

export const versionBadge = (v, attrs = {}) => h('span.vtag', attrs, icon('tag'), v.tag);

// ---------- history & versions: a column on the right of the item's page ----------
// The item's page with the column open (#/i/ID?h=1), at a point of the history (&at=).
export const histHref = (id, at = null) => `#/i/${id}?h=1${at ? `&at=${at}` : ''}`;

// On the item's page, in the header: its last version (a dot when it changed after it), and the button that opens
// and closes the column.
export function itemHeadVersion(it, open = false) {
  const v = lastVersion(it);
  const changed = changedSince(it);
  return [
    v && h('a.ver-head', {
      href: histHref(it.id, v.history_id),
      title: changed ? tr('Last version {tag}: changed since', { tag: v.tag }) : tr('Last version {tag}: no changes since', { tag: v.tag }),
    }, icon('tag'), v.tag, changed && h('span.ver-dot')),
    h('a.btn.sm.ghost', {
      href: open ? `#/i/${it.id}` : histHref(it.id), 'aria-pressed': String(open), class: open ? 'on' : null,
      title: tr('Every change of the item, with who and when; its versions and releases'),
    }, icon('history'), tr('History & versions')),
  ];
}

function releaseRow(r, { inside = false } = {}) {
  const D = S.data;
  const root = D.itemById.get(r.item_id);
  const n = (D.releaseItemsOf.get(r.id) || []).length;
  return h('a.rel-row', { href: `#/rilascio/${r.id}` },
    icon('release'), h('b', r.name),
    inside && root && h('span.muted', tr('in {code}', { code: root.code })),
    h('span.muted', trn(n, '1 item', '{n} items')),
    h('span.grow'),
    h('span.muted', `${fmtDay(localDay(r.created_at))} · ${userName(r.created_by)}`));
}

function loadHistory(id) {
  const rev = S.data.rev;
  if (ui.hist?.id === id && (ui.hist.rev === rev || ui.hist.loading)) return ui.hist;
  ui.hist = { id, rev, loading: true, data: ui.hist?.id === id ? ui.hist.data : null };
  api('GET', `/items/${id}/history`).then(data => { ui.hist = { id, rev, data }; render(); })
    .catch(e => { ui.hist = { id, rev, err: e.message }; render(); });
  return ui.hist;
}

// The whole state at a point (the latest point may still change: read again when the data changes).
function loadPoint(id, hid) {
  const key = `${hid}@${S.data.rev}`;
  ui.histPoints ??= new Map();
  if (!ui.histPoints.has(key)) {
    ui.histPoints.set(key, { loading: true });
    api('GET', `/items/${id}/history/${hid}`).then(p => { ui.histPoints.set(key, p); render(); })
      .catch(e => { ui.histPoints.set(key, { err: e.message }); render(); });
  }
  return ui.histPoints.get(key);
}

// The old page of the history (links saved somewhere): the item's page with the column open.
export function viewHistory(id, query = {}) {
  location.replace(histHref(id, query.at));
  return empty();
}

// The column: what can be done (new version, release of the tree), the versions, the releases, and the changes newest
// first; a click on a change opens it there (the item as it was, its note).
export function histPanel(it, query = {}) {
  const D = S.data;
  const w = can('magazzino', 'write');
  const st = loadHistory(it.id);
  const changed = changedSince(it);
  const vers = (D.versionsOf.get(it.id) || []).slice().reverse();
  const usedIn = v => D.releaseItems.filter(x => x.version_id === v.id).map(x => D.releaseById.get(x.release_id)).filter(Boolean);
  const isRoot = (D.childItems.get(it.id) || []).length > 0;
  const own = (D.releasesOf.get(it.id) || []).slice().reverse();
  const inOthers = D.releaseItems.filter(x => x.item_id === it.id).map(x => D.releaseById.get(x.release_id)).filter(r => r && r.item_id !== it.id);
  const at = +(query.at || 0);

  const head = h('div.hp-head',
    h('h2', tr('History & versions')),
    h('span.grow'),
    h('a.icon-btn', { href: `#/i/${it.id}`, title: tr('Close (Esc)') }, icon('x')));
  const actions = h('div.hp-actions',
    h('button.btn.primary', { onclick: () => makeVersion(it), disabled: !w || (!changed && vers.length > 0), title: !changed && vers.length ? tr('Nothing changed since {tag}', { tag: vers[0].tag }) : null },
      icon('tag'), tr('New version')),
    isRoot && h('a.btn.ghost', { href: `#/rilascio/nuovo?root=${it.id}`, title: tr('Freeze this tree: the version of each of its items') }, icon('release'), tr('Release the tree')),
    h('span.grow'),
    vers.length > 0 && h('span.muted', changed ? tr('changed since {tag}', { tag: vers[0].tag }) : tr('as {tag}', { tag: vers[0].tag })));
  const versions = h('div.hp-block',
    h('h3', tr('Versions'), h('span.count', vers.length)),
    !vers.length ? h('p.muted', tr('No versions yet. When the item is as it should be (description, components, documents), New version gives that state a name.'))
      : h('div.ver-list', vers.map(v => h('div.ver-row',
        h('a', { href: histHref(it.id, v.history_id), title: tr('The item as it was in {tag}', { tag: v.tag }) }, versionBadge(v)),
        h('span.ver-note', v.note || h('span.muted', '—')),
        usedIn(v).map(r => h('a.chip.sm', { href: `#/rilascio/${r.id}`, title: tr('Part of the release "{name}"', { name: r.name }) }, icon('release'), r.name)),
        h('span.muted.ver-when', `${fmtDay(localDay(v.created_at))} · ${userName(v.created_by)}`),
        w && h('button.icon-btn.sm', { title: tr('Rename'), onclick: () => editVersion(v) }, icon('edit')),
        w && h('button.icon-btn.sm', { title: tr('Delete'), onclick: () => deleteVersion(v) }, icon('trash'))))));
  const releases = (own.length > 0 || inOthers.length > 0) && h('div.hp-block',
    h('h3', tr('Releases'), h('span.count', own.length + inOthers.length)),
    h('div.rel-list', own.map(r => releaseRow(r)), inOthers.map(r => releaseRow(r, { inside: true }))));

  let changes;
  if (st.err) changes = h('p.muted', st.err);
  else if (!st.data) changes = h('p.muted', tr('Loading…'));
  else {
    const { history, versions: all } = st.data;
    const tags = new Map();
    for (const v of all) tags.set(v.history_id, [...(tags.get(v.history_id) || []), v]);
    const onlyVers = ui.histOnlyVersions;
    const list = history.slice().reverse().filter(p => !onlyVers || tags.has(p.id) || p.id === at);
    const headId = history.at(-1)?.id;
    let day = null;
    const tl = [];
    for (const p of list) {
      const d = localDay(p.at);
      if (d !== day) { day = d; tl.push(h('li.hist-day', fmtLongDay(d))); }
      const vs = tags.get(p.id) || [];
      const on = p.id === at;
      const more = p.changes.length - 3;
      tl.push(h('li.hist-pt', { class: [on && 'on', vs.length && 'tagged'].filter(Boolean).join(' ') || null, 'data-hid': p.id },
        h('button', { type: 'button', onclick: () => location.replace(on ? histHref(it.id) : histHref(it.id, p.id)), 'aria-expanded': String(on) },
          h('span.hist-dot'),
          h('span.hist-body',
            h('span.hist-top',
              h('span.hist-time', new Date(p.at).toLocaleTimeString(LOCALE, { hour: '2-digit', minute: '2-digit' })),
              h('span.hist-who', p.user_id ? userName(p.user_id) : tr('nobody')), p.user_id && botTag(p.user_id),
              vs.map(v => versionBadge(v))),
            h('ul.hist-ch', (on ? p.changes : p.changes.slice(0, 3)).map(changeLine), !on && more > 0 && h('li.muted', trn(more, '1 more change', '{n} more changes'))),
            !on && p.note && h('span.hist-note', icon('log'), p.note))),
        on && pointDetail(it, p, vs, p.id === headId)));
    }
    changes = [
      h('div.hp-filter',
        filterChip({ on: !onlyVers, label: tr('All the changes'), n: history.length, onclick: () => { ui.histOnlyVersions = false; render(); } }),
        filterChip({ on: !!onlyVers, label: tr('Versions'), n: all.length, onclick: () => { ui.histOnlyVersions = true; render(); } })),
      list.length ? h('ol.hist-tl', tl) : h('p.muted', tr('No versions yet.')),
    ];
  }
  return h('aside.hist-panel', { 'aria-label': tr('History & versions') }, head,
    h('div.hp-body', actions, versions, releases,
      h('div.hp-block', h('h3', tr('Changes')), h('p.muted.hp-hint', tr('Every change is kept by itself, with who made it and when. Click one to see the item as it was and to write a note on it.')), changes)));
}

// A change opened in the column: its note (anyone may write it), the version from there, the item as it was.
function pointDetail(it, p, vers, isHead) {
  const pt = loadPoint(it.id, p.id);
  const w = can('magazzino', 'write');
  const saveNote = ev => {
    const note = ev.target.value.trim();
    if (note === (p.note || '')) return;
    act(async () => { await api('PATCH', `/items/${it.id}/history/${p.id}`, { note }); p.note = note; });
  };
  return h('div.hist-d',
    h('label.hist-note-in',
      h('span.muted', tr('Note on this change')),
      h('textarea', {
        rows: 1, value: p.note || '', 'data-fk': `hnote-${p.id}`, readonly: !w || null,
        placeholder: tr('optional: why, what was tried, test results…'), onchange: saveNote,
      })),
    h('div.hist-d-head',
      h('div.hist-d-t', isHead ? tr('As it is now') : tr('As it was on {when}', { when: fmtTime(p.at) })),
      h('span.grow'),
      vers.map(v => h('span.chip-wrap', versionBadge(v, { title: v.note || null }),
        w && h('button.icon-btn.sm', { title: tr('Rename'), onclick: () => editVersion(v) }, icon('edit')))),
      w && !vers.length && h('button.btn.sm', { onclick: () => makeVersion(it, p.id) }, icon('tag'), tr('Version from here'))),
    pt.loading ? h('p.muted', tr('Loading…'))
      : pt.err ? h('p.muted', pt.err)
        : stateView(pt.snapshot, { docUrl: d => `api/items/${it.id}/history/${p.id}/docs/${d.id}/file`, prevNotes: pt.prev?.notes, notesChanged: pt.changes?.some(c => c.k === 'field' && c.f === 'notes') }));
}

// An item's state (of a point of the history, or of a release): what changed, fields, codes, components, documents, notes.
function stateView(s, { docUrl, prevNotes, notesChanged = false } = {}) {
  const D = S.data;
  const row = (k, v) => (v === '' || v == null ? null : h('div.st-row', h('span.muted', FIELD[k]()), h('span', k === 'url' ? h('a', { href: v, target: '_blank', rel: 'noopener noreferrer' }, v) : val(k, v))));
  return [
    s.deleted && h('p.st-deleted', icon('trash'), tr('In the trash at this point')),
    h('div.st-block', h('h4', tr('Details')),
      h('div.st-grid', ['code', 'name', 'category', 'firmware', 'location', 'qty', 'url', 'status'].map(k => row(k, s[k] ?? '')))),
    s.aliases.length > 0 && h('div.st-block', h('h4', tr('Alternative codes')), h('div.item-chips', s.aliases.map(c => h('span.code', c)))),
    s.children.length > 0 && h('div.st-block', h('h4', tr('Contains')), h('div.item-chips', s.children.map(c => {
      const now = D.itemById.get(c.id);
      return now ? h('a.code', { href: `#/i/${c.id}`, ...itemAttrs(now) }, c.code) : h('span.code.muted', c.code);
    }))),
    h('div.st-block', h('h4', tr('Documents'), h('span.count', s.docs.length)),
      !s.docs.length ? h('p.muted', tr('No documents')) : s.docs.map(d => h('div.st-doc',
        h('span.dk', dkAttrs(d.kind), kindLabel(d.kind)),
        h('span.st-doc-n', docLabel(d), d.version && h('span.muted', ` · ${d.version}`)),
        h('span.muted', d.url ? tr('link') : fmtSize(d.size || 0)),
        d.sha256 && h('button.sha', { title: tr('sha256 {hash} (click to copy)', { hash: d.sha256 }), onclick: () => copy(d.sha256) }, d.sha256.slice(0, 10)),
        d.url ? h('a.icon-btn', { href: d.url, target: '_blank', rel: 'noopener noreferrer', title: tr('Open the link') }, icon('link'))
          : d.folder_id ? h('span.muted', icon('server'))
            : h('a.icon-btn', { href: docUrl(d), download: '', title: tr('Download this file as it was') }, icon('download'))))),
    s.notes && h('div.st-block', h('h4', tr('Notes')), h('div.md', mdText(s.notes))),
    notesChanged && prevNotes && h('details.st-block', h('summary.muted', tr('Notes before this change')), h('div.md.muted', mdText(prevNotes))),
  ];
}

// ---------- releases ----------
// The tree as a list with depth: each item once (where it first appears), loops marked.
function treeRows(rootId, kidsOf) {
  const out = [];
  const seen = new Set();
  const walk = (id, depth) => {
    const again = seen.has(id);
    out.push({ id, depth, again });
    if (again) return;
    seen.add(id);
    for (const k of kidsOf(id)) walk(k, depth + 1);
  };
  walk(rootId, 0);
  return out;
}

export function viewRelease(id, query = {}) {
  return id === 'nuovo' ? releasePlanner(+query.root) : releasePage(+id);
}

function releasePlanner(rootId) {
  const D = S.data;
  const root = D.itemById.get(rootId);
  if (!root) return empty(h('p', tr('Item not found.')), h('a', { href: '#/magazzino' }, tr('Back to the inventory')));
  if (ui.relDraft?.root !== rootId) ui.relDraft = { root: rootId, name: '', notes: '', pick: {} };
  const dr = ui.relDraft;
  const byCode = (a, b) => (D.itemById.get(a)?.code || '').localeCompare(D.itemById.get(b)?.code || '', undefined, { numeric: true });
  const rows = treeRows(rootId, idx => (D.childItems.get(idx) || []).map(l => l.child_id).filter(x => D.itemById.has(x)).sort(byCode));
  const count = treeOf(rootId).length;
  const changed = rows.filter(r => !r.again && changedSince(D.itemById.get(r.id))).length;
  const submit = () => {
    const name = dr.name.trim();
    if (!name) return document.querySelector('[data-fk="rel-name"]')?.focus();
    act(async () => {
      const r = await api('POST', '/releases', { item_id: rootId, name, notes: dr.notes.trim(), pick: dr.pick });
      ui.relDraft = null;
      location.hash = `#/rilascio/${r.id}`;
    }, tr('Release "{name}" made', { name }));
  };
  return h('div.view.rel-page', { class: roClass(can('magazzino', 'write')) },
    h('div.head',
      h('a.icon-btn', { href: `#/i/${root.id}`, title: tr('Back to {code}', { code: root.code }) }, icon('back')),
      h('div.h-title.hist-title', icon('release'), ' ', tr('Release of {code}', { code: root.code }))),
    h('p.muted', tr('A release freezes the tree as it is delivered (a machine, a batch): for each item the version used. Later changes do not touch it; its files stay downloadable as they were.')),
    h('div.grid',
      h('label.f.wide', h('span', tr('Name of the release')), h('input', {
        value: dr.name, placeholder: tr('e.g. Rover R2, customer delivery March'), 'data-fk': 'rel-name', oninput: ev => { dr.name = ev.target.value; },
        onkeydown: ev => { if (ev.key === 'Enter') submit(); },
      })),
      h('label.f.wide', h('span', tr('Notes')), h('textarea', { rows: 2, value: dr.notes, 'data-fk': 'rel-notes', placeholder: tr('optional: what it is, for whom, test results…'), oninput: ev => { dr.notes = ev.target.value; } }))),
    h('div.rel-plan',
      h('div.rel-plan-h', h('span', trn(count, '1 item', '{n} items')), changed > 0 && h('span.muted', trn(changed, '1 changed since its last version: a new version is made', '{n} changed since their last version: new versions are made'))),
      rows.map(r => {
        const it = D.itemById.get(r.id);
        const vers = (D.versionsOf.get(it.id) || []).slice().reverse();
        const last = vers[0];
        const now = changedSince(it) ? tr('as it is now → new {tag}', { tag: nextTag(it.id) }) : tr('as it is now ({tag})', { tag: last.tag });
        return h('div.rel-plan-r', { style: `--d:${r.depth}`, class: r.again ? 'again' : null },
          h('a.code', { href: `#/i/${it.id}`, ...itemAttrs(it) }, it.code),
          h('span.rel-plan-n', r.again ? h('span.muted', tr('↻ already above')) : it.name),
          !r.again && h('select.sm', {
            'aria-label': tr('Version of {code}', { code: it.code }),
            onchange: ev => { dr.pick[it.id] = ev.target.value === 'new' ? 'new' : +ev.target.value; },
          }, h('option', { value: 'new', selected: (dr.pick[it.id] ?? 'new') === 'new' }, now),
          vers.filter(v => !(v === last && !changedSince(it))).map(v => h('option', { value: v.id, selected: dr.pick[it.id] === v.id }, `${v.tag} · ${fmtDay(localDay(v.created_at))}${v.note ? ` · ${v.note}` : ''}`))));
      })),
    h('div.toolbar',
      h('button.btn.primary', { onclick: submit }, icon('release'), tr('Release')),
      h('a.btn.ghost', { href: `#/i/${root.id}` }, tr('Cancel'))));
}

function loadRelease(id) {
  const rev = S.data.rev;
  if (ui.rel?.id === id && (ui.rel.rev === rev || ui.rel.loading)) return ui.rel;
  ui.rel = { id, rev, loading: true, data: ui.rel?.id === id ? ui.rel.data : null };
  api('GET', `/releases/${id}`).then(data => { ui.rel = { id, rev, data }; render(); })
    .catch(e => { ui.rel = { id, rev, err: e.message }; render(); });
  return ui.rel;
}

function releasePage(id) {
  const D = S.data;
  const st = loadRelease(id);
  if (st.err) return empty(h('p', st.err), h('a', { href: '#/magazzino' }, tr('Back to the inventory')));
  if (!st.data) return empty(h('p', tr('Loading…')));
  const r = st.data;
  const byId = new Map(r.items.map(x => [x.item_id, x]));
  const kids = new Map();
  for (const [p, c] of r.links) kids.set(p, [...(kids.get(p) || []), c]);
  const byCode = (a, b) => (byId.get(a)?.code || '').localeCompare(byId.get(b)?.code || '', undefined, { numeric: true });
  const rows = treeRows(r.item_id, x => (kids.get(x) || []).filter(c => byId.has(c)).sort(byCode));
  const changed = r.items.filter(x => x.changed || !x.exists).length;
  const patch = f => act(() => api('PATCH', `/releases/${r.id}`, f));
  ui.relOpen ??= new Set();
  const w = can('magazzino', 'write');
  return h('div.view.rel-page', { class: roClass(w) },
    h('div.head',
      h('a.icon-btn', { href: D.itemById.has(r.item_id) ? `#/i/${r.item_id}` : '#/magazzino', title: tr('Back') }, icon('back')),
      icon('release'),
      h('input.h-title', { value: r.name, 'data-fk': `rel-${r.id}`, onchange: ev => patch({ name: ev.target.value }) }),
      h('a.btn', { href: `api/releases/${r.id}/files.zip`, download: '', title: tr('A folder per item with its files as released, and the list in release.txt') }, icon('download'), tr('Download (.zip)'))),
    h('div.rel-meta',
      h('span.muted', tr('Released {when} by {who}', { when: fmtTime(r.created_at), who: userName(r.created_by) })),
      h('span.muted', trn(r.items.length, '1 item', '{n} items')),
      changed > 0 ? h('span.chip.warn', trn(changed, '1 changed since', '{n} changed since')) : h('span.chip.on', tr('nothing changed since'))),
    richField({ fk: `rel-notes-${r.id}`, cls: 'proj-notes', value: r.notes, md: true, placeholder: tr('Notes on the release: for whom, test results, serial numbers… (Markdown)'), onSave: notes => patch({ notes }) }),
    h('div.rel-tree', rows.map(row => {
      const x = byId.get(row.id);
      const s = x.snapshot;
      const v = x.version_id && D.versionById.get(x.version_id);
      const open = ui.relOpen.has(row.id) && !row.again;
      const toggle = () => { open ? ui.relOpen.delete(row.id) : ui.relOpen.add(row.id); render(); };
      return h('div.rel-node', { style: `--d:${row.depth}`, class: [open && 'open', row.again && 'again'].filter(Boolean).join(' ') || null },
        h('div.rel-node-h',
          h('button.icon-btn.sm.caret-btn', { onclick: toggle, disabled: row.again, 'aria-expanded': String(open), title: tr('Its state in the release') }, icon('back')),
          x.exists ? h('a.code', { href: `#/i/${x.item_id}`, ...itemAttrs(D.itemById.get(x.item_id)) }, x.code) : h('span.code', x.code),
          v ? h('a', { href: histHref(x.item_id, v.history_id), title: v.note || null }, versionBadge(x)) : versionBadge(x),
          h('span.rel-node-n', row.again ? h('span.muted', tr('↻ already above')) : s.name),
          !row.again && s.firmware && h('span.fw', s.firmware),
          !row.again && h('span.muted', trn(s.docs.length, '1 document', '{n} documents')),
          !x.exists ? h('span.chip.warn', tr('deleted')) : x.changed && !row.again && h('span.chip.warn', { title: tr('The item changed after the version released') }, tr('changed since'))),
        open && h('div.rel-node-b', stateView(s, { docUrl: d => `api/releases/${r.id}/items/${x.item_id}/docs/${d.id}/file` })));
    })),
    w && h('div.danger-zone',
      h('span.muted', tr('Deleting the release does not touch the items nor their versions.')),
      h('button.btn.sm.danger', {
        onclick: async () => {
          if (!await askConfirm(tr('Delete the release "{name}"?', { name: r.name }), { ok: tr('Delete'), danger: true })) return;
          act(async () => { await api('DELETE', `/releases/${r.id}`); location.hash = D.itemById.has(r.item_id) ? `#/i/${r.item_id}` : '#/magazzino'; });
        },
      }, icon('trash'), tr('Delete the release'))));
}

// ---------- project's page ----------
// The items a project follows: linked by hand and those of its trees (with the subprojects' when deep).
export function projectItems(ids) {
  const D = S.data;
  const out = new Set();
  for (const pid of ids) {
    for (const x of D.itemsOfProject.get(pid) || []) out.add(x.item_id);
    for (const t of D.treesOfProject.get(pid) || []) for (const id of treeOf(t.item_id)) out.add(id);
  }
  return out;
}

function loadActivity(p, deep) {
  const key = `${p.id}:${deep ? 1 : 0}`;
  const rev = S.data.rev;
  if (ui.projAct?.key === key && (ui.projAct.rev === rev || ui.projAct.loading)) return ui.projAct;
  ui.projAct = { key, rev, loading: true, data: ui.projAct?.key === key ? ui.projAct.data : null };
  api('GET', `/projects/${p.id}/activity?limit=40${deep ? '&deep=1' : ''}`).then(data => { ui.projAct = { key, rev, data }; render(); })
    .catch(() => { ui.projAct = { key, rev, data: { items: [], history: [] } }; render(); });
  return ui.projAct;
}

// A few numbers at the top of a project's page.
export function projectStrip(p, { open, over, ids }) {
  const D = S.data;
  const items = projectItems(ids);
  const trees = ids.flatMap(pid => D.treesOfProject.get(pid) || []).map(t => t.item_id);
  const rels = D.releases.filter(r => trees.includes(r.item_id));
  const unversioned = [...items].map(id => D.itemById.get(id)).filter(it => it && changedSince(it)).length;
  const act7 = (loadActivity(p, ids.length > 1).data?.history || []).filter(x => Date.now() - Date.parse(x.at) < 7 * 864e5).length;
  const tile = (n, label, cls) => h('div.p-tile', { class: cls || null }, h('b', String(n)), h('span', label));
  return h('div.p-tiles',
    tile(open, tr('open||to do')),
    over > 0 && tile(over, tr('overdue'), 'over'),
    tile(items.size, tr('items followed')),
    trees.length > 0 && tile(rels.length, trn(rels.length, 'release', 'releases')),
    items.size > 0 && tile(unversioned, tr('changed since their version'), unversioned ? 'warn' : null),
    items.size > 0 && tile(act7, tr('changes in 7 days')));
}

// Trees linked to the project, with their latest release; and the releases.
export function projectTreesSection(p, ids) {
  const D = S.data;
  const own = (D.treesOfProject.get(p.id) || []).map(t => D.itemById.get(t.item_id)).filter(Boolean);
  const subs = ids.filter(x => x !== p.id).flatMap(pid => D.treesOfProject.get(pid) || []).map(t => D.itemById.get(t.item_id))
    .filter(it => it && !own.includes(it));
  const card = (it, removable) => {
    const items = treeOf(it.id).map(id => D.itemById.get(id));
    const changed = items.filter(changedSince).length;
    const rel = (D.releasesOf.get(it.id) || []).at(-1);
    return h('div.tree-card', { style: catStyle(it.category) },
      h('div.tree-card-h',
        h('a.code', { href: `#/i/${it.id}`, ...itemAttrs(it) }, it.code),
        h('span.tree-card-n', it.name),
        removable && h('button.icon-btn.sm', { title: tr('Unlink from the project'), onclick: () => act(() => api('DELETE', `/projects/${p.id}/trees/${it.id}`)) }, icon('x'))),
      h('div.tree-card-m',
        h('span', trn(items.length, '1 item', '{n} items')),
        changed > 0 && h('span.warn-t', trn(changed, '1 changed since its version', '{n} changed since their version')),
        rel ? h('a', { href: `#/rilascio/${rel.id}` }, icon('release'), ` ${rel.name} · ${fmtDay(localDay(rel.created_at))}`) : h('span.muted', tr('never released'))),
      h('div.tree-card-a',
        h('a.btn.sm.ghost', { href: '#/magazzino', onclick: () => { ui.itemView = 'tree'; ui.treeFocus = it.id; } }, icon('tree'), tr('Tree')),
        can('magazzino', 'write') && h('a.btn.sm', { href: `#/rilascio/nuovo?root=${it.id}` }, icon('release'), tr('Release'))));
  };
  const trees = [...own, ...subs];
  const rels = D.releases.filter(r => trees.some(t => t.id === r.item_id)).slice().reverse();
  return section(`p${p.id}-trees`, tr('Trees and releases'), [
    h('p.muted', tr('A tree is an item with its components (a machine, a product): linked here, the project follows all its items, their changes and its releases.')),
    trees.length > 0 && h('div.tree-cards', own.map(it => card(it, true)), subs.map(it => card(it, false))),
    h('input.sub-in.mono', {
      placeholder: tr('+ code of the item at the top of the tree'), 'data-fk': `ptree-${p.id}`, size: 26, 'data-ac': 'code', autocomplete: 'off', autocapitalize: 'characters',
      onkeydown: ev => {
        if (ev.key !== 'Enter' || !ev.target.value.trim()) return;
        ev.preventDefault();
        const code = ev.target.value.trim().replace(/^#/, '');
        ev.target.value = '';
        act(() => api('POST', `/projects/${p.id}/trees`, { code }));
      },
    }),
    rels.length > 0 && h('div.rel-list', rels.map(r => releaseRow(r, { inside: true }))),
  ], { count: trees.length, collapsed: !trees.length });
}

// The latest changes to the project's items, newest first.
export function projectActivitySection(p, ids) {
  const D = S.data;
  const st = loadActivity(p, ids.length > 1);
  const list = st.data?.history || [];
  if (!list.length && !st.loading) return null;
  const tags = new Map(D.itemVersions.map(v => [v.history_id, v]));
  return section(`p${p.id}-act`, tr('Activity on the items'), [
    !list.length ? h('p.muted', tr('Loading…')) : h('ol.act-list', list.map(x => {
      const it = D.itemById.get(x.item_id);
      const v = tags.get(x.id);
      return h('li.act-row',
        h('span.muted.act-when', fmtTime(x.at)),
        it ? h('a.code', { href: histHref(it.id, x.id), ...itemAttrs(it) }, it.code) : h('span.code', '?'),
        v && versionBadge(v),
        h('span.act-who', x.user_id ? userName(x.user_id) : '—'),
        h('ul.hist-ch.inline', x.changes.slice(0, 2).map(changeLine), x.changes.length > 2 && h('li.muted', `+${x.changes.length - 2}`)),
        x.note && h('span.hist-note', icon('log'), x.note));
    })),
  ], { count: list.length, collapsed: false });
}
