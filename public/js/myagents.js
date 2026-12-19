// Agents (the design: docs/design/AGENTS.md, the API: docs/API.md "Agents"). Every person makes their own
// agents and connects them from wherever they run (Claude Code, Codex, a script) with the agent's token; Organizer
// does not run them, it is where they meet the work. This page, #/agenti:
//   - on the left one's agents (connected, working, paused), the board with all of one's tasks, what waits for one's
//     answer (approvals of one's agents, links other people ask one to accept) and, for the workspace's admins, every
//     agent of the workspace (All agents) and the workspace rules (the ceiling every agent stays under);
//   - on the right the chosen agent in tabs: its tasks (agenttasks.js), what it may do (its policy), whom it talks
//     with (links), how to connect it (token and the config to paste), what it did (its log).
import { h, icon, S, ui, api, act, render, fmtTime, userName, askConfirm, askFields, toast, copy, popSep } from './core.js';
import { AREAS } from './perms.js';
import { tr, trn } from './i18n.js';
import { tasksPane, taskPage, boardCounts, runList } from './agenttasks.js';

export const agentName = a => (a ? a.name || a.username : '—');
const initials = a => agentName(a).split(/[\s._-]+/).filter(Boolean).slice(0, 2).map(w => w[0].toUpperCase()).join('') || '?';
export const myAgents = D => D.agents.filter(a => a.owner_id === D.me.id);
export const agentById = (D, id) => D.agents.find(a => a.id === id) || null;

// Who the agent talks to, who runs it: the labels of the vendors (free text on the server; these have a ready config).
export const VENDORS = { claude: 'Claude Code', codex: 'Codex', qwen: 'Qwen Code', gemini: 'Gemini CLI', script: tr('A script') };

// ---------- the agents in full (with their tokens: when they were last used) ----------
// /api/sync has the agents without tokens; GET /api/agents has them, read again when the data changes.
const ONLINE_MS = 10 * 60e3; // a token used in the last 10 minutes: connected
function full(D) {
  if (ui.agentsFullRev !== D.rev || Date.now() - (ui.agentsFullAt || 0) > 60e3) {
    ui.agentsFullRev = D.rev;
    ui.agentsFullAt = Date.now();
    api('GET', '/agents').then(r => { ui.agentsFull = new Map(r.map(a => [a.id, a])); render(); }).catch(() => {});
  }
  return ui.agentsFull || new Map();
}
const lastSeen = a => (ui.agentsFull?.get(a.id)?.tokens || []).map(t => t.last_used_at).filter(Boolean).sort().at(-1) || null;
const runningTask = (D, a) => (D.agentTasks || []).find(t => t.agent_id === a.id && t.last_status === 'running') || null;
export function agentState(D, a) {
  const seen = lastSeen(a);
  return {
    seen,
    online: !!seen && Date.now() - Date.parse(seen) < ONLINE_MS,
    working: runningTask(D, a),
    cls: a.paused ? 'av-paused' : seen && Date.now() - Date.parse(seen) < ONLINE_MS ? 'av-on' : 'av-off',
  };
}
function stateText(D, a) {
  const st = agentState(D, a);
  if (a.paused) return tr('paused: it does nothing');
  if (st.working) return tr('working on "{title}"', { title: st.working.title });
  if (st.online) return tr('connected');
  if (st.seen) return tr('last seen {when}', { when: fmtTime(st.seen) });
  return ui.agentsFull ? tr('never connected') : '';
}

// ---------- what waits for me ----------
// Requests of my agents (their policy says the action waits for me) and links that need my yes: the other side of a
// link is a person (me), another person's agent (mine) or a channel (if I manage channels).
export function consentsForMe(D) {
  const me = D.me.id;
  return (D.agentLinks || []).filter(l => l.status === 'pending' && l.owner_id !== me && (
    (l.peer_kind === 'person' && l.peer_id === me)
    || (l.peer_kind === 'agent' && D.userById.get(l.peer_id)?.bot_owner === me)
    || (l.peer_kind === 'channel' && D.canManageChannels)));
}
export const approvalsForMe = D => D.agentApprovals || [];
export const waitingCount = D => approvalsForMe(D).length + consentsForMe(D).length;

const ACTIONS = {
  write: tr('every change'), delete: tr('deleting (to the trash)'), share: tr('sharing with others'), 'item.qty': tr('changing inventory quantities'),
};
const ago = iso => {
  const s = Math.max(0, Math.round((Date.now() - Date.parse(iso)) / 1000));
  return s < 60 ? tr('now') : s < 3600 ? tr('{n} min ago', { n: Math.floor(s / 60) }) : fmtTime(iso);
};

// Allow (this once), Always (the action no longer waits: it leaves the agent's policy), Deny. Also in the bell.
export function agentAsks(list) {
  const D = S.data;
  const answer = (a, decision) => act(() => api('POST', `/agent-approvals/${a.id}`, { decision }),
    decision === 'deny' ? tr('Denied') : decision === 'always' ? tr('Allowed for good') : tr('Allowed: it goes on at its next try'));
  return list.map(a => {
    const ag = agentById(D, a.agent_id);
    return h('div.bot-ask', { role: 'group', 'aria-label': tr('{agent} asks for your approval', { agent: agentName(ag) }) },
      h('div.bot-ask-h', icon('lock'), h('b', agentName(ag)), h('span', tr('asks for your approval:')), h('span', ACTIONS[a.action] || a.action),
        h('span.muted.bot-ask-t', ago(a.created_at))),
      h('code.bot-ask-what', a.what),
      h('div.bot-ask-b',
        h('button.btn.sm', { onclick: () => answer(a, 'allow') }, icon('check'), tr('Allow')),
        h('button.btn.sm.ghost', { title: tr('From now on {action} does not wait for you (Permissions → Ask me first)', { action: ACTIONS[a.action] || a.action }), onclick: () => answer(a, 'always') }, tr('Always')),
        h('button.btn.sm.ghost.danger', { onclick: () => answer(a, 'deny') }, icon('x'), tr('Deny'))));
  });
}

// A link someone asks me to accept: whose agent, with whom (me, my agent, a channel), in which direction.
function peerLabel(D, l) {
  if (l.peer_kind === 'person') return l.peer_id === D.me.id ? tr('you||object') : userName(l.peer_id);
  if (l.peer_kind === 'agent') {
    const a = agentById(D, l.peer_id);
    return a ? (a.owner_id === D.me.id ? tr('your agent {agent}', { agent: agentName(a) }) : tr('{agent} of {owner}', { agent: agentName(a), owner: userName(a.owner_id) })) : userName(l.peer_id);
  }
  const c = (D.chatChannels || []).find(x => x.id === l.peer_id);
  return c ? `#${c.name}` : tr('a channel');
}
export function consentAsks(list) {
  const D = S.data;
  return list.map(l => {
    const a = agentById(D, l.agent_id);
    return h('div.bot-ask.ag-consent', { role: 'group' },
      h('div.bot-ask-h', icon('link'), h('span', tr('{owner} asks to let their agent {agent} talk with {peer}', { owner: userName(l.owner_id), agent: agentName(a), peer: peerLabel(D, l) })),
        h('span.muted.bot-ask-t', ago(l.created_at))),
      h('p.muted.ag-consent-d', [DIRECTION[l.direction]?.(agentName(a)), a?.description].filter(Boolean).join(' · ')),
      h('div.bot-ask-b',
        h('button.btn.sm', { onclick: () => act(() => api('POST', `/agent-links/${l.id}/consent`), tr('Accepted')) }, icon('check'), tr('Accept')),
        h('button.btn.sm.ghost.danger', { onclick: () => act(() => api('POST', `/agent-links/${l.id}/revoke`), tr('Declined')) }, icon('x'), tr('Decline'))));
  });
}

