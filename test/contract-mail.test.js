// Contract: mail. The app's side (mails written in Organizer, their attachments, the .eml, the package for the local
// helper, conversations and topics) and the Thunderbird extension's side (thunderbird/background.js: the event
// stream, the outbox, sent and incoming mails, the queues it reads). The payloads below are those the extension
// sends. See test/README.md.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer, hasKeys, isError, isIso, until } from './helpers/server.js';

let srv;
let anna;
let tb; // fede's token in the extension
let ws; // fede's workspace

const THREAD = ['archived_at', 'created_at', 'deleted_at', 'deleted_by', 'hue', 'id', 'last_at', 'owner_id', 'shared_all', 'starred', 'subject',
  'topic_id'];
const MESSAGE = ['attachments', 'cc', 'created_at', 'date', 'direction', 'entry_id', 'from_addr', 'id', 'in_reply_to', 'message_id', 'read_at',
  'refs', 'subject', 'thread_id', 'to_addr', 'body'];
const TOPIC = ['created_at', 'hue', 'id', 'owner_id', 'shared_all', 'starred', 'title'];

const sync = async who => (await srv.json('GET', '/sync', undefined, { cookie: who?.cookie ?? srv.cookie })).body;
// What the extension sends for a mail (thunderbird/background.js, pass()).
const incoming = (m, opts = {}) => srv.json('POST', '/mail/incoming', {
  in_reply_to: null, references: [], to: 'fede@example.com', cc: '', date: new Date().toISOString(), body: '', inbox: true,
  direction: 'in', ws: null, attachments: [], ...m,
}, { token: tb, headers: { 'X-Organizer-Ext': '1.9' }, ...opts });

// The extension's event stream (it uses fetch with the token, the header says its version).
async function extStream() {
  const ctrl = new AbortController();
  const res = await fetch(`${srv.url}/api/mail/stream`, { headers: { Authorization: `Bearer ${tb}`, 'X-Organizer-Ext': '1.9' }, signal: ctrl.signal });
  assert.equal(res.status, 200);
  assert.match(res.headers.get('content-type'), /^text\/event-stream/);
  const reader = res.body.getReader();
  let text = '';
  (async () => {
    for (;;) {
      const { value, done } = await reader.read().catch(() => ({ done: true }));
      if (done) return;
      text += new TextDecoder().decode(value);
    }
  })();
  return { events: () => [...text.matchAll(/^event: (\w+)$/gm)].map(m => m[1]), close: () => ctrl.abort() };
}

before(async () => {
  srv = await startServer();
  anna = await srv.addUser('anna');
  tb = await srv.token('thunderbird');
  ws = (await sync()).workspace.id;
  await srv.json('POST', '/items', { code: 'SCH-042', name: 'Motor board' });
});

after(() => srv?.stop());

