// Workspace chat with channels: messages between members, with links to projects, items, documents, entries and
// contacts (autocomplete with @ # + and "[["). Each channel has its own people (or belongs to everyone); whoever
// manages channels (admin or "channels" permission) creates them, renames them, picks who reads and who writes.
// The last 100 messages of each channel arrive with /api/sync, earlier ones on request.
import { h, icon, S, ui, api, act, render, userName, botTag, chatText, fmtTime, fmtLongDay, localDay, can, save, load, askConfirm, hue, autosize, toast, notice } from './core.js';
import { tr, trn } from './i18n.js';

const GROUP_MS = 5 * 60e3; // close messages from the same person: a single header
const older = new Map();   // channel → messages loaded with "Earlier messages" (not in the synced data)
const olderDone = new Set();
const newFrom = new Map(); // channel → last message read when it was opened: "New messages" goes after it
let stick = true;          // the list stays at the bottom until it is scrolled up
let scrollTop = 0;
let fromBottom = null;     // after loading earlier ones: stays on the message being read
ui.chatChannel ??= load('org.chatChannel', null);

const myChannels = D => D.chatChannels.filter(c => c.member);
// A private chat (direct): the other one of the two; its name is the other's name.
const otherOf = (c, D) => c.members.find(m => m.user_id !== D.me.id)?.user_id;
export const chanName = (c, D) => (c.direct ? userName(otherOf(c, D)) : c.name);
// "#general" for a channel, "Marco" for a private chat.
const chanRef = (c, D) => (c.direct ? chanName(c, D) : `#${c.name}`);
// The open channel: the chosen one, if one is still in it, otherwise the first.
export function currentChannel(D) {
  const mine = myChannels(D);
  return mine.find(c => c.id === ui.chatChannel) || mine[0] || null;
}

function openChannel(id) {
  ui.chatChannel = id;
  ui.chanEdit = null;
  save('org.chatChannel', id);
  stick = true;
  newFrom.clear();
  render();
}

// Everything visible is read (if the window is in the foreground).
function markRead(D, c, msgs) {
  const last = msgs.at(-1)?.id || 0;
  if (document.visibilityState !== 'visible' || last <= c.read_id) return;
  D.chatUnread = Math.max(0, D.chatUnread - c.unread);
  c.read_id = last;
  c.unread = 0;
  api('POST', '/chat/read', { id: last, channel: c.id }).catch(() => {});
  queueMicrotask(render); // updates the number on the badges
}

// Slash commands, typed at the start of a message (with suggestions, autocomplete.js). /new goes to the bot as part of
// the message (its agent starts the conversation again); the others are done here and send nothing.
export const CHAT_COMMANDS = [
  { name: 'new', args: '+bot [text]', help: 'Start a new conversation with a bot: it forgets what was said' },
  { name: 'stop', args: '', help: 'Stop the bots answering in this channel' },
  { name: 'mute', args: '', help: 'Notifications of this channel only when you are mentioned' },
  { name: 'unmute', args: '', help: 'Notifications of this channel for every message' },
  { name: 'help', args: '', help: 'The chat commands' },
];

// Who answers for a bot: who manages the agents, or whoever made it (a bot of their own).
const runsBot = id => S.data.canManageBots || S.data.userById.get(id)?.bot_owner === S.data.me.id;

// The bots that may be meant in a channel: its members (in a channel for everyone, all the workspace's bots).
const botsOf = c => S.data.users.filter(u => u.bot && u.member && (c.everyone || c.members.some(m => m.user_id === u.id)));

