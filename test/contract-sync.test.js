// Contract: GET /api/sync, the one answer the app reads everything from, and GET /api/events, the stream that tells it
// to read again. The top-level keys and the keys of every kind of object are fixed here: another implementation of the
// server must give exactly these (an admin and a member with restricted permissions get the same keys; what they
// cannot read comes empty). See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer, hasKeys, keys, isIso, isError, until, serverBin } from './helpers/server.js';

let srv;
let anna; // a member, restricted below
let botToken;
let agentToken;
// The Node server (0.35) has bots, the Go server personal agents (bots become agents when it opens the data): the keys
// of each, the rest the same. The agents are tested in go/internal/agents/agents_test.go.
const AGENTS = !!serverBin;
let tbToken; // fede's token for the Thunderbird extension

const BOT_KEYS = ['botAccess', 'botApprovals', 'botsWorking', 'canManageBots', 'canOwnBots'];
const AGENT_KEYS = ['agentApprovals', 'agentLinks', 'agentRules', 'agentTasks', 'agents'];
const SYNC_KEYS = [
  ...(AGENTS ? AGENT_KEYS : BOT_KEYS), 'accessFailed', 'attachments', 'canManageChannels',
  'categoryColors', 'chat', 'chatChannels', 'chatUnread', 'contacts', 'customDocKinds', 'docKinds', 'docNotes', 'docs', 'entries',
  'entryDeps', 'entryItems', 'entryProjects', 'feedbackOpen', 'folders', 'itemAliases', 'itemLinks', 'itemVersions', 'items', 'logs',
  'mailExt', 'mailExtVersion', 'mailIgnore', 'mailMsgs', 'mailThreads', 'mailTopics', 'me', 'memberPerms', 'myAddresses',
  'notifUnread', 'notifications', 'onboarded', 'perms', 'projectItems', 'projectTrees', 'projects', 'pushDevices', 'releaseItems',
  'releases', 'rev', 'shares', 'threadLinks', 'topicLinks', 'tourWs', 'trashCount', 'users', 'workspace', 'workspaces',
];