test('a mail written in the app: attachments, .eml, the package for the local helper', async () => {
  const id = (await srv.json('POST', '/entries', { text: 'm: quote for SCH-042 >buyer@example.com' })).body.id;
  await srv.json('PATCH', `/entries/${id}`, { notes: 'Hello,\nthe quote is attached.', mail_cc: 'boss@example.com' });
  const item = (await sync()).items.find(i => i.code === 'SCH-042').id;
  const doc = (await srv.json('POST', `/items/${item}/docs?name=sch042.pdf&kind=datasheet`, undefined, { raw: '%PDF-1.4 sheet', type: 'application/pdf' })).body.id;

  const file = await srv.json('POST', `/entries/${id}/attachments?name=quote.txt`, undefined, { raw: 'the quote', type: 'text/plain' });
  hasKeys(file.body, ['id']);
  const fromDoc = await srv.json('POST', `/entries/${id}/attachments`, { doc_id: doc });
  hasKeys(fromDoc.body, ['id']);
  isError(await srv.json('POST', `/entries/${id}/attachments`, { doc_id: 999999 }), 404, 'Document not found (external links cannot be attached)');
  const atts = (await sync()).attachments.filter(a => a.entry_id === id);
  assert.deepEqual(atts.map(a => [a.id, a.doc_id, a.filename, a.mime, a.size]),
    [[file.body.id, null, 'quote.txt', 'text/plain', 9], [fromDoc.body.id, doc, 'sch042.pdf', 'application/pdf', 14]]);
  const e = (await srv.json('GET', `/entries/${id}`)).body;
  for (const a of e.attachments) hasKeys(a, ['doc_id', 'filename', 'id', 'mime', 'size'], 'attachments[]');

  let r = await srv.call('GET', `/attachments/${file.body.id}/file`);
  assert.equal(r.headers.get('content-type'), 'application/octet-stream');
  assert.match(r.headers.get('content-disposition'), /^attachment; filename="quote\.txt"/);
  assert.equal(await r.text(), 'the quote');
  assert.equal(await (await srv.call('GET', `/attachments/${fromDoc.body.id}/file`)).text(), '%PDF-1.4 sheet');

  // The .eml: recipients, subject, unsent.
  r = await srv.call('GET', `/entries/${id}/eml`);
  assert.equal(r.headers.get('content-type'), 'message/rfc822');
  assert.match(r.headers.get('content-disposition'), /^attachment; filename=".+\.eml"/);
  const eml = await r.text();
  assert.match(eml, /^To: buyer@example\.com\r\nCc: boss@example\.com\r\nSubject: quote for SCH-042\r\nX-Unsent: 1\r\n/);
  assert.match(eml, /filename="quote\.txt"/);

  // "Send" with the local helper: a token (workspace x random), the package read without a session.
  const send = await srv.json('POST', `/entries/${id}/send`);
  hasKeys(send.body, ['token']);
  assert.match(send.body.token, new RegExp(`^${ws}x[\\w-]+$`));
  const pkg = p => srv.call('GET', `/mailpkg/${send.body.token}/${p}`, undefined, { cookie: null });
  r = await pkg('manifest');
  assert.match(r.headers.get('content-type'), /^text\/plain/);
  assert.equal(await r.text(), 'TO\tbuyer@example.com\nCC\tboss@example.com\nSUBJECT\tquote for SCH-042\nATTACH\t1\tquote.txt\nATTACH\t2\tsch042.pdf\n');
  r = await pkg('body');
  assert.match(r.headers.get('content-type'), /^text\/html/);
  assert.match(await r.text(), /<body>Hello,<br>\nthe quote is attached\.<\/body>/);
  assert.equal(await (await pkg('file/1')).text(), 'the quote');
  assert.equal(await (await pkg('file/2')).text(), '%PDF-1.4 sheet');
  isError(await srv.json('GET', `/mailpkg/${send.body.token}/file/3`, undefined, { cookie: null }), 404, 'No such attachment');
  isError(await srv.json('GET', `/mailpkg/${ws}xnot-a-token/manifest`, undefined, { cookie: null }), 404, 'Link expired: press "Send" again');

  // Removed: gone from the mail.
  assert.equal((await srv.json('DELETE', `/attachments/${file.body.id}`)).status, 204);
  assert.deepEqual((await sync()).attachments.filter(a => a.entry_id === id).map(a => a.id), [fromDoc.body.id]);
  isError(await srv.json('GET', `/attachments/${file.body.id}/file`), 404, 'Attachment not found');
  isError(await srv.json('DELETE', `/attachments/${fromDoc.body.id}`, undefined, { cookie: anna.cookie }), 404, 'Entry not found'); // not hers
});