// A slash command: the text to send instead (/new), or null when it was done here (or refused).
async function slash(text, c) {
  const [, name] = text.match(/^\/([a-z]+)(?=\s|$)/i) || [];
  const cmd = name && CHAT_COMMANDS.find(x => x.name === name.toLowerCase());
  if (!cmd) {
    toast(tr('Unknown command /{name}: /help lists them', { name }), { err: true });
    return null;
  }
  const D = S.data;
  if (cmd.name === 'new') {
    if (/(^|\s)\+[\p{L}\d_.-]+/u.test(text)) return text;
    const bots = botsOf(c);
    if (bots.length === 1) return `${text.replace(/^\/new\b/i, `/new +${bots[0].username}`)}`;
    toast(bots.length ? tr('Which bot? /new +name') : tr('No bot in #{name}', { name: c.name }), { err: true });
    return null;
  }
  if (cmd.name === 'stop') {
    const busy = (D.botsWorking || []).filter(b => b.channel === c.id && !b.done && !b.stopped && (b.for === D.me.id || runsBot(b.user_id)));
    if (!busy.length) toast(tr('No bot is answering here'));
    for (const b of busy) await act(() => api('POST', `/bots/${b.user_id}/stop`), tr('{bot} stopped', { bot: userName(b.user_id) }));
    return null;
  }
  if (cmd.name === 'mute' || cmd.name === 'unmute') {
    const muted = cmd.name === 'mute';
    await act(() => api('POST', `/chat/channels/${c.id}/mute`, { muted }), muted ? tr('#{name} muted: notifications only when you are mentioned', { name: c.name }) : tr('#{name}: notifications for every message', { name: c.name }));
    return null;
  }
  notice(CHAT_COMMANDS.map(x => `/${x.name}${x.args ? ` ${x.args}` : ''}: ${tr(x.help)}`).join('\n'), { title: tr('Chat commands') });
  return null;
}

async function send(ta, c) {
  let text = ta.value.trim();
  if (!text) return;
  // A command (/word at the start; /Users/x or /etc are text).
  if (/^\/[a-z]+(?=\s|$)/i.test(text)) {
    const out = await slash(text, c);
    if (out === null) {
      if (!/^\/new\b/i.test(text)) { ta.value = ''; ui.chatDraft = ''; ta.closest('.chat-box')?.classList.remove('has'); autosize(ta); }
      return;
    }
    text = out;
  }
  ta.value = '';
  ui.chatDraft = '';
  ta.closest('.chat-box')?.classList.remove('has');
  autosize(ta);
  stick = true;
  newFrom.delete(c.id);
  const ok = await act(() => api('POST', '/chat', { text, channel: c.id }).then(() => true));
  if (!ok) {
    ta.value = text;
    ui.chatDraft = text;
    ta.closest('.chat-box')?.classList.add('has');
    autosize(ta);
  }
}

async function loadOlder(c, first) {
  const list = await act(() => api('GET', `/chat?channel=${c.id}&before=${first}&limit=100`));
  if (!list) return;
  if (list.length < 100) olderDone.add(c.id);
  older.set(c.id, [...list, ...(older.get(c.id) || [])]);
  const el = document.querySelector('.chat-list');
  if (el) fromBottom = el.scrollHeight - el.scrollTop;
  stick = false;
  render();
}

// Initials on a colour of the person's own (from the username, the same everywhere); a bot has the bot's icon.
function avatar(id) {
  const u = S.data.userById.get(id);
  const name = u ? u.name || u.username : '';
  const initials = name.split(/\s+/).filter(Boolean).slice(0, 2).map(w => [...w][0].toUpperCase()).join('');
  return h('span.av', { style: `--h:${hue(u?.username || '')}`, 'aria-hidden': 'true' }, u?.bot ? icon('bot') : initials || '?');
}

function editBox(m) {
  const done = ev => {
    const text = ev.target.value.trim();
    ui.chatEdit = null;
    if (text && text !== m.text) act(() => api('PATCH', `/chat/${m.id}`, { text }));
    else render();
  };
  return h('textarea.chat-edit', {
    value: m.text, rows: 1, 'data-fk': `chat-edit-${m.id}`, 'data-ac': 'chat', 'data-ac-only': '@#+', 'aria-label': tr('Edit the message'),
    oninput: autosize,
    onkeydown: ev => {
      if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); ev.target.blur(); }
      if (ev.key === 'Escape') { ev.preventDefault(); ev.stopPropagation(); ui.chatEdit = null; render(); }
    },
    onblur: done,
  });
}

