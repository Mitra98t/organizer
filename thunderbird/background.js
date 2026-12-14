// Organizer for Thunderbird. It keeps a connection with the Organizer server (API token, see the options):
//  - when "Send" is pressed in Organizer, it opens the mail here, already filled in and with the attachments; if it is
//    a reply, it opens it as a reply to the original message, so the conversation stays together;
//  - when the mail goes out, it tells Organizer (it becomes "sent", awaiting reply);
//  - when a mail arrives that replies to a conversation followed by Organizer, it passes it on;
//  - with "all incoming mail" (options, on by default) it also passes the other mails of the Inbox folders, which in
//    Organizer only whoever receives them sees. Off, the other mails do not leave Thunderbird;
//  - from the right click on a mail (old ones too, in any folder), "Bring the thread into Organizer" passes the whole
//    conversation: the messages before and all the replies after, among the active threads;
//  - at a person's first connection (the server says so) it loads the last month from all folders, except
//    spam, trash and drafts: in Organizer all the recent conversations show up, to be archived;
//  - new conversations go to the workspace chosen for their mail account (options), otherwise to the default one;
//  - "Open in Thunderbird" in Organizer opens the message here, in a tab.
// Texts: _locales/en and _locales/it (Thunderbird's language).
/* global browser */

let cfg = { server: '', token: '', inbox: true, wsByAccount: {} };
let watch = new Set(); // Message-IDs of the followed conversations
const t = (key, ...subs) => browser.i18n.getMessage(key, subs.map(String)) || key;
const composing = new Map(); // compose window → Organizer's request
let stream = null; // AbortController of the open connection

const sleep = ms => new Promise(r => setTimeout(r, ms));
const status = (state, text = '') => browser.storage.local.set({ status: { state, text, at: Date.now() } });

async function loadConfig() {
  const saved = await browser.storage.local.get(['server', 'token', 'inbox', 'wsByAccount']);
  const preset = await fetch(browser.runtime.getURL('config.json')).then(r => r.json()).catch(() => ({}));
  cfg = { server: String(saved.server || preset.server || '').replace(/\/+$/, ''), token: String(saved.token || ''), inbox: saved.inbox !== false,
    wsByAccount: saved.wsByAccount || {} };
}

async function call(method, path, body) {
  const r = await fetch(`${cfg.server}/api${path}`, {
    method,
    headers: { Authorization: `Bearer ${cfg.token}`, 'X-Organizer-Ext': browser.runtime.getManifest().version, ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body && JSON.stringify(body),
  });
  if (!r.ok) {
    const err = new Error((await r.json().catch(() => null))?.error || t('errStatus', r.status));
    err.status = r.status;
    throw err;
  }
  return r.status === 204 ? null : r.json();
}

function notify(text) {
  browser.notifications.create({ type: 'basic', title: 'Organizer', message: text, iconUrl: 'icon.png' }).catch(() => {});
}

// ---------- connection ----------
// A stream of events (Server-Sent Events) read with fetch, because the header with the token is needed.
async function connect() {
  stream?.abort();
  const ctrl = (stream = new AbortController());
  await loadConfig();
  if (!cfg.server || !cfg.token) return status('off', t('stEnterConfig'));
  for (let wait = 2000; !ctrl.signal.aborted; wait = Math.min(wait * 2, 60000)) {
    try {
      const r = await fetch(`${cfg.server}/api/mail/stream`, {
        headers: { Authorization: `Bearer ${cfg.token}`, 'X-Organizer-Ext': browser.runtime.getManifest().version }, signal: ctrl.signal,
      });
      if (r.status === 401) return status('error', t('stBadToken'));
      if (!r.ok) throw new Error(t('errStatus', r.status));
      status('on', cfg.server);
      wait = 2000;
      sendIdentities();
      refreshWatch().then(catchUp).then(backfill);
      openPending();
      saveAttachments();
      syncReads();
      const reader = r.body.pipeThrough(new TextDecoderStream()).getReader();
      let buf = '';
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += value;
        for (let i; (i = buf.indexOf('\n\n')) >= 0;) {
          const ev = buf.slice(0, i);
          buf = buf.slice(i + 2);
          if (/^event: outbox$/m.test(ev)) openPending();
          if (/^event: watch$/m.test(ev)) refreshWatch();
          if (/^event: fetch$/m.test(ev)) saveAttachments();
          if (/^event: open$/m.test(ev)) openMessages();
          if (/^event: read$/m.test(ev)) syncReads();
        }
      }
      status('error', t('stClosed'));
    } catch (e) {
      if (ctrl.signal.aborted) return;
      status('error', t('stUnreachable', e.message));
    }
    await sleep(wait);
  }
}