test('Thunderbird: connected, a mail to open (outbox), claimed once, its attachment, sent, the reply closes the wait', async () => {
  const id = (await srv.json('POST', '/entries', { text: 'm: delivery date for the boards >buyer@example.com' })).body.id;
  await srv.json('POST', `/entries/${id}/attachments?name=order.csv`, undefined, { raw: 'code,qty\nSCH-042,10\n', type: 'text/csv' });
  isError(await srv.json('POST', `/entries/${id}/compose`), 409, 'Thunderbird is not connected: open it and check the Organizer extension');

  const stream = await extStream();
  try {
    await until(async () => (await sync()).mailExt, 'extension connected');
    const s = await sync();
    assert.deepEqual([s.mailExt, s.mailExtVersion], [true, '1.9']);
    assert.deepEqual(stream.events(), ['hello']);

    assert.equal((await srv.json('POST', `/entries/${id}/compose`)).status, 204);
    await until(() => stream.events().includes('outbox'), 'outbox event');
    const outbox = (await srv.json('GET', '/mail/outbox', undefined, { token: tb })).body;
    assert.equal(outbox.length, 1);
    const o = outbox[0];
    hasKeys(o, ['body', 'cc', 'files', 'id', 'reply_to', 'subject', 'to', 'ws'], 'outbox[]');
    assert.deepEqual([o.ws, o.to, o.cc, o.subject, o.body, o.reply_to], [ws, 'buyer@example.com', '', 'delivery date for the boards', '', null]);
    assert.deepEqual(o.files, [{ n: 1, name: 'order.csv', mime: 'text/csv' }]);
    const f = await srv.call('GET', `/mail/outbox/${o.ws}/${o.id}/file/1`, undefined, { token: tb });
    assert.equal(await f.text(), 'code,qty\nSCH-042,10\n');
    isError(await srv.json('GET', `/mail/outbox/${o.ws}/${o.id}/file/2`, undefined, { token: tb }), 404, 'No such attachment');
    isError(await srv.json('GET', `/mail/outbox/999/${o.id}/file/1`, undefined, { token: tb }), 404, 'Workspace not found');

    assert.equal((await srv.json('POST', `/mail/outbox/${o.ws}/${o.id}/claim`, undefined, { token: tb })).status, 204);
    isError(await srv.json('POST', `/mail/outbox/${o.ws}/${o.id}/claim`, undefined, { token: tb }), 409, 'Already opened elsewhere');

    // Sent (what the extension posts after onAfterSend).
    const sent = await srv.json('POST', '/mail/sent', {
      ws: o.ws, outbox_id: o.id, message_id: '<sent-1@example.com>', from: 'Fede <fede@example.com>', to: 'buyer@example.com', cc: '',
      subject: 'delivery date for the boards', date: new Date().toISOString(),
    }, { token: tb });
    assert.equal(sent.status, 204);
    const e = (await srv.json('GET', `/entries/${id}`)).body;
    assert.ok(isIso(e.done_at));
    assert.equal(e.awaiting_reply, 1);
    assert.deepEqual(e.logs.map(l => [l.text, l.system]), [['sent by Thunderbird', 1]]);
    const out = (await sync()).mailMsgs.find(m => m.message_id === 'sent-1@example.com');
    assert.deepEqual([out.direction, out.entry_id, out.thread_id], ['out', id, e.thread_id]);
    assert.deepEqual((await srv.json('GET', '/mail/outbox', undefined, { token: tb })).body, []);
    assert.ok((await srv.json('GET', '/mail/watch', undefined, { token: tb })).body.includes('sent-1@example.com'));

    // The reply arrives: into the same conversation, the wait is over, fede is told.
    const reply = await incoming({ message_id: '<reply-1@example.com>', in_reply_to: '<sent-1@example.com>', references: ['<sent-1@example.com>'],
      from: 'Buyer <buyer@example.com>', subject: 'Re: delivery date for the boards', body: 'Next Friday.' });
    assert.deepEqual(reply.body, { matched: true, thread: e.thread_id, missing: [] });
    assert.equal((await srv.json('GET', `/entries/${id}`)).body.awaiting_reply, 0);
    const n = (await srv.json('GET', '/notifications?unread=1')).body[0];
    assert.deepEqual([n.kind, n.title, n.body], ['mail', 'Mail from Buyer', 'Re: delivery date for the boards']);
  } finally {
    stream.close();
  }
  await until(async () => !(await sync()).mailExt, 'extension disconnected');
});

