// Agents: the bots of the workspace on a page of their own. On the left the bots (who is connected, who is answering),
// on the right the chosen one in tabs: its scheduled tasks, how it behaves, its tools, what it may do and see, its
// token. Scheduled tasks are prompts the bot runs by itself every so often or at a time of the day: its agent, on its
// computer, decides when (cli/lib/schedule.js) and answers in the task's channel.
import { h, icon, S, ui, api, act, render, fmtTime, userName, askConfirm, toast } from './core.js';
import { loadBots, addBot, agentOnline, botRows } from './views.js';
import { nextRun } from './schedule.js';
import { tr, trn, LOCALE } from './i18n.js';

const TABS = [['tasks', 'Tasks'], ['behaviour', 'Behaviour'], ['tools', 'Tools'], ['perms', 'Permissions'], ['token', 'Token']];
const ROWS = {
  behaviour: ['name', 'prompt', 'engine', 'claude'],
  tools: ['dirs', 'programs', 'web', 'mcp'],
  perms: ['callers', 'approvals', 'access', 'limits'],
  token: ['token'],
};
const who = b => b.name || b.username;
const initials = b => who(b).split(/[\s._-]+/).filter(Boolean).slice(0, 2).map(w => w[0].toUpperCase()).join('') || '?';

export function viewAgents(id, query = {}) {
  const D = S.data;
  if (!D.canManageBots && !D.canOwnBots) return h('div.view', h('div.empty', h('p', tr('Only whoever manages the agents, or may have bots of their own.'))));
  if (ui.bots == null || Date.now() - (ui.botsAt || 0) > 30e3) loadBots(); // the agents' state, fresh enough
  const bots = ui.bots || [];
  // Yours first, then the others' (who manages the agents sees them all), by owner.
  const mine = bots.filter(x => x.owner_id === D.me.id);
  const others = bots.filter(x => x.owner_id !== D.me.id)
    .sort((x, y) => userName(x.owner_id).localeCompare(userName(y.owner_id)) || who(x).localeCompare(who(y)));
  const b = bots.find(x => x.id === +id) || (!id && (mine[0] || others[0])) || null;
  const patch = (bot, fields, done) => act(async () => { await api('PATCH', `/admin/bots/${bot.id}`, fields); loadBots(); }, done && tr(done, { name: who(bot) }));
  const online = bots.filter(agentOnline);

  return h('div.view.agents-page',
    h('div.agents-grid', { class: b && id ? 'has-bot' : null },
      h('aside.agents-list',
        h('div.toolbar',
          h('button.btn.primary', { onclick: addBot }, icon('plus'), tr('Add a bot')),
          bots.length > 1 && h('button.btn.ghost', {
            onclick: () => { const pause = bots.some(x => !x.conf.paused); act(async () => { for (const x of bots) await api('PATCH', `/admin/bots/${x.id}`, { paused: pause }); loadBots(); }, pause ? tr('All the bots paused') : tr('All the bots active')); },
          }, bots.some(x => !x.conf.paused) ? tr('Pause all') : tr('Activate all'))),
        ui.bots == null ? h('p.muted', tr('Loading…'))
          : !bots.length ? h('div.empty', h('p', tr('No bots yet.')), h('p.muted', tr('A bot is an account for a program: mentioned in the chat, assigned an entry, it answers with its name through Claude Code, run by the agent on a computer of yours. Here you choose for each bot what it may do there; it applies from its next answer.')))
            : h('nav.agent-items',
              mine.length > 0 && others.length > 0 && h('div.agent-group', tr('Yours')),
              mine.map(x => botItem(D, x, x === b)),
              others.length > 0 && h('div.agent-group', { class: mine.length ? 'below' : null }, mine.length ? tr('Of the others') : tr('Of the workspace')),
              others.map(x => botItem(D, x, x === b, true))),
        connectHint(D, online)),
      b ? botDetail(D, b, query.tab || ui.agentTab || 'tasks', patch) : h('div.agent-detail.empty', h('p.muted', tr('Choose a bot on the left.')))));
}

function connectHint(D, online) {
  const hosts = [...new Set(online.map(b => b.agent.host).filter(Boolean))];
  return h('p.muted.agents-hint', online.length ? tr('Agent connected on {hosts}.', { hosts: hosts.join(', ') || '?' })
    : D.canManageBots ? tr('No agent connected. On the computer that runs Organizer: make agent (the first time, with the bot\'s token) or make agent-on.')
      : tr('No agent connected. On your computer, with Claude Code and the Organizer CLI (Settings → CLI and tokens): npm install -g @agentclientprotocol/claude-agent-acp once, then org agent add {url} (it asks for the bot\'s token) and org agent run, which stays on while the bot answers.', { url: location.origin }));
}