// For the bell (notifiche.js): what waits for one's answer, at the top of the notifications.
export function waitingPanel(D) {
  const asks = approvalsForMe(D);
  const consents = consentsForMe(D);
  if (!asks.length && !consents.length) return null;
  return h('div.ag-waiting', popSep(tr('Waiting for your answer')), agentAsks(asks), consentAsks(consents));
}

// ---------- the page ----------
const TABS = [['tasks', 'Tasks'], ['perms', 'Permissions'], ['links', 'Talks with'], ['connect', 'Connect'], ['log', 'Activity']];

export function viewMyAgents(id, query = {}) {
  const D = S.data;
  full(D);
  const mine = myAgents(D);
  // #/agenti/task/ID (the notifications'): a task; #/agenti/board: all of my tasks; #/agenti/regole: the ceiling;
  // #/agenti/tutti: every agent of the workspace (admins).
  const taskId = id === 'task' ? +location.hash.split('?')[0].split('/')[3] : null;
  const task = taskId ? (D.agentTasks || []).find(t => t.id === taskId) : null;
  const a = id && /^\d+$/.test(id) ? agentById(D, +id) : task ? agentById(D, task.agent_id) : null;
  const what = taskId ? 'task' : id === 'board' ? 'board' : id === 'regole' ? 'rules' : id === 'tutti' ? 'all' : a ? 'agent' : null;
  // On a computer with nothing chosen: the first agent (or the board when there is none).
  const shown = what || (matchMedia('(max-width: 899px)').matches ? null : mine.length ? 'first' : 'board');
  const cur = shown === 'first' ? mine[0] : a;
  const open = !!what;
  return h('div.view.agents-page',
    h('div.agents-grid', { class: open ? 'has-bot' : null },
      leftColumn(D, mine, what === 'board' || shown === 'board' ? 'board' : what === 'rules' || what === 'all' ? what : cur?.id),
      shown === 'task' ? h('section.agent-detail', taskPage(D, taskId, cur))
        : shown === 'board' ? h('section.agent-detail', detailHead(D, null), tasksPane(D, null))
          : shown === 'rules' ? h('section.agent-detail', rulesPane(D))
            : shown === 'all' ? h('section.agent-detail', allAgentsPane(D))
            : cur && cur.owner_id === D.me.id ? agentDetail(D, cur, query.tab || ui.agentTab2 || 'tasks')
              : cur ? h('section.agent-detail', othersAgent(D, cur))
                : h('section.agent-detail.empty', h('p.muted', id ? tr('This agent is not there any more.') : tr('Choose an agent on the left.')))));
}

function leftColumn(D, mine, on) {
  const asks = approvalsForMe(D);
  const consents = consentsForMe(D);
  const counts = boardCounts(D);
  const rules = D.agentRules || {};
  const max = rules.maxAgentsPerPerson ?? 5;
  return h('aside.agents-list',
    h('div.toolbar',
      h('button.btn.primary', { onclick: newAgent, disabled: mine.length >= max, title: mine.length >= max ? tr('The workspace rules allow {n} agents per person', { n: max }) : null }, icon('plus'), tr('New agent'))),
    (asks.length > 0 || consents.length > 0) && h('div.ag-asks', { role: 'region', 'aria-label': tr('Waiting for your answer') },
      h('div.agent-group', tr('Waiting for your answer'), h('span.ag-n', asks.length + consents.length)),
      agentAsks(asks), consentAsks(consents)),
    h('nav.agent-items', { 'aria-label': tr('Agents') },
      h('a.agent-item', { href: '#/agenti/board', class: on === 'board' ? 'on' : null, 'aria-current': on === 'board' ? 'page' : null },
        h('span.agent-av.ag-board', icon('cols')),
        h('span.agent-item-t', h('b', tr('All my tasks')),
          h('span.muted', [trn(counts.open, '1 open||tasks', '{n} open||tasks'), counts.review && trn(counts.review, '1 to review', '{n} to review'), counts.blocked && trn(counts.blocked, '1 blocked', '{n} blocked')].filter(Boolean).join(' · ')))),
      mine.length > 0 && h('div.agent-group.below', tr('Your agents')),
      mine.map(a => agentItem(D, a, a.id === on)),
      !mine.length && h('div.empty.ag-empty',
        h('p', tr('No agents yet.')),
        h('p.muted', tr('An agent is an account for an AI assistant or a script of yours (Claude Code, Codex, Gemini…): it works on your tasks with its own token and only with the permissions you give it. Organizer does not run it: you connect it from where it runs.'))),
      D.me.is_admin && [h('div.agent-group.below', tr('Workspace')),
        h('a.agent-item', { href: '#/agenti/tutti', class: on === 'all' ? 'on' : null, 'aria-current': on === 'all' ? 'page' : null },
          h('span.agent-av.ag-board', icon('users')),
          h('span.agent-item-t', h('b', tr('All agents')), h('span.muted', trn(D.agents.length, '1 agent in the workspace', '{n} agents in the workspace')))),
        h('a.agent-item', { href: '#/agenti/regole', class: on === 'rules' ? 'on' : null, 'aria-current': on === 'rules' ? 'page' : null },
          h('span.agent-av.ag-board', icon('shield')),
          h('span.agent-item-t', h('b', tr('Workspace rules')), h('span.muted', rulesSummary(rules))))]),
    mine.length > 0 && h('p.muted.agents-hint', tr('An agent talks with you and with your other agents; with anybody else only through a link they accept.')));
}

function agentItem(D, a, on) {
  const st = agentState(D, a);
  const open = (D.agentTasks || []).filter(t => t.agent_id === a.id && !['done', 'cancelled'].includes(t.status)).length;
  const waiting = approvalsForMe(D).filter(x => x.agent_id === a.id).length;
  return h('a.agent-item', { href: `#/agenti/${a.id}`, class: on ? 'on' : null, 'aria-current': on ? 'page' : null },
    h('span.agent-av', { class: [st.cls, st.working && !a.paused && 'busy'].filter(Boolean).join(' ') }, initials(a)),
    h('span.agent-item-t', h('b', agentName(a)), h('span.muted', [VENDORS[a.vendor] || a.vendor, stateText(D, a)].filter(Boolean).join(' · '))),
    waiting > 0 && h('span.ag-n.warn', { title: trn(waiting, '1 request waiting for you', '{n} requests waiting for you') }, waiting),
    open > 0 && h('span.count', { title: trn(open, '1 open task', '{n} open tasks') }, icon('check'), open));
}