test('incoming mail: a new conversation in a topic of its own; what is missing; not followed without inbox', async () => {
  const r = await incoming({ message_id: '<new-1@example.com>', from: 'Lab <lab@example.com>', subject: 'Calibration of SCH-042', body: 'Results attached.',
    references: ['<older-1@example.com>'], attachments: [{ name: 'results.pdf', part: '1.2', size: 1234, type: 'application/pdf' }] });
  hasKeys(r.body, ['matched', 'missing', 'thread']);
  assert.equal(r.body.matched, true);
  assert.deepEqual(r.body.missing, ['older-1@example.com']); // the extension sends it again with history: true
  const thread = r.body.thread;
  const old = await incoming({ message_id: '<older-1@example.com>', from: 'Fede <fede@example.com>', subject: 'Calibration of SCH-042', direction: 'out',
    history: true, thread, inbox: false, date: '2026-10-01T10:00:00.000Z' });
  assert.deepEqual(old.body, { matched: true, thread, missing: [] });
  // Without inbox and replying to nothing known: not taken.
  assert.deepEqual((await incoming({ message_id: '<spam-1@example.com>', from: 'x@example.com', subject: 'Offer', inbox: false })).body, { matched: false, missing: [] });
  isError(await incoming({ message_id: '' }), 400, 'Missing Message-ID');

  const t = (await srv.json('GET', `/mail/threads/${thread}`)).body;
  hasKeys(t, [...THREAD, 'entries', 'messages'], 'thread');
  assert.deepEqual([t.subject, t.owner_id, t.archived_at, t.starred], ['Calibration of SCH-042', srv.user.id, null, 0]);
  for (const m of t.messages) hasKeys(m, MESSAGE, 'messages[]');
  assert.deepEqual(t.messages.map(m => [m.message_id, m.direction]), [['older-1@example.com', 'out'], ['new-1@example.com', 'in']]);
  const msg = t.messages[1];
  assert.deepEqual(msg.attachments, [{ name: 'results.pdf', part: '1.2', size: 1234, type: 'application/pdf' }]);
  assert.deepEqual(JSON.parse(msg.refs), ['older-1@example.com']);
  assert.equal(msg.read_at, null);
  // The code in the mail links the item.
  const item = (await sync()).items.find(i => i.code === 'SCH-042').id;
  assert.ok((await sync()).threadLinks.some(l => l.thread_id === thread && l.kind === 'articolo' && l.target_id === item && l.auto === 1));

  const topic = await srv.json('GET', `/mail/topics/${t.topic_id}`);
  hasKeys(topic.body, [...TOPIC, 'threads'], 'topic');
  assert.deepEqual(topic.body.threads.map(x => x.id), [thread]);
  const one = await srv.json('GET', `/mail/messages/${msg.id}`);
  assert.deepEqual(one.body, { id: msg.id, thread_id: thread, topic_id: t.topic_id, subject: 'Calibration of SCH-042', from_addr: 'Lab <lab@example.com>',
    date: msg.date, attachments: msg.attachments });
  assert.deepEqual((await srv.json('GET', '/mail/search?q=calibration results')).body, [thread]);
  assert.deepEqual((await srv.json('GET', '/mail/search?q=nothing-here')).body, []);
  // Private: anna does not see it.
  isError(await srv.json('GET', `/mail/threads/${thread}`, undefined, { cookie: anna.cookie }), 404, 'Thread not found');
  assert.ok(!(await sync(anna)).mailThreads.some(x => x.id === thread));
});

