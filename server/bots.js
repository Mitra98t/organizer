// Bots: accounts used by a program (an AI assistant, a script) that take part in the workspace like a person: they
// can be mentioned and assigned things, they write in the chat, what they do shows with their name. A bot belongs
// to one workspace (users.workspace_id): its admins add it, rename it, give it a new token, remove it, and they see
// everything it creates. It has no password: only tokens, bound to that workspace. Another workspace may have a bot
// with the same username: it is a different account, with its own tokens and permissions.
// From the app only (not with a token): a token cannot create bots nor tokens. Who manages them: the workspace's admins
// and the members with the "Manage the agents" permission (canManageBots).
import { route } from './api.js';
import { acc, addMember, removeMember, workspaceById, getAccount, createApiToken, apiTokensOf, syncMirror } from './accounts.js';
import { currentWorkspace } from './db.js';
import { logAccess } from './access.js';
import { validUsername } from './auth.js';
import { dropUser } from './events.js';
import { fail, now, str } from './util.js';
import { db } from './db.js';
import { setWorking, addStep, canManageBots, canOwnBots, heartbeat, agentOf, askApproval, approvalOf, decideApproval, dropApproval, stopWorking, workingOf, controlOf } from './botstate.js';
import { notify } from './notify.js';
import { directChannel } from './chatdata.js';
import { tx } from './db.js';

const fromApp = user => user.api_token && fail(403, 'Bots are managed from the app');
const manager = user => canManageBots(user) || fail(403, 'Only admins and whoever may manage the agents');
// A bot of one's own (canOwnBots), or every bot for who manages the agents.
const mayOwn = user => canOwnBots(user) || fail(403, 'You may not create bots of your own in this workspace');
const mine = (user, bot) => bot.owner_id === user.id && canOwnBots(user);
const mayEdit = (user, bot) => canManageBots(user) || mine(user, bot) || fail(403, 'Only its owner, the admins and whoever manages the agents');

