// Agents → Tasks: how a person orchestrates their agents. Each person has a board, private to them (admins
// included): tasks with a status (todo, doing, blocked, review, done, cancelled), one of their agents as assignee,
// a priority, a due date, a schedule for what repeats (every N minutes, or daily at a time: each due time is a run,
// started by the desktop app's runner), subtasks (an agent splits work and hands pieces to its siblings), a thread of
// comments where people and agents write their progress, the runs with their steps. The API: docs/API.md "Agents".
//   - tasksPane: the board, in columns by status or as a list, for one agent or for all of them;
//   - taskPage (#/agenti/task/ID, also from the notifications): one task, every field changed where it is.
import { h, icon, S, ui, api, act, render, fmtTime, userName, askConfirm, toast, dueInfo, richField, mdText, autosize, load, save } from './core.js';
import { today } from './parse.js';
import { nextRun } from './schedule.js';
import { tr, trn, LOCALE } from './i18n.js';
import { myAgents, agentById, agentName } from './myagents.js';

export const STATUSES = ['todo', 'doing', 'blocked', 'review', 'done', 'cancelled'];
const STATUS_LABEL = { todo: 'To do', doing: 'Doing', blocked: 'Blocked', review: 'To review', done: 'Done', cancelled: 'Cancelled' };
const COLUMNS = ['todo', 'doing', 'blocked', 'review'];
const PRIORITY = [[0, 'No priority'], [1, 'Low'], [2, 'Medium'], [3, 'High']];
const isOpen = t => t.status !== 'done' && t.status !== 'cancelled';

// The tasks on my board (and those I gave to other people's agents, which live on their boards).
const tasksOf = D => D.agentTasks || [];
export function boardCounts(D) {
  const mine = tasksOf(D).filter(t => t.owner_id === D.me.id);
  return { open: mine.filter(isOpen).length, review: mine.filter(t => t.status === 'review').length, blocked: mine.filter(t => t.status === 'blocked').length };
}

const statusLabel = s => tr(STATUS_LABEL[s] || s);
const prioMark = p => (p > 0 ? h('span.tb-prio', { class: `p${p}`, title: tr(PRIORITY[p][1]), 'aria-label': tr('Priority: {p}', { p: tr(PRIORITY[p][1]) }) }, '!'.repeat(p)) : null);
const taskHref = t => `#/agenti/task/${t.id}`;
const patchTask = (t, fields, msg) => act(async () => { await api('PATCH', `/agent-tasks/${t.id}`, { ...fields, today: today() }); dropFull(t.id); }, msg);

// ---------- the board ----------
export function tasksPane(D, agent) {
  const view = ui.tbView ??= load('org.tbView', 'cols');
  const all = tasksOf(D);
  const byId = new Map(all.map(t => [t.id, t]));
  // On the board the subtasks go inside their task (unless the task above is not visible).
  const top = all.filter(t => (!t.parent_id || !byId.has(t.parent_id)) && (agent ? t.agent_id === agent.id : true));
  const subsOf = id => all.filter(t => t.parent_id === id);
  const mineBoard = top.filter(t => t.owner_id === D.me.id);
  const forOthers = agent ? [] : top.filter(t => t.owner_id !== D.me.id);
  const nt = ui.newTask?.agent === (agent?.id ?? null) ? ui.newTask : null;
  const setView = v => { ui.tbView = v; save('org.tbView', v); render(); };
  return [
    h('div.toolbar.tb-bar',
      h('button.btn', { onclick: () => { ui.newTask = blankTask(agent); render(); }, disabled: !!nt }, icon('plus'), tr('New task')),
      h('span.grow'),
      view === 'list' && h('label.check-row.tb-done', h('input', { type: 'checkbox', checked: !!ui.tbDone, onchange: ev => { ui.tbDone = ev.target.checked; render(); } }), h('span', tr('Done and cancelled'))),
      h('div.seg', { role: 'group', 'aria-label': tr('How to show the tasks') },
        [['cols', tr('Columns')], ['list', tr('List')]].map(([k, l]) => h('button', { type: 'button', class: view === k ? 'on' : null, 'aria-pressed': String(view === k), onclick: () => setView(k) }, l)))),
    nt && taskEditor(D, nt),
    !mineBoard.length && !forOthers.length && !nt ? h('div.empty',
      h('p', agent ? tr('No tasks for {name}.', { name: agentName(agent) }) : tr('No tasks yet.')),
      h('p.muted', tr('A task is work for one of your agents, written like a todo: what to do, by when, and if it repeats ("every Friday at 17: what changed in the inventory this week"). The agent reads it with its tools, writes its progress in the comments and moves it along the columns.')))
      : view === 'cols' ? columns(D, mineBoard, subsOf, !agent) : list(D, mineBoard, subsOf, !agent),
    forOthers.length > 0 && h('section.ag-sec',
      h('h3', tr('Given to other people\'s agents')),
      h('div.tb-list', forOthers.map(t => taskRow(D, t, subsOf(t.id), true)))),
  ];
}