// The keys of each kind of object in the lists of /api/sync.
const SHAPES = {
  users: ['bot', 'bot_owner', 'id', 'is_admin', 'member', 'name', 'username'],
  workspaces: ['id', 'name', 'role', 'tour'],
  projects: ['created_at', 'created_by', 'deleted_at', 'deleted_by', 'hue', 'id', 'name', 'notes', 'parent_id', 'private', 'shared_all',
    'status', 'tag', 'updated_at'],
  entries: ['archived_at', 'assignee_id', 'awaiting_reply', 'client_id', 'contact', 'created_at', 'created_by', 'deleted_at', 'deleted_by',
    'done_at', 'due', 'eventually', 'id', 'kind', 'mail_cc', 'mail_subject', 'mail_thread', 'notes', 'parent_id', 'pinned', 'private',
    'project_id', 'reply_to', 'shared_all', 'thread_id', 'title', 'updated_at'],
  logs: ['created_at', 'entry_id', 'id', 'system', 'text', 'user_id'],
  entryDeps: ['after_id', 'entry_id'],
  entryItems: ['entry_id', 'item_id'],
  items: ['category', 'code', 'created_at', 'created_by', 'deleted_at', 'deleted_by', 'firmware', 'head', 'id', 'location', 'name', 'notes',
    'qty', 'status', 'updated_at', 'url'],
  itemVersions: ['created_at', 'created_by', 'history_id', 'id', 'item_id', 'note', 'tag'],
  releases: ['created_at', 'created_by', 'id', 'item_id', 'name', 'notes'],
  releaseItems: ['code', 'item_id', 'release_id', 'tag', 'version_id'],
  projectTrees: ['item_id', 'project_id'],
  itemAliases: ['code', 'item_id'],
  itemLinks: ['child_id', 'parent_id'],
  entryProjects: ['entry_id', 'project_id'],
  projectItems: ['item_id', 'project_id'],
  docs: ['created_at', 'created_by', 'filename', 'folder_id', 'folder_path', 'id', 'item_id', 'kind', 'label', 'mime', 'sha256', 'size',
    'url', 'version'],
  folders: ['can_write', 'created_at', 'created_by', 'host', 'id', 'name', 'online', 'shared_all'],
  contacts: ['company', 'created_at', 'created_by', 'deleted_at', 'deleted_by', 'email', 'hue', 'id', 'name', 'notes', 'phone', 'role',
    'shared_all', 'timeslot', 'updated_at'],
  categoryColors: ['hue', 'name'],
  docNotes: ['created_at', 'created_by', 'deleted_at', 'deleted_by', 'doc_id', 'id', 'marks', 'page', 'quote', 'resolved_at', 'shared_all',
    'text', 'updated_at', 'x', 'y', 'z'],
  shares: ['kind', 'obj_id', 'user_id'],
  attachments: ['doc_id', 'entry_id', 'filename', 'id', 'mime', 'size'],
  ...(AGENTS ? {
    agents: ['created_at', 'description', 'id', 'name', 'owner_id', 'paused', 'perms', 'policy', 'username', 'vendor'],
    agentTasks: ['active', 'agent_id', 'auto', 'channel_id', 'created_at', 'created_by', 'description', 'due', 'id', 'last_run_at', 'last_status',
      'owner_id', 'parent_id', 'priority', 'result', 'run_now', 'schedule', 'status', 'title', 'updated_at'],
    agentLinks: ['agent_id', 'consent_at', 'consent_by', 'created_at', 'created_by', 'direction', 'id', 'owner_id', 'peer_id', 'peer_kind', 'status'],
    agentApprovals: ['action', 'agent_id', 'created_at', 'decided_at', 'decided_by', 'id', 'key', 'status', 'used_at', 'what'],
  } : {
    botAccess: ['area', 'bot_id', 'granted_at', 'granted_by', 'person_id', 'scope'],
    botsWorking: ['channel', 'done', 'entry', 'for', 'started', 'steps', 'stopped', 'user_id', 'where'],
    botApprovals: ['bot', 'channel', 'created', 'entry', 'for', 'id', 'key', 'what'],
  }),
  notifications: ['actor_id', 'body', 'created_at', 'id', 'kind', 'read_at', 'title', 'url', 'workspace_id'],
  mailTopics: ['created_at', 'created_by', 'hue', 'id', 'shared_all', 'starred', 'title'],
  topicLinks: ['kind', 'target_id', 'topic_id'],
  mailThreads: ['archived_at', 'created_at', 'created_by', 'hue', 'id', 'last_at', 'shared_all', 'starred', 'subject', 'topic_id'],
  mailMsgs: ['cc', 'date', 'direction', 'entry_id', 'from_addr', 'has_att', 'id', 'in_reply_to', 'message_id', 'read_at', 'refs', 'snippet',
    'subject', 'thread_id', 'to_addr'],
  threadLinks: ['auto', 'kind', 'manual', 'target_id', 'thread_id'],
  chatChannels: ['can_write', 'direct', 'everyone', 'id', 'member', 'members', 'muted', 'name', 'read_id', 'unread'],
  chat: ['channel_id', 'created_at', 'edited_at', 'id', 'text', 'user_id'],
};
// The lists of plain values.
const STRINGS = ['docKinds', 'customDocKinds', 'myAddresses', 'mailIgnore'];

