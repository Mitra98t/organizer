// Settings → Devices (Go server only; the design: docs/design/DEVICES.md, the API: docs/API.md "Devices"). With
// approved devices on, the server answers only the devices its people approved: here one sees one's own (each with
// the tokens made from it), renames or revokes them and approves a new one by typing the code it shows. Workspace
// admins also see their people's devices and give the OK to those waiting; whoever runs the instance turns the whole
// thing on or off. The pairing page itself (what an unapproved device shows) is device.js.
import { h, icon, S, ui, api, act, render, fmtTime, askConfirm, askText, askFields, toast, deviceRefused } from './core.js';
import { tr, trn, LOCALE } from './i18n.js';

// A server that knows about devices even while they are off (it has the agents too; the Node server of 0.35 had
// not): only there the category exists. deviceRequired: the feature is in force now.
export const devicesHere = D => !!D && (D.deviceRequired || Array.isArray(D.agents));
const isOwner = D => D.accessFailed != null; // whoever runs the instance (they also see the access log)

export function devicesSummary(D) {
  if (!D.deviceRequired) return tr('Off on this server');
  const n = (D.devices || []).filter(d => d.status === 'approved').length;
  return trn(n, '1 approved device', '{n} approved devices');
}

// ---------- data ----------
// One's own come with /api/sync while the feature is on; otherwise (off, or an older answer) they are asked for.
function myDevices(D) {
  if (D.devices) return D.devices;
  if (ui.devices === undefined) {
    ui.devices = null;
    api('GET', '/devices').then(r => { ui.devices = r; render(); }).catch(() => { ui.devices = []; render(); });
  }
  return ui.devices;
}
const reloadMine = () => { ui.devices = undefined; };

// act() with its message only when the change went through (a cancelled password prompt gives null).
const actIf = (fn, msg) => act(async () => { const r = await fn(); if (r) toast(msg); });

// withoutDevice: only people. The server lists agents too (kind 'agent' is not its 'bot'), but an agent never has a
// device: it works with its token.
const people = list => (list || []).filter(u => !S.data?.userById.get(u.id)?.bot);

function loadAdmin(all) {
  ui.devAdmin = { all, list: null };
  api('GET', `/admin/devices${all ? '?all=1' : ''}`).then(r => { if (ui.devAdmin?.all === all) { ui.devAdmin.list = { ...r, withoutDevice: people(r.withoutDevice) }; render(); } })
    .catch(e => { if (ui.devAdmin?.all === all) { ui.devAdmin.list = { devices: [], withoutDevice: [], error: e.message }; render(); } });
}

function loadSettings() {
  ui.devSettings = null;
  api('GET', '/admin/devices/settings').then(r => { ui.devSettings = { ...r, withoutDevice: people(r.withoutDevice) }; render(); }).catch(() => { ui.devSettings = false; render(); });
}

// After a change: everything that shows devices again.
function refresh() {
  reloadMine();
  if (ui.devAdmin) loadAdmin(ui.devAdmin.all);
  if (ui.devSettings !== undefined) loadSettings();
}

// Some changes need a login of the last 10 minutes; otherwise the server answers {password: "required"} and the
// request goes again with the password, asked here.
async function withPassword(fn) {
  try {
    return await fn({});
  } catch (e) {
    if (e.data?.password !== 'required') throw e;
    const v = await askFields([{ name: 'password', type: 'password', label: tr('Password') }], {
      title: tr('Confirm with your password'), message: tr('You signed in more than 10 minutes ago: confirm it is you.'), ok: tr('Confirm'),
    });
    if (!v?.password) return null;
    return fn({ password: v.password });
  }
}

// ---------- how a device is shown ----------
const PLATFORMS = { ios: 'iPhone / iPad', android: 'Android', macos: 'macOS', windows: 'Windows', linux: 'Linux' };
const platformIcon = p => (p === 'ios' || p === 'android' ? 'phone' : p ? 'laptop' : 'terminal');
let regions = null;
const country = cc => {
  if (!cc) return null;
  try {
    regions ??= new Intl.DisplayNames([LOCALE], { type: 'region' });
    return regions.of(cc.toUpperCase()) || cc;
  } catch {
    return cc;
  }
};