function columns(D, tasks, subsOf, showAgent) {
  // Drag a card to another column to change its status (the task page has the same as a menu, also for the keyboard).
  const drop = status => ({
    ondragover: ev => { if (ev.dataTransfer.types.includes('text/x-org-task')) { ev.preventDefault(); ev.currentTarget.classList.add('drop'); } },
    ondragleave: ev => ev.currentTarget.classList.remove('drop'),
    ondrop: ev => {
      ev.preventDefault();
      ev.currentTarget.classList.remove('drop');
      const t = tasksOf(D).find(x => x.id === +ev.dataTransfer.getData('text/x-org-task'));
      if (t && t.status !== status) {
        t.status = status; // at once; the server confirms with the next sync
        render();
        patchTask(t, { status });
      }
    },
  });
  const order = (x, y) => y.priority - x.priority || (x.due || '9999').localeCompare(y.due || '9999') || x.id - y.id;
  // The four open states side by side; what is done goes in a strip under them (the latest few), so that the columns
  // stay wide enough to read in the agent's pane.
  const done = tasks.filter(t => t.status === 'done').sort((x, y) => y.updated_at.localeCompare(x.updated_at));
  return [
    h('div.tb-cols', COLUMNS.map(s => {
      const list = tasks.filter(t => t.status === s).sort(order);
      return h('div.tb-col', { class: `st-${s}`, ...drop(s) },
        h('div.tb-col-h', h('span.tb-dot'), h('b', statusLabel(s)), h('span.muted', list.length || '')),
        list.map(t => card(D, t, subsOf(t.id), showAgent)));
    })),
    h('div.tb-col.tb-done-strip.st-done', drop('done'),
      h('div.tb-col-h', h('span.tb-dot'), h('b', statusLabel('done')), h('span.muted', done.length || ''),
        !done.length && h('span.muted.tb-drop-hint', tr('drag a card here when it is done'))),
      done.slice(0, 6).map(t => taskRow(D, t, subsOf(t.id), showAgent)),
      done.length > 6 && h('p.muted.tb-more', trn(done.length - 6, '1 more, in the list', '{n} more, in the list'))),
  ];
}

function card(D, t, subs, showAgent) {
  const a = agentById(D, t.agent_id);
  const due = t.due && isOpen(t) ? dueInfo(t.due) : null;
  const doneSubs = subs.filter(x => !isOpen(x)).length;
  return h('a.tb-card', {
    href: taskHref(t), draggable: 'true',
    ondragstart: ev => { ev.dataTransfer.setData('text/x-org-task', String(t.id)); ev.dataTransfer.effectAllowed = 'move'; },
  },
  h('div.tb-card-t', prioMark(t.priority), h('span', t.title)),
  h('div.tb-card-m',
    showAgent && h('span', a ? agentName(a) : tr('unassigned')),
    due && h('span.due', { class: due.cls }, due.label),
    t.schedule && h('span', { title: scheduleLabel(t.schedule) }, icon('clock'), scheduleLabel(t.schedule)),
    subs.length > 0 && h('span', { title: tr('Subtasks done') }, icon('list'), `${doneSubs}/${subs.length}`),
    t.last_status && runMark(t.last_status, t.last_run_at)));
}

