// Contract: the workspace chat (channels, messages, read markers, private chats) and notifications (the bell, read,
// opened, push subscriptions). See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer, hasKeys, isError, isIso } from './helpers/server.js';

let srv;
let anna;
let marco;

const MESSAGE = ['channel_id', 'created_at', 'edited_at', 'id', 'text', 'user_id'];
const CHANNEL = ['can_write', 'direct', 'everyone', 'id', 'member', 'members', 'muted', 'name', 'read_id', 'unread'];
const NOTIFICATION = ['actor_id', 'body', 'created_at', 'id', 'kind', 'read_at', 'title', 'url', 'workspace_id'];

const sync = async who => (await srv.json('GET', '/sync', undefined, { cookie: who?.cookie ?? srv.cookie })).body;
const say = async (text, channel, who) => {
  const r = await srv.json('POST', '/chat', { text, ...(channel !== undefined ? { channel } : {}) }, { cookie: who?.cookie ?? srv.cookie });
  assert.equal(r.status, 200, JSON.stringify(r.body));
  return r.body;
};

before(async () => {
  srv = await startServer();
  anna = await srv.addUser('anna');
  marco = await srv.addUser('marco');
});

after(() => srv?.stop());

test('messages: written in the first channel, read back in order, before/after, edited and deleted', async () => {
  const general = (await sync()).chatChannels[0];
  hasKeys(general, CHANNEL, 'chatChannels[]');
  assert.deepEqual([general.name, general.everyone, general.direct, general.member, general.can_write], ['general', 1, 0, true, 1]);

  const first = await say('good morning');
  hasKeys(first, ['channel_id', 'id']);
  assert.equal(first.channel_id, general.id);
  const second = await say('the rover leaves on Monday', 'general', anna); // by name
  const third = await say('ok', general.id, marco); // by id

  const all = await srv.json('GET', `/chat?channel=${general.id}`);
  for (const m of all.body) hasKeys(m, MESSAGE, 'chat[]');
  assert.deepEqual(all.body.map(m => m.id), [first.id, second.id, third.id]);
  const m = all.body[1];
  assert.deepEqual([m.user_id, m.text, m.edited_at], [anna.id, 'the rover leaves on Monday', null]);
  assert.ok(isIso(m.created_at));
  assert.deepEqual((await srv.json('GET', `/chat?channel=general&before=${third.id}&limit=1`)).body.map(x => x.id), [second.id]);
  assert.deepEqual((await srv.json('GET', `/chat?after=${first.id}`)).body.map(x => x.id), [second.id, third.id]);
  assert.deepEqual((await sync()).chat.map(x => x.id).slice(-3), [first.id, second.id, third.id]);

  // Edited only by its author.
  assert.equal((await srv.json('PATCH', `/chat/${second.id}`, { text: 'the rover leaves on Tuesday' }, { cookie: anna.cookie })).status, 204);
  const edited = (await srv.json('GET', `/chat?after=${first.id}`)).body[0];
  assert.equal(edited.text, 'the rover leaves on Tuesday');
  assert.ok(isIso(edited.edited_at));
  isError(await srv.json('PATCH', `/chat/${second.id}`, { text: 'mine now' }), 403, 'You can only edit your own messages');
  isError(await srv.json('PATCH', `/chat/${second.id}`, { text: ' ' }, { cookie: anna.cookie }), 400, 'The message cannot be empty');
  isError(await srv.json('POST', '/chat', { text: '' }), 400, 'Write something');
  // Deleted: by its author, or by an admin; not by another member.
  isError(await srv.json('DELETE', `/chat/${second.id}`, undefined, { cookie: marco.cookie }), 403, 'You can only delete your own messages');
  assert.equal((await srv.json('DELETE', `/chat/${third.id}`, undefined, { cookie: marco.cookie })).status, 204);
  assert.equal((await srv.json('DELETE', `/chat/${second.id}`)).status, 204); // fede is admin
  assert.deepEqual((await srv.json('GET', `/chat?after=${first.id}`)).body, []);
  isError(await srv.json('DELETE', `/chat/${second.id}`), 404, 'Message not found');
  isError(await srv.json('GET', '/chat?channel=nowhere'), 404, 'Channel not found');
});