const tokenList = d => (d.tokens?.length
  ? h('span.dev-tokens', icon('key'), trn(d.tokens.length, '1 token made here:', '{n} tokens made here:'), ' ',
    d.tokens.map((t, i) => [i ? ', ' : '', h('span', { title: t.last_used_at ? tr('used {when}', { when: fmtTime(t.last_used_at) }) : tr('never used') }, t.name, h('code.dev-hint', ` …${t.hint}`))]))
  : null);

function deviceRow(d, { mine = false, admin = false } = {}) {
  const D = S.data;
  const rename = async () => {
    const name = await askText(tr('Name of the device'), { value: d.name, title: tr('Rename'), ok: tr('Rename') });
    if (name?.trim() && name.trim() !== d.name) act(async () => { await api('PATCH', `/devices/${d.id}`, { name: name.trim() }); refresh(); });
  };
  const revoke = async () => {
    const who = d.user_id !== D.me.id ? d.user_name || d.username : null;
    const msg = d.current
      ? tr('This is the device you are using now. Revoking it signs you out here at once, and its tokens stop working: to come back, this device needs a new approval from another device of yours (or from an admin).')
      : who ? tr('Revoke "{device}" of {name}? Its sessions end at once and its tokens stop working.', { device: d.name, name: who })
        : tr('Revoke "{device}"? Its sessions end at once and its tokens stop working.', { device: d.name });
    if (!await askConfirm(msg, { title: tr('Revoke the device'), ok: d.current ? tr('Revoke this device') : tr('Revoke'), danger: true })) return;
    act(async () => {
      await api('DELETE', `/devices/${d.id}`);
      if (d.current) deviceRefused(); // nothing works here any more: the pairing page
      refresh();
    }, tr('Device revoked'));
  };
  const approve = () => actIf(async () => {
    const r = await withPassword(p => api('POST', `/devices/${d.id}/approve`, p));
    if (r) refresh();
    return r;
  }, tr('Device approved'));
  const where = [PLATFORMS[d.platform] || d.platform, d.last_seen && tr('seen {when}', { when: fmtTime(d.last_seen) }), country(d.last_country)].filter(Boolean).join(' · ');
  return h('div.dev-row', { class: d.current ? 'cur' : null },
    h('span.dev-ic', icon(platformIcon(d.platform))),
    h('div.dev-t',
      h('div.dev-name', h('b', d.name || tr('Device')),
        d.current && h('span.chip.on.sm', tr('this device')),
        d.status === 'waiting' && h('span.chip.warn.sm', tr('waiting for an admin')),
        !mine && h('span.muted', `· ${d.user_name || d.username}`)),
      h('span.muted', where || '—'),
      d.approved_at && h('span.muted.dev-small', d.approved_by && d.approved_by !== d.user_id
        ? tr('approved {when} by {name}', { when: fmtTime(d.approved_at), name: d.approved_by_name || '?' })
        : tr('approved {when}', { when: fmtTime(d.approved_at) })),
      tokenList(d)),
    h('div.dev-a',
      admin && d.status === 'waiting' && h('button.btn.sm.primary', { onclick: approve }, icon('check'), tr('Approve')),
      mine && h('button.icon-btn', { title: tr('Rename'), 'aria-label': tr('Rename {name}', { name: d.name }), onclick: rename }, icon('edit')),
      h('button.btn.sm.ghost.danger', { onclick: revoke }, tr('Revoke'))));
}

// ---------- the pane ----------
export function devicesPane(D, card) {
  return [
    !D.deviceRequired && card('set-dev-off', tr('Approved devices are off'), [
      h('p', tr('On this server any browser or app signs in with username and password. With approved devices on, a password alone is not enough: each new device shows a code, and one of your devices (or an admin) approves it.')),
      h('p.muted', isOwner(D) ? tr('You run this server: you turn them on below.') : tr('Whoever runs this server turns them on.')),
    ]),
    myCard(D, card),
    D.deviceRequired && addCard(card),
    D.me.is_admin && adminCard(D, card),
    isOwner(D) && settingsCard(card),
  ];
}