const RUN = { running: ['clock', 'running…'], ok: ['check', 'ran'], error: ['x', 'ended with an error'], skipped: ['pause', 'skipped'] };
function runMark(status, at) {
  const [ic, l] = RUN[status] || ['clock', status];
  return h('span.tb-run', { class: `r-${status}`, title: at ? `${tr(l)} ${fmtTime(at)}` : tr(l) }, icon(ic), status === 'running' ? tr('running…') : '');
}

function list(D, tasks, subsOf, showAgent) {
  const shown = ui.tbDone ? STATUSES : STATUSES.filter(s => s !== 'done' && s !== 'cancelled');
  return h('div.tb-list', shown.map(s => {
    const rows = tasks.filter(t => t.status === s).sort((x, y) => y.priority - x.priority || (x.due || '9999').localeCompare(y.due || '9999'));
    return rows.length > 0 && [h('div.tb-list-h', { class: `st-${s}` }, h('span.tb-dot'), statusLabel(s), h('span.muted', rows.length)), rows.map(t => taskRow(D, t, subsOf(t.id), showAgent))];
  }));
}

function taskRow(D, t, subs, showAgent) {
  const a = agentById(D, t.agent_id);
  const due = t.due && isOpen(t) ? dueInfo(t.due) : null;
  return h('a.tb-row', { href: taskHref(t), class: `st-${t.status}` },
    h('span.tb-dot', { title: statusLabel(t.status) }),
    prioMark(t.priority),
    h('span.tb-row-t', t.title),
    h('span.tb-row-m.muted',
      showAgent && (a ? (a.owner_id === D.me.id ? agentName(a) : tr('{agent} of {owner}', { agent: agentName(a), owner: userName(a.owner_id) })) : tr('unassigned')),
      t.schedule && [' · ', scheduleLabel(t.schedule)],
      subs.length > 0 && ` · ${subs.filter(x => !isOpen(x)).length}/${subs.length}`),
    due && h('span.due', { class: due.cls }, due.label),
    t.last_status && runMark(t.last_status, t.last_run_at));
}

// ---------- new task ----------
const blankTask = agent => ({ agent: agent?.id ?? null, title: '', description: '', agent_id: agent?.id ?? '', priority: 0, due: '', schedule: null });

function taskEditor(D, nt) {
  const mine = myAgents(D);
  const set = (k, v, redraw) => { nt[k] = v; if (redraw) render(); };
  const create = () => {
    if (!nt.title.trim()) return toast(tr('The task needs a title'), { err: true });
    act(async () => {
      const r = await api('POST', '/agent-tasks', {
        title: nt.title.trim(), description: nt.description, agent_id: nt.agent_id ? +nt.agent_id : null, priority: +nt.priority,
        due: nt.due || null, schedule: nt.schedule, today: today(),
      });
      ui.newTask = null;
      location.hash = `#/agenti/task/${r.id}`;
    }, tr('Task created'));
  };
  return h('div.task-ed.tb-new',
    h('label.f', h('span', tr('Title')), h('input', { value: nt.title, maxlength: 200, placeholder: tr('e.g. Count the resistors in drawer B'), 'data-fk': 'tb-new-t', oninput: ev => set('title', ev.target.value),
      onkeydown: ev => { if (ev.key === 'Enter') { ev.preventDefault(); create(); } } })),
    h('label.f', h('span', tr('What to do (Markdown; [[ links an entry, a document, a project…)')), h('textarea', {
      rows: 4, value: nt.description, 'data-fk': 'tb-new-d', 'data-ac': 'text', 'data-ac-only': '#+', oninput: ev => { set('description', ev.target.value); autosize(ev); },
    })),
    h('div.tb-fields',
      h('label.f', h('span', tr('Assignee')), h('select', { onchange: ev => set('agent_id', ev.target.value) },
        h('option', { value: '', selected: !nt.agent_id }, tr('Nobody yet')),
        mine.map(a => h('option', { value: a.id, selected: String(a.id) === String(nt.agent_id) }, agentName(a))))),
      h('label.f', h('span', tr('Priority')), h('select', { onchange: ev => set('priority', +ev.target.value) },
        PRIORITY.map(([v, l]) => h('option', { value: v, selected: v === +nt.priority }, tr(l))))),
      h('label.f', h('span', tr('Due')), h('input', { type: 'date', value: nt.due, onchange: ev => set('due', ev.target.value) }))),
    scheduleEditor(nt.schedule, sc => set('schedule', sc, true)),
    h('div.toolbar', h('span.grow'),
      h('button.btn.ghost', { onclick: () => { ui.newTask = null; render(); } }, tr('Cancel')),
      h('button.btn.primary', { onclick: create }, tr('Create'))));
}

