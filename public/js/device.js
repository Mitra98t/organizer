// The pairing page (device.html), served by the Go server instead of the app to a device that is not approved yet
// (docs/design/DEVICES.md). It says hello once (the server sets the device's HttpOnly cookie: this script never sees
// the secret), shows the pairing code to type on a device already approved, and polls the device's state until it
// is approved, then opens the app. An invite link (#/registrati?code=…) shows the sign-up form too: registering
// with the invite approves this device. No framework and no import from the app: its files are closed here.
// Works the same in the native app's webview (same origin as the server).

const IT = {
  'Approve this device': 'Approva questo dispositivo',
  'On a device where you are already signed in, open Settings → Devices → Add a device and type this code:': 'Su un dispositivo dove hai già fatto l’accesso apri Impostazioni → Dispositivi → Aggiungi un dispositivo e scrivi questo codice:',
  'Valid for {n} more minutes.': 'Valido ancora {n} minuti.',
  'Valid for less than a minute.': 'Valido per meno di un minuto.',
  'The code has expired.': 'Il codice è scaduto.',
  'New code': 'Nuovo codice',
  'Lost every device? Ask an admin of your workspace to approve this code for you.': 'Hai perso tutti i dispositivi? Chiedi a un admin del tuo workspace di approvare questo codice per te.',
  'Waiting for an admin': 'In attesa di un admin',
  'This device has been added to your account: an admin of your workspace must give the OK before you can use it.': 'Il dispositivo è stato aggiunto al tuo account: prima di usarlo un admin del tuo workspace deve dare l’OK.',
  'This device was revoked': 'Questo dispositivo è stato revocato',
  'Its sessions have ended. To use it again, pair it again with a new code.': 'Le sue sessioni sono terminate. Per usarlo di nuovo abbinalo con un nuovo codice.',
  'Pair again': 'Abbina di nuovo',
  'Sign up with an invite': 'Registrati con un invito',
  'Registering with the invite also approves this device.': 'Registrandoti con l’invito approvi anche questo dispositivo.',
  'Name': 'Nome',
  'how the others see you': 'come ti vedono gli altri',
  'Create account': 'Crea account',
  'Already have an account? Approve this device with a code instead:': 'Hai già un account? Approva invece questo dispositivo con un codice:',
  'Approved: opening Organizer…': 'Approvato: apro Organizer…',
  'The server cannot be reached. Retrying…': 'Il server non risponde. Riprovo…',
};

const LANG = (() => {
  try {
    const saved = localStorage.getItem('org.lang'); // the app's choice (js/i18n.js)
    if (saved === 'it' || saved === 'en') return saved;
  } catch { /* private mode */ }
  return /^it\b/i.test(navigator.language || '') ? 'it' : 'en';
})();
document.documentElement.lang = LANG;
try {
  const theme = localStorage.getItem('org.theme'); // the app's theme (js/themes.js): only its light or dark base here
  if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
} catch { /* private mode */ }

const tr = (s, vars = {}) => (LANG === 'it' && IT[s] || s).replace(/\{(\w+)\}/g, (m, k) => vars[k] ?? m);

// A tiny h(): tag with classes ('p.muted'), attributes (on* are listeners), children.
function h(sel, attrs = {}, ...kids) {
  const [tag, ...cls] = sel.split('.');
  const el = document.createElement(tag);
  if (cls.length) el.className = cls.join(' ');
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat().filter(k => k != null && k !== false));
  return el;
}

