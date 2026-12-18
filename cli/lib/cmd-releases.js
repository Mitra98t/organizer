// Releases: a tree of the inventory (an item with its components, at any depth) frozen with one version per item, e.g.
// the machine delivered to a customer. The files stay as they were released, downloadable in one .zip.
import fs from 'node:fs';
import path from 'node:path';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { c, fail, table, heading, fmtTime, localPath } from './term.js';
import { itemRef, numRef, userName } from './data.js';
import { safeName } from './cmd-docs.js';
import { tr } from './i18n.js';

const releaseRef = (D, ref) => (D.releases || []).find(r => r.id === numRef(ref, tr('The release number is missing')))
  || fail(tr('Release {id} not found (org release for the list)', { id: ref }));

// The tree under root as the server sees it (the root and its components, at any depth).
function treeOf(D, rootId) {
  const kids = new Map();
  for (const l of D.itemLinks) kids.set(l.parent_id, [...(kids.get(l.parent_id) || []), l.child_id]);
  const seen = new Set();
  const walk = id => { if (seen.has(id) || !D.itemById.has(id)) return; seen.add(id); for (const k of kids.get(id) || []) walk(k); };
  walk(rootId);
  return [...seen];
}

export default {
  ls: {
    usage: tr('release [CODE]'),
    summary: tr('the releases (of one tree, with the code of its root item)'),
    async run(ctx, [ref]) {
      const D = await ctx.data();
      const it = ref ? itemRef(D, ref) : null;
      const list = (D.releases || []).filter(r => !it || r.item_id === it.id).slice().reverse();
      if (ctx.json) return ctx.out(list);
      if (!list.length) return console.log(c.dim(tr('No releases')));
      table(list.map(r => [c.dim(r.id), c.bold(r.name), c.cyan(D.itemById.get(r.item_id)?.code ?? '?'),
        tr('{n} items', { n: D.releaseItems.filter(x => x.release_id === r.id).length }), c.dim(fmtTime(r.created_at)), userName(D, r.created_by)]));
    },
  },

  show: {
    usage: tr('release show ID'),
    summary: tr('a release: each item with the version released, and whether it changed since'),
    async run(ctx, [ref]) {
      const D = await ctx.data();
      const r = await ctx.api().get(`/releases/${releaseRef(D, ref).id}`);
      if (ctx.json) return ctx.out(r);
      console.log(`${c.bold(r.name)}  ${c.dim(`${fmtTime(r.created_at)} · ${userName(D, r.created_by)}`)}`);
      console.log(c.dim(`${ctx.api().base}/#/rilascio/${r.id}`));
      if (r.notes) console.log(r.notes);
      heading(tr('Items'));
      table(r.items.map(x => [c.cyan(x.code), c.green(x.tag), x.snapshot.name, c.dim(x.snapshot.firmware ? `fw ${x.snapshot.firmware}` : ''),
        c.dim(`${x.snapshot.docs.length} doc`), !x.exists ? c.red(tr('deleted')) : x.changed ? c.yellow(tr('changed since')) : '']), { right: [] });
    },
  },

  new: {
    usage: tr('release new CODE NAME… [--pick CODE=TAG]… [-m NOTES]'),
    summary: tr('releases the tree of CODE: each item at its version chosen with --pick, the others as they are now (a version is made if needed)'),
    options: { pick: { type: 'string', multiple: true }, message: { type: 'string', short: 'm' } },
    async run(ctx, [ref, ...name], o) {
      const D = await ctx.data();
      const root = itemRef(D, ref ?? fail(tr('Which item is the root of the tree?')));
      if (!name.length) fail(tr('The release needs a name'));
      const tree = new Set(treeOf(D, root.id));
      const pick = {};
      for (const p of o.pick ?? []) {
        const [code, tag] = p.split('=');
        const it = itemRef(D, code);
        if (!tree.has(it.id)) fail(tr('{code} is not in the tree of {root}', { code: it.code, root: root.code }));
        const v = (D.itemVersions || []).find(x => x.item_id === it.id && x.tag.toLowerCase() === String(tag || '').toLowerCase())
          || fail(tr('{code} has no version {tag} (org item versions {code})', { code: it.code, tag }));
        pick[it.id] = v.id;
      }
      const r = await ctx.api().post('/releases', { item_id: root.id, name: name.join(' '), notes: o.message, pick });
      if (ctx.json) return ctx.out(r);
      console.log(`${c.green('+')} ${c.dim(r.id)} ${c.bold(name.join(' '))} ${c.dim(tr('({n} items)', { n: tree.size }))}`);
    },
  },

  get: {
    usage: tr('release get ID [DEST] [--force]'),
    summary: tr('downloads the release in a .zip: a folder per item with its files as released, and release.txt'),
    options: { force: { type: 'boolean' } },
    async run(ctx, [ref, dest], o) {
      const r = releaseRef(await ctx.data(), ref);
      const res = await ctx.api().request('GET', `/releases/${r.id}/files.zip`, { raw: true });
      let out = path.resolve(dest || '.');
      if (!dest || (fs.existsSync(out) && fs.statSync(out).isDirectory())) out = path.join(out, safeName(res.headers.get('content-disposition'), `release-${r.id}.zip`));
      localPath(out);
      if (fs.existsSync(out) && !o.force) fail(tr('{file} already exists (--force to overwrite it)', { file: out }));
      await pipeline(Readable.fromWeb(res.body), fs.createWriteStream(out));
      if (ctx.json) return ctx.out({ file: out });
      console.log(`${c.green('↓')} ${out}`);
    },
  },

  rm: {
    usage: tr('release rm ID'),
    summary: tr('deletes a release (the items and their versions stay)'),
    async run(ctx, [ref]) {
      const r = releaseRef(await ctx.data(), ref);
      await ctx.api().del(`/releases/${r.id}`);
      console.log(`${c.green('✓')} ${tr('{name} deleted', { name: r.name })}`);
    },
  },
};