// A message: with its avatar and the name when it opens a group (head), otherwise only the text, the time in the
// margin when hovered. Edit (own messages) and delete appear on hover.
function message(m, D, head, canWrite) {
  const mine = m.user_id === D.me.id;
  const editing = ui.chatEdit === m.id;
  const canDelete = mine || D.me.is_admin || D.canManageChannels;
  const time = fmtTime(m.created_at).split(' ').pop();
  const bubbles = ui.chatStyle === 'bubbles'; // the time sits in the bubble's corner instead of the header
  return h('div.msg', { class: [mine && 'mine', head && 'first'].filter(Boolean).join(' ') || null, 'data-id': m.id },
    head ? avatar(m.user_id) : h('span.msg-when', { 'aria-hidden': 'true' }, time),
    h('div.msg-b',
      head && h('div.msg-h', h('b', userName(m.user_id)), botTag(m.user_id), h('span.muted', time)),
      editing ? editBox(m) : h('div.msg-t', chatText(m.text), m.edited_at && h('span.muted.msg-ed', { title: tr('edited {when}', { when: fmtTime(m.edited_at) }) }, ` (${tr('edited')})`),
        bubbles && h('span.msg-tm', time))),
    !editing && canDelete && canWrite && h('div.msg-a',
      mine && h('button.icon-btn.sm', { title: tr('Edit'), 'aria-label': tr('Edit'), onclick: () => { ui.chatEdit = m.id; render(); } }, icon('edit')),
      h('button.icon-btn.sm', {
        title: tr('Delete'), 'aria-label': tr('Delete'),
        onclick: async () => { if (await askConfirm(tr('Delete the message?'), { ok: tr('Delete'), danger: true })) act(() => api('DELETE', `/chat/${m.id}`)); },
      }, icon('trash'))));
}

// Who is in the channel, briefly.
function whoText(c, D) {
  if (c.everyone) return tr('all the workspace members');
  const ro = c.members.filter(m => !m.can_write).length;
  return `${trn(c.members.length, '1 person', '{n} people')}${ro ? `, ${tr('{n} read-only', { n: ro })}` : ''}`
    + (c.members.length <= 4 ? `: ${c.members.map(m => userName(m.user_id)).join(', ')}` : '');
}