async function refreshWatch() {
  try {
    watch = new Set(await call('GET', '/mail/watch'));
  } catch (e) {
    console.warn('Organizer: conversations not read', e);
  }
}

// Our addresses: Organizer needs them for "reply all" without replying to oneself.
let myAddresses = new Set(); // to tell whether we sent an old mail
async function sendIdentities() {
  try {
    const accounts = await browser.accounts.list(false);
    const addresses = accounts.flatMap(a => (a.identities || []).map(i => i.email)).filter(Boolean);
    myAddresses = new Set(addresses.map(a => a.toLowerCase()));
    await call('POST', '/mail/identities', { addresses });
  } catch (e) {
    console.warn('Organizer: addresses not sent', e);
  }
}

// ---------- mails to open ----------
let busy = null;
function openPending() {
  busy = (busy || Promise.resolve()).then(async () => {
    let list = [];
    try {
      list = await call('GET', '/mail/outbox');
    } catch (e) {
      return console.warn('Organizer: queue not read', e);
    }
    for (const req of list) {
      try {
        await call('POST', `/mail/outbox/${req.ws}/${req.id}/claim`);
      } catch {
        continue; // taken by another Thunderbird
      }
      try {
        await openCompose(req);
      } catch (e) {
        console.error(e);
        notify(t('ntOpenFail', req.subject, e.message));
      }
    }
  });
  return busy;
}

