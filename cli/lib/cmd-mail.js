// Mails to send: prepared here (recipients, subject, text, attachments) and opened in Thunderbird with the app's
// helper (make mail-helper), or saved as .eml.
import fs from 'node:fs';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import path from 'node:path';
import { c, fail, table, heading, fmtSize, fmtTime, today, editText, openExternal, localPath } from './term.js';
import { numRef, itemRef, projectRef, refName } from './data.js';
import entries, { printTree, printEntry } from './cmd-entries.js';
import { mimeOf, docRef, safeName, checkKind } from './cmd-docs.js';
import { tr } from './i18n.js';

// Template for $EDITOR: headers as in a mail, an empty line, then the text. English and Italian header names work.
const HEADERS = { to: 'contact', a: 'contact', cc: 'mail_cc', subject: 'mail_subject', oggetto: 'mail_subject' };
const defaultSubject = e => e.title.replace(/(^|\s)#/g, '$1');

function parseMail(text, e) {
  const lines = text.replace(/\r/g, '').split('\n');
  const patch = {};
  while (lines.length && lines[0].trim() !== '') {
    const m = lines.shift().match(/^([\w]+)\s*:\s*(.*)$/);
    const key = m && HEADERS[m[1].toLowerCase()];
    if (key) patch[key] = m[2].trim();
  }
  patch.notes = lines.join('\n').replace(/^\n+/, '').trimEnd();
  // Subject left equal to the automatic one: it stays automatic (it follows the title).
  if (patch.mail_subject === defaultSubject(e)) patch.mail_subject = '';
  return patch;
}

// A conversation on the command line: t148 (the conversation), m527 (one of its messages, as org mail thread shows
// them) or the number of a mail entry that is in it.
async function threadRef(ctx, ref) {
  if (ref == null) fail(tr("Which conversation? t + its number (org mail threads), m + one of its messages, or a mail's number"));
  const m = String(ref).match(/^([tm])(\d+)$/i);
  if (m) return m[1].toLowerCase() === 't' ? { thread: +m[2] } : { message: +m[2] };
  const e = await ctx.api().get(`/entries/${numRef(ref)}`);
  if (!e.thread_id) fail(tr('Mail {id} is not in a conversation', { id: e.id }));
  return { thread: e.thread_id };
}

// The conversation of a message (from the data the account sees).
async function threadOfMessage(ctx, id) {
  const D = await ctx.data();
  return (D.mailMsgs || []).find(m => m.id === id)?.thread_id ?? notShared({ status: 404 }, `m${id}`);
}

// 404 on a conversation: it does not exist or it is not shared with whoever asks.
function notShared(e, what) {
  if (e.status === 404) fail(tr('{what} not found, or not shared with you: its owner shares the conversation (Visible to, or +name in the links field) or its whole topic (Visible to, next to the title)', { what }));
  throw e;
}

// What a conversation is linked to (picked by hand, found in its mails, mentioned in the mails written here; from
// /api/sync), as names: item codes, @projects, «other things».
function linksOf(D, threadId) {
  const names = (D.threadLinks || []).filter(l => l.thread_id === threadId).map(l => {
    if (l.kind === 'articolo') return D.itemById.get(l.target_id)?.code;
    if (l.kind === 'progetto') return D.projectById.get(l.target_id) && `@${D.projectById.get(l.target_id).tag}`;
    return `«${refName(D, l.kind, l.target_id)}»`;
  }).filter(Boolean);
  return [...new Set(names)];
}

// A link's target on the command line: an item code (with or without #), @project, or a [[kind:N]] token.
function linkTarget(D, ref) {
  const r = String(ref).trim();
  const tok = r.match(/^\[\[(doc|voce|contatto|progetto|mail):t?(\d+)\]\]$/);
  if (tok) return { kind: tok[1], id: +tok[2], label: r };
  if (r.startsWith('@')) {
    const p = projectRef(D, r);
    return { kind: 'progetto', id: p.id, label: `@${p.tag}` };
  }
  const it = itemRef(D, r);
  return { kind: 'articolo', id: it.id, label: it.code };
}

// Where the links go: a conversation (t148, m527, a mail's number) or a whole topic (topic:130, [[topic:130]]).
async function linkBase(ctx, ref) {
  const tp = String(ref ?? '').match(/^(?:\[\[)?topic:(\d+)(?:\]\])?$/i);
  if (tp) return { url: `/mail/topics/${tp[1]}/links`, what: `topic ${tp[1]}` };
  const r = await threadRef(ctx, ref);
  const id = r.thread ?? await threadOfMessage(ctx, r.message);
  return { url: `/mail/threads/${id}/links`, what: `t${id}` };
}

async function editLinks(ctx, [ref, ...targets], add) {
  if (!targets.length) fail(tr('What? Item codes, @projects or [[doc:N]]…, e.g. org mail link t148 SCH-042 @rover'));
  const D = await ctx.data();
  const base = await linkBase(ctx, ref);
  const done = [];
  for (const t of targets.map(x => linkTarget(D, x))) {
    if (add) await ctx.api().post(base.url, { kind: t.kind, id: t.id }).catch(e => notShared(e, base.what));
    else await ctx.api().del(`${base.url}/${t.kind}/${t.id}`).catch(e => notShared(e, base.what));
    done.push(t.label);
  }
  if (ctx.json) return ctx.out({ [add ? 'linked' : 'unlinked']: done, to: base.what });
  console.log(`${c.green('✓')} ${add ? tr('{what} linked to {to}', { what: done.join(', '), to: base.what }) : tr('{what} no longer linked to {to}', { what: done.join(', '), to: base.what })}`);
}

// A topic on the command line: its number (also as [[topic:N]], the way it is written in the texts).
function topicRef(ref) {
  const m = String(ref ?? '').match(/^(?:\[\[)?(?:topic:)?(\d+)(?:\]\])?$/i);
  return m ? +m[1] : fail(tr('Which topic? Its number, e.g. org mail topic 130 (in the texts it is written [[topic:130]])'));
}

// The messages of a conversation, oldest first, each with its m-number.
function printThread(t) {
  heading(`${t.subject || tr('(no subject)')} ${c.dim(`t${t.id}`)}${t.archived_at ? c.dim(` (${tr('archived')})`) : ''}`);
  for (const m of t.messages) {
    console.log(`\n${c.dim(`m${m.id}`)} ${m.direction === 'in' ? '←' : '→'} ${c.bold(firstName(m.from_addr))} ${c.dim(fmtTime(m.date))}`);
    console.log(c.dim(`  ${tr('To')}: ${m.to_addr}${m.cc ? `  Cc: ${m.cc}` : ''}`));
    for (const line of String(m.body || '').replace(/\r/g, '').trimEnd().split('\n')) console.log(`  ${line}`);
    // Its attachments, each with its reference (org mail attachment m308/1, org mail save m308/1 CODE).
    (m.attachments || []).forEach((a, i) => console.log(`  ${c.dim('📎')} ${c.dim(`m${m.id}/${i + 1}`)} ${a.name || tr('(no name)')}${a.size ? c.dim(` ${fmtSize(a.size)}`) : ''}`));
  }
  if (t.entries?.length) console.log(`\n${c.dim(tr('Mails prepared in this conversation: {ids} (org show ID)', { ids: t.entries.join(', ') }))}`);
}

// An attachment on the command line: m308/1 (the first attachment of message m308, as org mail thread shows them) or
// a12 (an attachment of a mail written in Organizer, as org show shows it).
function attachmentRef(ref) {
  const m = String(ref ?? '').match(/^m(\d+)\/(\d+)$/i);
  if (m && +m[2] >= 1) return { message: +m[1], n: +m[2] - 1, label: `m${m[1]}/${m[2]}` };
  const a = String(ref ?? '').match(/^a(\d+)$/i);
  if (a) return { attachment: +a[1], label: `a${a[1]}` };
  return fail(tr('Which attachment? m308/1 (message and number, from org mail thread) or a12 (of a mail written here, from org show)'));
}

// A received attachment's file comes from the Thunderbird of whoever received the mail, at that moment.
const fromThunderbird = (e, label) => {
  if (e.status === 404) notShared(e, label);
  throw e;
};

const firstName = a => String(a || '').replace(/<[^>]*>/g, '').replace(/"/g, '').trim() || String(a || '').match(/<([^>]+)>/)?.[1] || '';

export default {
  ls: {
    usage: 'mail [--all]',
    summary: tr('mails to send and threads awaiting reply (--all also the ones sent in the last 30 days)'),
    options: { all: { type: 'boolean', short: 'a' } },
    async run(ctx, _pos, o) {
      const D = await ctx.data();
      const mails = D.entries.filter(e => e.kind === 'mail');
      const open = mails.filter(e => !e.done_at);
      const waiting = mails.filter(e => e.done_at && e.awaiting_reply).sort((a, b) => a.done_at.localeCompare(b.done_at));
      const sent = o.all ? mails.filter(e => e.done_at && !e.awaiting_reply) : [];
      if (ctx.json) return ctx.out({ open, waiting, sent });
      if (!open.length && !waiting.length && !sent.length) return console.log(c.dim(tr('No mails to send or awaiting reply')));
      if (open.length) {
        heading(tr('To send'));
        printTree(D, open);
      }
      if (waiting.length) {
        heading(tr('Awaiting reply'));
        const days = e => Math.floor((Date.now() - Date.parse(e.done_at)) / 864e5);
        table(waiting.map(e => [c.dim(e.id), c.yellow(days(e) ? tr('for {n}d', { n: days(e) }) : tr('since today')), `✉ ${e.title}${e.contact ? c.dim(` → ${e.contact}`) : ''}`]));
        console.log(c.dim(`  ${tr('When the reply arrives: org mail replied ID')}`));
      }
      if (sent.length) {
        heading(tr('Sent'));
        printTree(D, sent);
      }
    },
  },

  replied: {
    usage: 'mail replied ID…',
    summary: tr('the reply arrived: the thread leaves "awaiting reply" (--undo puts it back)'),
    options: { undo: { type: 'boolean' } },
    async run(ctx, refs, o) {
      if (!refs.length) fail(tr('The mail number is missing'));
      for (const id of refs.map(r => numRef(r))) {
        await ctx.api().patch(`/entries/${id}`, { awaiting: !!o.undo });
        await printEntry(ctx, id);
      }
    },
  },

  threads: {
    usage: tr('mail threads [FILTER] [--all]'),
    summary: tr('the mail conversations you see, newest first, with their t-number (--all also the archived ones)'),
    options: { all: { type: 'boolean', short: 'a' } },
    async run(ctx, pos, o) {
      const D = await ctx.data();
      const f = pos.join(' ').toLowerCase();
      const people = t => [...new Set((D.mailMsgs || []).filter(m => m.thread_id === t.id && m.direction === 'in').map(m => firstName(m.from_addr)))].join(', ');
      const list = (D.mailThreads || []).filter(t => (o.all || !t.archived_at) && (!f || `${t.subject} ${people(t)}`.toLowerCase().includes(f)))
        .sort((a, b) => String(b.last_at).localeCompare(String(a.last_at)));
      if (ctx.json) return ctx.out(list);
      if (!list.length) return console.log(c.dim(tr('No conversation')));
      table(list.map(t => [c.dim(`t${t.id}`), c.dim(fmtTime(t.last_at)), `${t.subject || tr('(no subject)')}${t.archived_at ? c.dim(` (${tr('archived')})`) : ''}`, c.dim(people(t))]));
    },
  },

  thread: {
    usage: tr('mail thread t-NUMBER|m-NUMBER|ID'),
    summary: tr("a conversation's messages, oldest first, each with its m-number (to reply to that one)"),
    async run(ctx, [ref]) {
      const r = await threadRef(ctx, ref);
      const id = r.thread ?? await threadOfMessage(ctx, r.message);
      const t = await ctx.api().get(`/mail/threads/${id}`).catch(e => notShared(e, `t${id}`));
      if (ctx.json) return ctx.out(t);
      printThread(t);
      const links = linksOf(await ctx.data(), t.id);
      if (links.length) console.log(`\n${c.dim(tr('Linked to: {list}', { list: links.join(', ') }))}`);
      console.log(c.dim(tr('To link it in a text: [[mail:{id}]]', { id: t.id })));
    },
  },

  link: {
    usage: tr('mail link t-NUMBER|m-NUMBER|ID|topic:N TARGET…'),
    summary: tr('links items (CODE), projects (@tag) or [[doc:N]], [[voce:N]], [[contatto:N]] to a conversation, or to a whole topic (topic:N)'),
    run: (ctx, pos) => editLinks(ctx, pos, true),
  },

  attachment: {
    usage: tr('mail attachment m-NUMBER/N|aNUMBER… [-o FILE|FOLDER] [--force]'),
    summary: tr('downloads attachments of the mails: received ones (m308/1, from org mail thread; they come from the Thunderbird of whoever received them, which must be open) and those of the mails written here (a12, from org show)'),
    options: { out: { type: 'string', short: 'o' }, force: { type: 'boolean', short: 'f' } },
    async run(ctx, refs, o) {
      if (!refs.length) fail(tr('Which attachment? m308/1 (message and number, from org mail thread) or a12 (of a mail written here, from org show)'));
      if (refs.length > 1 && o.out && !(fs.existsSync(o.out) && fs.statSync(o.out).isDirectory())) fail(tr('With several attachments -o must be a folder'));
      for (const r of refs.map(attachmentRef)) {
        const url = r.attachment ? `/attachments/${r.attachment}/file` : `/mail/messages/${r.message}/attachments/${r.n}`;
        const res = await ctx.api().request('GET', url, { raw: true }).catch(e => fromThunderbird(e, r.label));
        const name = safeName(res.headers.get('content-disposition'), `attachment-${r.label.replace('/', '-')}`);
        let out = path.resolve(o.out || '.');
        if (!o.out || (fs.existsSync(out) && fs.statSync(out).isDirectory())) out = path.join(out, name);
        localPath(out);
        if (fs.existsSync(out) && !o.force) fail(tr('{file} already exists (--force to overwrite it)', { file: out }));
        await pipeline(Readable.fromWeb(res.body), fs.createWriteStream(out));
        if (ctx.json) ctx.out({ attachment: r.label, file: out, size: fs.statSync(out).size });
        else console.log(`${c.green('↓')} ${out} ${c.dim(fmtSize(fs.statSync(out).size))}`);
      }
    },
  },

  save: {
    usage: tr('mail save m-NUMBER/N CODE [-k KIND]'),
    summary: tr('saves a received attachment as a document of an item, like "→ inventory" in the app (e.g. org mail save m308/1 K75A -k cad)'),
    options: { kind: { type: 'string', short: 'k' } },
    async run(ctx, [ref, code], o) {
      const r = attachmentRef(ref);
      if (!r.message) fail(tr('Only received attachments (m308/1): those of the mails written here are already documents or files of the mail'));
      if (!code) fail(tr('On which item? e.g. org mail save m308/1 K75A'));
      const D = await ctx.data();
      const it = itemRef(D, code);
      const kind = (await checkKind(ctx, o.kind)) ?? 'altro';
      const out = await ctx.api().post('/mail/attachments/save', { id: r.message, n: r.n, item_id: it.id, kind }).catch(e => fromThunderbird(e, r.label));
      if (ctx.json) return ctx.out(out);
      console.log(out.saved
        ? `${c.green('✓')} ${tr('{att} saved as a document of {code}', { att: r.label, code: it.code })}`
        : `${c.green('✓')} ${tr('{att}: Thunderbird uploads it to {code} in a few seconds (org doc {code} to see it)', { att: r.label, code: it.code })}`);
    },
  },

  unlink: {
    usage: tr('mail unlink t-NUMBER|m-NUMBER|ID|topic:N TARGET…'),
    summary: tr('takes links away from a conversation or a topic (its owner, or a bot acting for them)'),
    run: (ctx, pos) => editLinks(ctx, pos, false),
  },

  topic: {
    usage: tr('mail topic NUMBER [--full]'),
    summary: tr('a whole mail topic: the conversations of it you see, with their t-number (--full also all their messages, oldest first)'),
    options: { full: { type: 'boolean', short: 'f' } },
    async run(ctx, [ref], o) {
      const id = topicRef(ref);
      const tp = await ctx.api().get(`/mail/topics/${id}`).catch(e => {
        if (e.status === 404) fail(tr('Topic {id} not found, or not shared with you: its owner shares it with Visible to, next to its title', { id }));
        throw e;
      });
      if (ctx.json) return ctx.out(tp);
      if (o.full) {
        console.log(c.bold(`${tp.title} ${c.dim(`topic ${tp.id}`)}`));
        for (const t of tp.threads) printThread(t);
        return;
      }
      heading(`${tp.title} ${c.dim(`topic ${tp.id}`)}`);
      const people = t => [...new Set(t.messages.filter(m => m.direction === 'in').map(m => firstName(m.from_addr)))].join(', ');
      table(tp.threads.map(t => [c.dim(`t${t.id}`), c.dim(fmtTime(t.last_at)), `${t.subject || tr('(no subject)')}${t.archived_at ? c.dim(` (${tr('archived')})`) : ''}`,
        c.dim(people(t)), c.dim(tr('{n} msg', { n: t.messages.length }))]));
      console.log(c.dim(`  ${tr('All the messages: org mail topic {id} --full; one conversation: org mail thread t-NUMBER', { id: tp.id })}`));
    },
  },

  reply: {
    usage: tr('mail reply t-NUMBER|m-NUMBER|ID [--all] [--new] [--body TEXT | --body-file FILE]'),
    summary: tr('prepares a reply in the conversation, like Reply in the app: to its last received message, or to the m-number given; --all to everyone, --new a new mail in the conversation; --body the text'),
    options: { all: { type: 'boolean', short: 'a' }, new: { type: 'boolean' }, body: { type: 'string', short: 'b' }, 'body-file': { type: 'string' } },
    async run(ctx, [ref], o) {
      const api = ctx.api();
      const r = await threadRef(ctx, ref);
      let made = null;
      if (r.message && !o.new) {
        made = await api.post(`/mail/messages/${r.message}/reply`, { all: !!o.all }).catch(e => notShared(e, `m${r.message}`));
      } else {
        const tid = r.thread ?? await threadOfMessage(ctx, r.message);
        const t = await api.get(`/mail/threads/${tid}`).catch(e => notShared(e, `t${tid}`));
        const last = o.new ? null : [...t.messages].reverse().find(m => m.direction === 'in');
        made = last ? await api.post(`/mail/messages/${last.id}/reply`, { all: !!o.all }) : await api.post(`/mail/threads/${tid}/draft`);
      }
      if (o.body !== undefined || o['body-file'] !== undefined) {
        const notes = o.body !== undefined ? o.body : fs.readFileSync(o['body-file'] === '-' ? 0 : localPath(o['body-file']), 'utf8');
        await api.patch(`/entries/${made.id}`, { notes });
      }
      if (ctx.json) return ctx.out(made);
      await printEntry(ctx, made.id);
      console.log(c.dim(`  ${tr('Then: org mail edit {id} (recipients, subject, text), org mail send {id} (opens it in Thunderbird)', { id: made.id })}`));
    },
  },

  new: {
    usage: tr('mail new TEXT… [-d WHEN] [-p PROJECT]'),
    summary: tr('new mail, e.g. org mail new \'quote for boards >supplier@company.example @rover\''),
    options: entries.add.options,
    run: (ctx, pos, o) => entries.add.run(ctx, pos, { ...o, mail: true }),
  },

  edit: {
    usage: tr('mail edit ID [--to TO] [--cc CC] [--subject SUBJECT] [--body TEXT | --body-file FILE]'),
    summary: tr('recipients, subject and text; without options it opens $EDITOR'),
    options: { to: { type: 'string' }, cc: { type: 'string' }, subject: { type: 'string', short: 's' }, body: { type: 'string', short: 'b' }, 'body-file': { type: 'string' } },
    async run(ctx, [ref], o) {
      const id = numRef(ref);
      const e = await ctx.api().get(`/entries/${id}`);
      if (e.kind !== 'mail') fail(tr('Entry {id} is not a mail (org edit for the others)', { id }));
      let patch = {};
      if (o.to !== undefined) patch.contact = o.to;
      if (o.cc !== undefined) patch.mail_cc = o.cc;
      if (o.subject !== undefined) patch.mail_subject = o.subject;
      if (o.body !== undefined) patch.notes = o.body;
      if (o['body-file'] !== undefined) patch.notes = fs.readFileSync(o['body-file'] === '-' ? 0 : localPath(o['body-file']), 'utf8');
      if (!Object.keys(patch).length) {
        const draft = `${tr('To||mail header')}: ${e.contact || ''}\nCc: ${e.mail_cc || ''}\n${tr('Subject||mail header')}: ${e.mail_subject || defaultSubject(e)}\n\n${e.notes || ''}`;
        const text = editText(draft, `mail-${id}.eml`);
        if (text === draft) return console.log(c.dim(tr('No changes')));
        patch = parseMail(text, e);
      }
      await ctx.api().patch(`/entries/${id}`, patch);
      await printEntry(ctx, id);
    },
  },

  attach: {
    usage: 'mail attach ID [FILE…] [--doc DOC_ID…]',
    summary: tr('attaches files from the computer or inventory documents'),
    options: { doc: { type: 'string', multiple: true } },
    async run(ctx, [ref, ...files], o) {
      const id = numRef(ref);
      if (!files.length && !o.doc) fail(tr('What should I attach? Files or --doc NUMBER'));
      for (const f of files) if (!fs.existsSync(localPath(f)) || !fs.statSync(f).isFile()) fail(tr('{file}: no such file', { file: f }));
      for (const file of files) {
        const blob = await fs.openAsBlob(file, { type: mimeOf(file) });
        await ctx.api().request('POST', `/entries/${id}/attachments?name=${encodeURIComponent(path.basename(file))}`, { body: blob, type: blob.type });
        console.log(`${c.green('📎')} ${path.basename(file)} ${c.dim(fmtSize(blob.size))}`);
      }
      for (const ref2 of o.doc ?? []) {
        const d = await docRef(ctx, ref2);
        await ctx.api().post(`/entries/${id}/attachments`, { doc_id: d.id });
        console.log(`${c.green('📎')} ${d.label || d.filename} ${c.dim(tr('document {id}', { id: d.id }))}`);
      }
    },
  },

  detach: {
    usage: tr('mail detach ATTACHMENT…'),
    summary: tr('removes attachments (the number shows with org show ID)'),
    async run(ctx, refs) {
      if (!refs.length) fail(tr('The attachment number is missing'));
      for (const ref of refs) await ctx.api().del(`/attachments/${numRef(ref, tr('The attachment number is missing'))}`);
      console.log(`${c.green('✓')} ${tr('removed')}`);
    },
  },

  send: {
    usage: 'mail send ID [--done]',
    summary: tr('opens the filled-in mail in Thunderbird with the attachments (needs make mail-helper); --done marks it sent'),
    options: { done: { type: 'boolean' } },
    async run(ctx, [ref], o) {
      const id = numRef(ref);
      const api = ctx.api();
      const { token } = await api.post(`/entries/${id}/send`);
      openExternal(`organizer-mail://open?server=${encodeURIComponent(`${api.base}/`)}&token=${token}`);
      console.log(`${c.green('✉')} ${tr('Opening mail {id} in Thunderbird', { id })} ${c.dim(tr('(if it does not open: make mail-helper, or org mail eml)'))}`);
      if (o.done) await api.patch(`/entries/${id}`, { done: true, today: today() });
    },
  },

  eml: {
    usage: tr('mail eml ID|t-NUMBER|m-NUMBER [-o FILE]'),
    summary: tr('saves as .eml (it opens with any mail client) a mail written here (ID), or a whole conversation (t148, or m527 one of its messages): each message attached as a mail of its own, the originals from Thunderbird with their attachments'),
    options: { out: { type: 'string', short: 'o' } },
    async run(ctx, [ref], o) {
      const conv = /^[tm]\d+$/i.test(String(ref ?? ''));
      let url, name;
      if (conv) {
        const r = await threadRef(ctx, ref);
        const id = r.thread ?? await threadOfMessage(ctx, r.message);
        [url, name] = [`/mail/threads/${id}/eml`, `conversation-t${id}.eml`];
      } else {
        const id = numRef(ref);
        [url, name] = [`/entries/${id}/eml`, `mail-${id}.eml`];
      }
      const res = await ctx.api().request('GET', url, { raw: true }).catch(e => (conv ? notShared(e, String(ref)) : Promise.reject(e)));
      const out = path.resolve(o.out || name);
      fs.writeFileSync(localPath(out), Buffer.from(await res.arrayBuffer()));
      const rebuilt = +res.headers.get('x-organizer-rebuilt') || 0;
      if (ctx.json) return ctx.out({ file: out, rebuilt });
      console.log(`${c.green('↓')} ${out}`);
      if (rebuilt) console.log(c.dim(tr('{n} messages rebuilt from the copy in Organizer, without attachments: Thunderbird was not available', { n: rebuilt })));
    },
  },
};

// Address book, to know whom to write to (>name in the quick bar).
export const contacts = {
  usage: tr('contacts [FILTER]'),
  summary: tr('address book: name, email, company, role'),
  async run(ctx, pos) {
    const D = await ctx.data();
    const q = pos.join(' ').toLowerCase();
    const list = D.contacts.filter(x => !q || `${x.name} ${x.email} ${x.company} ${x.role} ${x.phone}`.toLowerCase().includes(q));
    if (ctx.json) return ctx.out(list);
    if (!list.length) return console.log(c.dim(tr('No contacts')));
    const companies = [...new Set(list.map(x => x.company))].sort((a, b) => (!a) - (!b) || a.localeCompare(b));
    for (const company of companies) {
      heading(company || tr('no company'));
      table(list.filter(x => x.company === company).map(x => [x.name, c.cyan(x.email), c.dim(x.role), c.dim(x.phone)]), { right: [] });
    }
  },
};