// Every kind of object of the workspace, so that each list of /api/sync has at least one.
before(async () => {
  srv = await startServer();
  const { json } = srv;
  anna = await srv.addUser('anna');
  tbToken = await srv.token('thunderbird');
  const ok = (r, what) => { assert.ok(r.status < 300, `${what}: ${r.status} ${JSON.stringify(r.body)}`); return r.body; };

  const rover = ok(await json('POST', '/projects', { name: 'Rover', tag: 'rover' }), 'project');
  ok(await json('POST', '/projects', { name: 'Bench', tag: 'bench' }), 'project 2');
  const flash = ok(await json('POST', '/entries', { text: 'flash fw #SCH-042 @rover @bench !tomorrow +anna' }), 'entry').id;
  ok(await json('POST', '/entries', { text: `test the board ^${flash}` }), 'waiting entry');
  ok(await json('POST', `/entries/${flash}/log`, { text: 'tried 2.3.1' }), 'log');
  const offer = ok(await json('POST', '/entries', { text: 'm: offer for SCH-042 >buyer@example.com' }), 'mail').id;
  ok(await json('POST', `/entries/${offer}/attachments?name=offer.txt`, undefined, { raw: 'the offer', type: 'text/plain' }), 'attachment');

  const sch = (await json('GET', '/sync')).body.items.find(i => i.code === 'SCH-042').id;
  ok(await json('PATCH', `/items/${sch}`, { name: 'Motor board', category: 'boards', qty: 3 }), 'item');
  ok(await json('POST', `/items/${sch}/aliases`, { code: 'SCH-042B' }), 'alias');
  ok(await json('POST', `/items/${sch}/children`, { code: 'MOT-001' }), 'child');
  const doc = ok(await json('POST', `/items/${sch}/docs?name=fw.bin&kind=firmware&version=1.0`, undefined, { raw: Buffer.from('fw'), type: 'application/octet-stream' }), 'doc').id;
  ok(await json('POST', `/docs/${doc}/notes`, { text: 'check the reset pin', page: 1, x: 0.5, y: 0.5 }), 'doc note');
  ok(await json('POST', '/contacts', { name: 'Buyer', email: 'buyer@example.com' }), 'contact');
  ok(await json('PUT', '/categories/color', { name: 'boards', hue: 120 }), 'category colour');
  ok(await json('POST', '/doc-kinds', { name: 'gerber' }), 'doc kind');
  ok(await json('POST', '/chat', { text: 'the rover leaves on Monday +anna' }), 'chat');
  ok(await json('POST', `/items/${sch}/versions`, {}), 'version');
  ok(await json('POST', '/releases', { item_id: sch, name: 'Rover R1' }), 'release');
  ok(await json('POST', `/projects/${rover.id}/trees`, { code: 'SCH-042' }), 'project tree');
  ok(await json('POST', `/projects/${rover.id}/items`, { code: 'MOT-001' }), 'project item');

  // Mail from Thunderbird: a received message in a conversation of its own, linked to the item it names.
  ok(await json('POST', '/mail/incoming', {
    message_id: '<offer-1@example.com>', from: 'Buyer <buyer@example.com>', to: 'fede@example.com', subject: 'Offer SCH-042', body: 'Hello, the offer.',
    date: new Date().toISOString(), inbox: true, attachments: [{ name: 'offer.pdf', part: '1.2', size: 3, type: 'application/pdf' }],
  }, { token: tbToken }), 'incoming mail');
  const topic = (await json('GET', '/sync')).body.mailTopics[0].id;
  ok(await json('POST', `/mail/topics/${topic}/links`, { kind: 'progetto', id: rover.id }), 'topic link');

  ok(await json('POST', '/folders', { name: 'NAS', host: 'lab-pc', write: true }, { token: tbToken }), 'folder');

  if (AGENTS) {
    // An agent of fede's with a task, a link to anna waiting for her consent, and a deletion waiting for fede's approval.
    const ag = ok(await json('POST', '/agents', { username: 'claude', name: 'Claude', description: 'Checks the drawings', vendor: 'claude' }), 'agent');
    agentToken = ag.token;
    ok(await json('POST', '/agent-tasks', { title: 'Check the drawings of SCH-042', agent_id: ag.agent.id, schedule: { kind: 'daily', at: '08:30' } }), 'agent task');
    ok(await json('POST', '/agent-links', { agent_id: ag.agent.id, peer_kind: 'person', peer_id: anna.id }), 'agent link');
    const mine = ok(await json('POST', '/entries', { text: 'a todo of the agent' }, { token: agentToken }), 'agent entry');
    const wait = await json('DELETE', `/entries/${mine.id}`, undefined, { token: agentToken });
    assert.equal(wait.body.status, 'pending', JSON.stringify(wait.body));
  } else {
    // A bot with access to fede's todos, answering now and asking for an approval.
    const bot = ok(await json('POST', '/admin/bots', { username: 'claude', name: 'Claude' }), 'bot');
    botToken = bot.token;
    ok(await json('PUT', `/bots/${bot.bot.id}/access/${srv.user.id}`, { areas: ['todo'], scope: 'created' }), 'bot access');
    ok(await json('POST', '/bots/working', { working: true, where: '#general', for: srv.user.id }, { token: botToken }), 'bot working');
    ok(await json('POST', '/bots/working', { step: { kind: 'run', text: 'org ls' } }, { token: botToken }), 'bot step');
    ok(await json('POST', '/bots/approvals', { what: 'org rm 12', key: 'org rm', for: srv.user.id }, { token: botToken }), 'approval');
  }
});