test('conversations and topics: read, starred, renamed, coloured, archived, linked, drafts and replies, deleted with their topic', async () => {
  const thread = (await incoming({ message_id: '<q-1@example.com>', from: 'Paolo <paolo@example.com>', to: 'fede@example.com, anna@example.com',
    subject: 'Questions on the rover', body: 'A few questions.' })).body.thread;
  const msg = (await srv.json('GET', `/mail/threads/${thread}`)).body.messages[0];

  let r = await srv.json('PATCH', `/mail/threads/${thread}`, { read: true, starred: true, hue: 200, subject: 'Rover questions' });
  hasKeys(r.body, ['topic']);
  let t = (await sync()).mailThreads.find(x => x.id === thread);
  assert.deepEqual([t.starred, t.hue, t.subject], [1, 200, 'Rover questions']);
  assert.ok((await sync()).mailMsgs.find(m => m.id === msg.id).read_at);
  assert.equal((await srv.json('PATCH', `/mail/messages/${msg.id}`, { read: false })).status, 204);
  assert.equal((await sync()).mailMsgs.find(m => m.id === msg.id).read_at, null);
  // Read in Organizer = read in Thunderbird: the extension takes the queue once.
  await srv.json('PATCH', `/mail/messages/${msg.id}`, { read: true });
  assert.deepEqual((await srv.json('GET', '/mail/reads', undefined, { token: tb })).body.at(-1), ['q-1@example.com', true]);
  assert.deepEqual((await srv.json('GET', '/mail/reads', undefined, { token: tb })).body, []);
  await srv.json('PATCH', `/mail/threads/${thread}`, { archived: true });
  assert.ok(isIso((await sync()).mailThreads.find(x => x.id === thread).archived_at));
  await srv.json('PATCH', `/mail/threads/${thread}`, { archived: false });

  const topic = r.body.topic;
  assert.equal((await srv.json('PATCH', `/mail/topics/${topic}`, { title: 'Rover', starred: true, hue: 30 })).status, 204);
  const tp = (await sync()).mailTopics.find(x => x.id === topic);
  assert.deepEqual([tp.title, tp.starred, tp.hue, tp.created_by], ['Rover', 1, 30, srv.user.id]);

  // Links by hand: added, taken away (and not coming back).
  const proj = (await srv.json('POST', '/projects', { name: 'Rover', tag: 'rover' })).body.id;
  assert.equal((await srv.json('POST', `/mail/threads/${thread}/links`, { kind: 'progetto', id: proj })).status, 204);
  assert.ok((await sync()).threadLinks.some(l => l.thread_id === thread && l.kind === 'progetto' && l.target_id === proj));
  assert.equal((await srv.json('DELETE', `/mail/threads/${thread}/links/progetto/${proj}`)).status, 204);
  assert.ok(!(await sync()).threadLinks.some(l => l.thread_id === thread && l.kind === 'progetto'));
  assert.equal((await srv.json('POST', `/mail/topics/${topic}/links`, { kind: 'progetto', id: proj })).status, 204);
  assert.ok((await sync()).topicLinks.some(l => l.topic_id === topic && l.kind === 'progetto' && l.target_id === proj));
  assert.equal((await srv.json('DELETE', `/mail/topics/${topic}/links/progetto/${proj}`)).status, 204);

  // A reply to the message (to all but one's own addresses), a new mail in the conversation, one in a new conversation.
  await srv.json('POST', '/mail/identities', { addresses: ['Fede <fede@example.com>'] }, { token: tb });
  assert.deepEqual((await sync()).myAddresses, ['fede@example.com']);
  const reply = await srv.json('POST', `/mail/messages/${msg.id}/reply`, { all: true });
  hasKeys(reply.body, ['id']);
  const re = (await srv.json('GET', `/entries/${reply.body.id}`)).body;
  assert.deepEqual([re.kind, re.contact, re.mail_cc, re.mail_subject, re.thread_id, re.reply_to], ['mail', 'paolo@example.com', 'anna@example.com', 'Re: Questions on the rover', thread, msg.id]);
  const draft = (await srv.json('POST', `/mail/threads/${thread}/draft`)).body.id;
  assert.equal((await srv.json('GET', `/entries/${draft}`)).body.thread_id, thread);
  const fresh = (await srv.json('POST', `/mail/topics/${topic}/draft`)).body.id;
  const freshThread = (await srv.json('GET', `/entries/${fresh}`)).body.thread_id;
  assert.equal((await sync()).mailThreads.find(x => x.id === freshThread).topic_id, topic);
  assert.deepEqual((await srv.json('GET', `/mail/threads/${thread}`)).body.entries.sort(), [reply.body.id, draft].sort());

  // The topic to the trash: each of its conversations goes there (with the mails written in it) and comes back on its own.
  assert.equal((await srv.json('DELETE', `/mail/topics/${topic}`)).status, 204);
  let s = await sync();
  assert.ok(!s.mailThreads.some(x => x.id === thread || x.id === freshThread));
  assert.ok(!s.entries.some(e => e.id === reply.body.id));
  const trash = (await srv.json('GET', '/trash')).body.threads;
  for (const x of trash) hasKeys(x, ['created_by', 'deleted_at', 'deleted_by', 'id', 'messages', 'subject'], 'trash.threads[]');
  assert.deepEqual(trash.find(x => x.id === thread).messages, 1);
  assert.equal((await srv.json('POST', `/trash/thread/${thread}/restore`)).status, 204);
  s = await sync();
  assert.ok(s.mailThreads.some(x => x.id === thread));
  assert.ok(s.entries.some(e => e.id === reply.body.id));
  // The emptied topic went away: the conversation is back in a new topic of its own, named after it.
  const back = s.mailThreads.find(x => x.id === thread).topic_id;
  assert.equal(s.mailTopics.find(x => x.id === back).title, 'Rover questions');
  isError(await srv.json('DELETE', '/mail/topics/999999'), 404, 'Topic not found');
  // A single conversation to the trash.
  assert.equal((await srv.json('DELETE', `/mail/threads/${thread}`)).status, 204);
  isError(await srv.json('GET', `/mail/threads/${thread}`), 404, 'Thread not found');
  // Its messages, passed again, do not reopen it.
  assert.deepEqual((await incoming({ message_id: '<q-1@example.com>', from: 'paolo@example.com', subject: 'Questions on the rover' })).body,
    { matched: true, thread: null, missing: [] });
});

