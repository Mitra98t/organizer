// Contract: accounts and sessions (setup, login, logout, invites, the account), the CSRF header, the error answers,
// API tokens, workspaces, the admin's people. See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { startServer, cookieOf, hasKeys, isError, isIso, root, PASSWORD, serverBin } from './helpers/server.js';

let srv;
let anna;

// GET /api/me → user: the account.
const ACCOUNT = ['agent_conf', 'agent_dir', 'agent_effort', 'agent_model', 'id', 'kind', 'lang', 'last_workspace_id', 'name', 'owner_id',
  'username', 'workspace_id'];
const TOKEN_ROW = ['created_at', 'current', 'hint', 'id', 'last_agent', 'last_used_at', 'name', 'workspace_id', 'workspace_name'];

before(async () => {
  srv = await startServer();
  anna = await srv.addUser('anna');
});

after(() => srv?.stop());

test('setup: only once, on an empty server; the first account is admin of its first workspace', async () => {
  const fresh = await startServer({ setup: false });
  try {
    const me = await fresh.json('GET', '/me', undefined, { cookie: null });
    assert.deepEqual(me.body, { user: null, setup: true, workspaces: [], workspace: null, bound: null });
    isError(await fresh.json('POST', '/setup', { username: 'x', password: PASSWORD }, { cookie: null }), 400,
      'Username: 2-32 characters among letters, digits, . _ - (not "all" nor "tutti")');
    isError(await fresh.json('POST', '/setup', { username: 'all', password: PASSWORD }, { cookie: null }), 400, /not "all"/);
    isError(await fresh.json('POST', '/setup', { username: 'fede', password: 'short' }, { cookie: null }), 400, 'The password needs at least 8 characters');
    const r = await fresh.call('POST', '/setup', { username: 'fede', password: PASSWORD, workspace: 'Lab' }, { cookie: null });
    assert.equal(r.status, 200);
    // The session cookie: sid, HttpOnly, the whole site.
    assert.match(r.headers.get('set-cookie'), /^sid=[^;]+; Path=\/; HttpOnly; SameSite=Lax; Max-Age=\d+/);
    const body = await r.json();
    hasKeys(body, ['user']);
    hasKeys(body.user, ACCOUNT, 'user');
    assert.deepEqual([body.user.username, body.user.name, body.user.kind], ['fede', 'fede', 'person']);
    const cookie = cookieOf(r);
    const mine = (await fresh.json('GET', '/me', undefined, { cookie })).body;
    assert.deepEqual(mine.workspaces, [{ id: mine.workspace.id, name: 'Lab', role: 'admin', tour: 0 }]);
    isError(await fresh.json('POST', '/setup', { username: 'other', password: PASSWORD }, { cookie: null }), 403, 'Setup already done');
  } finally {
    await fresh.stop();
  }
});

test('me: without a session, with a session', async () => {
  assert.deepEqual((await srv.json('GET', '/me', undefined, { cookie: null })).body, { user: null, setup: false, workspaces: [], workspace: null, bound: null });
  const me = (await srv.json('GET', '/me')).body;
  hasKeys(me, ['bound', 'setup', 'user', 'workspace', 'workspaces'], 'me');
  hasKeys(me.user, ACCOUNT, 'me.user');
  assert.equal(me.user.id, srv.user.id);
  assert.equal(me.setup, false);
  assert.equal(me.bound, null);
  hasKeys(me.workspace, ['id', 'name', 'role'], 'me.workspace');
  assert.deepEqual(me.workspace, { id: me.workspaces[0].id, name: 'Main', role: 'admin' }); // the default name of the first one
  for (const w of me.workspaces) hasKeys(w, ['id', 'name', 'role', 'tour'], 'me.workspaces[]');
});