function botItem(D, b, on, owner = false) {
  const busy = (D.botsWorking || []).some(w => w.user_id === b.id && !w.done);
  const state = b.conf.paused ? 'paused' : agentOnline(b) ? 'on' : 'off';
  const tasks = (b.tasks || []).filter(t => t.active).length;
  return h('a.agent-item', { href: `#/agenti/${b.id}`, class: on ? 'on' : null, 'aria-current': on ? 'page' : null },
    h('span.agent-av', { class: [`av-${state}`, busy && 'busy'].filter(Boolean).join(' ') }, initials(b)),
    h('span.agent-item-t',
      h('b', who(b)),
      h('span.muted', [owner && tr('of {name}', { name: userName(b.owner_id) }),
        busy ? tr('answering…') : b.conf.paused ? tr('paused') : agentOnline(b) ? tr('connected on {host}', { host: b.agent.host || '?' }) : tr('agent not connected')].filter(Boolean).join(' · '))),
    tasks > 0 && h('span.count', { title: trn(tasks, '1 scheduled task', '{n} scheduled tasks') }, icon('clock'), tasks));
}

function botDetail(D, b, tab, patch) {
  const rows = botRows(D, b, patch);
  const a = b.agent;
  const on = agentOnline(b);
  const owner = b.owner_id && b.owner_id !== D.me.id ? tr('of {name}', { name: userName(b.owner_id) }) : null;
  const setTab = t => { ui.agentTab = t; location.hash = `#/agenti/${b.id}${t === 'tasks' ? '' : `?tab=${t}`}`; };
  return h('section.agent-detail',
    h('div.agent-d-head',
      h('a.icon-btn.agent-back', { href: '#/agenti', title: tr('Agents'), 'aria-label': tr('Back to the bots') }, icon('back')),
      h('span.agent-av.big', { class: `av-${b.conf.paused ? 'paused' : on ? 'on' : 'off'}` }, initials(b)),
      h('div.agent-d-t',
        h('h2', who(b), h('span.muted', ` @${b.username}`), owner && h('span.muted', ` · ${owner}`)),
        h('span.muted', on ? tr('agent connected on {host} · v{v} · {when}', { host: a.host || '?', v: a.version || '?', when: fmtTime(a.at) })
          : a ? tr('agent not connected (last contact {when})', { when: fmtTime(a.at) }) : tr('agent not connected'))),
      h('span.grow'),
      h('button.chip', { class: b.conf.paused ? null : 'on', onclick: () => patch(b, { paused: !b.conf.paused }, b.conf.paused ? '{name} active' : '{name} paused') },
        icon(b.conf.paused ? 'pause' : 'check'), b.conf.paused ? tr('Paused: it answers nothing') : tr('Active: it answers'))),
    h('div.seg.agent-tabs', { role: 'tablist' }, TABS.map(([k, l]) => h('button', {
      role: 'tab', 'aria-selected': String(k === tab), class: k === tab ? 'on' : null, onclick: () => setTab(k),
    }, tr(l), k === 'tasks' && (b.tasks || []).length > 0 && h('span.count', (b.tasks || []).length)))),
    h('div.agent-pane', tab === 'tasks' ? tasksPane(D, b) : (ROWS[tab] || ROWS.behaviour).map(k => rows[k])));
}

// ---------- scheduled tasks ----------
const DAY_NAMES = () => Array.from({ length: 7 }, (_, i) => new Date(2024, 0, 1 + i).toLocaleDateString(LOCALE, { weekday: 'short' }));
const UNITS = [[1, 'minutes'], [60, 'hours'], [1440, 'days']];

export function scheduleLabel(t) {
  if (t.kind === 'every') {
    const [u, name] = [...UNITS].reverse().find(([m]) => t.every % m === 0);
    const n = t.every / u;
    return { minutes: trn(n, 'Every minute', 'Every {n} minutes'), hours: trn(n, 'Every hour', 'Every {n} hours'), days: trn(n, 'Every day', 'Every {n} days') }[name];
  }
  const days = String(t.days);
  const names = DAY_NAMES();
  const which = days === '1234567' ? tr('Every day') : days === '12345' ? tr('Monday to Friday') : days === '67' ? tr('At the weekend') : [...days].map(d => names[+d - 1]).join(', ');
  return tr('{days} at {time}', { days: which, time: t.at });
}