function myCard(D, card) {
  const list = myDevices(D);
  return card('set-devices', tr('Your devices'), [
    list == null ? h('p.muted', tr('Loading…'))
      : !list.length ? h('p.muted', D.deviceRequired ? tr('No device yet.') : tr('No device is listed while approved devices are off.'))
        : h('div.dev-list', list.map(d => deviceRow(d, { mine: true }))),
    list?.length > 0 && h('p.muted', tr('Revoking a device ends its sessions at once and stops the tokens made from it (scripts, agents, the desktop app). Each device is renewed while in use; one unused for more than a year has to be approved again.')),
  ]);
}

// Add a device: the new one shows a code (device.js); typing it here approves it for oneself. If the session is older
// than 10 minutes the server wants the password too: the field appears here, under the code.
function addCard(card) {
  const st = (ui.devAdd ??= { code: '', password: '', needPass: false, error: '', busy: false });
  const submit = async ev => {
    ev.preventDefault();
    if (st.busy) return;
    const code = st.code.trim();
    if (!code) return;
    st.busy = true;
    st.error = '';
    render();
    try {
      const r = await api('POST', '/devices/approve', st.needPass ? { code, password: st.password } : { code });
      ui.devAdd = null;
      toast(tr('{name} approved: it now asks to sign in', { name: r?.device?.name || tr('The device') }));
      refresh();
    } catch (e) {
      if (e.data?.password === 'required') {
        st.needPass = true;
        st.error = '';
      } else st.error = e.message;
    } finally {
      st.busy = false;
      render();
    }
  };
  return card('set-dev-add', tr('Add a device'), [
    h('p.muted', tr('Open Organizer on the new device (a browser, the app, a phone): it shows a code of eight characters. Type it here, from this device that is already approved.')),
    h('form.dev-add', { onsubmit: submit },
      h('label.f', h('span', tr('Code shown on the new device')),
        h('input.dev-code', {
          value: st.code, placeholder: '4F7K-9QX2', maxlength: 12, autocomplete: 'off', autocapitalize: 'characters', spellcheck: 'false',
          'data-fk': 'dev-code', 'aria-describedby': 'dev-add-err', oninput: ev => { st.code = ev.target.value.toUpperCase(); ev.target.value = st.code; },
        })),
      st.needPass && h('label.f', h('span', tr('Your password (you signed in more than 10 minutes ago)')),
        h('input', { type: 'password', value: st.password, autocomplete: 'current-password', 'data-fk': 'dev-pass', oninput: ev => { st.password = ev.target.value; } })),
      h('div.dev-add-b', h('button.btn.primary', { type: 'submit', disabled: st.busy }, icon('check'), tr('Approve the device')))),
    h('p.err#dev-add-err', { role: 'alert' }, st.error),
  ]);
}

// Admins: the devices of the workspace's people, those waiting for an OK, who has none. Whoever runs the instance can
// look at everybody's.
function adminCard(D, card) {
  const all = !!ui.devAdmin?.all;
  if (!ui.devAdmin) loadAdmin(false);
  const r = ui.devAdmin.list;
  const waiting = (r?.devices || []).filter(d => d.status === 'waiting');
  const approved = (r?.devices || []).filter(d => d.status !== 'waiting' && d.user_id !== D.me.id);
  const byPerson = new Map();
  for (const d of approved) {
    if (!byPerson.has(d.user_id)) byPerson.set(d.user_id, []);
    byPerson.get(d.user_id).push(d);
  }
  const codeFor = async u => {
    const v = await askFields([{ name: 'code', label: tr('Code shown on their new device'), placeholder: '4F7K-9QX2' }], {
      title: tr('Approve a device for {name}', { name: u.name || u.username }),
      message: tr('For whoever lost every device of theirs: they open Organizer on the new one and tell you the code it shows. They are notified on their other devices, if any.'),
      ok: tr('Approve'),
    });
    if (!v?.code?.trim()) return;
    actIf(async () => {
      const res = await withPassword(p => api('POST', '/devices/approve', { code: v.code.trim(), user: u.id, ...p }));
      if (res) refresh();
      return res;
    }, tr('Device approved for {name}', { name: u.name || u.username }));
  };
  return card('set-dev-admin', all ? tr('Devices of everyone on this server') : tr('Devices of the people of "{ws}"', { ws: D.workspace.name }), [
    isOwner(D) && h('div.seg', { role: 'group', 'aria-label': tr('Whose devices') },
      [[false, tr('This workspace')], [true, tr('Everyone')]].map(([v, l]) => h('button', { type: 'button', class: v === all ? 'on' : null, 'aria-pressed': String(v === all), onclick: () => { loadAdmin(v); render(); } }, l))),
    !D.deviceRequired && h('p.muted', tr('Approved devices are off: this list shows the devices as they would be with them on.')),
    r == null ? h('p.muted', tr('Loading…')) : r.error ? h('p.err', r.error) : [
      waiting.length > 0 && [h('h4.dev-h', tr('Waiting for your OK')), h('div.dev-list', waiting.map(d => deviceRow(d, { admin: true })))],
      r.withoutDevice?.length > 0 && [
        h('h4.dev-h', tr('Without an approved device')),
        h('p.muted', tr('With approved devices on they cannot sign in until one of their devices is approved: they open Organizer on it and you approve the code it shows.')),
        h('div.dev-people', r.withoutDevice.map(u => h('div.dev-person', icon('user'), h('span', u.name || u.username), h('span.muted', `@${u.username}`), h('span.grow'),
          h('button.btn.sm', { onclick: () => codeFor(u) }, icon('key'), tr('Approve a code for them'))))),
      ],
      byPerson.size > 0 && [h('h4.dev-h', tr('Approved')), h('div.dev-list', [...byPerson.values()].flat().map(d => deviceRow(d, { admin: true })))],
      !waiting.length && !byPerson.size && !r.withoutDevice?.length && h('p.muted', tr('No other device.')),
    ],
  ]);
}