test('login and logout: wrong credentials, the session, closed by logout', async () => {
  isError(await srv.json('POST', '/login', { username: 'anna', password: 'not-her-password' }, { cookie: null }), 401, 'Wrong credentials');
  isError(await srv.json('POST', '/login', { username: 'nobody', password: PASSWORD }, { cookie: null }), 401, 'Wrong credentials');
  const r = await srv.call('POST', '/login', { username: 'anna', password: PASSWORD }, { cookie: null });
  assert.equal(r.status, 200);
  const body = await r.json();
  hasKeys(body, ['user']);
  assert.equal(body.user.username, 'anna');
  const cookie = cookieOf(r);
  assert.equal((await srv.json('GET', '/sync', undefined, { cookie })).status, 200);

  const out = await srv.call('POST', '/logout', undefined, { cookie });
  assert.equal(out.status, 200);
  assert.deepEqual(await out.json(), { ok: true });
  assert.match(out.headers.get('set-cookie'), /^sid=; .*Max-Age=0/);
  isError(await srv.json('GET', '/sync', undefined, { cookie }), 401, 'Login required');
  // Without a session it is fine too.
  assert.equal((await srv.json('POST', '/logout', undefined, { cookie: null })).status, 200);
});

test('errors: the JSON shape, the CSRF header, unknown endpoints, invalid JSON, the language', async () => {
  // A change with the cookie needs the app's header: a form of another site cannot set it.
  isError(await srv.json('POST', '/entries', { text: 'from a form' }, { csrf: false }), 403, 'Invalid request');
  isError(await srv.json('GET', '/no-such-thing'), 404, 'No such endpoint');
  isError(await srv.json('DELETE', '/sync'), 404, 'No such endpoint'); // a known path with another method
  isError(await srv.json('POST', '/entries', undefined, { raw: '{not json', type: 'application/json' }), 400, 'Invalid JSON');
  isError(await srv.json('GET', '/entries/999999'), 404, 'Entry not found');
  // The language: X-Lang (the app, the CLI), otherwise Accept-Language.
  isError(await srv.json('GET', '/sync', undefined, { cookie: null, lang: 'it' }), 401, 'Accesso richiesto');
  isError(await srv.json('GET', '/sync', undefined, { cookie: null, headers: { 'Accept-Language': 'it-IT,it;q=0.9' } }), 401, 'Accesso richiesto');
  isError(await srv.json('GET', '/entries/999999', undefined, { lang: 'it' }), 404, 'Voce non trovata');
  isError(await srv.json('GET', '/admin/invites', undefined, { cookie: anna.cookie, lang: 'it' }), 403, 'Solo per gli admin del workspace');

  const health = await srv.json('GET', '/healthz', undefined, { cookie: null });
  assert.deepEqual([health.status, health.body], [200, { ok: true }]);
});

