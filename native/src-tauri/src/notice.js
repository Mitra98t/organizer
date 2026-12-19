// Injected by the app into every page of its main window (lib.rs, initialization_script): the app's own notice for a
// server whose UI does not use the app (no public/js/native.js: an older server). Without it the app would silently
// behave like a website (Settings → Notifications saying "this browser…"). A server with native support says minApp
// in /api/info (the Go server) or its native.js sets window.__organizerNative (any server with native.js): then
// nothing is shown. Only on the server's pages, in the top frame; once per page, closable.
(() => {
  if (window.top !== window || !/^https?:$/.test(location.protocol) || location.hostname === 'tauri.localhost') return;
  const it = /^it\b/i.test(navigator.language || '');
  const text = v => (it
    ? `Questo server (Organizer ${v}) non supporta ancora le funzioni native dell'app: notifiche, cartelle e aggiornamenti funzionano come nel browser finché il server non viene aggiornato.`
    : `This server (Organizer ${v}) does not support the app's native features yet: notifications, folders and updates work as in a browser until the server is updated.`);

  function show(version) {
    try { if (sessionStorage.getItem('org.nativeNotice') === version) return; } catch { /* private storage */ }
    const bar = document.createElement('div');
    bar.setAttribute('role', 'status');
    bar.id = 'organizer-native-notice';
    bar.style.cssText = 'position:fixed;left:12px;right:12px;bottom:12px;z-index:2147483647;display:flex;gap:12px;align-items:flex-start;'
      + 'padding:12px 14px;border-radius:10px;background:#3b2f0b;color:#fff7e0;font:14px/1.4 -apple-system,system-ui,sans-serif;'
      + 'box-shadow:0 6px 24px rgba(0,0,0,.35)';
    const msg = document.createElement('span');
    msg.style.flex = '1';
    msg.textContent = text(version || '?');
    const close = document.createElement('button');
    close.type = 'button';
    close.textContent = '×';
    close.setAttribute('aria-label', it ? 'Chiudi' : 'Close');
    close.style.cssText = 'border:0;background:none;color:inherit;font-size:20px;line-height:1;cursor:pointer;padding:0 4px';
    close.onclick = () => {
      bar.remove();
      try { sessionStorage.setItem('org.nativeNotice', version); } catch { /* private storage */ }
    };
    bar.append(msg, close);
    document.body.append(bar);
  }

  async function check() {
    if (window.__organizerNative) return;
    let info;
    try {
      const r = await fetch(new URL('api/info', location.href), { headers: { 'X-Requested-With': 'organizer' } });
      if (!r.ok) return;
      info = await r.json();
    } catch { return; } // offline: the cached UI, nothing to say
    if (info?.app !== 'organizer' || info.minApp || window.__organizerNative) return;
    show(String(info.version || ''));
  }

  const later = () => setTimeout(check, 4000);
  if (document.readyState === 'complete') later();
  else addEventListener('load', later, { once: true });
})();
