// Out of reach once gone: a document in the trash is not downloaded, the number of a mail topic or conversation
// deleted for good is never given to a new one (links like #/t/12 would lead elsewhere). And the server's messages
// speak the request's language.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { startServer } from './helpers/server.js';

let srv;
const req = (method, p, body, opts) => srv.json(method, p, body, opts);

before(async () => { srv = await startServer(); });
after(() => srv?.stop());

test('a document in the trash is not downloaded; restored, it is again', async () => {
  const item = (await req('POST', '/items', { code: 'SCH-042', name: 'Relay board' })).body.id;
  const doc = (await req('POST', `/items/${item}/docs?name=notes.txt`, null, { raw: 'bench notes', type: 'text/plain' })).body;
  assert.equal((await req('GET', `/docs/${doc.id}/file`)).status, 200);
  assert.equal((await req('DELETE', `/docs/${doc.id}`)).status, 204);
  assert.equal((await req('GET', `/docs/${doc.id}/file`)).status, 404);
  assert.equal((await req('POST', `/trash/doc/${doc.id}/restore`)).status, 204);
  assert.equal((await req('GET', `/docs/${doc.id}/file`)).status, 200);
});

test('the number of a mail topic deleted for good is never given again', async () => {
  const mail = n => req('POST', '/mail/incoming', { message_id: `<m${n}@supplier.example>`, from: `ada${n}@supplier.example`, to: 'fede@lab.example',
    subject: `Quote number ${n}`, body: 'Here it is.', inbox: true }).then(r => r.body.thread);
  const topicOf = async tid => (await req('GET', '/sync')).body.mailThreads.find(t => t.id === tid).topic_id;
  const first = await mail(1);
  const second = await mail(2);
  const gone = await topicOf(second);
  // Merged into the first: the second topic, the highest number, is deleted for good.
  assert.equal((await req('POST', `/mail/topics/${gone}/merge`, { into: await topicOf(first) })).status, 204);
  assert.equal((await req('GET', '/sync')).body.mailTopics.some(t => t.id === gone), false);
  const third = await mail(3);
  assert.ok(await topicOf(third) > gone, 'a new topic takes a new number');
  // Its own topic again ("new"): a new number too.
  const moved = await req('PATCH', `/mail/threads/${second}`, { topic: 'new' });
  assert.ok(moved.body.topic > await topicOf(third));
});

test('the server\'s messages speak the request\'s language: the feedback\'s images limit', async () => {
  const { id } = (await req('POST', '/feedback', { text: 'the bench page is slow' })).body;
  for (let i = 0; i < 6; i++) assert.equal((await req('POST', `/feedback/${id}/files?name=s${i}.png`, null, { raw: 'png', type: 'image/png' })).status, 200);
  const en = await req('POST', `/feedback/${id}/files?name=s7.png`, null, { raw: 'png', type: 'image/png', lang: 'en' });
  assert.deepEqual([en.status, en.body.error], [400, 'At most 6 images']);
  const it = await req('POST', `/feedback/${id}/files?name=s7.png`, null, { raw: 'png', type: 'image/png', lang: 'it' });
  assert.equal(it.body.error, 'Al massimo 6 immagini');
});