// ---------- schedule: none, every N minutes/hours/days, daily at a time ----------
const DAY_NAMES = () => Array.from({ length: 7 }, (_, i) => new Date(2024, 0, 1 + i).toLocaleDateString(LOCALE, { weekday: 'short' }));
const UNITS = [[1, 'minutes'], [60, 'hours'], [1440, 'days']];
// How a schedule reads ("Monday to Friday at 08:00").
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

function scheduleEditor(sc, onChange) {
  const kind = sc?.kind || 'none';
  const pick = k => onChange(k === 'none' ? null : k === 'every' ? { kind: 'every', every: sc?.every || 60 } : { kind: 'daily', at: sc?.at || '08:00', days: sc?.days || '12345' });
  const unit = sc?.kind === 'every' ? [...UNITS].reverse().find(([m]) => sc.every % m === 0) || UNITS[0] : UNITS[1];
  const names = DAY_NAMES();
  return h('div.task-ed-row.tb-sched',
    h('span.f', h('span', tr('Repeats'))),
    h('div.seg', { role: 'group', 'aria-label': tr('Repeats') }, [['none', tr('No')], ['daily', tr('At a time')], ['every', tr('Every…')]].map(([k, l]) =>
      h('button', { type: 'button', class: kind === k ? 'on' : null, 'aria-pressed': String(kind === k), onclick: () => pick(k) }, l))),
    kind === 'every' && h('span.task-every',
      h('input', { type: 'number', min: 1, value: sc.every / unit[0], 'aria-label': tr('How many'), onchange: ev => onChange({ kind: 'every', every: Math.max(5, Math.max(1, Math.round(+ev.target.value || 1)) * unit[0]) }) }),
      h('select.sm', { 'aria-label': tr('Unit'), onchange: ev => onChange({ kind: 'every', every: Math.max(5, Math.max(1, Math.round(sc.every / unit[0])) * +ev.target.value) }) },
        UNITS.map(([m, n]) => h('option', { value: m, selected: m === unit[0] }, { minutes: tr('minutes'), hours: tr('hours'), days: tr('days') }[n])))),
    kind === 'daily' && h('span.task-daily',
      h('input', { type: 'time', value: sc.at, 'aria-label': tr('Time'), onchange: ev => onChange({ ...sc, at: ev.target.value }) }),
      h('span.task-days', names.map((n, i) => {
        const d = String(i + 1);
        const on = sc.days.includes(d);
        return h('button.chip.sm', { type: 'button', class: on ? 'on' : null, 'aria-pressed': String(on),
          onclick: () => { const days = on ? sc.days.replace(d, '') : [...sc.days, d].sort().join(''); if (days) onChange({ ...sc, days }); } }, n);
      }))));
}