// The agent's settings of a bot (users.agent_conf), with their defaults: the folders where it works (the first is its
// working folder, the others more folders it may read and write; none = a folder of its own), the programs it may run
// besides org (always there), the web (WebSearch, WebFetch), the MCP servers (null = all those set up on the computer
// that runs the agent), the answers per hour, the minutes a conversation goes on without a tag after a mention (0 =
// never), botTurns (how many messages in a row it sends to other bots in a channel before a person writes again; 0 =
// it never answers bots), paused (it answers nothing), prompt (who it is and how it behaves: written by the admins, given to Claude
// with each request; empty = none), engine (claude: Claude Code through ACP, with its adapter claude-agent-acp; acp:
// another agent that speaks ACP, started with engineCommand).
export const AGENT_DEFAULTS = { dirs: [], programs: ['kicad-cli', 'python3', 'node'], web: true, mcp: null, maxPerHour: 200, followMinutes: 10, botTurns: 3, paused: false, prompt: '', engine: 'claude', engineCommand: '', approvals: 'edits', always: [], sessionMinutes: 30, callers: 'all' };
// callers: who may call the bot (mention it, write to it, assign or share it something): 'all', or the ids of the people
// allowed besides its owner ([] = its owner only, what a new bot starts with). Bots made before 0.34 answer everyone.
// sessionMinutes: how long a conversation with the bot stays open after the last message (its session remembers what was
// said and done); 0 = each answer from scratch.
// What the agent asks before doing (approvals): ask = every change in Organizer and every program not in the list;
// edits = deletions and programs not in the list; all = nothing. always: what was allowed for good ("Always allow").
export const APPROVALS = ['ask', 'edits', 'all'];
export const ENGINES = ['claude', 'acp'];
export const PROMPT_MAX = 4000;
export function agentConf(bot) {
  let c = {};
  try { c = JSON.parse(bot?.agent_conf || '{}') || {}; } catch { /* default */ }
  const conf = { ...AGENT_DEFAULTS, ...c };
  if (!c.dirs && bot?.agent_dir) conf.dirs = [bot.agent_dir]; // the single folder of before
  if (!ENGINES.includes(conf.engine)) conf.engine = 'claude'; // claude-classic (claude -p) is no more: Claude Code through ACP
  return conf;
}
const DIR_OK = d => /^(\/|~\/)/.test(d) && !/[\n\r\0]/.test(d) && d.length <= 400;
const PROGRAM_OK = p => /^[a-z0-9][a-z0-9._+-]{0,40}$/i.test(p) && p !== 'org';
function checkConf(b, old) {
  const c = { ...old };
  if ('dirs' in b) {
    const dirs = [...new Set((Array.isArray(b.dirs) ? b.dirs : []).map(d => String(d).trim()).filter(Boolean))];
    if (dirs.length > 10 || !dirs.every(DIR_OK)) fail(400, 'Each folder must be an absolute path on the computer that runs the agent (e.g. /srv/bots/lab or ~/bots/lab); at most 10');
    c.dirs = dirs;
  }
  if ('programs' in b) {
    const programs = [...new Set((Array.isArray(b.programs) ? b.programs : []).map(p => String(p).trim()).filter(Boolean))];
    if (programs.length > 30 || !programs.every(PROGRAM_OK)) fail(400, 'A program is the name of a command (e.g. kicad-cli, python3): letters, digits, . _ + -; at most 30');
    c.programs = programs;
  }
  if ('web' in b) c.web = !!b.web;
  if ('mcp' in b) {
    if (b.mcp !== null && !(Array.isArray(b.mcp) && b.mcp.every(n => /^[\w.-]{1,60}$/.test(n)))) fail(400, 'Invalid MCP servers');
    c.mcp = b.mcp === null ? null : [...new Set(b.mcp)];
  }
  if ('maxPerHour' in b) c.maxPerHour = Math.max(1, Math.min(2000, Math.round(+b.maxPerHour) || AGENT_DEFAULTS.maxPerHour));
  if ('followMinutes' in b) c.followMinutes = Math.max(0, Math.min(120, Math.round(+b.followMinutes) || 0));
  if ('botTurns' in b) c.botTurns = Math.max(0, Math.min(50, Math.round(+b.botTurns) || 0));
  if ('paused' in b) c.paused = !!b.paused;
  if ('engine' in b) c.engine = ENGINES.includes(b.engine) ? b.engine : fail(400, `The engine must be one of ${ENGINES.join(', ')}`);
  if ('engineCommand' in b) {
    const cmd = String(b.engineCommand ?? '').trim();
    if (cmd.length > 300 || /[\n\r\0]/.test(cmd)) fail(400, 'The command of the agent: one line, at most 300 characters');
    c.engineCommand = cmd;
  }
  if ('sessionMinutes' in b) c.sessionMinutes = Math.max(0, Math.min(240, Math.round(+b.sessionMinutes) || 0));
  if ('callers' in b) {
    if (b.callers === 'all') c.callers = 'all';
    else if (Array.isArray(b.callers) && b.callers.length <= 200) {
      c.callers = [...new Set(b.callers.map(Number))].filter(id => db.prepare('SELECT 1 FROM users WHERE id = ? AND member = 1 AND bot = 0').get(id));
    } else fail(400, 'Who may call it: "all" or a list of people');
  }
  if ('approvals' in b) c.approvals = APPROVALS.includes(b.approvals) ? b.approvals : fail(400, `Approvals must be one of ${APPROVALS.join(', ')}`);
  if ('always' in b) {
    const always = [...new Set((Array.isArray(b.always) ? b.always : []).map(k => String(k).trim()).filter(Boolean))];
    if (always.length > 100 || !always.every(k => k.length <= 120 && !/[\n\r]/.test(k))) fail(400, 'Invalid list of what is always allowed');
    c.always = always;
  }
  if ('prompt' in b) {
    const prompt = String(b.prompt ?? '').replace(/\r\n?/g, '\n').replace(/\0/g, '').trim();
    if (prompt.length > PROMPT_MAX) fail(400, `The instructions can be at most ${PROMPT_MAX} characters`);
    c.prompt = prompt;
  }
  return c;
}
// How much Claude thinks before answering (claude --effort).
const EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max'];
const tokenName = ws => `bot · ${ws.name}`.slice(0, 60);
const botOf = (ws, id) => {
  const bot = getAccount(id);
  return bot?.kind === 'bot' && bot.workspace_id === ws.id ? bot : fail(404, 'Bot not found');
};