test('the extension: workspaces, first load (backfill), opens, its package', async () => {
  const list = (await srv.json('GET', '/mail/workspaces', undefined, { token: tb })).body;
  assert.deepEqual(list, [{ id: ws, name: 'Main', default: true }]);
  const b = (await srv.json('GET', '/mail/backfill', undefined, { token: tb })).body;
  hasKeys(b, ['since']);
  assert.ok(isIso(b.since));
  assert.equal((await srv.json('POST', '/mail/backfill/done', undefined, { token: tb })).status, 204);
  assert.deepEqual((await srv.json('GET', '/mail/backfill', undefined, { token: tb })).body, { since: null });
  assert.deepEqual((await srv.json('GET', '/mail/opens', undefined, { token: tb })).body, []);
  // "Open in Thunderbird" needs the extension connected.
  const thread = (await incoming({ message_id: '<o-1@example.com>', from: 'x@example.com', subject: 'Open me' })).body.thread;
  const msg = (await srv.json('GET', `/mail/threads/${thread}`)).body.messages[0].id;
  isError(await srv.json('POST', `/mail/messages/${msg}/open`), 409, 'Thunderbird is not connected: open it and try again');

  const r = await srv.call('GET', '/mail/thunderbird.xpi');
  assert.equal(r.headers.get('content-type'), 'application/x-xpinstall');
  assert.match(r.headers.get('content-disposition'), /filename="organizer-thunderbird\.xpi"/);
  assert.equal(Buffer.from(await r.arrayBuffer()).subarray(0, 2).toString(), 'PK');
});