// ---------- managing a channel ----------
// Name, "all members" or person by person: out, reads, writes.
function channelEditor(D, c) {
  const isNew = !c;
  const draft = ui.chanDraft ??= {
    name: c?.name || '', everyone: c ? !!c.everyone : false,
    members: Object.fromEntries((c?.members || []).map(m => [m.user_id, m.can_write ? 'write' : 'read'])),
  };
  const set = (k, v) => { draft[k] = v; render(); };
  const close = () => { ui.chanEdit = null; ui.chanDraft = null; render(); };
  const saveIt = () => {
    const body = {
      name: draft.name.trim(), everyone: draft.everyone,
      members: Object.entries(draft.members).filter(([, l]) => l !== 'none').map(([id, l]) => ({ user_id: +id, can_write: l === 'write' })),
    };
    act(async () => {
      const r = await api(isNew ? 'POST' : 'PATCH', isNew ? '/chat/channels' : `/chat/channels/${c.id}`, body);
      ui.chanEdit = null;
      ui.chanDraft = null;
      if (isNew) openChannel(r.id);
    }, isNew ? tr('#{name} created', { name: body.name }) : tr('Channel updated'));
  };
  return h('form.chan-ed', { onsubmit: ev => { ev.preventDefault(); saveIt(); }, 'aria-label': isNew ? tr('New channel') : tr('Manage #{name}', { name: c.name }) },
    h('div.chan-ed-h', h('b', isNew ? tr('New channel') : tr('Manage #{name}', { name: c.name })), h('span.grow'),
      h('button.icon-btn.sm', { type: 'button', title: tr('Close'), 'aria-label': tr('Close'), onclick: close }, icon('x'))),
    h('label.f', h('span', tr('Name')), h('input', { value: draft.name, required: true, placeholder: tr('e.g. workshop, suppliers'), 'data-fk': 'chan-name', oninput: ev => { draft.name = ev.target.value; } })),
    h('label.check-row', h('input', { type: 'checkbox', checked: draft.everyone, onchange: ev => set('everyone', ev.target.checked) }),
      h('b', tr('All the workspace members')), h('span.muted', tr(' read and write, also whoever joins later'))),
    !draft.everyone && h('table.chan-who',
      h('thead', h('tr', h('th', tr('Person')), h('th', tr('Out')), h('th', tr('Reads')), h('th', tr('Writes')))),
      h('tbody', D.members.map(u => h('tr',
        h('th', u.name || u.username, u.id === D.me.id && h('span.muted', ` (${tr('you')})`)),
        ['none', 'read', 'write'].map(l => h('td', h('input', {
          type: 'radio', name: `who-${u.id}`, 'aria-label': `${u.name || u.username}: ${{ none: tr('out'), read: tr('reads'), write: tr('writes') }[l]}`,
          checked: (draft.members[u.id] || 'none') === l, onchange: () => { draft.members[u.id] = l; },
        }))))))),
    h('div.toolbar',
      h('button.btn.primary', { type: 'submit' }, isNew ? tr('Create channel') : tr('Save')),
      h('button.btn.ghost', { type: 'button', onclick: close }, tr('Cancel')),
      h('span.grow'),
      !isNew && h('button.btn.sm.danger', {
        type: 'button',
        onclick: async () => {
          if (!await askConfirm(tr('Delete #{name}? Its messages will no longer be visible.', { name: c.name }), { ok: tr('Delete'), danger: true })) return;
          act(async () => { await api('DELETE', `/chat/channels/${c.id}`); close(); }, tr('#{name} deleted', { name: c.name }));
        },
      }, icon('trash'), tr('Delete'))));
}

// The private chats: one per person of the workspace and per bot of one's own, made the first time it is opened.
function privateList(D, cur) {
  const dms = D.chatChannels.filter(c => c.direct && c.member);
  const dmWith = u => dms.find(c => otherOf(c, D) === u.id);
  const people = D.members.filter(u => u.id !== D.me.id && (!u.bot || u.bot_owner === D.me.id))
    .sort((a, b) => (b.bot && b.bot_owner === D.me.id) - (a.bot && a.bot_owner === D.me.id) || (a.name || a.username).localeCompare(b.name || b.username));
  if (!people.length) return null;
  const open = u => {
    const c = dmWith(u);
    if (c) return openChannel(c.id);
    act(async () => { const r = await api('POST', '/chat/direct', { user_id: u.id }); openChannel(r.id); });
  };
  return [h('div.chans-h.priv', h('span', tr('Private'))), people.map(u => {
    const c = dmWith(u);
    return h('button.chan.dm', {
      class: [c && c.id === cur?.id && 'on', c?.unread > 0 && 'unread'].filter(Boolean).join(' ') || null,
      'aria-current': c && c.id === cur?.id ? 'true' : null,
      onclick: () => open(u), title: u.bot ? tr('Your bot {name}: it writes to you here', { name: u.name || u.username }) : tr('Private chat with {name}', { name: u.name || u.username }),
    }, h('span.dm-av', { style: `--h:${hue(u.username)}` }, u.bot ? icon('bot') : (u.name || u.username)[0].toUpperCase()),
    h('span.chan-n', u.name || u.username), !!u.bot && botTag(u.id),
    c?.muted ? h('span.chan-i', { title: tr('Muted: notifications only when you are mentioned') }, icon('bell-off')) : null, c?.unread > 0 && h('span.badge', c.unread));
  })];
}