// ---------- one task ----------
// Its comments, runs and subtasks come with GET /api/agent-tasks/:id, read again when the data changes.
function dropFull(id) { ui.taskFull?.delete(id); }
function taskFull(id) {
  ui.taskFull ||= new Map();
  const c = ui.taskFull.get(id);
  const rev = S.data.rev;
  if (!c || (c.rev !== rev && !c.loading)) {
    ui.taskFull.set(id, { ...c, loading: true });
    api('GET', `/agent-tasks/${id}`).then(r => { ui.taskFull.set(id, { rev, data: r }); render(); })
      .catch(e => { ui.taskFull.set(id, { rev, data: c?.data || null, error: e.message }); render(); });
  }
  return c || null;
}

export function taskPage(D, id, agent) {
  const base = tasksOf(D).find(t => t.id === id);
  const fullc = taskFull(id);
  const t = base ? { ...fullc?.data, ...base } : fullc?.data;
  const back = agent && agent.owner_id === D.me.id ? `#/agenti/${agent.id}` : '#/agenti/board';
  if (!t) {
    return [h('a.btn.ghost.sm.tb-back', { href: back }, icon('back'), tr('Tasks')),
      h('div.empty', h('p', fullc?.error || (fullc ? tr('Loading…') : tr('Loading…'))))];
  }
  const mineBoard = t.owner_id === D.me.id;
  const mine = myAgents(D);
  const a = agentById(D, t.agent_id);
  const subs = tasksOf(D).filter(x => x.parent_id === t.id);
  const parent = t.parent_id && tasksOf(D).find(x => x.id === t.parent_id);
  const set = (fields, msg) => patchTask(t, fields, msg);
  const run = () => act(async () => { await api('POST', `/agent-tasks/${t.id}/run`); dropFull(t.id); },
    a ? tr('{name} runs it at its runner\'s next look', { name: agentName(a) }) : tr('Asked: it runs once it has an agent'));
  const del = async () => {
    if (!await askConfirm(subs.length ? tr('Delete "{title}" with its {n} subtasks, comments and runs?', { title: t.title, n: subs.length }) : tr('Delete "{title}" with its comments and runs?', { title: t.title }), { ok: tr('Delete'), danger: true })) return;
    act(async () => { await api('DELETE', `/agent-tasks/${t.id}`); location.hash = back; }, tr('Task deleted'));
  };
  const next = t.schedule && t.active ? nextRun({ ...t.schedule, active: t.active, last_run_at: t.last_run_at, created_at: t.created_at }) : null;
  return h('div.task-d', { class: `st-${t.status}` },
    h('div.toolbar.task-d-top',
      h('a.btn.ghost.sm.tb-back', { href: back }, icon('back'), agent && agent.owner_id === D.me.id ? tr('Tasks of {name}', { name: agentName(agent) }) : tr('All my tasks')),
      h('span.grow'),
      mineBoard && h('button.btn.sm', { onclick: run, title: tr('The runner starts it at its next look, also when it is switched off') }, icon('play'), tr('Run now')),
      mineBoard && h('button.icon-btn', { title: tr('Delete the task'), 'aria-label': tr('Delete'), onclick: del }, icon('trash'))),
    parent && h('p.muted.task-d-parent', tr('Subtask of'), ' ', h('a', { href: taskHref(parent) }, parent.title)),
    !mineBoard && h('p.muted', tr('On the board of {owner}, for their agent {agent}: you change its title and description, or cancel it.', { owner: userName(t.owner_id), agent: agentName(a) })),
    h('input.task-d-title', { value: t.title, maxlength: 200, 'aria-label': tr('Title'), 'data-fk': `tk-title-${t.id}`,
      onchange: ev => { const v = ev.target.value.trim(); if (v && v !== t.title) set({ title: v }); else ev.target.value = t.title; } }),
    h('div.tb-fields',
      h('label.f', h('span', tr('Status')), h('select', { class: `st-${t.status}`, disabled: !mineBoard && t.status === 'cancelled',
        onchange: ev => set({ status: ev.target.value }) },
      (mineBoard ? STATUSES : [t.status, 'cancelled'].filter((x, i, arr) => arr.indexOf(x) === i)).map(s => h('option', { value: s, selected: s === t.status }, statusLabel(s))))),
      mineBoard && h('label.f', h('span', tr('Assignee')), h('select', { onchange: ev => set({ agent_id: ev.target.value ? +ev.target.value : null }) },
        h('option', { value: '', selected: !t.agent_id }, tr('Nobody yet')),
        mine.map(x => h('option', { value: x.id, selected: x.id === t.agent_id }, agentName(x))))),
      mineBoard && h('label.f', h('span', tr('Priority')), h('select', { onchange: ev => set({ priority: +ev.target.value }) },
        PRIORITY.map(([v, l]) => h('option', { value: v, selected: v === t.priority }, tr(l))))),
      mineBoard && h('label.f', h('span', tr('Due')), h('input', { type: 'date', value: t.due || '', onchange: ev => set({ due: ev.target.value || null }) }))),
    mineBoard && h('div.tb-sched-box',
      scheduleEditor(t.schedule, sc => { if (base) base.schedule = sc; render(); set({ schedule: sc }); }),
      t.schedule && h('div.task-ed-row',
        h('label.check-row', h('input', { type: 'checkbox', checked: !!t.active, onchange: ev => set({ active: ev.target.checked }) }), h('span', tr('Active||task'))),
        h('span.muted', next ? tr('next: {when}', { when: fmtTime(next.toISOString()) }) : t.active ? '' : tr('switched off: only Run now starts it'))),
      t.schedule?.kind === 'daily' && h('label.check-row', h('input', { type: 'checkbox', checked: !!t.catch_up, onchange: ev => set({ catch_up: ev.target.checked }) }),
        h('span', tr('Make up a missed time'), h('span.muted.dev-sub', tr('If the computer was off at its time, it runs once as soon as the app is open again.')))),
      !t.schedule && h('label.check-row', h('input', { type: 'checkbox', checked: !!t.auto, onchange: ev => set({ auto: ev.target.checked }) }),
        h('span', tr('Start it by itself'), h('span.muted.dev-sub', tr('The runner starts it once, as soon as it can, without waiting for Run now.'))))),
    h('section.ag-sec',
      h('h3', tr('Description')),
      richField({ fk: `tk-desc-${t.id}`, value: t.description, md: true, rows: 4, cls: 'task-d-desc',
        placeholder: tr('What to do, in Markdown. [[ links an entry, a document, a project; #CODE an item.'),
        attrs: { 'data-ac': 'text', 'data-ac-only': '#+' }, onSave: v => set({ description: v }) })),
    t.result && h('section.ag-sec', h('h3', tr('Result')), h('div.md.task-d-result', mdText(t.result))),
    h('section.ag-sec',
      h('h3', tr('Subtasks'), subs.length > 0 && h('span.muted', ` ${subs.filter(x => !isOpen(x)).length}/${subs.length}`)),
      subs.length > 0 && h('div.tb-list', subs.map(x => taskRow(D, x, tasksOf(D).filter(y => y.parent_id === x.id), true))),
      mineBoard && h('input.tb-sub-in', { placeholder: tr('+ subtask (Enter)'), 'data-fk': `tk-sub-${t.id}`, 'aria-label': tr('New subtask'),
        onkeydown: ev => {
          if (ev.key !== 'Enter' || !ev.target.value.trim()) return;
          ev.preventDefault();
          const title = ev.target.value.trim();
          ev.target.value = '';
          act(() => api('POST', '/agent-tasks', { title, parent_id: t.id, agent_id: t.agent_id || null, today: today() }), tr('Subtask added'));
        } })),
    h('section.ag-sec', h('h3', tr('Comments')), comments(D, t, fullc)),
    h('section.ag-sec', h('h3', tr('Runs')), runs(D, t, fullc)),
    h('p.muted.task-d-meta', tr('Created {when} by {name}', { when: fmtTime(t.created_at), name: userName(t.created_by) }),
      t.updated_at !== t.created_at && ` · ${tr('changed {when}', { when: fmtTime(t.updated_at) })}`));
}