const list = s => String(s || '').split(',').map(x => x.trim()).filter(Boolean);
const toHtml = text => String(text || '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/\r?\n/g, '<br>\n');

async function openCompose(req) {
  const attachments = await Promise.all(req.files.map(async f => {
    const r = await fetch(`${cfg.server}/api/mail/outbox/${req.ws}/${req.id}/file/${f.n}`, { headers: { Authorization: `Bearer ${cfg.token}` } });
    if (!r.ok) throw new Error(t('errAttachment', f.name, r.status));
    return { file: new File([await r.blob()], f.name, { type: f.mime }) };
  }));
  let tab = null;
  if (req.reply_to) {
    // Reply: it opens from the original message (if it is in Thunderbird), with the quote below the text.
    const found = await browser.messages.query({ headerMessageId: req.reply_to }).catch(() => null);
    const original = found?.messages?.[0];
    if (original) {
      tab = await browser.compose.beginReply(original.id, 'replyToSender', { attachments });
      const d = await browser.compose.getComposeDetails(tab.id);
      const details = { to: list(req.to), cc: list(req.cc) };
      if (d.isPlainText) details.plainTextBody = `${req.body}\n\n${d.plainTextBody || ''}`;
      else details.body = /<body[^>]*>/i.test(d.body || '') ? d.body.replace(/<body[^>]*>/i, m => `${m}${toHtml(req.body)}<br>`) : `${toHtml(req.body)}<br>${d.body || ''}`;
      await browser.compose.setComposeDetails(tab.id, details);
    }
  }
  if (!tab) {
    // Plain text or HTML as the default identity prefers (Account settings → Composition).
    const identity = (await browser.accounts.getDefault().catch(() => null))?.identities?.[0];
    const plain = identity?.composeHtml === false;
    tab = await browser.compose.beginNew({
      to: list(req.to), cc: list(req.cc), subject: req.subject, attachments,
      isPlainText: plain, ...(plain ? { plainTextBody: req.body } : { body: toHtml(req.body) }),
    });
  }
  composing.set(tab.id, req);
}

browser.tabs.onRemoved.addListener(id => composing.delete(id));

// A mail that went out: if Organizer prepared it, it becomes "sent"; in any case (with "all mail") it enters its
// thread, and if it replies to mails Organizer does not have, those are fetched too.
browser.compose.onAfterSend.addListener(async (tab, info) => {
  if (info.error) return;
  const req = composing.get(tab.id);
  composing.delete(tab.id);
  const m = info.messages?.[0];
  if (req) {
    try {
      await call('POST', '/mail/sent', {
        ws: req.ws, outbox_id: req.id,
        message_id: m?.headerMessageId || info.headerMessageId || null,
        date: (m?.date ? new Date(m.date) : new Date()).toISOString(),
        from: m?.author || '', to: (m?.recipients || []).join(', '), cc: (m?.ccList || []).join(', '), subject: m?.subject || req.subject,
      });
    } catch (e) {
      notify(t('ntSentUnknown', e.message));
    }
  }
  if (m && (req || cfg.inbox)) await pass(m, { direction: 'out' }).catch(e => console.warn('Organizer: sent mail not passed', e));
});

// ---------- attachments → inventory documents and previews ----------
// From Organizer one picks an attachment of a received mail and the item: the file is here, we upload it as a
// document of the item (same API as the uploads, in the workspace the request came from).
// For the preview the file only goes to the server, which shows it and keeps it for a short while.
// A whole message as it is (for the .eml of a conversation): a File where Thunderbird gives one, otherwise from the
// "binary string" of the older versions.
async function rawMessage(id) {
  const r = await browser.messages.getRaw(id, { data_format: 'File' }).catch(() => browser.messages.getRaw(id));
  if (r instanceof Blob) return r;
  return new Blob([Uint8Array.from(r, ch => ch.charCodeAt(0) & 255)], { type: 'message/rfc822' });
}

function saveAttachments() {
  busy = (busy || Promise.resolve()).then(async () => {
    let list = [];
    try {
      list = await call('GET', '/mail/fetches');
    } catch (e) {
      return console.warn('Organizer: attachment requests not read', e);
    }
    for (const f of list) {
      try {
        await call('POST', `/mail/fetches/${f.id}/claim`);
      } catch {
        continue;
      }
      try {
        const found = await browser.messages.query({ headerMessageId: f.message_id });
        const msg = found?.messages?.[0];
        if (!msg) throw new Error(t('errNotFound'));
        const file = f.raw ? await rawMessage(msg.id) : await browser.messages.getAttachmentFile(msg.id, f.part);
        const url = f.preview ? `${cfg.server}/api/mail/fetches/${f.id}/file`
          : `${cfg.server}/api/items/${f.item_id}/docs?${new URLSearchParams({ name: f.name, kind: f.kind })}`;
        const r = await fetch(url, {
          method: 'POST',
          headers: { Authorization: `Bearer ${cfg.token}`, 'X-Workspace': String(f.ws), 'Content-Type': file.type || f.type || 'application/octet-stream' },
          body: file,
        });
        if (!r.ok) throw new Error((await r.json().catch(() => null))?.error || t('errStatus', r.status));
      } catch (e) {
        // A preview that does not arrive says so in Organizer, where it is expected.
        if (f.preview) await call('POST', `/mail/fetches/${f.id}/done`, { error: e.message }).catch(() => {});
        else notify(t('ntAttachFail', f.name, e.message));
      } finally {
        if (!f.preview) call('POST', `/mail/fetches/${f.id}/done`).catch(() => {});
      }
    }
  });
  return busy;
}

// ---------- "Open in Thunderbird" ----------
// The message chosen in Organizer opens here in a tab, and the window comes to the front.
async function openMessages() {
  let list = [];
  try {
    list = await call('GET', '/mail/opens');
  } catch (e) {
    return console.warn('Organizer: mails to open not read', e);
  }
  for (const mid of list) {
    try {
      const found = await browser.messages.query({ headerMessageId: mid });
      const msg = found?.messages?.[0];
      if (!msg) throw new Error(t('errNoFolder'));
      const tab = await browser.messageDisplay.open({ messageId: msg.id, location: 'tab' });
      if (tab?.windowId != null) await browser.windows.update(tab.windowId, { focused: true }).catch(() => {});
    } catch (e) {
      notify(t('ntNotOpened', e.message));
    }
  }
}

// Mails read (or unread again) in Organizer: the same in Thunderbird, in every folder where the message is.
let syncingReads = false;
let readsAgain = false; // a signal arrived while marking: one more round at the end
async function syncReads() {
  if (syncingReads) {
    readsAgain = true;
    return;
  }
  syncingReads = true;
  try {
    do {
      readsAgain = false;
      const list = await call('GET', '/mail/reads');
      for (const [mid, read] of list) {
        const found = await browser.messages.query({ headerMessageId: mid }).catch(() => null);
        for (const msg of found?.messages || []) {
          if (msg.read !== read) await browser.messages.update(msg.id, { read }).catch(e => console.warn('Organizer: read not marked', e));
        }
      }
    } while (readsAgain);
  } catch (e) {
    console.warn('Organizer: mails read in Organizer not received', e);
  } finally {
    syncingReads = false;
  }
}

// ---------- incoming replies ----------
const ids = s => [...String(s || '').matchAll(/<([^>]+)>/g)].map(x => x[1]);

async function textOf(id, full) {
  try {
    const parts = await browser.messages.listInlineTextParts(id);
    const plain = parts.find(p => p.contentType === 'text/plain') || parts[0];
    if (plain) return plain.contentType === 'text/plain' ? plain.content : htmlToText(plain.content);
  } catch {
    // Older Thunderbird: search the message's parts.
  }
  const walk = p => (p.contentType === 'text/plain' && p.body) || (p.parts || []).map(walk).find(Boolean) || '';
  return walk(full);
}

function htmlToText(html) {
  const doc = new DOMParser().parseFromString(html, 'text/html');
  for (const br of doc.querySelectorAll('br')) br.replaceWith('\n');
  for (const b of doc.querySelectorAll('p, div, li, tr')) b.append('\n');
  return doc.body.textContent.replace(/\n{3,}/g, '\n\n').trim();
}

// Passes a Thunderbird mail to Organizer. extra: direction ('in' received, 'out' sent), history (old, asked for
// to complete a thread), thread (the one that asked for it), import (picked by hand: among the active ones).
async function pass(header, extra = {}, full = null) {
  full ||= await browser.messages.getFull(header.id);
  const h = name => (full.headers?.[name] || []).join(' ');
  const refs = [...ids(h('references')), ...ids(h('in-reply-to'))];
  if (!cfg.inbox && !extra.history && !extra.import && !extra.backfill && extra.direction !== 'out' && !refs.some(r => watch.has(r))) return null;
  const attachments = await browser.messages.listAttachments(header.id).catch(() => []);
  const r = await call('POST', '/mail/incoming', {
    message_id: header.headerMessageId, in_reply_to: ids(h('in-reply-to'))[0] || null, references: refs,
    from: header.author, to: (header.recipients || []).join(', '), cc: (header.ccList || []).join(', '),
    subject: header.subject, date: new Date(header.date).toISOString(),
    body: (await textOf(header.id, full)).slice(0, 100000), inbox: cfg.inbox, direction: 'in', ws: cfg.wsByAccount[header.folder?.accountId] || null, ...extra,
    attachments: attachments.map(a => ({ name: a.name, part: a.partName, size: a.size, type: a.contentType })),
  });
  if (r?.matched) watch.add(header.headerMessageId);
  if (r?.missing?.length) await history(r.missing, r.thread);
  return r;
}

// The old mails of a thread that Organizer does not have: searched in Thunderbird (in all folders) and sent
// as history. At most 30 at a time, not to block everything with very long conversations.
async function history(missing, thread, budget = { n: 30 }) {
  for (const mid of missing) {
    if (budget.n-- <= 0) return;
    const found = await browser.messages.query({ headerMessageId: mid }).catch(() => null);
    const old = found?.messages?.[0];
    if (!old) continue;
    const mine = myAddresses.has(String(old.author || '').replace(/.*<([^>]+)>.*/, '$1').trim().toLowerCase());
    await pass(old, { history: true, thread, direction: mine ? 'out' : 'in' }).catch(e => console.warn('Organizer: old mail not passed', e));
  }
}

// ---------- a thread picked by hand ----------
// From the chosen mail up to the quoted messages (References) and down to the replies: those with the same
// subject (without Re:, R:, Fwd:…) in all folders that quote a message already gathered, as long as new ones turn
// up. Then everything to Organizer, from the oldest, in the same thread.
const cleanSubject = s => String(s || '').replace(/^\s*((re|r|fw|fwd|i|aw|sv)\s*(\[\d+\])?\s*:\s*)+/i, '').trim();
const isMine = m => myAddresses.has(String(m.author || '').replace(/.*<([^>]+)>.*/, '$1').trim().toLowerCase());
const IMPORT_MAX = 200;

async function allPages(page) {
  const out = [];
  for (let p = page; p; p = p.id ? await browser.messages.continueList(p.id) : null) out.push(...p.messages);
  return out;
}

async function conversation(start) {
  const got = new Map(); // Message-ID → { header, full, refs }
  const add = async m => {
    if (!m?.headerMessageId || got.has(m.headerMessageId) || got.size >= IMPORT_MAX) return null;
    const full = await browser.messages.getFull(m.id);
    const h = name => (full.headers?.[name] || []).join(' ');
    const x = { header: m, full, refs: [...ids(h('references')), ...ids(h('in-reply-to'))] };
    got.set(m.headerMessageId, x);
    return x;
  };
  const first = await add(start);
  // Before: the quoted messages that are in Thunderbird.
  for (const mid of first.refs) {
    const found = await browser.messages.query({ headerMessageId: mid }).catch(() => null);
    if (found?.messages?.[0]) await add(found.messages[0]);
  }
  // After: the replies, searched by subject.
  const subject = cleanSubject(start.subject);
  if (subject) {
    const candidates = (await allPages(await browser.messages.query({ subject })).catch(() => []))
      .filter(m => cleanSubject(m.subject) === subject && !m.junk);
    const pending = new Map(candidates.map(m => [m.headerMessageId, m]));
    for (let more = true; more && got.size < IMPORT_MAX;) {
      more = false;
      for (const [mid, m] of pending) {
        if (got.has(mid)) { pending.delete(mid); continue; }
        const full = await browser.messages.getFull(m.id);
        const h = name => (full.headers?.[name] || []).join(' ');
        const refs = [...ids(h('references')), ...ids(h('in-reply-to'))];
        if (refs.some(r => got.has(r))) {
          got.set(mid, { header: m, full, refs });
          pending.delete(mid);
          more = true;
        }
      }
    }
  }
  return [...got.values()].sort((a, b) => new Date(a.header.date) - new Date(b.header.date));
}

async function importThread(start, done) {
  if (!cfg.token) return notify(t('ntConnectFirst'));
  try {
    const list = await conversation(start);
    for (const x of list) done.add(x.header.headerMessageId);
    let thread = null;
    for (const x of list) {
      const r = await pass(x.header, { import: true, thread, direction: isMine(x.header) ? 'out' : 'in' }, x.full);
      thread ||= r?.thread || null;
    }
    const subject = cleanSubject(start.subject) || t('noSubject');
    notify(list.length >= IMPORT_MAX ? t('ntImportedMax', subject, list.length) : list.length === 1 ? t('ntImported1', subject) : t('ntImportedN', subject, list.length));
  } catch (e) {
    console.error(e);
    notify(t('ntImportFail', e.message));
  }
}

browser.menus.create({ id: 'organizer-import', title: t('menuImport'), contexts: ['message_list'] });
browser.menus.onClicked.addListener(async (info, tab) => {
  if (info.menuItemId !== 'organizer-import') return;
  const picked = info.selectedMessages ? await allPages(info.selectedMessages)
    : [await browser.messageDisplay.getDisplayedMessage(tab.id).catch(() => null)].filter(Boolean);
  // Several mails picked: one thread per conversation (those already gathered are not repeated).
  const done = new Set();
  for (const m of picked) if (!done.has(m.headerMessageId)) await importThread(m, done);
});

async function check(header) {
  if (!cfg.token || header.junk) return;
  if (!cfg.inbox && !watch.size) return;
  await pass(header);
}

async function checkAll(page) {
  for (let p = page; p; p = p.id ? await browser.messages.continueList(p.id) : null) {
    for (const m of p.messages) await check(m).catch(e => console.warn('Organizer: mail not passed', e));
  }
}

browser.messages.onNewMailReceived.addListener((folder, page) => {
  if (folder.specialUse?.includes('inbox') || folder.type === 'inbox') checkAll(page);
});

// On connecting: the mails that arrived in the Inboxes since the extension last looked at them (Thunderbird
// closed, server unreachable…); the first time, the last 7 days. The server discards duplicates.
let catching = false;
async function catchUp() {
  if (catching) return;
  catching = true;
  const started = Date.now();
  try {
    const { lastCheck } = await browser.storage.local.get('lastCheck');
    const fromDate = new Date(lastCheck ? lastCheck - 3600e3 : started - 7 * 864e5);
    for (const f of await browser.folders.query({ specialUse: ['inbox'] })) {
      await checkAll(await browser.messages.query({ folderId: f.id, fromDate }));
    }
    await browser.storage.local.set({ lastCheck: started });
  } catch (e) {
    console.warn('Organizer: fetching the mails failed', e);
  } finally {
    catching = false;
  }
}

// ---------- first load: the last month ----------
const SKIP_FOLDERS = ['junk', 'trash', 'drafts', 'templates', 'outbox'];
let backfilling = false;
async function backfill() {
  if (backfilling) return;
  backfilling = true;
  try {
    const { since } = await call('GET', '/mail/backfill');
    if (!since) return;
    status('on', t('stBackfill'));
    const folders = (await browser.folders.query({})).filter(f => !f.isVirtual && !f.isUnified
      && !(f.specialUse || []).some(u => SKIP_FOLDERS.includes(u)) && !SKIP_FOLDERS.includes(f.type));
    const all = new Map();
    for (const f of folders) {
      const page = await browser.messages.query({ folderId: f.id, fromDate: new Date(since) }).catch(() => null);
      for (const m of page ? await allPages(page) : []) if (!m.junk && m.headerMessageId) all.set(m.headerMessageId, m);
    }
    // From the oldest: messages arrive after the ones they reply to and the tree builds itself.
    const list = [...all.values()].sort((a, b) => new Date(a.date) - new Date(b.date));
    let n = 0;
    for (const m of list) {
      await pass(m, { backfill: true, direction: isMine(m) ? 'out' : 'in' }).catch(e => console.warn('Organizer: mail not loaded', e));
      if (++n % 25 === 0) status('on', t('stBackfillN', n, list.length));
    }
    await call('POST', '/mail/backfill/done');
    status('on', cfg.server);
    notify(t('ntBackfillDone', list.length));
  } catch (e) {
    console.warn('Organizer: loading the last month failed', e);
    status('error', t('stBackfillFail', e.message));
  } finally {
    backfilling = false;
  }
}

// ---------- start ----------
browser.storage.onChanged.addListener((changes, area) => {
  if (area === 'local' && changes.wsByAccount) cfg.wsByAccount = changes.wsByAccount.newValue || {};
  if (area === 'local' && (changes.server || changes.token || changes.inbox)) connect();
});
connect();