// The bots of the workspace, with their tokens, their agent's settings and how the agent is (connected or not, where).
route('GET', '/api/admin/bots', ({ user }) => {
  mayOwn(user);
  const wsId = currentWorkspace();
  const all = canManageBots(user); // otherwise only one's own
  return acc.prepare(`SELECT id, username, name, owner_id, agent_dir, agent_model, agent_effort, agent_conf, created_at FROM users
    WHERE kind = 'bot' AND workspace_id = ? ${all ? '' : 'AND owner_id = ?'} ORDER BY name COLLATE NOCASE`).all(...(all ? [wsId] : [wsId, user.id]))
    .map(({ agent_conf: _, ...b }) => ({ ...b, conf: agentConf({ ...b, agent_conf: _ }), agent: agentOf(b.id), tokens: apiTokensOf(b.id, wsId), tasks: tasksOf(b.id) }));
});

// A new bot in this workspace. The answer has its token, shown only now.
route('POST', '/api/admin/bots', async ({ req, user, body }) => {
  mayOwn(user);
  fromApp(user);
  const b = await body();
  const ws = workspaceById(currentWorkspace());
  const username = str(b.username, 32);
  if (!validUsername(username)) fail(400, 'Username: 2-32 characters among letters, digits, . _ - (not "all" nor "tutti")');
  if (acc.prepare("SELECT 1 FROM users WHERE username = ? AND kind != 'bot'").get(username)) fail(409, 'Username already taken');
  if (acc.prepare("SELECT 1 FROM users WHERE username = ? AND kind = 'bot' AND workspace_id = ?").get(username, ws.id)) fail(409, 'This bot is already in the workspace');
  // No password ('!' matches none) and no Organizer tour (onboarded); owner_id = who added it, for the record.
  // A new bot answers only its owner until they choose otherwise (Agents → Permissions → Who may call it).
  const id = Number(acc.prepare(`INSERT INTO users (username, name, pass, created_at, kind, owner_id, onboarded_at, lang, workspace_id, agent_conf)
    VALUES (?, ?, '!', ?, 'bot', ?, ?, ?, ?, ?)`).run(username, str(b.name, 60) || username, now(), user.id, now(), user.lang || 'en', ws.id, JSON.stringify({ callers: [] })).lastInsertRowid);
  addMember(ws, id, 'member');
  const token = createApiToken(id, tokenName(ws), ws.id);
  logAccess(req, 'token_created', { userId: id, username });
  return { bot: getAccount(id), token: token.token };
});

// New token for the bot: the previous ones stop working (e.g. a token lost or leaked).
route('POST', '/api/admin/bots/:id/token', ({ req, params, user }) => {
  fromApp(user);
  const ws = workspaceById(currentWorkspace());
  const bot = botOf(ws, params.id);
  mayEdit(user, bot);
  acc.prepare('DELETE FROM api_tokens WHERE user_id = ?').run(bot.id);
  dropUser(bot.id, ws.id); // its open connections (the event stream) close
  const token = createApiToken(bot.id, tokenName(ws), ws.id);
  logAccess(req, 'token_created', { userId: bot.id, username: bot.username });
  return { token: token.token };
});