// Whoever runs the instance: approved devices on or off, and whether a member's new device also waits for an admin.
// Turning them on shows first who would be left out (no approved device yet).
function settingsCard(card) {
  if (ui.devSettings === undefined) loadSettings();
  const s = ui.devSettings;
  if (s === false) return null;
  const turn = async on => {
    if (on) {
      const out = s.withoutDevice || [];
      const ok = await askConfirm(out.length
        ? tr('These people have no approved device yet: they will not be able to sign in until one of theirs is approved (an admin approves a code for them): {names}. This device is approved for you now.', { names: out.map(u => u.name || u.username).join(', ') })
        : tr('From now on only approved devices reach this server. This device is approved for you now.'),
      { title: tr('Turn on approved devices'), ok: tr('Turn on') });
      if (!ok) return;
    } else if (!await askConfirm(tr('Any device will be able to sign in again with just the password.'), { title: tr('Turn off approved devices'), ok: tr('Turn off'), danger: true })) return;
    actIf(async () => {
      const r = await withPassword(p => api('PATCH', '/admin/devices/settings', { enabled: on, ...p }));
      if (r) { ui.devSettings = { ...r, withoutDevice: people(r.withoutDevice) }; refresh(); }
      return r;
    }, on ? tr('Approved devices on') : tr('Approved devices off'));
  };
  const adminOk = on => act(async () => { const r = await api('PATCH', '/admin/devices/settings', { adminOk: on }); ui.devSettings = { ...r, withoutDevice: people(r.withoutDevice) }; });
  return card('set-dev-instance', tr('This server'), s == null ? [h('p.muted', tr('Loading…'))] : [
    s.forcedOff && h('p.warn', icon('help'), tr('Turned off by DEVICES=off in the server\'s environment: the switch below has no effect until it is removed.')),
    h('label.check-row',
      h('input', { type: 'checkbox', checked: !!s.enabled, disabled: !!s.forcedOff && !s.enabled, onchange: ev => { ev.target.checked = !!s.enabled; turn(!s.enabled); } }),
      h('span', h('b', tr('Only approved devices')), h('span.muted.dev-sub', tr('A password alone is not enough: every new device is approved from another device of its person, by an invite, or by an admin.')))),
    h('label.check-row',
      h('input', { type: 'checkbox', checked: !!s.adminOk, onchange: ev => adminOk(ev.target.checked) }),
      h('span', h('b', tr('Every new device also needs an admin\'s OK')), h('span.muted.dev-sub', tr('A member\'s new device stays waiting until an admin of their workspace approves it here.')))),
    s.enabled && s.withoutDevice?.length > 0 && h('p.muted', tr('Without an approved device now: {names}.', { names: s.withoutDevice.map(u => u.name || u.username).join(', ') })),
    h('p.muted', tr('From the server\'s terminal: organizer devices on | off | approve CODE USER.')),
  ]);
}