test('unread and read markers: per channel, never going back; muted channels', async () => {
  const general = (await sync()).chatChannels[0].id;
  await say('one for anna', general, marco);
  const last = await say('two for anna', general, marco);
  let s = await sync(anna);
  assert.equal(s.chatChannels[0].unread, 2);
  assert.equal(s.chatUnread, 2);
  assert.equal((await srv.json('POST', '/chat/read', { id: last.id, channel: general }, { cookie: anna.cookie })).status, 204);
  s = await sync(anna);
  assert.deepEqual([s.chatChannels[0].unread, s.chatChannels[0].read_id, s.chatUnread], [0, last.id, 0]);
  // Never back: an older id changes nothing.
  await srv.json('POST', '/chat/read', { id: 1, channel: general }, { cookie: anna.cookie });
  assert.equal((await sync(anna)).chatChannels[0].read_id, last.id);
  isError(await srv.json('POST', '/chat/read', { id: -1 }, { cookie: anna.cookie }), 400, 'Invalid message');

  // Muted: no notification for every message, mentions still arrive.
  assert.equal((await srv.json('POST', `/chat/channels/${general}/mute`, { muted: true }, { cookie: anna.cookie })).status, 204);
  assert.equal((await sync(anna)).chatChannels[0].muted, 1);
  const before = (await sync(anna)).notifUnread;
  await say('nothing for anna', general, marco);
  assert.equal((await sync(anna)).notifUnread, before);
  await say('this one is for +anna', general, marco);
  const n = (await srv.json('GET', '/notifications?unread=1', undefined, { cookie: anna.cookie })).body[0];
  assert.deepEqual([n.kind, n.title, n.url], ['mention', 'marco mentioned you in #general', `#/chat?c=${general}`]);
  await srv.json('POST', `/chat/channels/${general}/mute`, { muted: false }, { cookie: anna.cookie });
  // Reading the channel reads its notifications too.
  const top = (await srv.json('GET', `/chat?channel=${general}&limit=1`)).body[0].id;
  await srv.json('POST', '/chat/read', { id: top, channel: general }, { cookie: anna.cookie });
  assert.ok((await srv.json('GET', '/notifications', undefined, { cookie: anna.cookie })).body.filter(x => x.url === `#/chat?c=${general}`).every(x => x.read_at));
});

test('channels: made by who manages them, with their people (some only reading), renamed, deleted', async () => {
  isError(await srv.json('POST', '/chat/channels', { name: 'lab' }, { cookie: anna.cookie }), 403, 'You are not allowed to manage channels');
  const made = await srv.json('POST', '/chat/channels', { name: '#lab', members: [{ user_id: anna.id, can_write: true }, { user_id: marco.id, can_write: false }] });
  hasKeys(made.body, ['id']);
  const lab = made.body.id;
  isError(await srv.json('POST', '/chat/channels', { name: 'LAB' }), 409, '#LAB already exists');
  isError(await srv.json('POST', '/chat/channels', { name: ' ' }), 400, 'Give the channel a name');

  let c = (await sync()).chatChannels.find(x => x.id === lab);
  assert.deepEqual([c.name, c.everyone, c.member, c.can_write], ['lab', 0, true, 1]);
  // The creator is in it even without putting themselves in the list.
  assert.deepEqual(c.members.map(m => [m.user_id, m.can_write]).sort(), [[srv.user.id, 1], [anna.id, 1], [marco.id, 0]].sort());
  for (const m of c.members) assert.deepEqual(Object.keys(m).sort(), ['can_write', 'user_id']);
  // marco reads, does not write.
  c = (await sync(marco)).chatChannels.find(x => x.id === lab);
  assert.deepEqual([c.member, c.can_write], [true, 0]);
  isError(await srv.json('POST', '/chat', { text: 'hello', channel: lab }, { cookie: marco.cookie }), 403, 'In #lab you can only read');
  await say('lab is open', lab, anna);

  assert.equal((await srv.json('PATCH', `/chat/channels/${lab}`, { name: 'workshop', members: [{ user_id: anna.id }] })).status, 204);
  assert.equal((await sync(anna)).chatChannels.find(x => x.id === lab).name, 'workshop');
  // marco is out: he does not see it any more.
  assert.ok(!(await sync(marco)).chatChannels.some(x => x.id === lab));
  isError(await srv.json('GET', `/chat?channel=${lab}`, undefined, { cookie: marco.cookie }), 404, 'Channel not found');
  isError(await srv.json('PATCH', `/chat/channels/${lab}`, { name: 'general' }), 409, '#general already exists');
  isError(await srv.json('PATCH', `/chat/channels/${lab}`, { name: 'x' }, { cookie: anna.cookie }), 403, 'You are not allowed to manage channels');

  // Who has the "channels" permission manages them too.
  await srv.json('PATCH', `/admin/users/${anna.id}`, { perms: { canali: 'write' } });
  assert.equal((await sync(anna)).canManageChannels, true);
  assert.equal((await srv.json('DELETE', `/chat/channels/${lab}`, undefined, { cookie: anna.cookie })).status, 204);
  assert.ok(!(await sync()).chatChannels.some(x => x.id === lab));
  isError(await srv.json('DELETE', `/chat/channels/${lab}`), 404, 'Channel not found');
  await srv.json('PATCH', `/admin/users/${anna.id}`, { perms: null });
});