// Any admin of the workspace renames it, or chooses the folder where its agent works (agent_dir: an absolute path
// on the computer that runs the agent, read there with GET /api/me; empty = a folder of its own), the Claude model it
// answers with (agent_model: an alias like opus or a model's full name) and how much it thinks (agent_effort); empty =
// Claude Code's default.
route('PATCH', '/api/admin/bots/:id', async ({ params, user, body }) => {
  const ws = workspaceById(currentWorkspace());
  const bot = botOf(ws, params.id);
  mayEdit(user, bot);
  const b = await body();
  if ('name' in b) {
    acc.prepare('UPDATE users SET name = ? WHERE id = ?').run(str(b.name, 60) || bot.username, bot.id);
    syncMirror(ws, bot.id);
  }
  if ('agent_dir' in b) {
    const dir = str(b.agent_dir, 400);
    if ((dir && !/^(\/|~\/)/.test(dir)) || /[\n\r]/.test(dir)) fail(400, 'The folder must be an absolute path on the computer that runs the agent (e.g. /srv/bots/lab or ~/bots/lab), or empty for its own');
    acc.prepare('UPDATE users SET agent_dir = ? WHERE id = ?').run(dir || null, bot.id);
  }
  if ('agent_model' in b) {
    const model = str(b.agent_model, 80);
    if (model && !/^[a-z0-9][a-z0-9.\-[\]]*$/i.test(model)) fail(400, 'The model must be an alias (fable, opus, sonnet, haiku) or a model\'s full name, or empty for the default');
    acc.prepare('UPDATE users SET agent_model = ? WHERE id = ?').run(model || null, bot.id);
  }
  if ('agent_effort' in b) {
    const effort = str(b.agent_effort, 10);
    if (effort && !EFFORTS.includes(effort)) fail(400, `The effort must be one of ${EFFORTS.join(', ')}, or empty for the default`);
    acc.prepare('UPDATE users SET agent_effort = ? WHERE id = ?').run(effort || null, bot.id);
  }
  // The other settings (Settings → Agents): only those given change. agent_dir follows the first folder (older agents).
  if (['dirs', 'programs', 'web', 'mcp', 'maxPerHour', 'followMinutes', 'botTurns', 'paused', 'prompt', 'engine', 'engineCommand', 'approvals', 'always', 'sessionMinutes', 'callers'].some(k => k in b)) {
    const conf = checkConf(b, agentConf(bot));
    acc.prepare('UPDATE users SET agent_conf = ?, agent_dir = ? WHERE id = ?').run(JSON.stringify(conf), conf.dirs[0] || null, bot.id);
  }
});

// Removing a bot from the workspace (its account, tokens and settings; what it wrote stays).
route('DELETE', '/api/admin/bots/:id', ({ params, user }) => {
  const ws = workspaceById(currentWorkspace());
  const bot = botOf(ws, params.id);
  mayEdit(user, bot);
  removeMember(ws, bot.id);
  db.prepare('DELETE FROM bot_access WHERE bot_id = ?').run(bot.id);
  db.prepare('DELETE FROM bot_tasks WHERE bot_id = ?').run(bot.id);
  acc.prepare('DELETE FROM api_tokens WHERE user_id = ?').run(bot.id);
  dropUser(bot.id, ws.id);
});

// The agent's heartbeat (once a minute, with the bot's token): which computer, which version, which of its programs
// and MCP servers are there. Settings → Agents shows it.
route('POST', '/api/bots/heartbeat', async ({ user, body }) => {
  if (!user.bot) fail(403, 'Only bots');
  const b = await body();
  const programs = Object.fromEntries(Object.entries(b.programs && typeof b.programs === 'object' ? b.programs : {}).slice(0, 40).map(([k, v]) => [str(k, 40), !!v]));
  heartbeat(user.id, {
    host: str(b.host, 80), version: str(b.version, 40), programs, work: str(b.work, 400),
    engine: b.engine && typeof b.engine === 'object' ? { command: str(b.engine.command, 80), found: !!b.engine.found } : null,
    mcp: (Array.isArray(b.mcp) ? b.mcp : []).slice(0, 40).map(n => str(n, 60)),
  });
}, { quiet: true });

// The agent of a bot says when it starts answering ({working: true, where: "#channel"} or {entry: id}, for: who
// asked), each step ({step: {kind, text}}) and when it is done ({working: false}): the app shows it turning around
// the connection dot, and the steps on a click.
const STEP_KINDS = ['run', 'say', 'error', 'ask'];
route('POST', '/api/bots/working', async ({ user, body }) => {
  if (!user.bot) fail(403, 'Only bots');
  const b = await body();
  const ws = currentWorkspace();
  if (b.step) {
    addStep(ws, user.id, { kind: STEP_KINDS.includes(b.step.kind) ? b.step.kind : 'say', text: str(b.step.text, 400) });
    return;
  }
  setWorking(ws, user.id, b.working ? { where: str(b.where, 80), channel: +b.channel || null, entry: +b.entry || null, for: +b.for || null } : null);
});

