// Web pages in the app: the little browser for an item's link and link documents, shown like a PDF with notes.
// The server downloads the page (only public addresses, see remote.js), takes the scripts away, puts the style
// sheets inside it and gives it to the app, which shows it in a frame without scripts (sandbox).
// Link documents keep a saved copy (doc_pages): notes stay where they were put even if the site changes, and the
// page is still there if the site removes it. "Update" downloads it again.
//
// The page is drawn at a fixed width (WIDTH in docview.js) and as tall as its content, without its own scroll:
// units tied to the window's height (vh) and fixed or sticky elements would grow or repeat with it, so they become
// pixels of a VIEW_H window and normal elements.
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { db, UPLOAD_DIR, currentWorkspace, withWorkspace } from './db.js';
import { workspaceById } from './accounts.js';
import { route } from './api.js';
import { fetchPublic } from './remote.js';
import { fail, now, str } from './util.js';
import { tr } from './i18n.js';

const PAGE_MAX = 6 * 1048576;
const CSS_MAX = 2 * 1048576;
const CSS_FILES = 30;
const VIEW_H = 900; // px of the window the page is drawn for (1vh = 9px)
const VIEW_W = 1280;

// ---------- cleaning ----------
const attr = (tag, name) => tag.match(new RegExp(`\\s${name}\\s*=\\s*("([^"]*)"|'([^']*)'|([^\\s>]+))`, 'i'))?.slice(2).find(x => x !== undefined);
const decodeEnt = s => s.replace(/&amp;/g, '&').replace(/&quot;/g, '"').replace(/&#39;|&apos;/g, "'").replace(/&lt;/g, '<').replace(/&gt;/g, '>');
const escAttr = s => String(s).replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
const abs = (u, base) => { try { return new URL(u, base).href; } catch { return null; } };

function setAttr(tag, name, value) {
  const re = new RegExp(`\\s${name}\\s*=\\s*("[^"]*"|'[^']*'|[^\\s>]+)`, 'i');
  const v = ` ${name}="${escAttr(value)}"`;
  return re.test(tag) ? tag.replace(re, v) : tag.replace(/\s*\/?>$/, m => `${v}${m}`);
}
const dropAttr = (tag, name) => tag.replace(new RegExp(`\\s${name}\\s*=\\s*("[^"]*"|'[^']*'|[^\\s>]+)`, 'gi'), '');

// CSS made fit for a page drawn as tall as its content (see above).
export function fixCss(css) {
  return css
    .replace(/(-?\d*\.?\d+)(?:s|d|l)?vh\b/gi, (_, n) => `${+(n * VIEW_H / 100).toFixed(2)}px`)
    .replace(/(-?\d*\.?\d+)vmin\b/gi, (_, n) => `${+(n * Math.min(VIEW_W, VIEW_H) / 100).toFixed(2)}px`)
    .replace(/(-?\d*\.?\d+)vmax\b/gi, (_, n) => `${+(n * Math.max(VIEW_W, VIEW_H) / 100).toFixed(2)}px`)
    .replace(/position\s*:\s*fixed/gi, 'position:absolute')
    .replace(/position\s*:\s*(?:-webkit-)?sticky/gi, 'position:relative')
    .replace(/expression\s*\(/gi, 'x(');
}

// Addresses in a style sheet downloaded on its own: they become absolute (the page's base is the page's address).
export function absCss(css, base) {
  return css
    .replace(/url\(\s*(['"]?)([^'")]+)\1\s*\)/gi, (m, q, u) => (/^(data:|#)/i.test(u.trim()) ? m : `url("${abs(u.trim(), base) || ''}")`))
    .replace(/@import\s+(['"])([^'"]+)\1/gi, (m, q, u) => `@import "${abs(u, base) || ''}"`);
}

function charsetOf(buf, type) {
  const fromType = type.match(/charset=["']?([\w-]+)/i)?.[1];
  if (fromType) return fromType;
  const head = buf.subarray(0, 4096).toString('latin1');
  return head.match(/<meta[^>]+charset=["']?([\w-]+)/i)?.[1] || 'utf-8';
}

export function decodeHtml(buf, type = '') {
  try {
    return new TextDecoder(charsetOf(buf, type)).decode(buf);
  } catch {
    return new TextDecoder('utf-8').decode(buf);
  }
}

// The page without scripts, frames, plugins and automatic redirects, with the addresses made absolute where needed.
// `sheets`: address → text of the style sheets already downloaded (put inside the page instead of the <link>).
export function cleanPage(html, base, { sheets = new Map(), savedAt = null } = {}) {
  let s = html
    .replace(/<!--[\s\S]*?-->/g, '')
    // Structured data (JSON-LD: name, images, price of a product) stays, as inert text in a <template>: the preview of
    // pages drawn by scripts reads it (see preview()).
    .replace(/<script\b[^>]*type\s*=\s*["']?application\/ld\+json["']?[^>]*>([\s\S]*?)<\/script\s*>/gi,
      (m, json) => (json.length < 200000 ? `<template data-ld>${json.replace(/</g, '\\u003c')}</template>` : ''))
    .replace(/<script\b[\s\S]*?<\/script\s*>/gi, '')
    .replace(/<script\b[^>]*>/gi, '')
    .replace(/<(iframe|frame|frameset|object|applet|portal|noembed)\b[\s\S]*?<\/\1\s*>/gi, '')
    .replace(/<\/?(iframe|frame|frameset|object|embed|applet|portal|base)\b[^>]*>/gi, '');

  s = s.replace(/<meta\b[^>]*>/gi, tag => {
    const eq = (attr(tag, 'http-equiv') || '').toLowerCase();
    if (eq || attr(tag, 'charset') !== undefined || /^referrer$/i.test(attr(tag, 'name') || '')) return '';
    return tag;
  });

  s = s.replace(/<link\b[^>]*>/gi, tag => {
    const rel = (attr(tag, 'rel') || '').toLowerCase();
    const href = attr(tag, 'href');
    if (!/\bstylesheet\b/.test(rel) || /\balternate\b/.test(rel)) return /\bicon\b/.test(rel) ? tag : '';
    const url = href && abs(decodeEnt(href), base);
    if (!url) return '';
    const media = attr(tag, 'media');
    if (sheets.has(url)) return `<style${media ? ` media="${escAttr(media)}"` : ''} data-href="${escAttr(url)}">${fixCss(absCss(sheets.get(url), url)).replace(/<\/style/gi, '<\\/style')}</style>`;
    return setAttr(tag, 'href', url);
  });

  s = s.replace(/(<style\b[^>]*>)([\s\S]*?)(<\/style\s*>)/gi, (m, a, css, b) => (/data-href=/.test(a) ? m : a + fixCss(css) + b));

  // Every opening tag: no on…= handlers, no javascript: addresses, styles fixed, images loaded "later" (by a script
  // that no longer runs) loaded now.
  s = s.replace(/<([a-z][\w-]*)\b([^>]*)>/gi, (tag, name) => {
    let t = tag.replace(/\s(on[a-z]+)\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)/gi, '');
    t = t.replace(/\s(href|src|action|formaction|xlink:href|poster|data)\s*=\s*("\s*javascript:[^"]*"|'\s*javascript:[^']*'|javascript:[^\s>]+)/gi, ' $1="#"');
    const style = attr(t, 'style');
    if (style && /vh|vmin|vmax|fixed|sticky|expression/i.test(style)) t = setAttr(t, 'style', fixCss(decodeEnt(style)));
    if (/^(img|source)$/i.test(name)) {
      const lazy = attr(t, 'data-src') || attr(t, 'data-lazy-src') || attr(t, 'data-original');
      const lazySet = attr(t, 'data-srcset') || attr(t, 'data-lazy-srcset');
      const src = attr(t, 'src');
      if (lazy && (!src || /^data:|blank|placeholder|spacer|lazy/i.test(src))) t = setAttr(t, 'src', decodeEnt(lazy));
      if (lazySet) t = setAttr(t, 'srcset', decodeEnt(lazySet));
      t = dropAttr(t, 'loading');
    }
    return t;
  });

  const head = headOf(base, savedAt);
  if (/<head\b[^>]*>/i.test(s)) s = s.replace(/<head\b[^>]*>/i, m => m + head);
  else if (/<html\b[^>]*>/i.test(s)) s = s.replace(/<html\b[^>]*>/i, m => `${m}<head>${head}</head>`);
  else s = `<head>${head}</head>${s}`;
  if (!/^\s*<!doctype/i.test(s)) s = `<!DOCTYPE html>${s}`;
  return s;
}

const headOf = (base, savedAt) => `<meta charset="utf-8"><base href="${escAttr(base)}"><meta name="referrer" content="no-referrer">`
  + `<meta name="organizer-page" content="${escAttr(base)}"${savedAt ? ` data-saved="${escAttr(savedAt)}"` : ''}>`;

// ---------- pages drawn by scripts ----------
// Some sites (shops like AliExpress) send an empty page that their scripts fill in: without scripts only "Your
// browser does not support JavaScript!" is left. Then the app shows a card with what the page says about itself
// (title, images, price, description: Open Graph, JSON-LD), with the original page one click away.
const escHtml = s => String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const visibleText = html => decodeEnt(html.replace(/<(script|style|template|noscript)\b[\s\S]*?<\/\1\s*>/gi, ' ').replace(/<[^>]+>/g, ' '))
  .replace(/\s+/g, ' ').trim();
const JS_ASKED = /<noscript\b[^>]*>[\s\S]*?(javascript|enable js|abilita)[\s\S]*?<\/noscript>/i;

export function needsScripts(html) {
  const body = html.match(/<body\b[^>]*>([\s\S]*)<\/body>/i)?.[1] ?? html;
  const text = visibleText(body).length;
  const images = (body.match(/<img\b/gi) || []).length;
  // It asks for JavaScript and shows (almost) nothing else, or it is empty: only a short page with no images.
  return (JS_ASKED.test(body) && images <= 2 && text < 4000) || (text < 40 && !images);
}

const metaAll = (html, ...keys) => keys.flatMap(k => [...html.matchAll(new RegExp(`<meta\\b[^>]*(?:property|name|itemprop)\\s*=\\s*["']${k}["'][^>]*>`, 'gi'))]
  .map(m => decodeEnt(attr(m[0], 'content') || '').trim()).filter(Boolean));
const meta = (html, ...keys) => metaAll(html, ...keys)[0] || '';

// The product (or the page) in the JSON-LD kept by cleanPage.
function ldOf(html) {
  const all = [];
  const walk = x => {
    if (Array.isArray(x)) return x.forEach(walk);
    if (!x || typeof x !== 'object') return;
    all.push(x);
    if (x['@graph']) walk(x['@graph']);
  };
  for (const m of html.matchAll(/<template data-ld>([\s\S]*?)<\/template>/gi)) {
    try { walk(JSON.parse(m[1])); } catch { /* not JSON */ }
  }
  const type = x => [].concat(x['@type'] || []).map(String);
  return all.find(x => type(x).includes('Product')) || all.find(x => x.name && (x.image || x.description)) || {};
}
const urlsOf = v => [].concat(v || []).map(x => (typeof x === 'string' ? x : x?.url || x?.contentUrl)).filter(u => typeof u === 'string');

function priceOf(html, ld) {
  const offer = [].concat(ld.offers || [])[0] || {};
  const amount = offer.price ?? offer.lowPrice ?? meta(html, 'product:price:amount', 'og:price:amount');
  const currency = offer.priceCurrency || meta(html, 'product:price:currency', 'og:price:currency');
  if (amount === '' || amount == null) return '';
  const hi = offer.highPrice && offer.highPrice !== amount ? ` – ${offer.highPrice}` : '';
  return `${amount}${hi}${currency ? ` ${currency}` : ''}`;
}

export function preview(html) {
  const page = html.match(/<meta name="organizer-page" content="([^"]*)"(?: data-saved="([^"]*)")?>/);
  const base = page ? decodeEnt(page[1]) : '';
  const ld = ldOf(html);
  const title = ld.name || meta(html, 'og:title', 'twitter:title') || decodeEnt(html.match(/<title\b[^>]*>([\s\S]*?)<\/title>/i)?.[1] || '').trim();
  const description = ld.description || meta(html, 'og:description', 'twitter:description', 'description');
  const host = (() => { try { return new URL(base).hostname.replace(/^www\./, ''); } catch { return ''; } })();
  const site = meta(html, 'og:site_name').replace(/\.$/, '');
  const abs2 = u => abs(u.startsWith('//') ? `https:${u}` : u, base);
  const images = [...new Set([...urlsOf(ld.image), ...metaAll(html, 'og:image', 'og:image:url', 'twitter:image')].map(abs2).filter(u => /^https?:/i.test(u || '')))].slice(0, 8);
  const price = priceOf(html, ld);
  const body = `<main>
<p class="site">${escHtml([site && !host.toLowerCase().includes(site.toLowerCase()) ? site : '', host].filter(Boolean).join(' · '))}</p>
<h1>${escHtml(title || host || base)}</h1>
${price ? `<p class="price">${escHtml(price)}</p>` : ''}
${images.length ? `<div class="imgs">${images.map(u => `<img src="${escAttr(u)}" alt="">`).join('')}</div>` : ''}
${description ? `<p class="desc">${escHtml(description)}</p>` : ''}
<p class="note">${escHtml(tr('This site draws its page with scripts, which Organizer does not run: here is what the page says about itself. To see it whole, open the original page.'))}</p>
</main>`;
  const style = `<style>
body{margin:0;background:#fff;color:#1d1d1f;font:16px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif}
main{max-width:980px;margin:0 auto;padding:40px 48px 56px}
.site{margin:0 0 6px;color:#6e6e73;font-size:14px}
h1{margin:0 0 12px;font-size:28px;line-height:1.25;font-weight:600}
.price{margin:0 0 20px;font-size:24px;font-weight:600}
.imgs{display:grid;grid-template-columns:repeat(auto-fill,minmax(220px,1fr));gap:12px;margin:0 0 20px}
.imgs img{width:100%;aspect-ratio:1;object-fit:contain;background:#f5f5f7;border-radius:10px}
.imgs img:only-child{grid-column:1/-1;max-height:640px;aspect-ratio:auto}
.desc{margin:0 0 24px;white-space:pre-wrap}
.note{margin:24px 0 0;padding-top:16px;border-top:1px solid #e5e5ea;color:#6e6e73;font-size:13px}
</style>`;
  return `<!DOCTYPE html><html><head>${headOf(base, page?.[2] ? decodeEnt(page[2]) : null)}<title>${escHtml(title)}</title>${style}</head><body>${body}</body></html>`;
}
const showable = html => (needsScripts(html) ? preview(html) : html);

// Downloads the page and its style sheets (in parallel, those that do not answer stay links).
export async function loadPage(raw) {
  const page = await fetchPublic(raw, { accept: 'text/html,application/xhtml+xml;q=0.9,*/*;q=0.5', maxBytes: PAGE_MAX, timeout: 15000, tooLarge: 'Page too large (max {mb} MB)' });
  if (page.type && !/html|xml/i.test(page.type)) fail(415, 'The link does not lead to a web page ({type})', { type: page.type.split(';')[0] });
  const html = decodeHtml(page.buf, page.type);
  const hrefs = [...html.matchAll(/<link\b[^>]*>/gi)].map(m => m[0])
    .filter(t => /\bstylesheet\b/i.test(attr(t, 'rel') || '') && !/\balternate\b/i.test(attr(t, 'rel') || ''))
    .map(t => attr(t, 'href') && abs(decodeEnt(attr(t, 'href')), page.url)).filter(Boolean);
  const sheets = new Map();
  await Promise.all([...new Set(hrefs)].slice(0, CSS_FILES).map(async u => {
    try {
      const r = await fetchPublic(u, { accept: 'text/css,*/*;q=0.1', maxBytes: CSS_MAX, timeout: 10000 });
      sheets.set(u, decodeHtml(r.buf, r.type));
    } catch { /* stays a link */ }
  }));
  return { url: page.url, html, sheets };
}

// ---------- routes ----------
const HEADERS = {
  'Content-Type': 'text/html; charset=utf-8',
  'X-Content-Type-Options': 'nosniff',
  'Referrer-Policy': 'no-referrer',
  // No scripts, no forms, no frames; the page's images, styles and fonts come from its site. Same origin (so the app
  // can measure it and place the notes), but without scripts: also opened on its own it cannot do anything.
  'Content-Security-Policy': "sandbox allow-same-origin; default-src 'none'; img-src * data: blob:; style-src * 'unsafe-inline'; font-src * data:; media-src *; form-action 'none'; frame-ancestors 'self'; base-uri http: https:",
};

function send(res, html, cache) {
  const body = Buffer.from(html);
  res.writeHead(200, { ...HEADERS, 'Content-Length': body.length, 'Cache-Control': cache });
  res.end(body);
}

// The little browser: the page as it is now (kept 10 minutes, the app redraws often).
const live = new Map(); // address → { html, at }
const LIVE_MS = 10 * 60e3;
route('GET', '/api/web', async ({ res, query }) => {
  const url = str(query.url, 2000);
  if (!/^https?:\/\//i.test(url)) fail(400, 'The link must start with http:// or https://');
  let hit = live.get(url);
  if (!hit || Date.now() - hit.at > LIVE_MS) {
    const p = await loadPage(url);
    hit = { html: cleanPage(p.html, p.url, { sheets: p.sheets }), at: Date.now() };
    live.delete(url);
    live.set(url, hit);
    while (live.size > 40) live.delete(live.keys().next().value);
  }
  send(res, showable(hit.html), 'private, max-age=600');
}, { area: 'magazzino' });

const linkDoc = id => db.prepare('SELECT id, url FROM documents WHERE id = ? AND deleted_at IS NULL AND url IS NOT NULL').get(+id)
  || fail(404, 'Document not found');

async function savePage(d) {
  const p = await loadPage(d.url);
  const at = now();
  const html = cleanPage(p.html, p.url, { sheets: p.sheets, savedAt: at });
  db.prepare(`INSERT INTO doc_pages (doc_id, url, html, saved_at) VALUES (?, ?, ?, ?)
    ON CONFLICT (doc_id) DO UPDATE SET url = excluded.url, html = excluded.html, saved_at = excluded.saved_at`).run(d.id, p.url, html, at);
  return { html, saved_at: at };
}

// An uploaded web page (.html, .htm): shown like a link's copy, cleaned the same way (no scripts, no frames, no
// redirects) and with the same protections. Its relative links (images, styles next to it) have nothing to point to.
const isHtmlFile = d => !!d.stored && (/^text\/html\b/i.test(d.mime || '') || /\.html?$/i.test(d.filename || ''));

// Link document: its saved copy (made the first time it is opened). An uploaded .html: the file, cleaned.
route('GET', '/api/docs/:id/page', async ({ res, params }) => {
  const doc = db.prepare('SELECT id, url, stored, mime, filename FROM documents WHERE id = ? AND deleted_at IS NULL').get(+params.id)
    || fail(404, 'Document not found');
  if (!doc.url) {
    if (!isHtmlFile(doc)) fail(404, 'Document not found');
    const file = path.join(UPLOAD_DIR, doc.stored);
    if (!fs.existsSync(file)) fail(404, 'File missing on the server');
    if (fs.statSync(file).size > PAGE_MAX) fail(413, 'Page too large (max {mb} MB)', { mb: PAGE_MAX / 1048576 });
    return send(res, cleanPage(decodeHtml(fs.readFileSync(file)), 'about:blank'), 'private, max-age=300');
  }
  const d = linkDoc(params.id);
  const saved = db.prepare('SELECT html FROM doc_pages WHERE doc_id = ?').get(d.id) || await savePage(d);
  send(res, showable(saved.html), 'no-cache');
}, { area: 'documenti' });

// Update: downloads the page again (the notes stay at the same point of the page).
route('POST', '/api/docs/:id/page', async ({ params }) => {
  const { saved_at } = await savePage(linkDoc(params.id));
  return { saved_at };
}, { area: 'documenti' });

// ---------- uploaded .html with its scripts ----------
// An uploaded .html can run its own scripts (tabs, charts, calculators), isolated: the page is served with
// "sandbox allow-scripts" and without allow-same-origin, so it has an origin of its own (opaque): it cannot read the
// app, its storage nor its cookies, and a request of its to /api is a cross-origin one, without the session and
// refused. It is reached through a short-lived read-only token (no session on that address), and talks to the app
// only through messages: a small bridge put at its top says its height and the links clicked (docview.js).
// The app chooses per document "Run scripts" or "Content only" (the cleaned copy above).
const RUN_KEY = crypto.randomBytes(32); // per process: the tokens die with a restart, they last minutes anyway
const RUN_MS = 5 * 60e3;
const runSig = s => crypto.createHmac('sha256', RUN_KEY).update(s).digest('base64url');
export const runToken = (wsId, docId, now = Date.now()) => {
  const s = `${wsId}x${docId}x${now + RUN_MS}`;
  return `${s}x${runSig(s)}`;
};
export function readRunToken(t) {
  const m = String(t || '').match(/^(\d+)x(\d+)x(\d+)x([\w-]+)$/);
  if (!m) return null;
  const s = `${m[1]}x${m[2]}x${m[3]}`;
  const a = Buffer.from(runSig(s));
  const b = Buffer.from(m[4]);
  if (a.length !== b.length || !crypto.timingSafeEqual(a, b) || +m[3] < Date.now()) return null;
  return { ws: +m[1], doc: +m[2] };
}

// The bridge: the page's height at every change, and its links (opened by the app in a new tab).
const BRIDGE = `<script>(function () {
  var last = 0;
  function size() {
    var d = document.documentElement, b = document.body;
    var h = Math.max(d.scrollHeight, b ? b.scrollHeight : 0);
    if (h !== last) { last = h; parent.postMessage({ organizer: 'height', h: h }, '*'); }
  }
  addEventListener('load', size);
  addEventListener('DOMContentLoaded', function () {
    size();
    if (window.ResizeObserver) new ResizeObserver(size).observe(document.documentElement);
  });
  setInterval(size, 1000);
  document.addEventListener('click', function (e) {
    var a = e.target && e.target.closest && e.target.closest('a[href]');
    if (!a) return;
    var href = a.getAttribute('href') || '';
    if (href.charAt(0) === '#') return;
    e.preventDefault();
    if (/^https?:/i.test(a.href)) parent.postMessage({ organizer: 'open', url: a.href }, '*');
  }, true);
})();</script>`;

const RUN_HEADERS = {
  'Content-Type': 'text/html; charset=utf-8',
  'X-Content-Type-Options': 'nosniff',
  'Referrer-Policy': 'no-referrer',
  // Scripts yes, same origin no; forms may run their handlers but not be sent anywhere; no popups, no navigating the app.
  'Content-Security-Policy': "sandbox allow-scripts allow-forms; default-src 'none'; script-src * 'unsafe-inline' 'unsafe-eval' data: blob:; "
    + "style-src * 'unsafe-inline' data:; img-src * data: blob:; font-src * data:; media-src * data: blob:; connect-src *; worker-src blob:; "
    + "form-action 'none'; frame-ancestors 'self'; base-uri 'none'",
  'Cache-Control': 'private, no-store',
};

// A token for the page with its scripts (from the app, with the session).
route('POST', '/api/docs/:id/run', ({ params }) => {
  const doc = db.prepare('SELECT id, stored, mime, filename FROM documents WHERE id = ? AND deleted_at IS NULL').get(+params.id) || fail(404, 'Document not found');
  if (!isHtmlFile(doc)) fail(404, 'Document not found');
  return { src: `api/run/${runToken(currentWorkspace(), doc.id)}` };
}, { area: 'documenti' });

// The page as it is, with the bridge at its top. No session here: the token says the workspace and the document.
route('GET', '/api/run/:token', ({ res, params }) => {
  const t = readRunToken(params.token) || fail(404, 'Link expired: open the document again');
  const ws = workspaceById(t.ws) || fail(404, 'Document not found');
  const html = withWorkspace(ws, () => {
    const doc = db.prepare('SELECT id, stored, mime, filename FROM documents WHERE id = ? AND deleted_at IS NULL').get(t.doc);
    if (!doc || !isHtmlFile(doc)) fail(404, 'Document not found');
    const file = path.join(UPLOAD_DIR, doc.stored);
    if (!fs.existsSync(file)) fail(404, 'File missing on the server');
    if (fs.statSync(file).size > PAGE_MAX) fail(413, 'Page too large (max {mb} MB)', { mb: PAGE_MAX / 1048576 });
    return decodeHtml(fs.readFileSync(file));
  });
  // The bridge first, so it runs before the page's own scripts.
  const page = /<head\b[^>]*>/i.test(html) ? html.replace(/<head\b[^>]*>/i, m => `${m}<meta charset="utf-8">${BRIDGE}`)
    : `<!DOCTYPE html><meta charset="utf-8">${BRIDGE}${html}`;
  const body = Buffer.from(page);
  res.writeHead(200, { ...RUN_HEADERS, 'Content-Length': body.length });
  res.end(body);
}, { auth: 'none' });