test('private chats: made the first time, the same afterwards, seen only by the two', async () => {
  const dm = await srv.json('POST', '/chat/direct', { user_id: anna.id });
  hasKeys(dm.body, ['id', 'name']);
  assert.equal(dm.body.name, `dm-${Math.min(srv.user.id, anna.id)}-${Math.max(srv.user.id, anna.id)}`);
  assert.deepEqual((await srv.json('POST', '/chat/direct', { user_id: srv.user.id }, { cookie: anna.cookie })).body, dm.body);
  const c = (await sync(anna)).chatChannels.find(x => x.id === dm.body.id);
  assert.deepEqual([c.direct, c.everyone, c.can_write], [1, 0, 1]);
  // Not even an admin (fede manages channels) sees someone else's: marco's with anna.
  const theirs = (await srv.json('POST', '/chat/direct', { user_id: anna.id }, { cookie: marco.cookie })).body.id;
  assert.ok(!(await sync()).chatChannels.some(x => x.id === theirs));
  // A message there is for the other one: a mention.
  await say('can you call me?', dm.body.id);
  const n = (await srv.json('GET', '/notifications?unread=1', undefined, { cookie: anna.cookie })).body[0];
  assert.deepEqual([n.kind, n.title], ['mention', 'fede wrote to you']);
  isError(await srv.json('POST', '/chat/direct', { user_id: srv.user.id }), 400, 'A private chat is with someone else');
  isError(await srv.json('POST', '/chat/direct', { user_id: 999999 }), 404, 'Person not found');
});

test('notifications: the list, read by ids, by url, all; opened from the system notification', async () => {
  // Three notifications for marco.
  await srv.json('POST', '/entries', { text: 'check the wiring +marco' });
  await srv.json('POST', '/entries', { text: 'order screws ++marco' });
  await say('ping +marco');
  const list = await srv.json('GET', '/notifications', undefined, { cookie: marco.cookie });
  for (const n of list.body) hasKeys(n, NOTIFICATION, 'notifications[]');
  assert.ok(list.body.length >= 3);
  assert.ok(list.body.every((n, i) => i === 0 || n.id < list.body[i - 1].id), 'newest first');
  const [chat, assigned, shared] = list.body;
  assert.deepEqual([chat.kind, assigned.title, shared.title], ['mention', 'fede assigned you a todo', 'fede shared a todo with you']);
  assert.equal(shared.actor_id, srv.user.id);
  assert.equal(typeof shared.workspace_id, 'number');
  assert.equal((await srv.json('GET', '/notifications?limit=1', undefined, { cookie: marco.cookie })).body.length, 1);

  // Opened from the system notification: where it leads; it is read.
  const open = await srv.json('GET', `/notifications/${shared.id}`, undefined, { cookie: marco.cookie });
  assert.deepEqual(open.body, { id: shared.id, workspace_id: shared.workspace_id, url: shared.url });
  isError(await srv.json('GET', `/notifications/${shared.id}`), 404, 'Notification not found'); // not fede's
  assert.equal((await srv.json('POST', '/notifications/read', { ids: [assigned.id] }, { cookie: marco.cookie })).status, 204);
  await srv.json('POST', '/notifications/read', { url: chat.url }, { cookie: marco.cookie });
  const unread = (await srv.json('GET', '/notifications?unread=1', undefined, { cookie: marco.cookie })).body.map(n => n.id);
  assert.ok(![shared.id, assigned.id, chat.id].some(id => unread.includes(id)));
  await srv.json('POST', '/notifications/read', { all: true }, { cookie: marco.cookie });
  assert.deepEqual((await srv.json('GET', '/notifications?unread=1', undefined, { cookie: marco.cookie })).body, []);
  assert.equal((await sync(marco)).notifUnread, 0);
});

test('push: the public key, subscriptions of a device, a test notification', async () => {
  const key = await srv.json('GET', '/push/key');
  hasKeys(key.body, ['key']);
  assert.match(key.body.key, /^[\w-]{80,}$/); // a P-256 public key, base64url
  isError(await srv.json('POST', '/push/test'), 409, 'No device with notifications turned on');
  isError(await srv.json('POST', '/push/subscribe', { endpoint: 'http://insecure.example/x', keys: { p256dh: 'a', auth: 'b' } }), 400, 'Invalid subscription');
  // A device that cannot be reached here (nothing listens): the subscription is kept, sending fails quietly.
  const endpoint = 'https://127.0.0.1:9/push/device-1';
  assert.equal((await srv.json('POST', '/push/subscribe', { endpoint, keys: { p256dh: 'BPk', auth: 'c2VjcmV0' } })).status, 204);
  assert.equal((await sync()).pushDevices, 1);
  assert.deepEqual((await srv.json('POST', '/push/test')).body, { devices: 1 });
  assert.equal((await srv.json('POST', '/push/unsubscribe', { endpoint })).status, 204);
  assert.equal((await sync()).pushDevices, 0);
});