// The head of the right column: the agent (or the board).
function detailHead(D, a) {
  if (!a) {
    return h('div.agent-d-head',
      h('a.icon-btn.agent-back', { href: '#/agenti', 'aria-label': tr('Back to the agents') }, icon('back')),
      h('span.agent-av.big.ag-board', icon('cols')),
      h('div.agent-d-t', h('h2', tr('All my tasks')), h('span.muted', tr('Your board: private, admins included. Each task can go to one of your agents.'))));
  }
  const st = agentState(D, a);
  const patch = (fields, msg) => act(() => api('PATCH', `/agents/${a.id}`, fields), msg);
  const edit = async () => {
    const v = await askFields([
      { name: 'name', label: tr('Name'), value: a.name },
      { name: 'description', type: 'textarea', rows: 3, label: tr('What it is for (your other agents read it, to know whom to delegate to)'), value: a.description },
      { name: 'vendor', type: 'choice', label: tr('Where it runs'), value: a.vendor in VENDORS ? a.vendor : 'script', options: Object.entries(VENDORS).map(([value, label]) => ({ value, label })) },
    ], { title: tr('Change {name}', { name: agentName(a) }), ok: tr('Save') });
    if (v) patch({ name: v.name.trim(), description: v.description, vendor: v.vendor }, tr('Saved'));
  };
  const del = async () => {
    if (!await askConfirm(tr('Delete {name}? Its tokens stop working and its links end. Its tasks stay on your board, unassigned; what it wrote stays.', { name: agentName(a) }), { title: tr('Delete the agent'), ok: tr('Delete'), danger: true })) return;
    act(async () => { await api('DELETE', `/agents/${a.id}`); location.hash = '#/agenti'; }, tr('{name} deleted', { name: agentName(a) }));
  };
  return h('div.agent-d-head',
    h('a.icon-btn.agent-back', { href: '#/agenti', 'aria-label': tr('Back to the agents') }, icon('back')),
    h('span.agent-av.big', { class: [st.cls, st.working && !a.paused && 'busy'].filter(Boolean).join(' ') }, initials(a)),
    h('div.agent-d-t',
      h('h2', agentName(a), h('span.muted', ` +${a.username}`), a.vendor && h('span.chip.sm.ag-vendor', VENDORS[a.vendor] || a.vendor)),
      h('span.muted', stateText(D, a) || ' '),
      a.description && h('p.ag-desc', a.description)),
    h('span.grow'),
    h('div.ag-head-a',
      h('button.chip', { class: a.paused ? null : 'on', 'aria-pressed': String(!a.paused), onclick: () => patch({ paused: !a.paused }, a.paused ? tr('{name} active', { name: agentName(a) }) : tr('{name} paused', { name: agentName(a) })) },
        icon(a.paused ? 'pause' : 'check'), a.paused ? tr('Paused') : tr('Active||agent')),
      h('button.icon-btn', { title: tr('Change name, description, where it runs'), 'aria-label': tr('Change'), onclick: edit }, icon('edit')),
      h('button.icon-btn', { title: tr('Delete the agent'), 'aria-label': tr('Delete'), onclick: del }, icon('trash'))));
}

function agentDetail(D, a, tab) {
  if (!TABS.some(([k]) => k === tab)) tab = 'tasks';
  const setTab = t => { ui.agentTab2 = t; location.hash = `#/agenti/${a.id}${t === 'tasks' ? '' : `?tab=${t}`}`; };
  const counts = {
    tasks: (D.agentTasks || []).filter(t => t.agent_id === a.id && !['done', 'cancelled'].includes(t.status)).length,
    links: (D.agentLinks || []).filter(l => l.agent_id === a.id || (l.peer_kind === 'agent' && l.peer_id === a.id)).length,
  };
  return h('section.agent-detail',
    detailHead(D, a),
    h('div.seg.agent-tabs', { role: 'tablist' }, TABS.map(([k, l]) => h('button', {
      role: 'tab', 'aria-selected': String(k === tab), class: k === tab ? 'on' : null, onclick: () => setTab(k),
    }, tr(l), counts[k] > 0 && h('span.count', counts[k])))),
    h('div.agent-pane', { role: 'tabpanel' },
      tab === 'tasks' ? tasksPane(D, a)
        : tab === 'perms' ? permsPane(D, a)
          : tab === 'links' ? linksPane(D, a)
            : tab === 'connect' ? connectPane(D, a)
              : logPane(D, a)));
}

// Someone else's agent (from a link or a task): only what it is.
function othersAgent(D, a) {
  return [
    h('div.agent-d-head',
      h('a.icon-btn.agent-back', { href: '#/agenti', 'aria-label': tr('Back to the agents') }, icon('back')),
      h('span.agent-av.big', initials(a)),
      h('div.agent-d-t', h('h2', agentName(a), h('span.muted', ` +${a.username}`)), h('span.muted', tr('agent of {owner}', { owner: userName(a.owner_id) })),
        a.description && h('p.ag-desc', a.description))),
    h('p.muted', tr('Only its owner changes it. It talks with you through a link its owner opened and you accepted.')),
  ];
}