function channelList(D, cur) {
  const mine = myChannels(D).filter(c => !c.direct);
  const others = D.canManageChannels ? D.chatChannels.filter(c => !c.member) : [];
  const item = c => h('button.chan', {
    class: [c.id === cur?.id && 'on', c.unread > 0 && 'unread'].filter(Boolean).join(' ') || null,
    'aria-current': c.id === cur?.id ? 'true' : null,
    onclick: () => openChannel(c.id), title: whoText(c, D),
  }, icon('hash'), h('span.chan-n', c.name), !c.can_write && h('span.chan-i', { title: tr('Read-only') }, icon('lock')),
  c.muted ? h('span.chan-i', { title: tr('Muted: notifications only when you are mentioned') }, icon('bell-off')) : null, c.unread > 0 && h('span.badge', c.unread));
  return h('nav.chans', { 'aria-label': tr('Channels') },
    h('div.chans-h', h('span', tr('Channels')),
      D.canManageChannels && h('button.icon-btn.sm', { title: tr('New channel'), 'aria-label': tr('New channel'), onclick: () => { ui.chanEdit = 'new'; ui.chanDraft = null; render(); } }, icon('plus'))),
    mine.map(item),
    others.length > 0 && [h('div.chans-h.sub', tr('Not in')), others.map(c => h('button.chan.out', {
      onclick: () => { ui.chanEdit = c.id; ui.chanDraft = null; render(); }, title: tr('Manage'),
    }, icon('hash'), h('span.chan-n', c.name)))],
    privateList(D, cur));
}

