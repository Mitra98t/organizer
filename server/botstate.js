// What the bots are doing right now: the agent (cli/lib/cmd-agent.js) says when it starts answering, each step
// (a command it runs, a note) and when it is done; the app shows a ring turning around the connection dot and, on a
// click, the steps. In memory, per workspace; forgotten after a few minutes without news (agent crashed, network).
// The steps are seen only by whoever asked and by the admins (the bot is the workspace's): the others see that it
// is answering and where.
import { bump } from './events.js';

// Who manages the bots and their agents of a workspace: its admins, and the members (people, not bots) given the
// "Manage the agents" permission (perms.agenti, like perms.canali for the channels).
export const canManageBots = user => !!user && !user.bot && (!!user.is_admin || user.perms?.agenti === 'write');
// Who may make bots of their own (perms.bot, "Create their own bots"): they manage those, and may give them access to
// their own things; the admins and whoever manages the agents see and manage every bot.
export const canOwnBots = user => !!user && !user.bot && (canManageBots(user) || user.perms?.bot === 'write');

// The agents' heartbeat (cli/lib/cmd-agent.js, once a minute with each bot's token): on which computer, which version,
// which programs and MCP servers it finds there. In memory: after a restart of the server they come back within a minute.
const beats = new Map(); // bot id → { at, host, version, programs: { name: found }, mcp: [names] }
export const heartbeat = (botId, info) => beats.set(botId, { ...info, at: new Date().toISOString() });
export const agentOf = botId => beats.get(botId) || null;

const KEEP = 6 * 60e3;
const KEEP_DONE = 2 * 60e3; // a finished answer stays (done) for a while: the steps can still be read
const MAX_STEPS = 50;
const working = new Map(); // `${wsId}:${userId}` → { user_id, where, entry, for, started, steps, until }

function expireLater(k, wsId) {
  setTimeout(() => {
    if (working.has(k) && working.get(k).until <= Date.now()) {
      working.delete(k);
      bump(null, wsId);
    }
  }, KEEP + 1000).unref();
}

// info null = done; otherwise { where, channel, entry, for }.
export function setWorking(wsId, userId, info) {
  const k = `${wsId}:${userId}`;
  dropApprovalsOf(wsId, userId); // a new answer, or the end of one: what it asked is no longer waiting
  if (!info) {
    const w = working.get(k);
    if (!w) return;
    Object.assign(w, { done: true, until: Date.now() + KEEP_DONE });
    setTimeout(() => {
      if (working.get(k) === w && w.until <= Date.now()) {
        working.delete(k);
        bump(null, wsId);
      }
    }, KEEP_DONE + 1000).unref();
    return;
  }
  working.set(k, { user_id: userId, ...info, started: new Date().toISOString(), steps: [], until: Date.now() + KEEP });
  expireLater(k, wsId);
}

// A step of the answer in progress ({ kind: 'run' | 'say' | 'error', text }); false if it is not working.
export function addStep(wsId, userId, step) {
  const k = `${wsId}:${userId}`;
  const w = working.get(k);
  if (!w || w.done) return false;
  w.steps.push({ ...step, at: new Date().toISOString() });
  if (w.steps.length > MAX_STEPS) w.steps.splice(0, w.steps.length - MAX_STEPS);
  w.until = Date.now() + KEEP;
  expireLater(k, wsId);
  return true;
}

// For /api/sync: who is working in the workspace, on what (a channel "#name" or an entry id), since when; the steps
// only to whoever asked (viewer) and to the admins.
export const botsWorking = (wsId, viewer, admin = false) => [...working.entries()]
  .filter(([k, v]) => k.startsWith(`${wsId}:`) && v.until > Date.now())
  .map(([, v]) => ({
    user_id: v.user_id, where: v.where, channel: v.channel || null, entry: v.entry, for: v.for, started: v.started, done: !!v.done, stopped: !!v.stop,
    steps: admin || viewer === v.for ? v.steps : null,
  }));

// ---------- approvals and stop ----------
// What a bot's agent may not do by itself (Settings → Agents → Approvals) it asks: the request waits here until whoever
// asked the bot, or whoever manages the agents, answers (allow once, always, deny) from the chat or the dot's panel.
// The agent reads the answer (GET /api/bots/control, every few seconds while it waits) and gives up after a few
// minutes (then it is a no). Stop: whoever asked or manages the agents stops the answer in progress.
const ASK_KEEP = 5 * 60e3;
const approvals = new Map(); // id → { id, ws, bot, for, channel, entry, what, key, created, status, by }
let nextApproval = 1;

export function askApproval(wsId, botId, info) {
  const id = nextApproval++;
  approvals.set(id, { id, ws: wsId, bot: botId, ...info, created: new Date().toISOString(), status: 'pending', by: null });
  setTimeout(() => { if (approvals.delete(id)) bump(null, wsId); }, ASK_KEEP).unref();
  bump(null, wsId);
  return id;
}
export const approvalOf = id => approvals.get(+id) || null;
export function decideApproval(id, status, by) {
  const a = approvals.get(+id);
  if (!a || a.status !== 'pending') return false;
  Object.assign(a, { status, by });
  bump(null, a.ws);
  return true;
}
export function dropApproval(id) {
  const a = approvals.get(+id);
  if (a && approvals.delete(+id)) bump(null, a.ws);
}
const dropApprovalsOf = (wsId, botId) => {
  for (const [id, a] of approvals) if (a.ws === wsId && a.bot === botId) approvals.delete(id);
};

// For /api/sync: the requests waiting for an answer that this person may give.
export const botApprovals = (wsId, viewer, manager = false, owned = []) => [...approvals.values()]
  .filter(a => a.ws === wsId && a.status === 'pending' && (manager || a.for === viewer || owned.includes(a.bot)))
  .map(({ id, bot, for: who, channel, entry, what, key, created }) => ({ id, bot, for: who, channel, entry, what, key, created }));

// Stop the answer in progress: false if the bot is not answering.
export function stopWorking(wsId, botId, by) {
  const w = working.get(`${wsId}:${botId}`);
  if (!w || w.done) return false;
  w.stop = by;
  bump(null, wsId);
  return true;
}
export const workingOf = (wsId, botId) => working.get(`${wsId}:${botId}`) || null;

// For the agent: whether its answer was stopped, and the answers to its requests.
export function controlOf(wsId, botId) {
  const decisions = {};
  for (const a of approvals.values()) if (a.ws === wsId && a.bot === botId && a.status !== 'pending') decisions[a.id] = a.status;
  return { stop: workingOf(wsId, botId)?.stop || null, decisions };
}