// ---------- approvals and stop (botstate.js) ----------
// The agent asks: what (as people read it: "org rm 12", "uname -a"), key (what "Always allow" remembers: "org rm",
// "run uname"), who asked the bot and where. That person is told; they, or whoever manages the agents, answer.
route('POST', '/api/bots/approvals', async ({ user, body }) => {
  if (!user.bot) fail(403, 'Only bots');
  const b = await body();
  const ws = currentWorkspace();
  const w = workingOf(ws, user.id);
  const info = { for: +b.for || w?.for || null, channel: +b.channel || w?.channel || null, entry: +b.entry || w?.entry || null, what: str(b.what, 400), key: str(b.key, 120) };
  if (!info.what) fail(400, 'What to approve is missing');
  const id = askApproval(ws, user.id, info);
  if (info.for) {
    notify([info.for], {
      ws, kind: 'mention', actor: user.id, title: ['{actor} asks for your approval', { actor: user.name || user.username }], body: info.what,
      url: info.channel ? `#/chat?c=${info.channel}` : info.entry ? `#/v/${info.entry}` : '', tag: `bot-ask-${ws}-${user.id}`,
    });
  }
  return { id };
});

// The agent, while it answers: whether it was stopped, and the answers to its requests.
route('GET', '/api/bots/control', ({ user }) => {
  if (!user.bot) fail(403, 'Only bots');
  return controlOf(currentWorkspace(), user.id);
}, { quiet: true });

// The agent gave up waiting (or the answer ended): the request goes.
route('DELETE', '/api/bots/approvals/:id', ({ user, params }) => {
  const a = approvalOf(params.id);
  if (a && a.bot === user.id) dropApproval(a.id);
});

// An answer to a request: allow (this once), always (remembered in the bot's settings: only who manages the agents),
// deny. Whoever asked the bot, or whoever manages the agents.
route('POST', '/api/bots/approvals/:id', async ({ user, params, body }) => {
  const a = approvalOf(params.id);
  if (!a || a.ws !== currentWorkspace() || a.status !== 'pending') fail(404, 'This request is no longer waiting');
  const bot = getAccount(a.bot);
  const manager = canManageBots(user) || (!!bot && mine(user, bot));
  if (!manager && a.for !== user.id) fail(403, 'Only whoever asked the bot, or whoever manages the agents, answers');
  const { decision } = await body();
  if (!['allow', 'always', 'deny'].includes(decision)) fail(400, 'The answer is allow, always or deny');
  if (decision === 'always') {
    if (!manager) fail(403, 'Only whoever manages the agents allows something for good');
    if (bot && a.key) {
      const conf = agentConf(bot);
      if (!conf.always.includes(a.key)) {
        conf.always = [...conf.always, a.key].slice(-100);
        acc.prepare('UPDATE users SET agent_conf = ? WHERE id = ?').run(JSON.stringify(conf), bot.id);
      }
    }
  }
  decideApproval(a.id, decision, user.id);
});

// Stop: the bot's answer in progress ends (the agent sees it within a few seconds).
route('POST', '/api/bots/:id/stop', ({ user, params }) => {
  const ws = currentWorkspace();
  const w = workingOf(ws, +params.id);
  if (!w || w.done) fail(404, 'The bot is not answering');
  const bot = getAccount(+params.id);
  if (!canManageBots(user) && w.for !== user.id && !(bot && mine(user, bot))) fail(403, 'Only whoever asked the bot, or whoever manages the agents, stops it');
  stopWorking(ws, +params.id, user.id);
});

