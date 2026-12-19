# Inside the app: what the UI does differently

Every place where the web UI (served by the server, `public/`) must behave differently inside the native app
(`native/`), how to check it on macOS and on Android, and the result of the last run. Run it again on the real apps
before a release that changes the native part.

How to look inside the real webview without clicking around: a debug build with its own identifier and a test script
(`ORGANIZER_TEST_SCRIPT`, see `native/README.md` → *Trying the UI inside the real webview*); the script can sign in,
open a page and report what it saw by creating an entry through the API (`REPORT …`), read back with `curl`. On
Android: `chrome://inspect` on the computer (the debug APK's WebView is inspectable) or `adb logcat`. Never read the
app's keychain entries with `security` (macOS asks the person every time).

**Last run: 2026-12-19, macOS 26 (debug build `io.github.mitra98t.organizer.devtest`) against the Go server of this
branch on `http://127.0.0.1`; no Android device connected; GUI runs were stopped midway on request (no windows on the
owner's screen), so most rows wait for the final run on the real apps.**

| # | What | Expected in the app | How to check (macOS / Android) | Result |
|---|---|---|---|---|
| 1 | Pairing (approved devices) | before the page loads, the app puts its `dev` cookie (keychain) or says hello as *Organizer app on macOS/Android*; the pairing page shows that device's code; approved, the app opens the login | fresh server with devices on and one account; start the app on it: one `device_hello` only (Settings → Access), the code on the page; `organizer devices approve CODE user`; the page goes to the login. Android: same, on the phone | **macOS pass** (debug build): one hello from the app, the page polled the app's device, after `approve` it left the pairing page. It first **failed** on `http://`: the cookie was stored as Secure (wry passes `Secure=FALSE`, WebKit reads it as Secure) and the page said hello again: fixed in `device::cookie_for`. Android: not testable here |
| 2 | Restart keeps the approval; lost webview data | the next start opens the app directly; with the webview's data deleted the keychain puts the cookie back (no new code) | quit (⌘Q), start: no new hello. Quit, delete `~/Library/WebKit/<id>` and `~/Library/HTTPStorages/<id>*`, start: no new hello, login page. Android: clear the WebView cookies (Settings → Apps → Organizer → Storage would clear the secret too: use `chrome://inspect` → Application → Cookies) | logic **pass** in `tests/devices_e2e.rs` against the Go server (stand-in webview and keychain); real keychain round trip **pass** (`--ignored keychain`, test service). In the real app: **pending** (final run) |
| 3 | Revoked device | revoked from Settings → Devices, the next start shows a new code | revoke the app's device, restart the app | **pass** in `devices_e2e.rs`; real app **pending** |
| 4 | Settings → Notifications | *In the Organizer app: they arrive as system notifications…* (`pushState()` = `'native'`), never "This browser does not receive notifications" | open Settings → Notifications in the app. Android the same | **pending** (the in-window run was stopped before its report). The owner's report of the browser text came from a production server without `native.js` (Node from `main`): see row 5 |
| 5 | A server without native support | a banner: *This server (Organizer X) does not support the app's native features yet…* (Italian with an Italian system) | connect the app to a server whose UI has no `js/native.js` (Node from `main`); a few seconds after the load the banner shows; against the Go server or Node of this branch, none | logic **pass** (`node --test native/scripts/`: older server → banner in both languages; Go server, page with `native.js`, picker, frames → none). Checked by hand: the Go server says `minApp`, the Node server of this branch serves `js/native.js`. Real webview **pending** |
| 6 | System notifications | a toast with the window not in view also becomes a system notification; a click opens `#/n/ID` | hide the window, get mentioned from another account | not run now (unchanged since the first app round) |
| 7 | Folders: Folder button and dropped folders | Connected folders shows **Folder** (desktop); a dropped folder uploads with its subfolders; on an item's Documents the files go side by side | Documents → Connected folders → Folder; drop a folder | not run now (unchanged). Android: no Folder button (by design) |
| 8 | This computer's connected folders | Settings → App → *This computer shares folders*, Connect a folder opens the dialog here | see `native/README.md` | not run now; `tests/folders_e2e.rs` passes against the Go server |
| 9 | External links | plain links and `_blank` to other sites open in the system browser; the window never leaves the server | click a link to another site in a note | not run now (unchanged) |
| 10 | Downloads | into Downloads, a notification names the file | download a document | not run now (unchanged); Android: through the WebView's download handling |
| 11 | File pickers (File button, attachments) | the system's file dialog, as in a browser | upload a file | not run now (unchanged) |
| 12 | Updates: dialog | with a newer release on the channel: dialog with version, notes, Update / Later; Later hides it for 24 h or until the next start | needs a published release (`latest.json`/`latest-preview.json` in the release `updater`); start an older build | **not testable yet**: no release published. Manifest generation dry-run **pass** (fake artifacts signed with the real key, `release.mjs manifest`); version/prompt logic unit tests **pass** |
| 13 | Updates: install | desktop: progress, signature checked, installed, restarted; Android: APK verified, system installer opens (first time: the "install unknown apps" switch) | Update in the dialog | **not testable yet** (needs a release) |
| 14 | Updates: Settings → App | version, channel (stable / preview), Check now, the last check's result | Settings → App and help → Organizer app | **pending** (before a release Check now says it could not check: the manifest does not exist yet) |
| 15 | Update required | a server with `minApp` newer than the app: dialog *Update required*, no Later | `MIN_APP` raised on a test server | unit test **pass** (`min_app_says_when_an_update_is_required`); real **pending** |
| 16 | Offline / service worker | server unreachable: the picker offers **Open anyway**, the UI opens from the service worker's cache; no notice, no device hello | stop the server, start the app | not run now (unchanged). With **Open anyway** the app only puts the keychain's cookie back, without requests |
| 17 | Deep links | `organizer://` opens or brings forward the app | `open organizer://x` / an `adb shell am start -d organizer://x` | not run now (unchanged) |
| 18 | Window | macOS: closing hides, Dock brings it back, ⌘Q quits; size and place kept; one instance | | not run now (unchanged). No tray icon (by design) |
| 19 | Change server | menu Server → Change server…, Settings → App → Change server | | not run now (unchanged) |