after(() => srv?.stop());

test('sync for an admin: the top-level keys, their types, and the keys of every kind of object', async () => {
  const r = await srv.json('GET', '/sync');
  assert.equal(r.status, 200);
  assert.match(r.headers.get('content-type'), /^application\/json/);
  assert.ok(r.headers.get('etag'), 'an ETag');
  const s = r.body;
  hasKeys(s, SYNC_KEYS, 'sync');

  // Every list has at least one object here, with exactly its keys.
  for (const [k, shape] of Object.entries(SHAPES)) {
    assert.ok(Array.isArray(s[k]) && s[k].length, `${k} is a non-empty list`);
    for (const o of s[k]) hasKeys(o, shape, `${k}[]`);
  }
  for (const k of STRINGS) assert.ok(Array.isArray(s[k]) && s[k].every(x => typeof x === 'string'), `${k}: strings`);

  // The single objects and values.
  hasKeys(s.me, ['id', 'is_admin', 'name', 'username'], 'me');
  assert.deepEqual(s.me, { id: srv.user.id, username: 'fede', name: 'fede', is_admin: 1 });
  hasKeys(s.workspace, ['id', 'name', 'role'], 'workspace');
  assert.equal(s.workspace.role, 'admin');
  assert.equal(s.perms, null); // admins: everything
  // memberPerms: { userId: perms | null } of every member, for admins.
  assert.deepEqual(keys(s.memberPerms), s.users.filter(u => u.member).map(u => String(u.id)).sort());
  assert.ok(Object.values(s.memberPerms).every(p => p === null || typeof p === 'object'));
  assert.equal(typeof s.rev, 'number');
  for (const k of ['chatUnread', 'notifUnread', 'pushDevices', 'trashCount', 'feedbackOpen', 'accessFailed']) assert.equal(typeof s[k], 'number', k);
  for (const k of ['mailExt', 'onboarded', 'canManageChannels', ...(AGENTS ? [] : ['canManageBots', 'canOwnBots'])]) assert.equal(typeof s[k], 'boolean', k);
  assert.equal(s.mailExt, false);
  assert.equal(s.mailExtVersion, null);
  assert.equal(s.tourWs, null);
  assert.equal(s.canManageChannels, true);
  if (!AGENTS) assert.deepEqual([s.canManageBots, s.canOwnBots], [true, true]);
  // The built-in document kinds, the added ones before "altro" (other), always last.
  assert.deepEqual(s.docKinds, ['firmware', 'datasheet', 'schema', 'footprint', 'manuale', 'foto', 'gerber', 'altro']);
  assert.deepEqual(s.customDocKinds, ['gerber']);

  // A few values the app relies on.
  const flash = s.entries.find(e => e.title === 'flash fw #SCH-042');
  assert.ok(flash, 'the quick-bar tokens are out of the title, #CODE stays');
  assert.equal(flash.kind, 'todo');
  assert.match(flash.due, /^\d{4}-\d{2}-\d{2}$/);
  assert.ok(isIso(flash.created_at) && isIso(flash.updated_at));
  const rover = s.projects.find(p => p.tag === 'rover');
  assert.equal(flash.project_id, rover.id); // the first @ is the main project
  assert.deepEqual(s.entryProjects, [{ entry_id: flash.id, project_id: s.projects.find(p => p.tag === 'bench').id }]);
  assert.ok(s.shares.some(x => x.kind === 'entry' && x.obj_id === flash.id && x.user_id === anna.id));
  const sch = s.items.find(i => i.code === 'SCH-042');
  assert.deepEqual([sch.name, sch.category, sch.qty, sch.firmware], ['Motor board', 'boards', 3, '1.0']);
  assert.equal(typeof sch.head, 'number');
  assert.deepEqual(s.itemAliases, [{ item_id: sch.id, code: 'SCH-042B' }]);
  assert.deepEqual(s.itemLinks, [{ parent_id: sch.id, child_id: s.items.find(i => i.code === 'MOT-001').id }]);
  assert.deepEqual(s.categoryColors, [{ name: 'boards', hue: 120 }]);
  assert.equal(s.docs[0].sha256.length, 64);
  assert.equal(s.docNotes[0].text, 'check the reset pin');
  assert.equal(s.mailMsgs[0].direction, 'in');
  assert.equal(s.mailMsgs[0].read_at, null); // a new mail is unread
  assert.equal(s.mailMsgs[0].message_id, 'offer-1@example.com'); // without the angle brackets
  assert.ok(s.threadLinks.some(l => l.kind === 'articolo' && l.target_id === sch.id), 'the code in the mail links the item');
  assert.equal(s.folders[0].online, false);
  assert.equal(s.chatChannels[0].name, 'general');
  assert.equal(s.chatChannels[0].everyone, 1);
  assert.deepEqual(s.chatChannels[0].members, []);
  if (AGENTS) {
    hasKeys(s.agentRules, ['areasMax', 'channels', 'crossOwner', 'maxAgentsPerPerson'], 'agentRules');
    assert.equal(s.agents[0].username, 'claude');
    assert.equal(s.agents[0].policy.scope, 'owner'); // its owner gets it in full
    assert.deepEqual(s.agentTasks[0].schedule, { kind: 'daily', at: '08:30', days: '1234567' });
    assert.equal(s.agentLinks[0].status, 'pending'); // anna has not consented yet
    assert.match(s.agentApprovals[0].what, /^DELETE \/api\/entries\/\d+$/);
  } else {
    assert.equal(s.botsWorking[0].where, '#general');
    assert.deepEqual(s.botsWorking[0].steps.map(x => [x.kind, x.text]), [['run', 'org ls']]);
    assert.equal(s.botApprovals[0].what, 'org rm 12');
  }
  assert.ok(s.users.some(u => u.username === 'claude' && u.bot === 1 && u.bot_owner === srv.user.id)); // owner: who made it
});