// ---------- access to people's things ----------
// What a bot sees of a person (bot_access, api.js visibility): areas among todo, note, mail, projects, contacts,
// docnotes, and how much: created (what the person creates) or sees (everything the person sees: shared with them,
// assigned…). The admins and whoever manages the agents give it for any person; the owner of a bot only for their own
// things. The person is told, and sees it in Settings → Privacy. areas [] takes it away.
export const ACCESS_AREAS = ['todo', 'note', 'mail', 'projects', 'contacts', 'docnotes'];
route('PUT', '/api/bots/:id/access/:person', async ({ user, params, body }) => {
  fromApp(user);
  const ws = workspaceById(currentWorkspace());
  const bot = botOf(ws, params.id);
  const person = +params.person;
  const p = db.prepare('SELECT id, bot FROM users WHERE id = ? AND member = 1').get(person) || fail(404, 'Person not found');
  if (p.bot) fail(400, 'Access is given to people\'s things, not to other bots\'');
  if (!canManageBots(user) && !(mine(user, bot) && person === user.id)) fail(403, 'You may give your own bots access to your own things only');
  const b = await body();
  const areas = [...new Set(Array.isArray(b.areas) ? b.areas : [])];
  if (!areas.every(a => ACCESS_AREAS.includes(a))) fail(400, `Areas among ${ACCESS_AREAS.join(', ')}`);
  const scope = b.scope === 'sees' ? 'sees' : 'created';
  const before = db.prepare('SELECT area FROM bot_access WHERE bot_id = ? AND person_id = ?').all(bot.id, person).map(r => r.area);
  db.exec('BEGIN');
  try {
    db.prepare('DELETE FROM bot_access WHERE bot_id = ? AND person_id = ?').run(bot.id, person);
    for (const a of areas) db.prepare('INSERT INTO bot_access (bot_id, person_id, area, scope, granted_by, granted_at) VALUES (?, ?, ?, ?, ?, ?)').run(bot.id, person, a, scope, user.id, now());
    db.exec('COMMIT');
  } catch (e) {
    db.exec('ROLLBACK');
    throw e;
  }
  // The person is told when someone else gives a bot more of their things.
  const added = areas.filter(a => !before.includes(a));
  if (person !== user.id && added.length) {
    notify([person], {
      ws: ws.id, kind: 'security', actor: user.id, url: '#/impostazioni/privacy',
      title: ['{actor} gave {bot} access to your things', { actor: user.name || user.username, bot: bot.name || bot.username }],
      body: added.join(', '),
    });
  }
});

// ---------- scheduled tasks ----------
// What a bot does by itself at set times, explained with a prompt: every N minutes (kind every), or at a time of the
// day on some days of the week (kind daily, at HH:MM, days 1-7 from Monday). The bot's agent, on its computer, reads its
// tasks, decides when one is due (with that computer's clock: cli/lib/schedule.js) and runs it like a request, answering
// in the task's channel. Run now asks for it at once. Who manages the bot (manager or its owner) manages its tasks.
const TASK_FIELDS = 'id, bot_id, title, prompt, kind, every, at, days, channel_id, active, run_now, last_run_at, last_status, created_by, created_at, updated_at';
export const tasksOf = botId => db.prepare(`SELECT ${TASK_FIELDS} FROM bot_tasks WHERE bot_id = ? ORDER BY title COLLATE NOCASE, id`).all(botId);
const taskById = id => db.prepare(`SELECT ${TASK_FIELDS} FROM bot_tasks WHERE id = ?`).get(+id) || fail(404, 'Task not found');

function checkTask(b, old, botId) {
  const t = { ...old };
  if ('title' in b) t.title = str(b.title, 120) || fail(400, 'The task needs a name');
  if ('prompt' in b) {
    t.prompt = String(b.prompt ?? '').replace(/\r\n?/g, '\n').replace(/\0/g, '').trim();
    if (!t.prompt) fail(400, 'Write what the bot has to do');
    if (t.prompt.length > PROMPT_MAX) fail(400, `The instructions can be at most ${PROMPT_MAX} characters`);
  }
  if ('kind' in b) t.kind = ['every', 'daily'].includes(b.kind) ? b.kind : fail(400, 'The schedule is every (minutes) or daily (at a time)');
  if ('every' in b) {
    const n = Math.round(+b.every);
    if (!(n >= 5 && n <= 60 * 24 * 31)) fail(400, 'Every: from 5 minutes to 31 days');
    t.every = n;
  }
  if ('at' in b) {
    const m = String(b.at || '').match(/^([01]?\d|2[0-3]):([0-5]\d)$/) || fail(400, 'The time is HH:MM');
    t.at = `${m[1].padStart(2, '0')}:${m[2]}`;
  }
  if ('days' in b) {
    const days = [...new Set(String(b.days || '').replace(/[^1-7]/g, ''))].sort().join('');
    t.days = days || fail(400, 'Choose at least one day');
  }
  if ('channel_id' in b) {
    if (b.channel_id == null || b.channel_id === '') t.channel_id = null;
    else {
      const ch = db.prepare(`SELECT c.id FROM chat_channels c WHERE c.id = ? AND c.deleted_at IS NULL AND (c.everyone = 1
        OR EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.user_id = ? AND m.can_write = 1))`).get(+b.channel_id, botId);
      t.channel_id = ch?.id ?? fail(400, 'The bot cannot write in that channel: add it to the channel first');
    }
  }
  if ('active' in b) t.active = b.active ? 1 : 0;
  if (t.kind === 'every' && !t.every) fail(400, 'Every how many minutes?');
  if (t.kind === 'daily' && !t.at) fail(400, 'At what time?');
  return t;
}