// New agent: name, username, what it is for, where it runs. Its token is shown once, in Connect.
const slug = s => s.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '').replace(/[^a-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32);
async function newAgent() {
  const v = await askFields([
    { name: 'name', label: tr('Name'), placeholder: tr('e.g. Scribe') },
    { name: 'username', label: tr('Username, to mention it with +name (empty: from the name)'), placeholder: 'scribe' },
    { name: 'description', type: 'textarea', rows: 3, label: tr('What it is for (your other agents read it, to know whom to delegate to)') },
    { name: 'vendor', type: 'choice', label: tr('Where it runs'), value: 'claude', options: Object.entries(VENDORS).map(([value, label]) => ({ value, label })) },
  ], {
    title: tr('New agent'),
    message: tr('It starts reading your projects, inventory and documents and writing todos and chat; deleting and sharing wait for your OK. You change all this in Permissions.'),
    ok: tr('Create'),
  });
  if (!v || !(v.name.trim() || v.username.trim())) return;
  const username = slug(v.username.trim() || v.name.trim());
  act(async () => {
    const r = await api('POST', '/agents', { username, name: v.name.trim() || username, description: v.description, vendor: v.vendor });
    (ui.freshToken ||= {})[r.agent.id] = r.token;
    ui.agentsFullAt = 0;
    location.hash = `#/agenti/${r.agent.id}?tab=connect`;
  }, tr('{name} created: connect it with its token', { name: v.name.trim() || username }));
}

// ---------- Permissions: the agent's policy ----------
const RANK = { none: 0, read: 1, write: 2 };
const LEVELS = [['none', 'No access'], ['read', 'Read'], ['write', 'Write']];
const AREA_DESC = {
  voci: tr('todos, subtasks, journal notes'), mail: tr('mails to send and sent, conversations (it never sends: it prepares the draft for you)'),
  progetti: tr('projects and subprojects'), magazzino: tr('items, codes, categories'), documenti: tr('item files and notes on files'),
  contatti: tr('address book'), chat: tr('messages, in the channels it is in'),
};
const SCOPES = [
  ['owner', 'Everything you see', 'Also what the others shared with you: you share it on, as when you delegate.'],
  ['owner-own', 'Only what you created', 'Yours and your agents\', not what the others shared with you.'],
  ['own', 'Only its own', 'What it created itself and what is shared with it (+name).'],
];
// The MCP server's tools by group (docs/design/AGENTS.md): a whitelist names tools or prefixes (task_*).
const TOOL_GROUPS = [
  ['whoami', 'inbox', 'peers'], ['task_*'], ['message_send', 'chat_history'], ['search'], ['entry_*'], ['project_*'], ['item_*'], ['doc_*'],
  ['contact_*'], ['mail_*'], ['notification_list'],
];
const TOOL_LABEL = ['Itself and coordination', 'Tasks', 'Messages', 'Search', 'Todos and notes', 'Projects', 'Inventory', 'Documents', 'Contacts', 'Mail', 'Notifications'];
const APPROVE = [
  ['write', 'Every change', 'every write waits for you (reading never)'],
  ['delete', 'Deleting', 'moving things to the trash'],
  ['share', 'Sharing', 'with +person, Visible to, links'],
  ['item.qty', 'Inventory quantities', 'changing how many pieces there are'],
];

const ownerLevel = (D, area) => (D.perms ? D.perms[area] ?? 'write' : 'write');
const ceilingLevel = (D, area) => D.agentRules?.areasMax?.[area] ?? 'write';

function permsPane(D, a) {
  const p = a.policy || {};
  const save = (policy, msg = tr('Permissions of {name} saved', { name: agentName(a) })) => act(() => api('PATCH', `/agents/${a.id}`, { policy }), msg);
  const tools = p.tools;
  const projects = p.projects;
  const approve = p.approve || [];
  const knownTools = TOOL_GROUPS.flat();
  const extraTools = (tools || []).filter(t => !knownTools.includes(t));
  const extraApprove = approve.filter(x => !APPROVE.some(([k]) => k === x));
  const projList = (D.projects || []).filter(x => x.status !== 'closed' || (projects || []).includes(x.id)).sort((x, y) => x.name.localeCompare(y.name));
  return [
    h('p.muted.ag-intro', tr('{name} never does more than you can, nor more than the workspace rules allow: what is above them stays off, whatever is set here.', { name: agentName(a) })),
    h('section.ag-sec',
      h('h3', tr('Areas')),
      h('div.ag-areas', Object.keys(AREAS).map(area => {
        const want = p.areas?.[area] || 'none';
        const mine = ownerLevel(D, area);
        const ceil = ceilingLevel(D, area);
        const eff = a.perms?.[area] ?? want;
        const why = RANK[want] > RANK[eff]
          ? (RANK[mine] <= RANK[ceil] ? tr('in effect {level}: your own permissions', { level: tr(LEVELS.find(([k]) => k === eff)[1]).toLowerCase() })
            : tr('in effect {level}: the workspace rules', { level: tr(LEVELS.find(([k]) => k === eff)[1]).toLowerCase() }))
          : null;
        return h('div.ag-area',
          h('div.ag-area-l', h('b', tr(AREAS[area])), h('span.muted', AREA_DESC[area])),
          h('div.seg.ag-lv', { role: 'radiogroup', 'aria-label': tr(AREAS[area]) }, LEVELS.map(([k, l]) => {
            const over = RANK[k] > RANK[mine] ? tr('above your permissions') : RANK[k] > RANK[ceil] ? tr('above the workspace rules') : null;
            return h('button', {
              type: 'button', role: 'radio', 'aria-checked': String(k === want), class: [k === want && 'on', over && 'over'].filter(Boolean).join(' ') || null,
              title: over, onclick: () => k !== want && save({ areas: { [area]: k } }),
            }, tr(l));
          })),
          why && h('span.ag-why', icon('lock'), why));
      }))),
    h('section.ag-sec',
      h('h3', tr('Whose things')),
      h('div.ag-radios', SCOPES.map(([k, l, d]) => h('label.check-row',
        h('input', { type: 'radio', name: `scope-${a.id}`, checked: (p.scope || 'owner') === k, onchange: () => save({ scope: k }) }),
        h('span', h('b', tr(l)), h('span.muted.dev-sub', tr(d))))))),
    h('section.ag-sec',
      h('h3', tr('Projects')),
      h('div.ag-radios',
        h('label.check-row', h('input', { type: 'radio', name: `proj-${a.id}`, checked: projects == null, onchange: () => save({ projects: null }) }),
          h('span', h('b', tr('All of them')))),
        h('label.check-row', h('input', { type: 'radio', name: `proj-${a.id}`, checked: projects != null, onchange: () => save({ projects: [] }) }),
          h('span', h('b', tr('Only these')), h('span.muted.dev-sub', tr('Your todos, journal notes and mail only in these projects and their subprojects.'))))),
      projects != null && h('div.agent-chips',
        projects.map(id => {
          const pr = D.projectById.get(id);
          return h('span.chip.on', pr ? `@${pr.tag}` : `#${id}`,
            h('button.icon-btn.sm', { title: tr('Remove'), 'aria-label': tr('Remove'), onclick: () => save({ projects: projects.filter(x => x !== id) }) }, icon('x')));
        }),
        h('select.sm.agent-add', { 'aria-label': tr('Add a project'), onchange: ev => ev.target.value && save({ projects: [...projects, +ev.target.value] }) },
          h('option', { value: '' }, tr('+ project')),
          projList.filter(x => !projects.includes(x.id)).map(x => h('option', { value: x.id }, `${x.name} (@${x.tag})`))),
        !projects.length && h('span.muted', tr('None yet: it sees no todo, note or mail of yours.')))),
    h('section.ag-sec',
      h('h3', tr('Tools')),
      h('div.ag-radios',
        h('label.check-row', h('input', { type: 'radio', name: `tools-${a.id}`, checked: tools == null, onchange: () => save({ tools: null }) }),
          h('span', h('b', tr('All those its areas allow')))),
        h('label.check-row', h('input', { type: 'radio', name: `tools-${a.id}`, checked: tools != null, onchange: () => save({ tools: knownTools }) }),
          h('span', h('b', tr('Only these')), h('span.muted.dev-sub', tr('The tools of the MCP server it may call; the others it does not even see.'))))),
      tools != null && h('div.agent-chips',
        TOOL_GROUPS.map((g, i) => {
          const on = g.every(t => tools.includes(t));
          return h('button.chip', { type: 'button', class: on ? 'on' : null, 'aria-pressed': String(on), title: g.join(', '),
            onclick: () => save({ tools: on ? tools.filter(t => !g.includes(t)) : [...tools, ...g.filter(t => !tools.includes(t))] }) }, on && icon('check'), tr(TOOL_LABEL[i]));
        }),
        extraTools.map(t => h('span.chip.on', h('code', t), h('button.icon-btn.sm', { title: tr('Remove'), 'aria-label': tr('Remove'), onclick: () => save({ tools: tools.filter(x => x !== t) }) }, icon('x')))),
        h('input.sm.agent-add', { placeholder: tr('+ tool name (e.g. doc_read)'), 'aria-label': tr('Add a tool'), onchange: ev => { const t = ev.target.value.trim(); if (t) save({ tools: [...tools, t] }); } }))),
    h('section.ag-sec',
      h('h3', tr('Ask me first')),
      h('p.muted', tr('The request waits until you answer here or in the notifications: Allow (this once), Always (it no longer asks) or Deny.')),
      h('div.ag-radios', APPROVE.map(([k, l, d]) => h('label.check-row',
        h('input', { type: 'checkbox', checked: approve.includes(k), onchange: ev => save({ approve: ev.target.checked ? [...approve, k] : approve.filter(x => x !== k) }) }),
        h('span', h('b', tr(l)), h('span.muted.dev-sub', tr(d)))))),
      extraApprove.length > 0 && h('div.agent-chips', extraApprove.map(x => h('span.chip.on', h('code', x),
        h('button.icon-btn.sm', { title: tr('Remove'), 'aria-label': tr('Remove'), onclick: () => save({ approve: approve.filter(y => y !== x) }) }, icon('x')))))),
    h('section.ag-sec',
      h('h3', tr('Pace')),
      h('div.agent-num',
        h('input', { type: 'number', min: 1, max: 5000, value: p.maxPerHour || 300, 'aria-label': tr('Requests per hour'),
          onchange: ev => { const n = Math.round(+ev.target.value); if (n >= 1 && n <= 5000) save({ maxPerHour: n }); } }),
        h('span.muted', tr('requests per hour at most; beyond, it waits')))),
  ];
}

// ---------- Talks with: the links ----------
const DIRECTION = {
  both: () => tr('both ways'),
  out: name => tr('only {agent} writes to them', { agent: name }),
  in: name => tr('only they write to {agent}', { agent: name }),
};
const CROSS = {
  off: tr('The workspace rules keep agents among their owner\'s: no links with people or with other people\'s agents.'),
  people: tr('The workspace rules allow links with people, not with other people\'s agents.'),
  all: tr('The workspace rules allow links with people and with other people\'s agents.'),
};
const linkAllowed = (rules, kind) => (kind === 'person' ? rules.crossOwner !== 'off' : kind === 'agent' ? rules.crossOwner === 'all' : rules.channels !== false);

function linksPane(D, a) {
  const rules = D.agentRules || {};
  const siblings = myAgents(D).filter(x => x.id !== a.id);
  const links = (D.agentLinks || []).filter(l => l.agent_id === a.id);
  const incoming = (D.agentLinks || []).filter(l => l.peer_kind === 'agent' && l.peer_id === a.id);
  const f = (ui.linkForm?.agent === a.id ? ui.linkForm : null);
  const kinds = [['person', tr('A person')], ['agent', tr('Another person\'s agent')], ['channel', tr('A channel')]];
  const taken = new Set(links.map(l => `${l.peer_kind}:${l.peer_id}`));
  const peers = kind => (kind === 'person' ? D.members.filter(u => !u.bot && u.id !== D.me.id).map(u => [u.id, u.name || u.username])
    : kind === 'agent' ? D.agents.filter(x => x.owner_id !== D.me.id).map(x => [x.id, tr('{agent} of {owner}', { agent: agentName(x), owner: userName(x.owner_id) })])
      : (D.chatChannels || []).filter(c => !c.direct).map(c => [c.id, `#${c.name}`])).filter(([id]) => !taken.has(`${kind}:${id}`));
  const start = () => {
    const kind = kinds.find(([k]) => linkAllowed(rules, k))?.[0];
    ui.linkForm = { agent: a.id, kind, peer: '', direction: 'both' };
    render();
  };
  const openLink = () => {
    if (!f.peer) return toast(tr('Choose with whom'), { err: true });
    act(async () => {
      const l = await api('POST', '/agent-links', { agent_id: a.id, peer_kind: f.kind, peer_id: +f.peer, direction: f.direction });
      ui.linkForm = null;
      toast(l.status === 'active' ? tr('Link active') : tr('Link opened: it works once the other side accepts'));
    });
  };
  const end = (l, msg) => async () => {
    if (await askConfirm(msg, { ok: tr('End the link'), danger: true })) act(() => api('POST', `/agent-links/${l.id}/revoke`), tr('Link ended'));
  };
  const status = l => (l.status === 'active' ? h('span.chip.on.sm', tr('active'))
    : l.status === 'suspended' ? h('span.chip.warn.sm', { title: tr('The workspace rules no longer allow it: it comes back if they are raised again') }, tr('suspended by the workspace rules'))
      : h('span.chip.warn.sm', l.peer_kind === 'channel' ? tr('waiting for the channel\'s managers') : l.peer_kind === 'person' ? tr('waiting for {name} to accept', { name: userName(l.peer_id) })
        : tr('waiting for {name} to accept', { name: userName(agentById(D, l.peer_id)?.owner_id) })));
  const kindIcon = k => icon(k === 'person' ? 'user' : k === 'agent' ? 'bot' : 'hash');
  return [
    h('p.ag-intro', siblings.length
      ? tr('{name} always talks with you and with your other agents ({others}). With anybody else only through a link you open here, which works once the other side accepts.', { name: agentName(a), others: siblings.map(agentName).join(', ') })
      : tr('{name} always talks with you and with your other agents. With anybody else only through a link you open here, which works once the other side accepts.', { name: agentName(a) })),
    h('p.muted', `${CROSS[rules.crossOwner] || CROSS.people} ${rules.channels === false ? tr('Channels are off for agents.') : tr('Channels are allowed, with the consent of their managers.')}`),
    h('p.muted', tr('A link lets messages, mentions, tasks and shares through; what the agent can read is still decided by its permissions.')),
    h('div.ag-links',
      !links.length && !incoming.length && h('p.muted', tr('No links: it talks only with you and your agents.')),
      links.map(l => h('div.ag-link',
        kindIcon(l.peer_kind),
        h('div.ag-link-t', h('b', peerLabel(D, l)), h('span.muted', DIRECTION[l.direction]?.(agentName(a)))),
        status(l),
        h('button.btn.sm.ghost.danger', { onclick: end(l, tr('End the link of {agent} with {peer}? Messages between them stop at once.', { agent: agentName(a), peer: peerLabel(D, l) })) }, l.status === 'pending' ? tr('Withdraw') : tr('End')))),
      incoming.map(l => {
        const other = agentById(D, l.agent_id);
        return h('div.ag-link',
          icon('bot'),
          h('div.ag-link-t', h('b', tr('{agent} of {owner}', { agent: agentName(other), owner: userName(l.owner_id) })), h('span.muted', tr('opened by {owner}', { owner: userName(l.owner_id) }))),
          status(l),
          h('button.btn.sm.ghost.danger', { onclick: end(l, tr('End the link of {agent} with {peer}?', { agent: agentName(other), peer: agentName(a) })) }, tr('End')));
      })),
    !f ? h('div.toolbar', h('button.btn', { onclick: start, disabled: !kinds.some(([k]) => linkAllowed(rules, k)) }, icon('link'), tr('Open a link')))
      : h('div.task-ed.ag-link-ed',
        h('div.seg', { role: 'group', 'aria-label': tr('With whom') }, kinds.map(([k, l]) => h('button', {
          type: 'button', class: f.kind === k ? 'on' : null, 'aria-pressed': String(f.kind === k), disabled: !linkAllowed(rules, k),
          title: linkAllowed(rules, k) ? null : tr('Not allowed by the workspace rules'), onclick: () => { f.kind = k; f.peer = ''; render(); },
        }, l))),
        h('label.f', h('span', f.kind === 'person' ? tr('Person') : f.kind === 'agent' ? tr('Agent') : tr('Channel')),
          h('select', { value: f.peer, onchange: ev => { f.peer = ev.target.value; } },
            h('option', { value: '' }, tr('Choose…')),
            peers(f.kind).map(([id, label]) => h('option', { value: id, selected: String(id) === String(f.peer) }, label)))),
        h('label.f', h('span', tr('Direction')),
          h('select', { value: f.direction, onchange: ev => { f.direction = ev.target.value; } },
            Object.entries(DIRECTION).map(([k, fn]) => h('option', { value: k, selected: k === f.direction }, fn(agentName(a)))))),
        h('p.muted', f.kind === 'channel' ? tr('It joins the channel once one of its managers accepts (at once if you manage channels).')
          : f.kind === 'agent' ? tr('Its owner is asked; until they accept nothing goes through.') : tr('The person is asked; until they accept nothing goes through.')),
        h('div.toolbar', h('span.grow'),
          h('button.btn.ghost', { onclick: () => { ui.linkForm = null; render(); } }, tr('Cancel')),
          h('button.btn.primary', { onclick: openLink }, tr('Open the link||agent')))),
  ];
}

// ---------- Connect: the token and the config to paste ----------
// An agent's tokens: name, …hint, made, last used, from what (the last client); each with Revoke.
const tokenRows = (tokens, revoke) => h('div.ag-tokens', tokens.map(t => h('div.invite',
  icon('key'), h('b', t.name), h('code', `…${t.hint}`),
  h('span.muted', tr('made {when}', { when: fmtTime(t.created_at) })),
  h('span.muted', t.last_used_at ? tr('used {when}', { when: fmtTime(t.last_used_at) }) : tr('never used')),
  t.last_agent && h('span.muted', t.last_agent),
  h('span.grow'),
  h('button.btn.sm.ghost.danger', { onclick: () => revoke(t) }, tr('Revoke')))));

const CLIENTS = [['claude', 'Claude Code'], ['codex', 'Codex'], ['qwen', 'Qwen Code'], ['gemini', 'Gemini CLI'], ['other', 'Other']];
const mcpUrl = () => new URL('mcp', location.href.split('#')[0].replace(/index\.html$/, '')).href;

// Built here when the server has no GET /api/agents/:id/connect (or an older one): the same shapes the design gives.
function localSnippets(url, token, name) {
  const auth = `Bearer ${token}`;
  const json = JSON.stringify({ mcpServers: { [name]: { httpUrl: url, headers: { Authorization: auth } } } }, null, 2);
  return {
    claude: `claude mcp add -s user --transport http ${name} ${url} --header "Authorization: ${auth}"`,
    codex: `# ~/.codex/config.toml\n[mcp_servers.${name}]\nurl = "${url}"\nhttp_headers = { "Authorization" = "${auth}" }`,
    qwen: json,
    gemini: json,
    other: `URL:    ${url}  (MCP, Streamable HTTP)\nHeader: Authorization: ${auth}`,
  };
}

// The server's answer, whatever its exact shape: {snippets|clients: {claude: "…"}} or a list of {client, text}.
function serverSnippets(r) {
  if (!r || typeof r !== 'object') return null;
  const src = r.snippets || r.clients || r.configs || r;
  const out = {};
  if (Array.isArray(src)) for (const x of src) { const k = x.client || x.id || x.name; const t = x.text || x.snippet || x.config; if (k && typeof t === 'string') out[k] = t; }
  else for (const [k, v] of Object.entries(src)) if (typeof v === 'string' && CLIENTS.some(([c]) => c === k)) out[k] = v;
  return Object.keys(out).length ? { url: r.url || r.mcp_url || null, list: out } : null;
}

function connectInfo(a) {
  ui.agentConnect ||= {};
  if (!(a.id in ui.agentConnect)) {
    ui.agentConnect[a.id] = null;
    api('GET', `/agents/${a.id}/connect`).then(r => { ui.agentConnect[a.id] = serverSnippets(r) || false; render(); })
      .catch(() => { ui.agentConnect[a.id] = false; render(); }); // not there yet: built here
  }
  return ui.agentConnect[a.id];
}

function connectPane(D, a) {
  const info = full(D).get(a.id);
  const tokens = info?.tokens || [];
  const fresh = ui.freshToken?.[a.id] || null;
  const server = connectInfo(a);
  const client = ui.agentClient?.[a.id] || (CLIENTS.some(([k]) => k === a.vendor) ? a.vendor : 'claude');
  const url = server?.url || mcpUrl();
  const placeholder = '<TOKEN>';
  const token = fresh || placeholder;
  // The server's snippets read the token from $ORGANIZER_TOKEN: here it goes in as it is, or <TOKEN> to replace by hand.
  const fill = t => t.replace(/<TOKEN>|<token>|\{\{?token\}?\}|\$\{?ORGANIZER_TOKEN\}?/g, token);
  const snippets = server ? Object.fromEntries(Object.entries(server.list).map(([k, v]) => [k, fill(v)])) : localSnippets(url, token, `organizer-${a.username}`);
  const text = snippets[client] || localSnippets(url, token, `organizer-${a.username}`)[client];
  // One token per place it runs from ("Claude Code on lab-pc", the app's runner…): a new one leaves the others working.
  const newToken = async () => {
    const v = await askFields([{ name: 'name', label: tr('Where it will be used'), value: CLIENTS.find(([k]) => k === client)?.[1] || '' }],
      { title: tr('A new token for {name}', { name: agentName(a) }), ok: tr('Make a token') });
    if (!v?.name.trim()) return;
    act(async () => {
      const r = await api('POST', `/agents/${a.id}/tokens`, { name: v.name.trim() });
      (ui.freshToken ||= {})[a.id] = r.token;
      ui.agentsFullAt = 0;
    }, tr('New token made: copy it now'));
  };
  const revoke = async t => {
    if (!await askConfirm(tr('Revoke the token "{name}" of {agent}? Wherever it is configured, {agent} stops connecting from there at once.', { name: t.name, agent: agentName(a) }),
      { title: tr('Revoke the token'), ok: tr('Revoke'), danger: true })) return;
    act(async () => { await api('DELETE', `/agents/${a.id}/tokens/${t.id}`); ui.agentsFullAt = 0; }, tr('Token revoked'));
  };
  return [
    h('section.ag-sec',
      h('h3', tr('Token')),
      fresh && h('div.ag-fresh', { role: 'status' },
        h('p', h('b', tr('The token of {name}, shown only now:', { name: agentName(a) }))),
        h('div.ag-fresh-t', h('code', fresh), h('button.btn.sm', { onclick: () => copy(fresh) }, icon('copy'), tr('Copy'))),
        h('p.muted', tr('It is already in the config below. Organizer keeps only its fingerprint: if you lose it, make a new one.'))),
      tokens.length ? tokenRows(tokens, revoke) : info && h('p.muted', tr('No token: it cannot connect.')),
      h('div.toolbar', h('button.btn', { onclick: newToken }, icon('key'), tokens.length ? tr('New token') : tr('Make a token')),
        tokens.length > 0 && h('span.muted.ag-tok-n', tr('The others keep working.')))),
    h('section.ag-sec',
      h('h3', tr('Connect it')),
      h('p.muted', tr('Organizer is an MCP server: paste this where the agent runs. It acts as {name}, with its permissions.', { name: agentName(a) })),
      h('div.seg.ag-clients', { role: 'tablist' }, CLIENTS.map(([k, l]) => h('button', {
        type: 'button', role: 'tab', 'aria-selected': String(k === client), class: k === client ? 'on' : null,
        onclick: () => { (ui.agentClient ||= {})[a.id] = k; render(); },
      }, k === 'other' ? tr(l) : l))),
      h('div.ag-snippet', h('pre', text), h('button.btn.sm.ag-copy', { onclick: () => copy(text) }, icon('copy'), tr('Copy'))),
      !fresh && h('p.muted', tr('{token} stands for the token: make a new one above to have it filled in, or put yours.', { token: placeholder })),
      h('p.muted', { 'data-src': server ? 'server' : 'local' }, client === 'claude' ? tr('In a terminal, once: then Claude Code has it in every folder, next to your other agents.')
        : client === 'codex' ? tr('In Codex\'s config file; then codex sees the organizer tools.')
          : client === 'other' ? tr('Any MCP client with Streamable HTTP and a header; a script can also call the REST API with the same token (docs/API.md).')
            : tr('Merge it into {file} (its mcpServers), or the same file in the project\'s folder.', { file: client === 'qwen' ? '~/.qwen/settings.json' : '~/.gemini/settings.json' }))),
    h('section.ag-sec',
      h('h3', tr('When nobody is typing')),
      h('p.muted', tr('Scheduled tasks and Run now are started by the Organizer desktop app on your computer, while it runs, with this agent\'s program; and so is what is addressed to it by whom it talks with (a message, a mention, an entry assigned to it, a comment on its task): it answers by itself within seconds. With the computer off nothing starts, and a time missed is skipped, not made up later. A connected agent also finds its tasks by itself (inbox, task_list).'))),
  ];
}

// ---------- Activity: the agent's log ----------
function loadLog(a, more = false) {
  const st = (ui.agentLog ||= {})[a.id] ||= { rows: null, more: true, loading: false };
  if (st.loading) return;
  st.loading = true;
  const before = more && st.rows?.length ? `&before=${st.rows.at(-1).id}` : '';
  api('GET', `/agents/${a.id}/log?limit=100${before}`).then(r => {
    st.rows = more ? [...(st.rows || []), ...r] : r;
    st.more = r.length === 100;
    st.at = Date.now();
  }).catch(() => { st.rows ??= []; st.more = false; }).finally(() => { st.loading = false; render(); });
}

// Its last runs (its owner's: of its tasks, and answering what was addressed to it), with their steps.
function loadRuns(a) {
  const st = (ui.agentRuns ||= {})[a.id] ||= { rows: null, loading: false };
  if (st.loading) return;
  st.loading = true;
  api('GET', `/agents/${a.id}/runs`).then(r => { st.rows = r; st.at = Date.now(); })
    .catch(() => { st.rows ??= []; }).finally(() => { st.loading = false; render(); });
}

function runsSection(D, a) {
  const st = ui.agentRuns?.[a.id];
  if (!st || (!st.loading && Date.now() - (st.at || 0) > 30e3)) loadRuns(a);
  return h('section.ag-sec',
    h('h3', tr('Runs')),
    st?.rows == null ? h('p.muted', tr('Loading…'))
      : !st.rows.length ? h('p.muted', tr('No runs yet: the Organizer app on your computer starts {name} for a task that is due, or to answer what is addressed to it.', { name: agentName(a) }))
        : runList(D, st.rows, true));
}

const OUTCOME = s => (s >= 200 && s < 300 ? ['ok', tr('done||outcome')] : s === 403 ? ['refused', tr('refused||request')] : s === 429 ? ['limit', tr('over its pace')] : s === 401 ? ['refused', tr('not signed in')] : ['err', tr('error {status}', { status: s })]);

function logPane(D, a) {
  const st = ui.agentLog?.[a.id];
  if (!st || (!st.loading && Date.now() - (st.at || 0) > 30e3)) loadLog(a);
  const asks = approvalsForMe(D).filter(x => x.agent_id === a.id);
  return [
    asks.length > 0 && h('section.ag-sec', h('h3', tr('Waiting for your answer')), agentAsks(asks)),
    a.owner_id === D.me.id && runsSection(D, a),
    h('section.ag-sec',
      h('div.toolbar', h('h3.grow', tr('What it did')), h('button.btn.sm.ghost', { onclick: () => { loadLog(a); loadRuns(a); } }, icon('restore'), tr('Refresh'))),
      st?.rows == null ? h('p.muted', tr('Loading…'))
        : !st.rows.length ? h('p.muted', tr('Nothing yet: every request of {name} (through the API or as an MCP tool) shows here, with its outcome. Kept 30 days.', { name: agentName(a) }))
          : h('div.ag-log', { role: 'table', 'aria-label': tr('What it did') },
            st.rows.map(r => {
              const [cls, label] = OUTCOME(r.status);
              return h('div.ag-log-r', { role: 'row', class: `o-${cls}` },
                h('span.ag-log-at.muted', { role: 'cell' }, fmtTime(r.at)),
                h('code.ag-log-tool', { role: 'cell' }, r.tool),
                h('span.ag-log-o', { role: 'cell' }, label),
                h('span.ag-log-ms.muted', { role: 'cell' }, r.ms != null ? `${r.ms} ms` : ''));
            })),
      st?.more && st.rows?.length > 0 && h('button.btn.more', { onclick: () => loadLog(a, true), disabled: st.loading }, tr('Earlier'))),
  ];
}

// ---------- All agents (the workspace's admins) ----------
// Every agent of the workspace by owner (whoever left it too), each opening on its tokens and what it did. An admin
// pauses it, revokes a token, deletes it (its owner is told); never makes a token for it, changes what it may do or
// sees its owner's board: the server says no.
function allAgentsPane(D) {
  const head = h('div.agent-d-head',
    h('a.icon-btn.agent-back', { href: '#/agenti', 'aria-label': tr('Back to the agents') }, icon('back')),
    h('span.agent-av.big.ag-board', icon('users')),
    h('div.agent-d-t', h('h2', tr('All agents')), h('span.muted', tr('Every agent of "{ws}", by owner. You pause them, revoke their tokens, see what they did and delete them; what they may do and their tasks stay their owners\'.', { ws: D.workspace.name }))));
  if (!D.me.is_admin) return [head, h('p.muted', tr('Only the workspace\'s admins see every agent.'))];
  if (!ui.agentsFull) return [head, h('p.muted', tr('Loading…'))];
  // The full list has the tokens and the owners; the data's agents are fresher (paused, deleted).
  const list = [...ui.agentsFull.values()].filter(a => agentById(D, a.id)).map(a => ({ ...a, ...agentById(D, a.id) }));
  const groups = new Map();
  for (const a of list) {
    const o = a.owner || { id: a.owner_id, name: userName(a.owner_id), member: true };
    if (!groups.has(o.id ?? 0)) groups.set(o.id ?? 0, { owner: o, agents: [] });
    groups.get(o.id ?? 0).agents.push(a);
  }
  const ownerName = o => (o.id ? o.name || o.username : tr('an account that is gone'));
  const sorted = [...groups.values()].sort((x, y) => (y.owner.member - x.owner.member) || ownerName(x.owner).localeCompare(ownerName(y.owner)));
  return [
    head,
    !list.length && h('p.muted', tr('No agents in this workspace.')),
    sorted.map(g => h('section.ag-sec',
      h('h3', ownerName(g.owner),
        g.owner.username && h('span.muted', ` @${g.owner.username}`),
        g.owner.id === D.me.id ? h('span.muted', ` · ${tr('you||object')}`)
          : g.owner.id && !g.owner.member ? h('span.muted', ` · ${tr('no longer in the workspace')}`) : null),
      h('div.ag-all', g.agents.map(a => allAgentRow(D, a, ownerName(g.owner), g.owner.id === D.me.id, !!g.owner.id && g.owner.member))))),
  ];
}

// One agent of All agents: what it is and its state; open, its tokens and its log. told: its owner gets a notification.
function allAgentRow(D, a, owner, mine, told) {
  const open = (ui.allAgentsOpen ||= new Set()).has(a.id);
  const st = agentState(D, a);
  const name = agentName(a);
  const toggle = () => { if (open) ui.allAgentsOpen.delete(a.id); else ui.allAgentsOpen.add(a.id); render(); };
  const tell = told && !mine ? ` ${tr('{owner} is told.', { owner })}` : '';
  const pause = () => act(async () => { await api('PATCH', `/agents/${a.id}`, { paused: !a.paused }); ui.agentsFullAt = 0; },
    a.paused ? tr('{name} active', { name }) : tr('{name} paused', { name }));
  const del = async () => {
    const msg = mine ? tr('Delete {name}? Its tokens stop working and its links end. Its tasks stay on your board, unassigned; what it wrote stays.', { name })
      : tr('Delete {agent}, the agent of {owner}? Its tokens stop working and its links end. Its tasks stay on {owner}\'s board, unassigned; what it wrote stays.', { agent: name, owner }) + tell;
    if (!await askConfirm(msg, { title: tr('Delete the agent'), ok: tr('Delete'), danger: true })) return;
    act(async () => { await api('DELETE', `/agents/${a.id}`); ui.agentsFullAt = 0; }, tr('{name} deleted', { name }));
  };
  const revoke = async t => {
    const msg = mine ? tr('Revoke the token "{name}" of {agent}? Wherever it is configured, {agent} stops connecting from there at once.', { name: t.name, agent: name })
      : tr('Revoke the token "{name}" of {agent}, the agent of {owner}? Wherever it is configured, {agent} stops connecting from there at once.', { name: t.name, agent: name, owner }) + tell;
    if (!await askConfirm(msg, { title: tr('Revoke the token'), ok: tr('Revoke'), danger: true })) return;
    act(async () => { await api('DELETE', `/agents/${a.id}/tokens/${t.id}`); ui.agentsFullAt = 0; }, tr('Token revoked'));
  };
  const state = a.paused ? tr('paused: it does nothing') : st.online ? tr('connected') : st.seen ? tr('last seen {when}', { when: fmtTime(st.seen) }) : tr('never connected');
  return h('div.ag-all-a', { class: open ? 'open' : null },
    h('div.ag-all-h',
      h('button.ag-all-t', { type: 'button', 'aria-expanded': String(open), onclick: toggle },
        h('span.ag-all-c', icon('back')),
        h('span.agent-av', { class: st.cls }, initials(a)),
        h('span.agent-item-t', h('b', name, h('span.muted', ` +${a.username}`)), h('span.muted', [VENDORS[a.vendor] || a.vendor, state].filter(Boolean).join(' · ')))),
      h('div.ag-head-a',
        h('button.chip', { class: a.paused ? null : 'on', 'aria-pressed': String(!a.paused), title: tell.trim() || null, onclick: pause },
          icon(a.paused ? 'pause' : 'check'), a.paused ? tr('Paused') : tr('Active||agent')),
        h('button.icon-btn', { title: tr('Delete the agent'), 'aria-label': tr('Delete'), onclick: del }, icon('trash')))),
    open && h('div.ag-all-x',
      h('section.ag-sec', h('h3', tr('Tokens')),
        a.tokens?.length ? tokenRows(a.tokens, revoke) : h('p.muted', tr('No token: it cannot connect.')),
        !mine && h('p.muted', tr('Only {owner} makes its tokens and changes what it may do.', { owner }))),
      logPane(D, a)));
}

// ---------- the workspace rules (the ceiling) ----------
function rulesSummary(r) {
  return [{ off: tr('agents only among their owner\'s'), people: tr('links with people'), all: tr('links with anyone') }[r.crossOwner] || '', trn(r.maxAgentsPerPerson ?? 5, '1 agent per person', '{n} agents per person')].filter(Boolean).join(' · ');
}

function rulesPane(D) {
  const r = D.agentRules || {};
  const admin = !!D.me.is_admin;
  const save = (fields, msg = tr('Workspace rules saved')) => act(() => api('PUT', `/workspaces/${D.workspace.id}/agent-rules`, fields), msg);
  const CROSS_OPTS = [
    ['off', 'Only among their owner\'s', 'An agent talks with its owner and its owner\'s other agents, nobody else.'],
    ['people', 'Also with people', 'With a link the person accepted; not with other people\'s agents.'],
    ['all', 'Also with other people\'s agents', 'With a link the other agent\'s owner accepted.'],
  ];
  return [
    h('div.agent-d-head',
      h('a.icon-btn.agent-back', { href: '#/agenti', 'aria-label': tr('Back to the agents') }, icon('back')),
      h('span.agent-av.big.ag-board', icon('shield')),
      h('div.agent-d-t', h('h2', tr('Workspace rules')), h('span.muted', tr('The most any agent of "{ws}" may do, whatever its owner sets. Lowering them suspends the links above them; raising them brings them back.', { ws: D.workspace.name })))),
    !admin && h('p.muted', tr('Set by the workspace\'s admins.')),
    h('section.ag-sec',
      h('h3', tr('Talking beyond their owner')),
      h('div.ag-radios', CROSS_OPTS.map(([k, l, d]) => h('label.check-row',
        h('input', { type: 'radio', name: 'cross', checked: (r.crossOwner || 'people') === k, disabled: !admin, onchange: () => save({ crossOwner: k }) }),
        h('span', h('b', tr(l)), h('span.muted.dev-sub', tr(d)))))),
      h('label.check-row',
        h('input', { type: 'checkbox', checked: r.channels !== false, disabled: !admin, onchange: ev => save({ channels: ev.target.checked }) }),
        h('span', h('b', tr('Agents in the channels')), h('span.muted.dev-sub', tr('A link with a channel, accepted by one of its managers.'))))),
    h('section.ag-sec',
      h('h3', tr('Agents per person')),
      h('div.agent-num',
        h('input', { type: 'number', min: 0, max: 100, value: r.maxAgentsPerPerson ?? 5, disabled: !admin, 'aria-label': tr('Agents per person'),
          onchange: ev => { const n = Math.round(+ev.target.value); if (n >= 0 && n <= 100) save({ maxAgentsPerPerson: n }); } }),
        h('span.muted', tr('0: nobody makes new agents (those already there stay).')))),
    h('section.ag-sec',
      h('h3', tr('Highest level per area')),
      h('p.muted', tr('No agent goes above these, e.g. Mail: no access for everyone.')),
      h('div.ag-areas', Object.keys(AREAS).map(area => {
        const v = r.areasMax?.[area] || 'write';
        return h('div.ag-area',
          h('div.ag-area-l', h('b', tr(AREAS[area])), h('span.muted', AREA_DESC[area])),
          h('div.seg.ag-lv', { role: 'radiogroup', 'aria-label': tr(AREAS[area]) }, LEVELS.map(([k, l]) => h('button', {
            type: 'button', role: 'radio', 'aria-checked': String(k === v), class: k === v ? 'on' : null, disabled: !admin,
            onclick: () => k !== v && save({ areasMax: { [area]: k } }),
          }, tr(l)))));
      }))),
  ];
}