test('sync for a member with restricted permissions: the same keys, nothing of the areas they cannot read', async () => {
  // anna: no mail, chat, contacts, documents; projects and inventory only read (her todos need them).
  const set = await srv.json('PATCH', `/admin/users/${anna.id}`, { perms: { mail: 'none', chat: 'none', contatti: 'none', documenti: 'none', progetti: 'read', magazzino: 'read' } });
  assert.equal(set.status, 200);
  const perms = { voci: 'write', mail: 'none', progetti: 'read', magazzino: 'read', documenti: 'none', contatti: 'none', chat: 'none', canali: 'none', agenti: 'none', bot: 'none' };
  assert.deepEqual(set.body, { perms });

  const s = (await srv.json('GET', '/sync', undefined, { cookie: anna.cookie })).body;
  hasKeys(s, SYNC_KEYS, 'sync');
  assert.deepEqual(s.perms, perms);
  assert.equal(s.memberPerms, null); // not an admin
  assert.deepEqual(s.me, { id: anna.id, username: 'anna', name: 'anna', is_admin: 0 });
  assert.equal(s.workspace.role, 'member');
  // The areas she cannot read come empty.
  for (const k of ['docs', 'folders', 'contacts', 'docNotes', 'mailTopics', 'topicLinks', 'mailThreads', 'mailMsgs', 'threadLinks', 'chatChannels', 'chat']) {
    assert.deepEqual(s[k], [], k);
  }
  assert.equal(s.chatUnread, 0);
  assert.equal(s.canManageChannels, false);
  if (!AGENTS) assert.deepEqual([s.canManageBots, s.canOwnBots], [false, false]);
  assert.equal(s.accessFailed, null); // only whoever runs the instance
  assert.equal(s.feedbackOpen, null);
  if (AGENTS) {
    assert.deepEqual(s.agentApprovals, []); // fede's agent asks fede
    assert.deepEqual(s.agentTasks, []); // a board is its owner's only
    assert.equal(s.agents[0].policy, null); // someone else's agent: brief
    assert.equal(s.agentLinks[0].peer_id, anna.id); // the link waiting for her consent
  } else {
    assert.deepEqual(s.botApprovals, []); // she did not ask the bot
    assert.equal(s.botsWorking[0].steps, null); // the steps only for who asked and the admins
  }
  // Private by default: of fede's entries she sees only the one shared with her (+anna), not the mail nor the others.
  assert.deepEqual(s.entries.map(e => e.title), ['flash fw #SCH-042']);
  assert.equal(s.logs.length, 1);
  assert.deepEqual(s.projects, []); // projects are private: not shared with her
  assert.deepEqual(s.entryProjects, []);
  // The objects she gets have the same keys as an admin's.
  for (const [k, shape] of Object.entries(SHAPES)) for (const o of s[k]) hasKeys(o, shape, `${k}[] (member)`);
  // Inventory belongs to the workspace: read.
  assert.ok(s.items.some(i => i.code === 'SCH-042'));
  assert.ok(s.itemVersions.length && s.releases.length);
  // The notifications are hers: shared todo, chat mention (before chat was taken away).
  assert.ok(s.notifications.length >= 1);
  for (const n of s.notifications) hasKeys(n, SHAPES.notifications, 'notifications[]');
  // The documents area forbidden: 403 with the reason.
  isError(await srv.json('GET', '/folders', undefined, { cookie: anna.cookie }), 403, 'You are not allowed to see the Documents area in this workspace');
  isError(await srv.json('POST', '/chat', { text: 'hi' }, { cookie: anna.cookie }), 403, 'You are not allowed to change the Chat area in this workspace');
});