function comments(D, t, fullc) {
  const list = fullc?.data?.comments;
  const draft = ui.tkComment?.[t.id] || '';
  const send = () => {
    const text = (ui.tkComment?.[t.id] || '').trim();
    if (!text) return;
    act(async () => {
      await api('POST', `/agent-tasks/${t.id}/comments`, { text });
      ui.tkComment[t.id] = '';
      dropFull(t.id);
    });
  };
  return [
    list == null ? h('p.muted', tr('Loading…'))
      : !list.length ? h('p.muted', tr('No comments: the agents write their progress here, and you your remarks.'))
        : h('div.tk-comments', list.map(c => h('div.tk-c', { class: D.userById.get(c.user_id)?.bot ? 'agent' : null },
          h('div.tk-c-h', h('b', userName(c.user_id)), D.userById.get(c.user_id)?.bot ? h('span.bot-tag', tr('agent')) : null, h('span.muted', fmtTime(c.created_at))),
          h('div.md.tk-c-t', mdText(c.text))))),
    h('div.tk-c-new',
      h('textarea', { rows: 2, value: draft, placeholder: tr('Write a comment (⌘/Ctrl+Enter sends)'), 'data-fk': `tk-c-${t.id}`, 'data-ac': 'text', 'data-ac-only': '#+',
        'aria-label': tr('New comment'),
        oninput: ev => { (ui.tkComment ||= {})[t.id] = ev.target.value; autosize(ev); },
        onkeydown: ev => { if (ev.key === 'Enter' && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); send(); } } }),
      h('button.btn', { onclick: send }, icon('send'), tr('Send'))),
  ];
}