const whenText = d => {
  if (!d) return '—';
  const today = new Date();
  const tomorrow = new Date(); tomorrow.setDate(today.getDate() + 1);
  const time = d.toLocaleTimeString(LOCALE, { hour: '2-digit', minute: '2-digit' });
  if (d.toDateString() === today.toDateString()) return tr('today at {time}', { time });
  if (d.toDateString() === tomorrow.toDateString()) return tr('tomorrow at {time}', { time });
  return d.toLocaleString(LOCALE, { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
};

// Channels where the bot may write (everyone's, or those it is a member of with writing; not private chats).
const channelsFor = (D, b) => (D.chatChannels || []).filter(c => !c.direct && (c.everyone || (c.members || []).some(m => m.user_id === b.id && m.can_write)));

const STATUS = { ok: ['check', 'done||task run'], error: ['x', 'ended with an error'], skipped: ['pause', 'skipped'], running: ['clock', 'running…'] };

function tasksPane(D, b) {
  const tasks = (b.tasks || []).slice().sort((x, y) => (nextRun(x)?.getTime() ?? Infinity) - (nextRun(y)?.getTime() ?? Infinity));
  const ed = ui.taskEdit?.bot === b.id ? ui.taskEdit : null;
  const edit = t => {
    const ch = channelsFor(D, b);
    ui.taskEdit = t ? { bot: b.id, id: t.id, title: t.title, prompt: t.prompt, kind: t.kind, every: t.every || 60, at: t.at || '08:00', days: t.days, channel_id: t.channel_id ?? '', active: !!t.active }
      : { bot: b.id, id: null, title: '', prompt: '', kind: 'daily', every: 60, at: '08:00', days: '12345', channel_id: '', active: true };
    render();
  };
  const run = t => act(async () => { await api('POST', `/admin/bot-tasks/${t.id}/run`); loadBots(); }, agentOnline(b) ? tr('{name} runs it within a minute', { name: who(b) }) : tr('It runs as soon as the agent of {name} connects', { name: who(b) }));
  const toggle = t => act(async () => { await api('PATCH', `/admin/bot-tasks/${t.id}`, { active: !t.active }); loadBots(); });
  const del = async t => {
    if (!await askConfirm(tr('Delete the task "{title}"?', { title: t.title }), { ok: tr('Delete'), danger: true })) return;
    act(async () => { await api('DELETE', `/admin/bot-tasks/${t.id}`); loadBots(); });
  };
  return [
    h('div.toolbar',
      h('button.btn', { onclick: () => edit(null), disabled: !!(ed && !ed.id) }, icon('plus'), tr('New task')),
      h('span.grow'),
      h('span.muted', tr('Times are those of the computer that runs the agent.'))),
    ed && !ed.id && taskEditor(D, b, ed),
    !tasks.length && !ed ? h('div.empty',
      h('p', tr('No scheduled tasks.')),
      h('p.muted', tr('A task is something {name} does by itself, every so often or at a time of the day, explained like a message. For example: "Every morning: the todos due today of the lab, in two lines", "Every Friday at 17: what changed in the inventory this week", "Every hour: mails awaiting a reply for more than 3 days".', { name: who(b) })))
      : h('div.task-list', tasks.map(t => (ed?.id === t.id ? taskEditor(D, b, ed) : (() => {
        const next = nextRun(t);
        const [ic, label] = STATUS[t.last_status] || [];
        const ch = (D.chatChannels || []).find(c => c.id === t.channel_id && !c.direct);
        return h('div.task', { class: t.active ? null : 'off' },
          h('div.task-main',
            h('div.task-t', h('b', t.title), !t.active && h('span.chip.sm', tr('off'))),
            h('div.task-when', icon('clock'), scheduleLabel(t), h('span.muted', ch ? ` · #${ch.name}` : ` · ${tr('private chat with {name}', { name: userName(t.created_by) })}`)),
            h('p.task-p', t.prompt),
            h('div.task-meta.muted',
              t.active && h('span', tr('next: {when}', { when: whenText(next) })),
              t.last_run_at && h('span', { class: t.last_status === 'error' ? 'err' : null }, icon(ic || 'clock'), ` ${tr(label || 'ran')} ${fmtTime(t.last_run_at)}`),
              t.run_now && h('span', tr('requested now')))),
          h('div.task-a',
            h('button.btn.sm', { onclick: () => run(t), title: tr('Run it now, once') }, icon('play'), tr('Run now')),
            h('label.check-row', h('input', { type: 'checkbox', checked: !!t.active, onchange: () => toggle(t) }), h('span', tr('Active||task'))),
            h('button.icon-btn', { title: tr('Change'), onclick: () => edit(t) }, icon('edit')),
            h('button.icon-btn', { title: tr('Delete'), onclick: () => del(t) }, icon('trash'))));
      })()))),
  ];
}

function taskEditor(D, b, ed) {
  const channels = channelsFor(D, b);
  const unit = [...UNITS].reverse().find(([m]) => ed.every % m === 0) || UNITS[0];
  const set = (k, v, redraw = false) => { ed[k] = v; if (redraw) render(); };
  const names = DAY_NAMES();
  const save = () => {
    if (!ed.title.trim() || !ed.prompt.trim()) return toast(tr('The task needs a name and what to do'), { err: true });
    const body = { title: ed.title.trim(), prompt: ed.prompt, kind: ed.kind, channel_id: ed.channel_id === '' ? null : +ed.channel_id, active: ed.active };
    if (ed.kind === 'every') body.every = ed.every;
    else Object.assign(body, { at: ed.at, days: ed.days });
    act(async () => {
      await api(ed.id ? 'PATCH' : 'POST', ed.id ? `/admin/bot-tasks/${ed.id}` : `/admin/bots/${b.id}/tasks`, body);
      ui.taskEdit = null;
      loadBots();
    }, ed.id ? tr('Task saved') : tr('Task "{title}" scheduled', { title: body.title }));
  };
  return h('div.task-ed',
    h('label.f', h('span', tr('Name')), h('input', { value: ed.title, maxlength: 120, placeholder: tr('e.g. Morning summary'), 'data-fk': `task-t-${ed.id || 'new'}`, oninput: ev => set('title', ev.target.value) })),
    h('label.f', h('span', tr('What to do (a prompt, like a message to {name})', { name: who(b) })), h('textarea', {
      rows: 4, value: ed.prompt, maxlength: 4000, 'data-fk': `task-p-${ed.id || 'new'}`,
      placeholder: tr('e.g. Look at the todos of @lab due today or late and write them in two lines; if there are none, write nothing.'),
      oninput: ev => set('prompt', ev.target.value),
    })),
    h('div.task-ed-row',
      h('div.seg', [['daily', tr('At a time')], ['every', tr('Every…')]].map(([k, l]) => h('button', { type: 'button', class: ed.kind === k ? 'on' : null, onclick: () => set('kind', k, true) }, l))),
      ed.kind === 'every' ? h('span.task-every',
        h('input', { type: 'number', min: 1, value: ed.every / unit[0], 'aria-label': tr('How many'), onchange: ev => set('every', Math.max(1, Math.round(+ev.target.value || 1)) * unit[0], true) }),
        h('select.sm', { 'aria-label': tr('Unit'), onchange: ev => set('every', Math.max(1, Math.round(ed.every / unit[0])) * +ev.target.value, true) },
          UNITS.map(([m, n]) => h('option', { value: m, selected: m === unit[0] }, { minutes: tr('minutes'), hours: tr('hours'), days: tr('days') }[n]))))
        : h('span.task-daily',
          h('input', { type: 'time', value: ed.at, 'aria-label': tr('Time'), onchange: ev => set('at', ev.target.value, true) }),
          h('span.task-days', names.map((n, i) => {
            const d = String(i + 1);
            const on = ed.days.includes(d);
            return h('button.chip.sm', { type: 'button', class: on ? 'on' : null, 'aria-pressed': String(on),
              onclick: () => set('days', on ? ed.days.replace(d, '') : [...ed.days, d].sort().join(''), true) }, n);
          })))),
    h('label.f', h('span', tr('Where it reports')), h('select', { onchange: ev => set('channel_id', ev.target.value) },
      h('option', { value: '', selected: ed.channel_id === '' }, tr('Private chat with {name}', { name: userName(ed.id ? (b.tasks || []).find(t => t.id === ed.id)?.created_by : D.me.id) })),
      channels.map(c => h('option', { value: c.id, selected: String(c.id) === String(ed.channel_id) }, `#${c.name}`)))),
    ed.channel_id !== '' && h('p.muted', tr('{name} needs to be able to write there: add it to the channel first.', { name: who(b) })),
    h('div.toolbar',
      h('label.check-row', h('input', { type: 'checkbox', checked: ed.active, onchange: ev => set('active', ev.target.checked) }), h('span', tr('Active||task'))),
      h('span.grow'),
      h('button.btn.ghost', { onclick: () => { ui.taskEdit = null; render(); } }, tr('Cancel')),
      h('button.btn.primary', { onclick: save }, ed.id ? tr('Save') : tr('Schedule'))));
}