test('sync: ETag and If-None-Match, 304 until something changes', async () => {
  const a = await srv.call('GET', '/sync');
  const etag = a.headers.get('etag');
  await a.text();
  const b = await srv.call('GET', '/sync', undefined, { headers: { 'If-None-Match': etag } });
  assert.equal(b.status, 304);
  assert.equal(await b.text(), '');
  // A change: the next read is a full answer with another ETag.
  await srv.json('POST', '/entries', { text: 'one more' });
  const c = await srv.call('GET', '/sync', undefined, { headers: { 'If-None-Match': etag } });
  assert.equal(c.status, 200);
  assert.notEqual(c.headers.get('etag'), etag);
  await c.text();
  // Without a session: 401.
  isError(await srv.json('GET', '/sync', undefined, { cookie: null }), 401, 'Login required');
});

// Reads the Server-Sent Events of a response: next() waits for the next event matching a test.
function eventStream(res) {
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buf = '';
  const queue = [];
  const pump = (async () => {
    for (;;) {
      const { value, done } = await reader.read().catch(() => ({ done: true }));
      if (done) return;
      buf += decoder.decode(value, { stream: true });
      for (let i; (i = buf.indexOf('\n\n')) >= 0;) {
        const block = buf.slice(0, i);
        buf = buf.slice(i + 2);
        const ev = { event: 'message', data: '', comment: false };
        for (const line of block.split('\n')) {
          if (line.startsWith(':')) ev.comment = true;
          else if (line.startsWith('event:')) ev.event = line.slice(6).trim();
          else if (line.startsWith('data:')) ev.data += line.slice(5).trim();
          else if (line.startsWith('retry:')) ev.retry = +line.slice(6).trim();
        }
        if (!ev.comment) queue.push(ev);
      }
    }
  })();
  return {
    async next(fn = () => true, what = 'event') {
      await until(() => queue.some(fn), what);
      return queue.splice(queue.findIndex(fn), 1)[0];
    },
    close: () => reader.cancel().catch(() => {}).then(() => pump),
  };
}

test('events: the stream starts with a change event, then one at every write in the workspace', async () => {
  const ctrl = new AbortController();
  const res = await fetch(`${srv.url}/api/events`, { headers: { Cookie: anna.cookie }, signal: ctrl.signal });
  assert.equal(res.status, 200);
  assert.match(res.headers.get('content-type'), /^text\/event-stream/);
  const events = eventStream(res);
  try {
    const first = await events.next(e => e.event === 'change', 'first change');
    assert.equal(first.retry, 3000);
    const { rev } = JSON.parse(first.data);
    assert.equal(typeof rev, 'number');
    // fede writes: anna's stream gets a change with a higher rev and who made it.
    await srv.json('POST', '/entries', { text: 'a write that bumps' });
    const ev = await events.next(e => e.event === 'change' && JSON.parse(e.data).rev > rev, 'change after a write');
    assert.deepEqual(keys(JSON.parse(ev.data)), ['by', 'rev']);
    assert.equal(JSON.parse(ev.data).by, srv.user.id);
  } finally {
    ctrl.abort();
    await events.close();
  }
  isError(await srv.json('GET', '/events', undefined, { cookie: null }), 401, 'Login required');
});