const REASON = { schedule: 'scheduled', catch_up: 'made up', run_now: 'Run now', auto: 'by itself', manual: 'started by hand', messages: 'answering messages' };
function runs(D, t, fullc) {
  const list = fullc?.data?.runs;
  if (list == null) return h('p.muted', tr('Loading…'));
  if (!list.length) return h('p.muted', tr('No runs yet. A run is one go of an agent at the task: started by the schedule, by Run now, or by the agent.'));
  return runList(D, list);
}

// Runs with their outcome, summary and steps (a task's; an agent's, withTask: the task's title or answering).
export function runList(D, list, withTask = false) {
  const dur = r => {
    if (!r.ended_at) return null;
    const s = Math.round((Date.parse(r.ended_at) - Date.parse(r.started_at)) / 1000);
    return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`;
  };
  return h('div.tk-runs', list.map(r => h('details.tk-run', { class: `r-${r.status}`, open: r.status === 'running' },
    h('summary',
      runMark(r.status), h('b', tr(RUN[r.status]?.[1] || r.status)),
      withTask && r.task_id && h('a', { href: `#/agenti/task/${r.task_id}`, onclick: ev => ev.stopPropagation() }, r.title || `#${r.task_id}`),
      h('span.muted', [fmtTime(r.started_at), dur(r), tr(REASON[r.reason] || r.reason || ''), r.runner, !withTask && r.agent_id && agentName(agentById(D, r.agent_id))].filter(Boolean).join(' · '))),
    r.summary && h('div.md.tk-run-s', mdText(r.summary)),
    Array.isArray(r.steps) && r.steps.length > 0 && h('ol.bot-steps', r.steps.map(st => h('li', { class: `k-${st.kind}` },
      h('span.muted', st.kind === 'run' ? '$' : st.kind === 'error' ? '!' : st.kind === 'ask' ? '?' : '›'), ' ', st.text))))));
}