async function api(method, path, body) {
  const r = await fetch(`api/${path}`, {
    method,
    credentials: 'same-origin',
    cache: 'no-store',
    headers: { 'X-Requested-With': 'organizer', 'X-Lang': LANG, ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await r.json().catch(() => null);
  if (!r.ok) throw Object.assign(new Error(data?.error || `HTTP ${r.status}`), { status: r.status });
  return data;
}

// The invite of an invite link (#/registrati?code=…), if this page was opened from one.
const invite = (() => {
  const m = location.hash.match(/^#\/registrati\?(.*)$/);
  return m ? new URLSearchParams(m[1]).get('code') : null;
})();

// What the device calls itself. Browsers: the server names them from the User-Agent ("Firefox on macOS"); the native
// app says so, its webview looks like a browser.
function helloBody() {
  if (!window.__TAURI_INTERNALS__) return {};
  const ua = navigator.userAgent;
  const os = /iPhone|iPad/.test(ua) ? 'iOS' : /Android/.test(ua) ? 'Android' : /Mac OS X/.test(ua) ? 'macOS' : /Windows/.test(ua) ? 'Windows' : 'Linux';
  return { name: `Organizer app on ${os}`, platform: os.toLowerCase() };
}

const card = document.getElementById('card');
let state = null;
let busy = false;

// The app, with the hash kept (an invite link goes on to the app's own invite page). Always to another path than
// this one ("/" ↔ "/index.html", the same app): a reload of a page opened from another site (a link in a mail) would
// again come without the SameSite=Strict device cookie, and show this page forever. A navigation started here is
// same-site and carries it. Should it still come back here (cookies blocked), a link to click after two tries.
function enterApp(hash = location.hash) {
  card.replaceChildren(brand(), h('p.muted', {}, tr('Approved: opening Organizer…')));
  const target = new URL(/\/index\.html$/.test(location.pathname) ? './' : './index.html', location.href);
  target.hash = hash;
  let tries = 0;
  try {
    const last = JSON.parse(sessionStorage.getItem('org.device.enter') || '{}');
    tries = Date.now() - (last.at || 0) < 15000 ? last.n || 0 : 0;
    sessionStorage.setItem('org.device.enter', JSON.stringify({ n: tries + 1, at: Date.now() }));
  } catch { /* private mode: no guard */ }
  if (tries >= 2) card.append(h('a.btn.primary', { href: target.href }, 'Organizer'));
  else location.replace(target);
}

const brand = () => h('div.brand', {}, h('img', { src: 'icons/icon.svg', alt: '' }), h('span', {}, 'Organizer'));

function expiresText() {
  if (!state?.expires) return tr('The code has expired.');
  const min = Math.floor((Date.parse(state.expires) - Date.now()) / 60000);
  if (min < 0) return tr('The code has expired.');
  return min < 1 ? tr('Valid for less than a minute.') : tr('Valid for {n} more minutes.', { n: min });
}

async function hello() {
  busy = true;
  try {
    state = await api('POST', 'devices/hello', helloBody());
  } finally {
    busy = false;
  }
  render();
}

function codeSection(err) {
  const expiry = h('p.muted.small', {}, expiresText());
  return [
    h('h2', {}, tr('Approve this device')),
    h('p.muted', {}, tr('On a device where you are already signed in, open Settings → Devices → Add a device and type this code:')),
    h(`div.code${state.code ? '' : '.off'}`, { 'aria-label': state.code || '' }, state.code || '––––-––––'),
    h('div.row', {}, h('span.grow', {}, expiry),
      h('button.btn', { type: 'button', onclick: () => hello().catch(e => { err.textContent = e.message; }) }, tr('New code'))),
    h('p.muted.small', {}, tr('Lost every device? Ask an admin of your workspace to approve this code for you.')),
  ];
}

function signUpForm(err) {
  return h('form', {
    onsubmit: async ev => {
      ev.preventDefault();
      err.textContent = '';
      const f = Object.fromEntries(new FormData(ev.target));
      try {
        await api('POST', 'register', { ...f, code: invite });
        enterApp('#/agenda');
      } catch (e) {
        err.textContent = e.message;
      }
    },
  },
  h('h2', {}, tr('Sign up with an invite')),
  h('p.muted.small', {}, tr('Registering with the invite also approves this device.')),
  h('label.f', {}, h('span', {}, 'Username'), h('input', { name: 'username', required: true, autocomplete: 'username', autocapitalize: 'none', autocorrect: 'off' })),
  h('label.f', {}, h('span', {}, tr('Name')), h('input', { name: 'name', autocomplete: 'name', placeholder: tr('how the others see you') })),
  h('label.f', {}, h('span', {}, 'Password'), h('input', { name: 'password', type: 'password', required: true, minlength: 8, autocomplete: 'new-password' })),
  h('button.btn.primary', { type: 'submit' }, tr('Create account')));
}

function render() {
  const err = h('p.err', { role: 'alert' });
  const parts = [brand()];
  if (state.status === 'waiting') {
    parts.push(h('h2', {}, tr('Waiting for an admin')),
      h('p.muted', {}, tr('This device has been added to your account: an admin of your workspace must give the OK before you can use it.')));
  } else if (state.status === 'revoked') {
    parts.push(h('h2', {}, tr('This device was revoked')),
      h('p.muted', {}, tr('Its sessions have ended. To use it again, pair it again with a new code.')),
      h('button.btn.primary', { type: 'button', onclick: () => hello().catch(e => { err.textContent = e.message; }) }, tr('Pair again')));
  } else {
    if (invite) parts.push(signUpForm(err), h('hr'), h('p.muted.small', {}, tr('Already have an account? Approve this device with a code instead:')));
    parts.push(...codeSection(err));
  }
  parts.push(err);
  card.replaceChildren(...parts);
}

// Polling: every 3 seconds while the page is in view, every 20 when hidden. An expired code is renewed by itself
// while someone looks at it.
async function poll() {
  let wait = document.visibilityState === 'visible' ? 3000 : 20000;
  try {
    const now = await api('GET', 'devices/state');
    if (!now.required || now.status === 'approved') return enterApp();
    const changed = now.status !== state?.status || now.code !== state?.code;
    state = now;
    if (state.status === 'pending' && !state.code && document.visibilityState === 'visible' && !busy) await hello();
    else if (changed) render();
    else card.querySelector('.row > span')?.replaceChildren(expiresText());
  } catch (e) {
    wait = 10000;
    if (!card.querySelector('.err')?.textContent) card.querySelector('.err')?.replaceChildren(tr('The server cannot be reached. Retrying…'));
  }
  setTimeout(poll, wait);
}

async function main() {
  try {
    state = await api('GET', 'devices/state');
  } catch {
    card.replaceChildren(brand(), h('p.err', {}, tr('The server cannot be reached. Retrying…')));
    setTimeout(main, 5000);
    return;
  }
  if (!state.required || state.status === 'approved') return enterApp();
  if (state.status === 'none' || (state.status === 'pending' && !state.code)) await hello();
  else render();
  setTimeout(poll, 3000);
}

main();
