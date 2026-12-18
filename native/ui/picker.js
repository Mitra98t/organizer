// The server picker, bundled in the app: the only page that is not the server's. At start it connects to the
// server used last (after checking it answers); ?pick=1 (menu Server → Change server, or the app's settings) shows
// the choice instead. The commands are in src-tauri/src/lib.rs (servers, connect, forget).
const invoke = (cmd, args) => window.__TAURI_INTERNALS__.invoke(cmd, args);

const IT = {
  'Connecting to': 'Connessione a',
  'Address of your Organizer server': 'Indirizzo del tuo server Organizer',
  Connect: 'Collegati',
  'Try again': 'Riprova',
  'Open anyway': 'Apri comunque',
  'Servers used before': 'Server usati prima',
  Forget: 'Dimentica',
  'Checking…': 'Verifica…',
  empty: 'Scrivi l\'indirizzo del server.',
  invalid: 'Non è un indirizzo valido.',
  scheme: 'Solo indirizzi http o https.',
  credentials: 'Niente nome utente né password nell\'indirizzo: si entra nell\'app.',
  unreachable: 'Il server non risponde. Senza rete "Apri comunque" apre l\'app con gli ultimi dati sincronizzati.',
  'not-organizer': 'Risponde, ma non è un server Organizer (o è dietro una pagina di accesso: "Apri comunque").',
  failed: 'Non è stato possibile aprirlo.',
};
const EN = {
  empty: 'Write the address of the server.',
  invalid: 'This is not a valid address.',
  scheme: 'Only http or https addresses.',
  credentials: 'No user name or password in the address: you log in in the app.',
  unreachable: 'The server does not answer. Offline, "Open anyway" opens the app with the last synced data.',
  'not-organizer': 'It answers, but it is not an Organizer server (or it is behind a login page: "Open anyway").',
  failed: 'It could not be opened.',
};
const it = /^it\b/i.test(navigator.language || '');
const tr = s => (it ? IT[s] : EN[s]) ?? s;
document.documentElement.lang = it ? 'it' : 'en';
for (const el of document.querySelectorAll('[data-t]')) el.textContent = tr(el.dataset.t);

const $ = id => document.getElementById(id);
const pick = new URLSearchParams(location.search).has('pick');
let last = ''; // the address of the last attempt, for "Try again" and "Open anyway"

function showPicker(state, problem) {
  $('connecting').hidden = true;
  $('picker').hidden = false;
  $('error').hidden = !problem;
  if (problem) {
    $('error-text').textContent = tr(problem.code || 'failed');
    $('error-detail').textContent = problem.detail || (typeof problem === 'string' ? problem : '');
    // Without an answer, or with an answer that is not Organizer's (a proxy's login page), it may still open.
    $('force').hidden = !['unreachable', 'not-organizer'].includes(problem.code);
  }
  const list = state?.list || [];
  $('known').hidden = !list.length;
  $('list').replaceChildren(...list.map(s => {
    const open = document.createElement('button');
    open.type = 'button';
    open.className = `open${s.url === state.current ? ' current' : ''}`;
    open.textContent = s.url.replace(/^https:\/\//, '').replace(/\/$/, '');
    if (s.version) open.append(Object.assign(document.createElement('small'), { textContent: s.version }));
    open.onclick = () => connect(s.url);
    const forget = document.createElement('button');
    forget.type = 'button';
    forget.className = 'forget';
    forget.title = tr('Forget');
    forget.setAttribute('aria-label', `${tr('Forget')} ${s.url}`);
    forget.textContent = '×';
    forget.onclick = async () => showPicker(await invoke('forget', { url: s.url }));
    const li = document.createElement('li');
    li.append(open, forget);
    return li;
  }));
  if (!$('url').value) $('url').value = last || state?.current || '';
  $('url').focus();
}

async function connect(url, force = false) {
  last = url;
  const buttons = document.querySelectorAll('button');
  for (const b of buttons) b.disabled = true;
  const submit = document.querySelector('#form button');
  submit.textContent = tr('Checking…');
  try {
    await invoke('connect', { url, force }); // the window leaves this page
  } catch (e) {
    showPicker(await invoke('servers'), e);
  } finally {
    for (const b of buttons) b.disabled = false;
    submit.textContent = tr('Connect');
  }
}

$('form').addEventListener('submit', ev => {
  ev.preventDefault();
  $('url').value = $('url').value.trim();
  connect($('url').value);
});
$('retry').onclick = () => connect(last);
$('force').onclick = () => connect(last, true);

(async () => {
  const state = await invoke('servers');
  if (state.current && !pick) {
    $('connecting').hidden = false;
    $('connecting-url').textContent = state.current;
    last = state.current;
    try {
      await invoke('connect', { url: state.current, force: false });
    } catch (e) {
      showPicker(state, e);
    }
  } else {
    showPicker(state);
  }
})();