test('info and changelog: without a session, and the What\'s new page', async () => {
  const { version } = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
  const info = (await srv.json('GET', '/info', undefined, { cookie: null })).body;
  // The Go server also says minApp: the oldest native app it works with (semver; the app asks to be updated below it).
  if (serverBin) assert.match(info.minApp, /^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$/);
  delete info.minApp;
  assert.deepEqual(info, { app: 'organizer', version, api: 1 });
  const r = await srv.call('GET', '/changelog');
  assert.equal(r.status, 200);
  assert.match(r.headers.get('content-type'), /^text\/markdown/);
  assert.equal(await r.text(), fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8'));
  isError(await srv.json('GET', '/changelog', undefined, { cookie: null }), 401, 'Login required');
});

test('invites: seen without a session, used to register or by someone already in, deleted', async () => {
  const inv = await srv.json('POST', '/admin/invites');
  hasKeys(inv.body, ['code', 'expires_at'], 'invite');
  assert.match(inv.body.code, /^[A-Z0-9]{10}$/); // typed by hand: upper case letters and digits
  assert.ok(isIso(inv.body.expires_at));
  const list = (await srv.json('GET', '/admin/invites')).body;
  for (const i of list) hasKeys(i, ['code', 'created_at', 'expires_at'], 'invites[]');
  assert.ok(list.some(i => i.code === inv.body.code));
  // Members cannot see nor make them.
  isError(await srv.json('POST', '/admin/invites', undefined, { cookie: anna.cookie }), 403, 'Workspace admins only');

  assert.deepEqual((await srv.json('GET', `/invites/${inv.body.code}`, undefined, { cookie: null })).body, { workspace: 'Main' });
  // Lower case works too (codes are written by hand).
  assert.equal((await srv.json('GET', `/invites/${inv.body.code.toLowerCase()}`, undefined, { cookie: null })).status, 200);
  isError(await srv.json('GET', '/invites/NOPE123456', undefined, { cookie: null }), 404, 'Invalid or expired invite');
  isError(await srv.json('POST', '/register', { code: 'NOPE123456', username: 'luca', password: PASSWORD }, { cookie: null }), 400, 'Invalid or expired invite');
  isError(await srv.json('POST', '/register', { code: inv.body.code, username: 'anna', password: PASSWORD }, { cookie: null }), 409, 'Username already taken');

  // Deleted: it no longer works.
  assert.equal((await srv.json('DELETE', `/admin/invites/${inv.body.code}`)).status, 204);
  isError(await srv.json('GET', `/invites/${inv.body.code}`, undefined, { cookie: null }), 404, 'Invalid or expired invite');

  // Register: a member of the workspace, logged in.
  const inv2 = (await srv.json('POST', '/admin/invites')).body;
  const reg = await srv.call('POST', '/register', { code: inv2.code, username: 'marco', password: PASSWORD, name: 'Marco' }, { cookie: null });
  assert.equal(reg.status, 200);
  const marco = cookieOf(reg);
  assert.equal((await reg.json()).user.name, 'Marco');
  assert.deepEqual((await srv.json('GET', '/me', undefined, { cookie: marco })).body.workspace.role, 'member');
  // An invite is used once.
  isError(await srv.json('GET', `/invites/${inv2.code}`, undefined, { cookie: null }), 404, 'Invalid or expired invite');

  // Someone already in the app accepts an invite to another workspace: they join it and it becomes their active one.
  const home = (await srv.json('POST', '/workspaces', { name: 'Home lab' }, { cookie: marco })).body.id;
  const inv3 = (await srv.json('POST', '/admin/invites', undefined, { cookie: marco })).body;
  const acc = await srv.json('POST', `/invites/${inv3.code}/accept`);
  assert.deepEqual(acc.body, { workspace: { id: home, name: 'Home lab' } });
  assert.deepEqual((await srv.json('GET', '/me')).body.workspace, { id: home, name: 'Home lab', role: 'member' });
  isError(await srv.json('POST', `/invites/${inv3.code}/accept`), 400, 'Invalid or expired invite');
  const main = (await srv.json('GET', '/workspaces')).body.find(w => w.name === 'Main').id;
  assert.deepEqual((await srv.json('POST', `/workspaces/${main}/switch`)).body, { id: main });
  assert.equal((await srv.json('GET', '/me')).body.workspace.id, main);
});

test('the account: name, password, rules for the contacts not to suggest', async () => {
  const c = await srv.login('anna');
  const named = await srv.json('PATCH', '/me', { name: 'Anna B' }, { cookie: c });
  assert.equal(named.status, 200);
  hasKeys(named.body, ['user']);
  assert.equal(named.body.user.name, 'Anna B');
  assert.equal((await srv.json('GET', '/sync')).body.users.find(u => u.username === 'anna').name, 'Anna B');

  isError(await srv.json('PATCH', '/me', { current: 'wrong-one', password: 'new-password-1' }, { cookie: c }), 400, 'Wrong current password');
  isError(await srv.json('PATCH', '/me', { current: PASSWORD, password: 'short' }, { cookie: c }), 400, 'The password needs at least 8 characters');
  assert.equal((await srv.json('PATCH', '/me', { current: PASSWORD, password: 'new-password-1' }, { cookie: c })).status, 200);
  await srv.login('anna', 'new-password-1');
  assert.equal((await srv.json('PATCH', '/me', { current: 'new-password-1', password: PASSWORD }, { cookie: c })).status, 200);

  await srv.json('PATCH', '/me', { mailIgnore: ['Noreply@', 'noreply@', ' newsletter '] }, { cookie: c });
  assert.deepEqual((await srv.json('GET', '/sync', undefined, { cookie: c })).body.mailIgnore, ['noreply@', 'newsletter']);
});

test('tokens: made from the app, listed, named by themselves, bound to a workspace, revoked', async () => {
  const made = await srv.json('POST', '/tokens', { name: 'backup script' });
  assert.equal(made.status, 200);
  hasKeys(made.body, ['id', 'name', 'token', 'workspace_id'], 'token');
  assert.match(made.body.token, /^org_[\w-]{20,}$/);
  assert.equal(made.body.workspace_id, null);
  const { token, id } = made.body;
  isError(await srv.json('POST', '/tokens', {}), 400, 'Give the token a name (e.g. "telegram bot")');
  isError(await srv.json('POST', '/tokens', { name: 'from a token' }, { token }), 403, 'Tokens are created from the app or with username and password');

  // A token needs no X-Requested-With.
  assert.equal((await srv.json('POST', '/entries', { text: 'from the script' }, { token })).status, 200);
  const list = (await srv.json('GET', '/tokens', undefined, { token })).body;
  for (const t of list) hasKeys(t, TOKEN_ROW, 'tokens[]');
  const row = list.find(t => t.id === id);
  assert.deepEqual([row.name, row.hint, row.current], ['backup script', token.slice(-4), true]);
  assert.ok(isIso(row.last_used_at));
  assert.equal((await srv.json('GET', '/tokens')).body.find(t => t.id === id).current, false); // from the app

  // The token in use renames itself (the CLI writes the computer's name).
  assert.deepEqual((await srv.json('PATCH', '/tokens/current', { name: 'lab-pc' }, { token })).body, { id, name: 'lab-pc' });
  isError(await srv.json('PATCH', '/tokens/current', { name: 'x' }), 400, 'Only with a token');

  // With username and password (the CLI's login): the token and the account.
  const cli = await srv.json('POST', '/auth/token', { username: 'fede', password: PASSWORD, name: 'cli' }, { cookie: null });
  hasKeys(cli.body, ['id', 'name', 'token', 'user', 'workspace_id'], 'auth/token');
  hasKeys(cli.body.user, ACCOUNT, 'auth/token user');
  isError(await srv.json('POST', '/auth/token', { username: 'fede', password: 'wrong-password' }, { cookie: null }), 401, 'Wrong credentials');

  // Bound to a workspace: only there.
  const me = (await srv.json('GET', '/me')).body;
  const other = (await srv.json('POST', '/workspaces', { name: 'Side' })).body.id;
  await srv.json('POST', `/workspaces/${me.workspace.id}/switch`);
  const bound = (await srv.json('POST', '/tokens', { name: 'bound', workspace: me.workspace.id })).body;
  assert.equal(bound.workspace_id, me.workspace.id);
  const bme = (await srv.json('GET', '/me', undefined, { token: bound.token })).body;
  assert.equal(bme.bound, me.workspace.id);
  assert.deepEqual(bme.workspaces.map(w => w.id), [me.workspace.id]);
  isError(await srv.json('GET', '/sync', undefined, { token: bound.token, ws: other }), 403);
  isError(await srv.json('POST', '/workspaces', { name: 'no' }, { token: bound.token }), 403, 'This token works only inside its workspace');
  isError(await srv.json('POST', '/tokens', { name: 'x', workspace: 999 }), 403, 'You are not in workspace 999');
  // X-Workspace picks the workspace of a free token; one the person is not in → 403.
  assert.equal((await srv.json('GET', '/sync', undefined, { token, ws: other })).body.workspace.id, other);
  isError(await srv.json('GET', '/sync', undefined, { token, ws: 999 }), 403);

  // Revoked: 401 on anything; revoking again 404.
  assert.equal((await srv.json('DELETE', `/tokens/${id}`)).status, 204);
  isError(await srv.json('GET', '/me', undefined, { token }), 401, 'Invalid or revoked token');
  isError(await srv.json('DELETE', `/tokens/${id}`), 404, 'Token not found');
});

test('workspaces: listed, created, switched, renamed, left, deleted', async () => {
  const list = (await srv.json('GET', '/workspaces')).body;
  for (const w of list) hasKeys(w, ['id', 'name', 'role', 'tour'], 'workspaces[]');
  const main = list.find(w => w.name === 'Main').id;

  isError(await srv.json('POST', '/workspaces', { name: '  ' }), 400, 'Give the workspace a name');
  const made = await srv.json('POST', '/workspaces', { name: 'Lab B' });
  hasKeys(made.body, ['id']);
  const b = made.body.id;
  // The new one is the active one, with its own (empty) data.
  assert.equal((await srv.json('GET', '/me')).body.workspace.id, b);
  const s = (await srv.json('GET', '/sync')).body;
  assert.deepEqual([s.workspace.name, s.entries.length, s.chatChannels.length], ['Lab B', 0, 1]);

  assert.equal((await srv.json('PATCH', `/workspaces/${b}`, { name: 'Lab Bee' })).status, 204);
  isError(await srv.json('PATCH', `/workspaces/${b}`, { name: '' }), 400, 'The name cannot be empty');
  isError(await srv.json('PATCH', `/workspaces/${main}`, { name: 'Mine' }, { cookie: anna.cookie }), 403, 'Only workspace admins can do that');
  isError(await srv.json('PATCH', `/workspaces/${b}`, { name: 'x' }, { cookie: anna.cookie }), 404, 'Workspace not found');
  isError(await srv.json('POST', `/workspaces/${b}/switch`, undefined, { cookie: anna.cookie }), 404, 'Workspace not found');

  isError(await srv.json('DELETE', `/workspaces/${b}`, { confirm: 'Lab' }), 400, 'To delete it, type the workspace\'s name exactly');
  assert.equal((await srv.json('DELETE', `/workspaces/${b}`, { confirm: 'Lab Bee' })).status, 204);
  assert.ok(!(await srv.json('GET', '/workspaces')).body.some(w => w.id === b));
  // The session was in it: it goes back to another workspace of the person (the last one used).
  const now = (await srv.json('GET', '/sync')).body.workspace;
  assert.ok(now.id !== b && list.some(w => w.id === now.id));
  assert.deepEqual((await srv.json('POST', `/workspaces/${main}/switch`)).body, { id: main });

  // Leaving: a member goes (and is in no workspace any more); the only admin cannot.
  const c = (await srv.addUser('luca')).cookie;
  assert.equal((await srv.json('POST', `/workspaces/${main}/leave`, undefined, { cookie: c })).status, 204);
  assert.deepEqual((await srv.json('GET', '/workspaces', undefined, { cookie: c })).body, []);
  isError(await srv.json('GET', '/sync', undefined, { cookie: c }), 409, 'You are not in any workspace');
  isError(await srv.json('POST', `/workspaces/${main}/leave`), 400, 'They are the only admin of the workspace: make someone else admin first');
});

test('admin: roles, permissions, password reset, removal', async () => {
  const main = (await srv.json('GET', '/workspaces')).body.find(w => w.name === 'Main').id;
  await srv.json('POST', `/workspaces/${main}/switch`); // the session's active workspace: Main, whatever came before
  const luigi = await srv.addUser('luigi');
  // Admin and back.
  assert.equal((await srv.json('PATCH', `/admin/users/${luigi.id}`, { is_admin: true })).status, 204);
  assert.equal((await srv.json('GET', '/me', undefined, { cookie: luigi.cookie })).body.workspace.role, 'admin');
  isError(await srv.json('PATCH', `/admin/users/${luigi.id}`, { perms: { mail: 'none' } }), 400,
    'Admins always have access to everything: remove the admin role first');
  assert.equal((await srv.json('PATCH', `/admin/users/${luigi.id}`, { is_admin: false })).status, 204);
  isError(await srv.json('PATCH', `/admin/users/${srv.user.id}`, { is_admin: false }), 400, 'You are the only admin: make someone else admin first');
  // Permissions: null = everything again.
  assert.deepEqual((await srv.json('PATCH', `/admin/users/${luigi.id}`, { perms: null })).body, { perms: null });

  // Reset: a new password, every session and token of the person closed.
  const tok = await srv.token('luigi', { as: luigi.cookie });
  const reset = await srv.json('PATCH', `/admin/users/${luigi.id}`, { reset_password: true });
  hasKeys(reset.body, ['password']);
  assert.match(reset.body.password, /^[A-Z0-9]{12}$/);
  isError(await srv.json('GET', '/sync', undefined, { cookie: luigi.cookie }), 401, 'Login required');
  isError(await srv.json('GET', '/sync', undefined, { token: tok }), 401, 'Invalid or revoked token');
  await srv.login('luigi', reset.body.password);

  isError(await srv.json('DELETE', `/admin/users/${srv.user.id}`), 400, 'To leave, use "Leave the workspace"');
  assert.equal((await srv.json('DELETE', `/admin/users/${luigi.id}`)).status, 204);
  isError(await srv.json('DELETE', `/admin/users/${luigi.id}`), 404, 'Not a member of this workspace');
  // A former member stays among the users (for the names), not a member.
  const u = (await srv.json('GET', '/sync')).body.users.find(x => x.id === luigi.id);
  assert.equal(u.member, 0);
  isError(await srv.json('PATCH', `/admin/users/${luigi.id}`, { is_admin: true }), 404, 'Not a member of this workspace');
});