route('POST', '/api/admin/bots/:id/tasks', async ({ params, user, body }) => {
  const bot = botOf(workspaceById(currentWorkspace()), params.id);
  mayEdit(user, bot);
  const t = checkTask(await body(), { kind: 'daily', every: null, at: null, days: '1234567', channel_id: null, active: 1 }, bot.id);
  if (!t.title || !t.prompt) fail(400, 'The task needs a name and what to do');
  const at = now();
  const id = Number(db.prepare(`INSERT INTO bot_tasks (bot_id, title, prompt, kind, every, at, days, channel_id, active, created_by, created_at, updated_at)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`).run(bot.id, t.title, t.prompt, t.kind, t.every ?? null, t.at ?? null, t.days, t.channel_id ?? null, t.active, user.id, at, at).lastInsertRowid);
  return { id };
});

const taskFor = (user, id) => {
  const t = taskById(id);
  mayEdit(user, botOf(workspaceById(currentWorkspace()), t.bot_id));
  return t;
};

route('PATCH', '/api/admin/bot-tasks/:id', async ({ params, user, body }) => {
  const old = taskFor(user, params.id);
  const t = checkTask(await body(), old, old.bot_id);
  db.prepare(`UPDATE bot_tasks SET title = ?, prompt = ?, kind = ?, every = ?, at = ?, days = ?, channel_id = ?, active = ?, updated_at = ? WHERE id = ?`)
    .run(t.title, t.prompt, t.kind, t.every ?? null, t.at ?? null, t.days, t.channel_id ?? null, t.active, now(), t.id);
});

route('DELETE', '/api/admin/bot-tasks/:id', ({ params, user }) => {
  db.prepare('DELETE FROM bot_tasks WHERE id = ?').run(taskFor(user, params.id).id);
});

// Run now: the agent sees it within a minute (also for a task switched off).
route('POST', '/api/admin/bot-tasks/:id/run', ({ params, user }) => {
  db.prepare('UPDATE bot_tasks SET run_now = ? WHERE id = ?').run(now(), taskFor(user, params.id).id);
});

// The agent: its bot's tasks (with the channel's name, for the prompt) …
route('GET', '/api/bots/tasks', ({ user }) => {
  if (!user.bot) fail(403, 'Only bots');
  return db.prepare(`SELECT t.id, t.title, t.prompt, t.kind, t.every, t.at, t.days, t.channel_id, c.name AS channel, t.active, t.run_now,
    t.last_run_at, t.last_status, t.created_by, t.created_at FROM bot_tasks t LEFT JOIN chat_channels c ON c.id = t.channel_id AND c.deleted_at IS NULL
    WHERE t.bot_id = ?`).all(user.id).map(t => ({ ...t, ...taskChannel(user.id, t) }));
}, { quiet: true });

// A task without a channel reports in the private chat between the bot and whoever made the task (made if missing).
function taskChannel(botId, t) {
  if (t.channel) return { channel_id: t.channel_id, channel: t.channel };
  const who = db.prepare('SELECT id FROM users WHERE id = ? AND member = 1 AND bot = 0').get(t.created_by);
  if (!who) return { channel_id: null, channel: null };
  const c = tx(() => directChannel(botId, who.id));
  return { channel_id: c.id, channel: c.name, direct: true };
}

// … and how a run went: running (it starts now: the run requested is taken), ok, error, skipped.
route('POST', '/api/bots/tasks/:id/ran', async ({ params, user, body }) => {
  if (!user.bot) fail(403, 'Only bots');
  const t = taskById(params.id);
  if (t.bot_id !== user.id) fail(404, 'Task not found');
  const b = await body();
  const status = ['running', 'ok', 'error', 'skipped'].includes(b.status) ? b.status : fail(400, 'Invalid status');
  if (status === 'running') db.prepare('UPDATE bot_tasks SET last_run_at = ?, last_status = ?, run_now = NULL WHERE id = ?').run(now(), status, t.id);
  else db.prepare('UPDATE bot_tasks SET last_status = ? WHERE id = ?').run(status, t.id);
});