export function viewChat(_id, query = {}) {
  const D = S.data;
  // Coming from another page (the class is put after the first render): the "New messages" marks start over.
  if (!document.body.classList.contains('chat-page')) newFrom.clear();
  // #/chat?c=ID (from notifications): opens that channel.
  if (query.c && +query.c !== ui.chatChannel && D.chatChannels.some(c => c.id === +query.c && c.member)) {
    ui.chatChannel = +query.c;
    save('org.chatChannel', ui.chatChannel);
    stick = true;
    newFrom.clear();
  }
  const cur = currentChannel(D);
  const editing = ui.chanEdit === 'new' ? channelEditor(D, null)
    : ui.chanEdit ? channelEditor(D, D.chatChannels.find(c => c.id === ui.chanEdit)) : null;
  if (!cur) {
    return h('div.view.chat',
      h('div.chat-cols', channelList(D, null),
        h('div.chat-main', editing || h('div.empty', h('p', tr('You are not in any channel.')),
          h('p', D.canManageChannels ? tr('Create a channel with +.') : tr('Ask whoever manages the channels to add you.'))))));
  }
  const synced = D.chat.filter(m => m.channel_id === cur.id);
  const ids = new Set(synced.map(m => m.id));
  const msgs = [...(older.get(cur.id) || []).filter(m => !ids.has(m.id) && m.id < (synced[0]?.id ?? Infinity)), ...synced];
  const canWrite = !!cur.can_write && can('chat', 'write');
  // Opened with unread messages: a mark before the first one, until the channel is changed or something is sent.
  if (cur.unread > 0 && !newFrom.has(cur.id)) newFrom.set(cur.id, cur.read_id);
  const nf = newFrom.get(cur.id);

  const rows = [];
  let prev = null;
  for (const m of msgs) {
    const day = localDay(m.created_at);
    if (!prev || localDay(prev.created_at) !== day) rows.push(h('div.chat-day', h('span', fmtLongDay(day))));
    const fresh = nf != null && prev && prev.id <= nf && m.id > nf;
    if (fresh) rows.push(h('div.chat-day.new', h('span', tr('New messages'))));
    const head = fresh || !prev || prev.user_id !== m.user_id || localDay(prev.created_at) !== day
      || Date.parse(m.created_at) - Date.parse(prev.created_at) > GROUP_MS;
    rows.push(message(m, D, head, canWrite));
    prev = m;
  }

  const list = h('div.chat-list', {
    role: 'log', 'aria-label': tr('Messages of {name}', { name: chanRef(cur, D) }),
    onscroll: ev => {
      const el = ev.target;
      scrollTop = el.scrollTop;
      stick = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
      el.parentNode.classList.toggle('away', !stick);
    },
  },
  synced.length >= 100 && !olderDone.has(cur.id) && h('button.btn.sm.ghost.chat-older', { onclick: () => loadOlder(cur, msgs[0].id) }, tr('Earlier messages')),
  msgs.length ? rows : h('div.empty',
    h('p', cur.direct ? tr('No messages with {name} yet.', { name: chanName(cur, D) }) : tr('No messages in #{name}.', { name: cur.name })),
    h('p', tr('In a message '), h('code.k', '@project'), ' ', h('code.k', '#CODE'), ' ', h('code.k', '+person'),
      tr(' and '), h('code.k', '[['), tr(' to link a document, an entry or a contact: they become links.'))));
  // Scrolled up: a button to get back to the latest messages (shown by the .away class, see onscroll).
  const body = h('div.chat-body', list,
    h('button.chat-jump', {
      type: 'button', title: tr('Latest messages'), 'aria-label': tr('Latest messages'),
      onclick: () => { stick = true; list.scrollTop = list.scrollHeight; body.classList.remove('away'); markRead(D, cur, msgs); },
    }, icon('up')));

  const input = h('textarea.chat-in', {
    rows: 1, value: ui.chatDraft, 'aria-label': tr('Message in {name}', { name: chanRef(cur, D) }),
    // On a phone the short one: the long placeholder would wrap and make the box two lines tall.
    placeholder: matchMedia('(max-width: 899px)').matches ? tr('Message in {name}…', { name: chanRef(cur, D) }) : tr('Message in {name}… (@ # + and [[ to link)', { name: chanRef(cur, D) }),
    'data-fk': 'chat-in', 'data-ac': 'chat', 'data-ac-only': '@#+', enterkeyhint: 'send',
    oninput: ev => { ui.chatDraft = ev.target.value; autosize(ev); box.classList.toggle('has', !!ev.target.value.trim()); },
    onkeydown: ev => {
      if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) {
        ev.preventDefault();
        send(ev.target, cur);
      }
    },
  });
  const box = h('div.chat-box', { class: ui.chatDraft?.trim() ? 'has' : null }, input,
    h('button.chat-send', { type: 'button', title: tr('Send (Enter; Shift+Enter for a new line)'), 'aria-label': tr('Send'), onclick: () => send(input, cur) }, icon('send')));

  // Once the view is in the page: reading position and read messages.
  queueMicrotask(() => {
    if (!list.isConnected) return;
    if (fromBottom != null) list.scrollTop = list.scrollHeight - fromBottom;
    else list.scrollTop = stick ? list.scrollHeight : scrollTop;
    fromBottom = null;
    body.classList.toggle('away', !stick);
    if (stick) markRead(D, cur, msgs);
  });

  return h('div.view.chat',
    h('div.chat-cols',
      channelList(D, cur),
      // Rows (one under the other) or bubbles: a choice of this device, Settings → Appearance.
      h('div.chat-main', { class: ui.chatStyle === 'bubbles' ? 'bubbles' : null },
        h('div.chat-h', icon(cur.direct ? (S.data.userById.get(otherOf(cur, D))?.bot ? 'bot' : 'user') : 'hash'), h('b.chat-h-n', chanName(cur, D)),
          h('span.muted.chat-h-who', cur.direct ? tr('private: only the two of you') : whoText(cur, D)),
          // Muted: no notification for every message, only when you are mentioned (+person).
          h('button.icon-btn', {
            class: cur.muted ? 'on' : null, 'aria-pressed': String(!!cur.muted),
            title: cur.muted ? tr('Muted: notifications only when you are mentioned') : tr('Mute: notifications only when you are mentioned'),
            'aria-label': cur.muted ? tr('Muted') : tr('Mute'),
            onclick: () => act(() => api('POST', `/chat/channels/${cur.id}/mute`, { muted: !cur.muted }), cur.muted ? tr('#{name}: notifications for every message', { name: cur.name }) : tr('#{name} muted: notifications only when you are mentioned', { name: cur.name })),
          }, icon(cur.muted ? 'bell-off' : 'bell')),
          D.canManageChannels && !cur.direct && h('button.icon-btn', { title: tr('Manage'), 'aria-label': tr('Manage'), onclick: () => { ui.chanEdit = cur.id; ui.chanDraft = null; render(); } }, icon('settings'))),
        editing,
        body,
        // The bots at work here, and what they ask (botAsks, botLive).
        h('div.chat-bots', botLive((D.botsWorking || []).filter(b => b.channel === cur.id)), botAsks((D.botApprovals || []).filter(a => a.channel === cur.id))),
        // Whoever can only read the channel has no bar to write.
        canWrite
          ? h('div.chat-bar', box)
          : h('p.muted.chat-ro', icon('lock'), ' ', tr('In {name} you can only read.', { name: chanRef(cur, D) })))));
}

// ---------- bots: approvals and answers in progress ----------
// What a bot asks before doing (Settings → Agents → Approvals): to whoever asked it and to whoever manages the agents,
// here in the channel and in the panel of the connection dot. Allow (this once), Always (remembered for the bot:
// only who manages the agents), Deny. Unanswered for 4 minutes it is a no.
const since = iso => {
  const s = Math.max(0, Math.round((Date.now() - Date.parse(iso)) / 1000));
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`;
};
export function botAsks(list) {
  const D = S.data;
  const answer = (a, decision) => act(() => api('POST', `/bots/approvals/${a.id}`, { decision }),
    decision === 'deny' ? tr('Denied') : decision === 'always' ? tr('Allowed for good') : tr('Allowed'));
  return list.map(a => h('div.bot-ask', { role: 'group', 'aria-label': tr('{bot} asks for approval', { bot: userName(a.bot) }) },
    h('div.bot-ask-h', icon('lock'), h('b', userName(a.bot)), h('span', tr('asks to run')),
      h('span.muted.bot-ask-t', [a.for && a.for !== D.me.id ? tr('for {name}', { name: userName(a.for) }) : null, since(a.created)].filter(Boolean).join(' · '))),
    h('code.bot-ask-what', a.what),
    h('div.bot-ask-b',
      h('button.btn.sm', { onclick: () => answer(a, 'allow') }, icon('check'), tr('Allow')),
      runsBot(a.bot) && a.key && h('button.btn.sm.ghost', { title: tr('From now on {key} runs without asking (Settings → Agents)', { key: a.key }), onclick: () => answer(a, 'always') }, tr('Always allow')),
      h('button.btn.sm.ghost.danger', { onclick: () => answer(a, 'deny') }, icon('x'), tr('Deny')))));
}

// A bot answering: who, for how long, and Stop (for whoever asked it and whoever manages the agents).
export function botLive(list) {
  const D = S.data;
  return list.filter(b => !b.done).map(b => h('div.bot-live',
    h('span.bot-live-dot'), h('b', userName(b.user_id)), h('span.muted', b.stopped ? tr('stopping…') : tr('is answering · {time}', { time: since(b.started) })),
    !b.stopped && (b.for === D.me.id || runsBot(b.user_id)) && h('button.btn.sm.ghost', {
      onclick: () => act(() => api('POST', `/bots/${b.user_id}/stop`), tr('{bot} stopped', { bot: userName(b.user_id) })),
    }, icon('pause'), tr('Stop'))));
}
