// Organizer as a native app: a window that shows the UI of the person's own Organizer server (so app and server never
// drift apart: the UI comes from the server at every start), plus what a browser cannot do, through Tauri's IPC.
//
// - The first time a bundled page (ui/index.html) asks for the server's address, checks it (GET api/info) and
//   remembers it with the others used before; then the window goes there. Cookies, the live events and the service
//   worker work as in the browser: the UI and the API have the same origin.
// - The native commands are granted at runtime to that server's origin only (grant()): no other site can call them,
//   and the window does not go to other sites (allowed()): their links open in the system browser.
// - Desktop: this computer's connected folders (computer.rs), served while the app runs.
// - The device secret of approved devices (device.rs): the webview's cookie put back from the keychain before the
//   window goes to the server.
// - App updates (update.rs): a dialog in the window when a release is out, or when the server needs a newer app.
// - Desktop: the agents' runner (runner.rs, agentcmd.rs): the owner's agents started on this computer when a run
//   is due, while the app runs.
#[cfg(desktop)]
pub mod agentcmd;
#[cfg(desktop)]
pub mod computer;
pub mod device;
mod folders;
#[cfg(desktop)]
pub mod foldershare;
#[cfg(target_os = "android")]
mod mobile;
#[cfg(desktop)]
pub mod runner;
mod servers;
mod update;

use serde::Serialize;
use servers::{Problem, Servers};
use std::{
    collections::{HashMap, HashSet},
    path::PathBuf,
    sync::{
        atomic::{AtomicI32, Ordering},
        Mutex,
    },
};
use tauri::{
    ipc::{CapabilityBuilder, Response},
    AppHandle, Manager, Url, WebviewUrl, WebviewWindow, WebviewWindowBuilder,
};
use tauri_plugin_notification::NotificationExt;
use tauri_plugin_opener::OpenerExt;

const MAIN: &str = "main";

/// The app's version: the project's, the VERSION file (build.rs), the one the bundles carry and the release's tag.
pub const VERSION: &str = env!("ORGANIZER_VERSION");

struct Shell {
    file: PathBuf,
    servers: Mutex<Servers>,
    granted: Mutex<HashSet<String>>, // origins that got the server's permissions in this run
    roots: Mutex<Vec<PathBuf>>,      // folders chosen with pick_folder in this run (read_file reads only there)
    notes: Mutex<HashMap<i32, i64>>, // system notification → Organizer notification, to open it on a click
}

static NEXT_NOTE: AtomicI32 = AtomicI32::new(1);

fn shell(app: &AppHandle) -> tauri::State<'_, Shell> {
    app.state::<Shell>()
}

/// The menu and the few texts made here follow the system's language, like the UI's default.
#[cfg(desktop)]
fn italian() -> bool {
    sys_locale::get_locale().is_some_and(|l| l.to_lowercase().starts_with("it"))
}

#[cfg(desktop)]
fn t(en: &'static str, it: &'static str) -> &'static str {
    if italian() {
        it
    } else {
        en
    }
}

/// The bundled picker page. Windows and Android serve the app's files on http://tauri.localhost.
fn picker_url(pick: bool) -> Url {
    let base = if cfg!(any(windows, target_os = "android")) {
        "http://tauri.localhost/"
    } else {
        "tauri://localhost/"
    };
    Url::parse(base)
        .unwrap()
        .join(if pick { "index.html?pick=1" } else { "index.html" })
        .unwrap()
}

fn current_server(app: &AppHandle) -> Option<Url> {
    shell(app)
        .servers
        .lock()
        .unwrap()
        .current
        .as_deref()
        .and_then(|u| Url::parse(u).ok())
}

fn same_origin(a: &Url, b: &Url) -> bool {
    a.origin() == b.origin()
}

/// Where the window may go: the bundled pages and the current server. The policy is asked for every frame (on macOS
/// too for the frames inside the page), so here nothing is opened: links to other sites reach the system browser
/// from on_new_window (target=_blank, window.open) and from native.js (plain links). Only mailto: and tel: go to the
/// system from here. On Android _blank links load in the same view, so they are handed to the browser here.
fn allowed(app: &AppHandle, url: &Url) -> bool {
    match url.scheme() {
        "about" | "blob" | "data" | "tauri" => return true,
        "http" | "https" if url.host_str() == Some("tauri.localhost") => return true,
        "http" | "https" => {}
        "mailto" | "tel" => {
            let _ = app.opener().open_url(url.as_str(), None::<&str>);
            return false;
        }
        _ => return false, // file:, other apps' schemes…: never from a web page
    }
    let ours = current_server(app).is_some_and(|s| same_origin(&s, url));
    // Another site: on Android it goes to the system browser from here (on desktop the new-window handler does it).
    #[cfg(target_os = "android")]
    if !ours {
        let _ = app.opener().open_url(url.as_str(), None::<&str>);
    }
    ours
}

/// The server's origin gets the commands of the server's UI (public/js/native.js), in the main window only. Tauri
/// cannot take a capability back: one granted to a server used before stays for this run, but the window can no
/// longer reach that origin (allowed()).
fn grant(app: &AppHandle, origin: &str) -> Result<(), String> {
    let sh = shell(app);
    let mut granted = sh.granted.lock().unwrap();
    if granted.contains(origin) {
        return Ok(());
    }
    let cap = CapabilityBuilder::new(format!("server-{}", granted.len()))
        .remote(format!("{origin}/*"))
        .local(false)
        .window(MAIN)
        .permission("allow-info")
        .permission("allow-notify")
        .permission("allow-pick-folder")
        .permission("allow-read-file")
        .permission("allow-change-server")
        .permission("allow-shares")
        .permission("allow-shares-on")
        .permission("allow-shares-off")
        .permission("allow-shares-disconnect")
        .permission("allow-shares-take-cli")
        .permission("allow-shares-reveal")
        .permission("allow-runner")
        .permission("allow-runner-on")
        .permission("allow-runner-off")
        .permission("allow-runner-agent")
        .permission("allow-runner-folder")
        .permission("allow-runner-folder-remove")
        .permission("allow-runner-import")
        .permission("allow-runner-poke")
        .permission("allow-runner-cancel")
        .permission("allow-update-status")
        .permission("allow-update-check")
        .permission("allow-update-install")
        .permission("allow-update-later")
        .permission("allow-update-channel")
        // The notification plugin puts its own window.Notification into every page and asks this at once: without
        // it every page logged a refusal, and Notification.permission never said what the system allows (Android:
        // turned off in the system settings, shown in Settings → Notifications). Read only.
        .permission("notification:allow-is-permission-granted");
    app.add_capability(cap).map_err(|e| e.to_string())?;
    granted.insert(origin.to_string());
    Ok(())
}

fn show_main(app: &AppHandle) {
    // On a phone the app's only window is already the one in front.
    #[cfg(desktop)]
    if let Some(w) = app.get_webview_window(MAIN) {
        let _ = w.show();
        let _ = w.unminimize();
        let _ = w.set_focus();
    }
    #[cfg(mobile)]
    let _ = app;
}

fn go_to_picker(app: &AppHandle) {
    if let Some(w) = app.get_webview_window(MAIN) {
        let _ = w.navigate(picker_url(true));
        show_main(app);
    }
}

// ---------- windows ----------

#[cfg(desktop)]
static NEXT_POPUP: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(1);

/// A link with target=_blank or window.open: another page of the server opens in a window of the app (with the same
/// session; it gets no native commands), anything else in the system browser.
#[cfg(desktop)]
fn new_window(
    app: &AppHandle,
    url: Url,
    features: tauri::webview::NewWindowFeatures,
) -> tauri::webview::NewWindowResponse<tauri::Wry> {
    use tauri::webview::NewWindowResponse;
    if current_server(app).is_some_and(|s| same_origin(&s, &url)) {
        let label = format!("popup-{}", NEXT_POPUP.fetch_add(1, Ordering::Relaxed));
        let (a, b) = (app.clone(), app.clone());
        let built = WebviewWindowBuilder::new(app, label, WebviewUrl::External(url))
            .window_features(features)
            .title("Organizer")
            .on_navigation(move |u| allowed(&a, u))
            .on_new_window(move |u, f| new_window(&b, u, f))
            .on_document_title_changed(|w, title| {
                let _ = w.set_title(&title);
            })
            .build();
        return match built {
            Ok(window) => NewWindowResponse::Create { window },
            Err(_) => NewWindowResponse::Deny,
        };
    }
    if matches!(url.scheme(), "http" | "https" | "mailto" | "tel") {
        let _ = app.opener().open_url(url.as_str(), None::<&str>);
    }
    NewWindowResponse::Deny
}

fn main_window(app: &AppHandle) -> tauri::Result<WebviewWindow> {
    let a = app.clone();
    let builder = WebviewWindowBuilder::new(app, MAIN, WebviewUrl::App("index.html".into()))
        .on_navigation(move |u| allowed(&a, u))
        // macOS 14+ (WebKit's inactiveSchedulingPolicy): a page whose window is hidden (closed, on macOS) or covered
        // is suspended a few seconds later by default: no live events, so no notifications, until the window shows
        // again. Throttled it keeps running, slower. Elsewhere nothing changes (WebView2, WebKitGTK and Android's
        // WebView do not suspend it this way).
        .background_throttling(tauri::utils::config::BackgroundThrottlingPolicy::Throttle)
        // The app's own notice on a server whose UI does not use the app (notice.js).
        .initialization_script(include_str!("notice.js"));
    // Debug builds only: a script of the tester's, run in every page of the window (ORGANIZER_TEST_SCRIPT=file.js),
    // to check the UI inside the real webview (native/AUDIT.md). Release builds have no such door.
    #[cfg(debug_assertions)]
    let builder = match std::env::var_os("ORGANIZER_TEST_SCRIPT").map(std::fs::read_to_string) {
        Some(Ok(script)) => builder.initialization_script(script),
        _ => builder,
    };
    #[cfg(desktop)]
    let builder = {
        let (b, c) = (app.clone(), app.clone());
        // Where each download goes, by its URL: on macOS the end of a download never says it (wry), so the
        // notification would never come.
        let going = Mutex::new(HashMap::<String, PathBuf>::new());
        builder
            .title("Organizer")
            .inner_size(1280.0, 860.0)
            .min_inner_size(360.0, 480.0)
            // Files dropped on the window reach the page as in a browser (the drop targets of the UI, and folders
            // through native.js): Tauri's own handler would take them before the page.
            .disable_drag_drop_handler()
            .on_new_window(move |u, f| new_window(&b, u, f))
            .on_download(move |_, ev| {
                // Downloads go to the Downloads folder (a number added to a name already there): say where it went.
                use tauri::webview::DownloadEvent;
                match ev {
                    DownloadEvent::Requested { url, destination } => {
                        going.lock().unwrap().insert(url.to_string(), destination.clone());
                    }
                    DownloadEvent::Finished { url, path, success } => {
                        let to = going.lock().unwrap().remove(url.as_str());
                        if let (Some(p), true) = (path.or(to), success) {
                            let name = p
                                .file_name()
                                .map(|n| n.to_string_lossy().into_owned())
                                .unwrap_or_default();
                            let _ = c
                                .notification()
                                .builder()
                                .title(t("Downloaded", "Scaricato"))
                                .body(name)
                                .show();
                        }
                    }
                    _ => {}
                }
                true
            })
    };
    builder.build()
}

#[cfg(desktop)]
fn menu(app: &AppHandle) -> tauri::Result<()> {
    use tauri::menu::{Menu, MenuItem, PredefinedMenuItem, Submenu};
    let menu = Menu::default(app)?;
    let server = Submenu::with_items(
        app,
        t("Server", "Server"),
        true,
        &[
            &MenuItem::with_id(
                app,
                "change-server",
                t("Change server…", "Cambia server…"),
                true,
                Some("CmdOrCtrl+Shift+S"),
            )?,
            &MenuItem::with_id(
                app,
                "open-browser",
                t("Open in the browser", "Apri nel browser"),
                true,
                None::<&str>,
            )?,
            &PredefinedMenuItem::separator(app)?,
            &MenuItem::with_id(app, "reload", t("Reload", "Ricarica"), true, Some("CmdOrCtrl+R"))?,
        ],
    )?;
    // After the app's, File and Edit menus on macOS; at the end elsewhere.
    let at = menu.items()?.len().min(3);
    menu.insert(&server, at)?;
    app.set_menu(menu)?;
    app.on_menu_event(|app, ev| match ev.id().as_ref() {
        "change-server" => go_to_picker(app),
        "reload" => {
            if let Some(w) = app.get_webview_window(MAIN) {
                let _ = w.eval("location.reload()");
            }
        }
        "open-browser" => {
            if let Some(url) = current_server(app) {
                let _ = app.opener().open_url(url.as_str(), None::<&str>);
            }
        }
        _ => {}
    });
    Ok(())
}

// ---------- commands of the picker page (local) ----------

#[tauri::command]
fn servers(app: AppHandle) -> Servers {
    shell(&app).servers.lock().unwrap().clone()
}

/// Checks the server (unless force: e.g. offline, the UI can still open from the service worker's cache), puts the
/// device cookie into the webview, remembers the server, grants it the native commands and takes the window there.
#[tauri::command]
async fn connect(app: AppHandle, url: String, force: bool) -> Result<(), Problem> {
    let base = servers::normalize(&url)?;
    let info = if force {
        None
    } else {
        let b = base.clone();
        Some(
            tauri::async_runtime::spawn_blocking(move || servers::check(&b))
                .await
                .map_err(|e| Problem {
                    code: "failed",
                    detail: e.to_string(),
                })??,
        )
    };
    let fail = |e: String| Problem {
        code: "failed",
        detail: e,
    };
    let w = app.get_webview_window(MAIN).ok_or_else(|| fail("no window".into()))?;
    // The device cookie, before the first request of the page. Not fatal: without it the server's pairing page
    // introduces the device by itself, as in a browser.
    let (a, ww, b, online) = (app.clone(), w.clone(), base.clone(), info.is_some());
    match tauri::async_runtime::spawn_blocking(move || ensure_device(&a, &ww, &b, online)).await {
        Ok(Ok(_)) => {}
        Ok(Err(e)) => eprintln!("device cookie for {base}: {e}"),
        Err(e) => eprintln!("device cookie for {base}: {e}"),
    }
    app.state::<update::Updates>()
        .set_min_app(info.as_ref().and_then(|i| i.min_app.clone()));
    {
        let sh = shell(&app);
        let mut list = sh.servers.lock().unwrap();
        list.use_server(base.as_str(), info.map(|i| i.version));
        list.save(&sh.file).map_err(fail)?;
    }
    grant(&app, &servers::origin(&base)).map_err(fail)?;
    w.navigate(base).map_err(|e| fail(e.to_string()))?;
    #[cfg(target_os = "android")]
    ask_notifications(&app);
    Ok(())
}

/// Android 13+: an app that targets them must ask for the notifications itself (POST_NOTIFICATIONS), otherwise the
/// system drops them without a word. Asked once, while the app is in front (connecting); after a no the person
/// turns them on in the system settings (Settings → Notifications says so).
#[cfg(target_os = "android")]
fn ask_notifications(app: &AppHandle) {
    use tauri::plugin::PermissionState;
    let a = app.clone();
    tauri::async_runtime::spawn_blocking(move || {
        if matches!(a.notification().permission_state(), Ok(PermissionState::Prompt)) {
            let _ = a.notification().request_permission();
        }
    });
}

/// The webview's cookies of the server (desktop: the webview's own store).
#[cfg(desktop)]
struct WebJar(WebviewWindow);

#[cfg(desktop)]
impl device::Jar for WebJar {
    // All the cookies, filtered here: wry's cookies_for_url compares Url::domain(), which is None for an IP address
    // (http://192.168.1.20:8080), so it would never find the cookie of a server on the local network.
    fn get(&self, base: &Url) -> Option<String> {
        let host = base.host_str()?;
        self.0
            .cookies()
            .ok()?
            .into_iter()
            .find(|c| c.name() == device::COOKIE && c.domain().map(|d| d.trim_start_matches('.')) == Some(host))
            .map(|c| c.value().to_string())
    }

    fn set(&self, base: &Url, secret: &str) -> Result<(), String> {
        self.0
            .set_cookie(device::cookie_for(base, secret))
            .map_err(|e| e.to_string())
    }
}

/// The device secret of this install for the server (device.rs). online: the server answered its check, so it is
/// asked about the device too. Blocking (the keychain, the requests, the webview's cookie store): not on the main
/// thread.
fn ensure_device(app: &AppHandle, w: &WebviewWindow, base: &Url, online: bool) -> Result<device::Outcome, String> {
    let remote = device::Remote::new(base);
    let pairing: Option<&dyn device::Pairing> = if online { Some(&remote) } else { None };
    #[cfg(desktop)]
    {
        let marks = app
            .path()
            .app_config_dir()
            .map_err(|e| e.to_string())?
            .join("devices.json");
        device::ensure(base, &device::Keychain::new(marks), &WebJar(w.clone()), pairing)
    }
    #[cfg(target_os = "android")]
    {
        let _ = w;
        let a = mobile::android(app);
        device::ensure(base, &*a, &*a, pairing)
    }
    #[cfg(target_os = "ios")]
    {
        let _ = (app, w, pairing);
        Ok(device::Outcome::Nothing)
    }
}

#[tauri::command]
fn forget(app: AppHandle, url: String) -> Result<Servers, String> {
    let sh = shell(&app);
    let mut list = sh.servers.lock().unwrap();
    list.forget(&url);
    list.save(&sh.file)?;
    Ok(list.clone())
}

// ---------- commands of the server's UI (granted to its origin) ----------

#[derive(Serialize)]
struct Info {
    version: &'static str,
    platform: &'static str,
    folders: bool, // whole folders can be chosen (desktop)
    shares: bool,  // this computer can serve connected folders (desktop)
    agents: bool,  // the agents' runner (desktop)
    updates: bool, // the update_* commands (the dialog, the channel and Check now in Settings → App)
    host: String,  // this computer's name, as the server shows it
}

#[tauri::command]
fn info() -> Info {
    Info {
        version: VERSION,
        platform: std::env::consts::OS,
        folders: cfg!(desktop),
        shares: cfg!(desktop),
        agents: cfg!(desktop),
        updates: true,
        #[cfg(desktop)]
        host: computer::host_name(),
        #[cfg(mobile)]
        host: String::new(),
    }
}

/// A system notification for one of the app's (public/js/notifiche.js); id: the Organizer notification, opened by
/// a click on it.
#[tauri::command]
fn notify(app: AppHandle, title: String, body: Option<String>, id: Option<i64>) -> Result<(), String> {
    let cut = |s: &str, n: usize| s.chars().take(n).collect::<String>();
    let note = NEXT_NOTE.fetch_add(1, Ordering::Relaxed);
    if let Some(id) = id {
        shell(&app).notes.lock().unwrap().insert(note, id);
    }
    let mut n = app.notification().builder().id(note).title(cut(&title, 200));
    if let Some(b) = body.filter(|b| !b.is_empty()) {
        n = n.body(cut(&b, 400));
    }
    n.show().map_err(|e| e.to_string())
}

#[tauri::command]
async fn pick_folder(app: AppHandle, window: WebviewWindow) -> Result<Option<folders::Tree>, String> {
    #[cfg(desktop)]
    {
        use tauri_plugin_dialog::DialogExt;
        let Some(picked) = app.dialog().file().set_parent(&window).blocking_pick_folder() else {
            return Ok(None);
        };
        let path = picked.into_path().map_err(|e| e.to_string())?;
        let id = {
            let sh = shell(&app);
            let mut roots = sh.roots.lock().unwrap();
            roots.push(path.clone());
            roots.len() - 1
        };
        tauri::async_runtime::spawn_blocking(move || folders::walk(&path, id))
            .await
            .map_err(|e| e.to_string())?
            .map(Some)
    }
    #[cfg(mobile)]
    {
        let _ = (app, window);
        Err("Not available on this device".into())
    }
}

/// A piece of a file of a chosen folder (up to folders::CHUNK bytes from offset), as raw bytes; with b64 as a base64
/// string. Raw bytes are the fastest through the IPC's custom protocol (ipc://localhost), but when the page's
/// Content-Security-Policy does not allow connecting there Tauri falls back to postMessage, where raw bytes travel
/// as a JSON array of numbers: base64 is ~10 times faster there (measured: 8 MB in 0.35 s against ~3 s), and
/// native.js always asks for it, since Organizer's CSP (connect-src 'self') blocks ipc://localhost.
#[tauri::command]
async fn read_file(
    app: AppHandle,
    root: usize,
    rel: String,
    offset: u64,
    b64: Option<bool>,
) -> Result<Response, String> {
    let base = shell(&app)
        .roots
        .lock()
        .unwrap()
        .get(root)
        .cloned()
        .ok_or("Folder not chosen")?;
    let bytes = tauri::async_runtime::spawn_blocking(move || {
        folders::resolve(&base, &rel).and_then(|p| folders::read_chunk(&p, offset))
    })
    .await
    .map_err(|e| e.to_string())??;
    Ok(if b64.unwrap_or(false) {
        use base64::Engine;
        let text = base64::engine::general_purpose::STANDARD.encode(bytes);
        Response::new(tauri::ipc::InvokeResponseBody::Json(
            serde_json::to_string(&text).unwrap(),
        ))
    } else {
        Response::new(bytes)
    })
}

#[tauri::command]
fn change_server(app: AppHandle) {
    go_to_picker(&app);
}

// ---------- this computer's connected folders (desktop): the card in Settings → App (native.js) ----------
// They act on the current server's account only: a server's page can only turn on, read and change its own. The
// commands are async, so the keychain (which may ask the person) never holds up the window.

#[cfg(desktop)]
fn sharing(app: &AppHandle) -> std::sync::Arc<computer::Sharing> {
    app.state::<std::sync::Arc<computer::Sharing>>().inner().clone()
}

#[cfg(desktop)]
fn keychain(app: &AppHandle) -> computer::Keychain {
    computer::Keychain {
        service: app.config().identifier.clone(),
    }
}

fn server_key(app: &AppHandle) -> Result<String, String> {
    current_server(app)
        .map(|u| u.to_string())
        .ok_or_else(|| "No server".to_string())
}

#[cfg(mobile)]
const NOT_HERE: &str = "Not available on this device";

#[tauri::command]
async fn shares(app: AppHandle) -> Result<serde_json::Value, String> {
    let server = server_key(&app)?;
    #[cfg(desktop)]
    return serde_json::to_value(sharing(&app).status(&server)).map_err(|e| e.to_string());
    #[cfg(mobile)]
    {
        let _ = server;
        Err(NOT_HERE.into())
    }
}

/// Turned on: the token the page has just made with its session goes into the keychain, and the folders are
/// served from now on.
#[tauri::command]
async fn shares_on(
    app: AppHandle,
    token: String,
    token_id: Option<i64>,
    user: String,
) -> Result<serde_json::Value, String> {
    let server = server_key(&app)?;
    #[cfg(desktop)]
    {
        if !token.starts_with("org_") {
            return Err("Not a token".into());
        }
        let (k, s, t) = (keychain(&app), server.clone(), token.clone());
        tauri::async_runtime::spawn_blocking(move || k.set(&s, &t))
            .await
            .map_err(|e| e.to_string())??;
        let sh = sharing(&app);
        sh.enable(&server, &user, token, token_id)?;
        serde_json::to_value(sh.status(&server)).map_err(|e| e.to_string())
    }
    #[cfg(mobile)]
    {
        let _ = (server, token, token_id, user);
        Err(NOT_HERE.into())
    }
}

/// Turned off: the connections close and the token leaves the keychain. The token's id, for the page to revoke it
/// with its session.
#[tauri::command]
async fn shares_off(app: AppHandle) -> Result<Option<i64>, String> {
    let server = server_key(&app)?;
    #[cfg(desktop)]
    {
        let id = sharing(&app).disable(&server)?;
        let (k, s) = (keychain(&app), server);
        tauri::async_runtime::spawn_blocking(move || k.delete(&s))
            .await
            .map_err(|e| e.to_string())??;
        Ok(id)
    }
    #[cfg(mobile)]
    {
        let _ = server;
        Err(NOT_HERE.into())
    }
}

#[tauri::command]
async fn shares_disconnect(app: AppHandle, id: i64) -> Result<serde_json::Value, String> {
    let server = server_key(&app)?;
    #[cfg(desktop)]
    {
        let sh = sharing(&app);
        sh.disconnect(&server, id).await?;
        serde_json::to_value(sh.status(&server)).map_err(|e| e.to_string())
    }
    #[cfg(mobile)]
    {
        let _ = (server, id);
        Err(NOT_HERE.into())
    }
}

/// The folders the CLI of 0.35 (`org files run`) has here for this server move to the app (same folders, same ids).
#[tauri::command]
async fn shares_take_cli(app: AppHandle) -> Result<usize, String> {
    let server = server_key(&app)?;
    #[cfg(desktop)]
    return sharing(&app).take_cli(&server);
    #[cfg(mobile)]
    {
        let _ = server;
        Err(NOT_HERE.into())
    }
}

/// Shows a connected folder in the file manager: its path stays here, the page only says which one.
#[tauri::command]
async fn shares_reveal(app: AppHandle, id: i64) -> Result<(), String> {
    let server = server_key(&app)?;
    #[cfg(desktop)]
    {
        let p = sharing(&app).path_of(&server, id).ok_or("Folder not found")?;
        app.opener().reveal_item_in_dir(p).map_err(|e| e.to_string())
    }
    #[cfg(mobile)]
    {
        let _ = (server, id);
        Err(NOT_HERE.into())
    }
}

// ---------- the agents' runner (desktop): the card "Agents on this computer" in Settings → App (native.js) ----------
// Like the folders' commands they act on the current server's account only. Whatever changes what runs here is
// confirmed by the person in a dialog of the app (runner::Runner::change): a server's page cannot make this computer
// run something on its own. The blocking parts (keychain, dialog, the login shell's PATH) run off the async threads.

#[cfg(desktop)]
fn agents_runner(app: &AppHandle) -> std::sync::Arc<runner::Runner> {
    app.state::<std::sync::Arc<runner::Runner>>().inner().clone()
}

/// Runs f(runner, server) on a blocking thread: the answer, or the error as text.
async fn on_runner<T: Send + 'static>(
    app: &AppHandle,
    #[cfg_attr(mobile, allow(unused_variables))] f: impl FnOnce(&runner_api::R, &str) -> Result<T, String> + Send + 'static,
) -> Result<T, String> {
    let server = server_key(app)?;
    #[cfg(desktop)]
    {
        let r = agents_runner(app);
        tauri::async_runtime::spawn_blocking(move || f(&r, &server))
            .await
            .map_err(|e| e.to_string())?
    }
    #[cfg(mobile)]
    {
        let _ = server;
        Err(NOT_HERE.into())
    }
}

/// The runner's type, or a stand-in where there is none (phones: every command answers NOT_HERE).
mod runner_api {
    #[cfg(desktop)]
    pub type R = std::sync::Arc<crate::runner::Runner>;
    #[cfg(mobile)]
    pub type R = ();
}

#[cfg(desktop)]
fn runner_status(r: &runner_api::R, server: &str) -> Result<serde_json::Value, String> {
    serde_json::to_value(r.status(server)).map_err(|e| e.to_string())
}
#[cfg(mobile)]
fn runner_status(_: &runner_api::R, _: &str) -> Result<serde_json::Value, String> {
    Err(NOT_HERE.into())
}

#[tauri::command]
async fn runner(app: AppHandle) -> Result<serde_json::Value, String> {
    on_runner(&app, runner_status).await
}

/// Turned on: the owner's token the page has just made with its session goes into the keychain, and the runner
/// starts looking for work.
#[tauri::command]
async fn runner_on(
    app: AppHandle,
    token: String,
    token_id: Option<i64>,
    user: String,
) -> Result<serde_json::Value, String> {
    on_runner(&app, move |r, s| {
        #[cfg(desktop)]
        r.enable(s, &user, token, token_id)?;
        #[cfg(mobile)]
        let _ = (&user, token, token_id);
        runner_status(r, s)
    })
    .await
}

/// Turned off: runs cancelled, tokens out of the keychain. Their ids, for the page to revoke them with its session:
/// {person, agents: [{agent, token}]}.
#[tauri::command]
async fn runner_off(app: AppHandle) -> Result<serde_json::Value, String> {
    on_runner(&app, |r, s| {
        #[cfg(desktop)]
        {
            let (person, agents) = r.disable(s)?;
            Ok(serde_json::json!({
                "person": person,
                "agents": agents.iter().map(|(a, t)| serde_json::json!({ "agent": a, "token": t })).collect::<Vec<_>>(),
            }))
        }
        #[cfg(mobile)]
        runner_status(r, s)
    })
    .await
}

/// An agent changed here (on, off, its settings, its token): {revoke: the token id to revoke, status}.
#[tauri::command]
async fn runner_agent(app: AppHandle, change: serde_json::Value) -> Result<serde_json::Value, String> {
    on_runner(&app, move |r, s| {
        #[cfg(desktop)]
        {
            let ch: runner::Change = serde_json::from_value(change).map_err(|e| e.to_string())?;
            let revoke = r.change(s, ch)?;
            Ok(serde_json::json!({ "revoke": revoke, "status": runner_status(r, s)? }))
        }
        #[cfg(mobile)]
        {
            let _ = change;
            runner_status(r, s)
        }
    })
    .await
}

/// The working folder (extra: one more folder) chosen in the system's dialog: the page never gives a path.
#[tauri::command]
async fn runner_folder(
    app: AppHandle,
    window: WebviewWindow,
    id: i64,
    extra: bool,
) -> Result<serde_json::Value, String> {
    let a = app.clone();
    on_runner(&app, move |r, s| {
        #[cfg(desktop)]
        {
            use tauri_plugin_dialog::DialogExt;
            if let Some(p) = a
                .dialog()
                .file()
                .set_parent(&window)
                .blocking_pick_folder()
                .and_then(|f| f.into_path().ok())
            {
                r.add_folder(s, id, &p, extra)?;
            }
        }
        #[cfg(mobile)]
        let _ = (a, window, id, extra);
        runner_status(r, s)
    })
    .await
}

/// A folder left out (0: the working one, back to the home folder; 1…: the others).
#[tauri::command]
async fn runner_folder_remove(app: AppHandle, id: i64, index: usize) -> Result<serde_json::Value, String> {
    on_runner(&app, move |r, s| {
        #[cfg(desktop)]
        r.remove_folder(s, id, index)?;
        #[cfg(mobile)]
        let _ = (id, index);
        runner_status(r, s)
    })
    .await
}

/// The 0.34 settings of the owner's agents (GET api/agents/runner/import, read by the page): the agents imported.
#[tauri::command]
async fn runner_import(app: AppHandle, agents: Vec<serde_json::Value>) -> Result<Vec<i64>, String> {
    on_runner(&app, move |r, s| {
        #[cfg(desktop)]
        return r.import(s, &agents);
        #[cfg(mobile)]
        {
            let _ = (r, s, agents);
            Err(NOT_HERE.into())
        }
    })
    .await
}

/// Looks for work now (after Run now).
#[tauri::command]
async fn runner_poke(app: AppHandle) -> Result<(), String> {
    on_runner(&app, |r, s| {
        #[cfg(desktop)]
        r.poke(s);
        #[cfg(mobile)]
        let _ = (r, s);
        Ok(())
    })
    .await
}

/// Stops an agent's run in progress (it ends as an error, "cancelled").
#[tauri::command]
async fn runner_cancel(app: AppHandle, id: i64) -> Result<(), String> {
    on_runner(&app, move |r, s| {
        #[cfg(desktop)]
        r.cancel(s, id, "cancelled from the Organizer app");
        #[cfg(mobile)]
        let _ = (r, s, id);
        Ok(())
    })
    .await
}

/// What the person allows to run on this computer: a dialog of the app itself, not of the page.
#[cfg(desktop)]
fn confirm_run(app: &AppHandle, text: &str) -> bool {
    use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};
    app.dialog()
        .message(text)
        .title(t("Agents on this computer", "Agenti su questo computer"))
        .kind(MessageDialogKind::Warning)
        .buttons(MessageDialogButtons::OkCancelCustom(
            t("Allow", "Consenti").into(),
            t("Cancel", "Annulla").into(),
        ))
        .blocking_show()
}

/// At the start: the runner, and the servers it works for (their tokens from the keychain).
#[cfg(desktop)]
fn start_runner(app: &tauri::App) -> tauri::Result<()> {
    let h = app.handle().clone();
    let confirm: runner::Confirm = std::sync::Arc::new(move |text: &str| confirm_run(&h, text));
    let r = runner::Runner::new(
        tauri::async_runtime::handle().inner().clone(),
        app.path().app_config_dir()?.join("agents.json"),
        computer::host_name(),
        if italian() { "it" } else { "en" },
        std::sync::Arc::new(runner::Keychain {
            service: runner::SERVICE.into(),
        }),
        Some(confirm),
    );
    app.manage(r.clone());
    tauri::async_runtime::spawn_blocking(move || {
        runner::remove_stale_runs();
        for server in r.enabled_servers() {
            r.resume(&server);
        }
    });
    Ok(())
}

// ---------- app updates (update.rs): the dialog and Settings → App (native.js) ----------

#[tauri::command]
fn update_status(app: AppHandle) -> update::Status {
    app.state::<update::Updates>().status()
}

/// Check now (Settings → App).
#[tauri::command]
async fn update_check(app: AppHandle) -> update::Status {
    update::check(&app).await
}

/// Update: the progress is in update_status while it runs. On the desktop the app restarts at the end.
#[tauri::command]
async fn update_install(app: AppHandle) -> Result<update::Status, String> {
    update::install(&app).await
}

/// Later: asked again at the next start, or in 24 hours.
#[tauri::command]
fn update_later(app: AppHandle) -> update::Status {
    let u = app.state::<update::Updates>();
    u.later();
    u.status()
}

#[tauri::command]
async fn update_channel(app: AppHandle, channel: update::Channel) -> Result<update::Status, String> {
    app.state::<update::Updates>().set_channel(channel)?;
    Ok(update::check(&app).await)
}

/// The folder dialog for "Connect a folder" (asked by the server, on this computer's screen). Not attached to the
/// window, which may be hidden: the system's panel floats above the other apps, like the CLI's.
#[cfg(desktop)]
fn pick_for_server(app: &AppHandle, p: &computer::PickPrompt) -> Option<PathBuf> {
    use tauri_plugin_dialog::DialogExt;
    let text = if p.write {
        t(
            "Folder to connect to Organizer, workspace \"{ws}\". Only {user} sees it until it is shared; files can be added, never changed or deleted.",
            "Cartella da collegare a Organizer, workspace \"{ws}\". La vede solo {user} finché non viene condivisa; si possono aggiungere file, mai modificarli o eliminarli.",
        )
    } else {
        t(
            "Folder to connect to Organizer, workspace \"{ws}\", read only. Only {user} sees it until it is shared.",
            "Cartella da collegare a Organizer, workspace \"{ws}\", in sola lettura. La vede solo {user} finché non viene condivisa.",
        )
    };
    let text = text.replace("{ws}", &p.workspace).replace("{user}", &p.user);
    app.dialog()
        .file()
        .set_title(text)
        .set_can_create_directories(true)
        .blocking_pick_folder()
        .and_then(|f| f.into_path().ok())
}

/// At the start: the servers this computer shares folders with, each with its token from the keychain.
#[cfg(desktop)]
fn start_sharing(app: &tauri::App) -> tauri::Result<()> {
    let h = app.handle().clone();
    let picker: computer::Picker = std::sync::Arc::new(move |p: &computer::PickPrompt| pick_for_server(&h, p));
    let sh = computer::Sharing::new(
        tauri::async_runtime::handle().inner().clone(),
        app.path().app_config_dir()?.join("folders.json"),
        computer::host_name(),
        if italian() { "it" } else { "en" },
        Some(picker),
    );
    app.manage(sh.clone());
    let k = keychain(app.handle());
    tauri::async_runtime::spawn_blocking(move || {
        for server in sh.enabled_servers() {
            match k.get(&server) {
                Ok(token) => sh.start(&server, token),
                Err(e) => sh.set_error(
                    &server,
                    format!("The token is not in the keychain ({e}): turn sharing off and on again"),
                ),
            }
        }
    });
    Ok(())
}

// ---------- the app ----------

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    let builder = tauri::Builder::default();
    // Desktop: one instance only (a second launch, or an organizer:// link, brings the open window forward), the
    // window's size and place kept, the folder dialog.
    #[cfg(desktop)]
    let builder = builder
        .plugin(tauri_plugin_single_instance::init(|app, _argv, _cwd| show_main(app)))
        .plugin(
            tauri_plugin_window_state::Builder::default()
                // Not whether it was visible: closed on macOS it is only hidden, and it would start hidden.
                .with_state_flags(
                    tauri_plugin_window_state::StateFlags::all() - tauri_plugin_window_state::StateFlags::VISIBLE,
                )
                .with_filter(|label| label == MAIN)
                .build(),
        )
        .plugin(tauri_plugin_dialog::init());
    #[cfg(target_os = "android")]
    let builder = builder.plugin(mobile::init());
    builder
        .plugin(tauri_plugin_deep_link::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_updater::Builder::new().build())
        .invoke_handler(tauri::generate_handler![
            servers,
            connect,
            forget,
            info,
            notify,
            pick_folder,
            read_file,
            change_server,
            shares,
            shares_on,
            shares_off,
            shares_disconnect,
            shares_take_cli,
            shares_reveal,
            runner,
            runner_on,
            runner_off,
            runner_agent,
            runner_folder,
            runner_folder_remove,
            runner_import,
            runner_poke,
            runner_cancel,
            update_status,
            update_check,
            update_install,
            update_later,
            update_channel
        ])
        .setup(|app| {
            let config = app.path().app_config_dir()?;
            app.manage(update::Updates::new(config.join("updates.json")));
            let file = config.join("servers.json");
            let list = Servers::load(&file);
            app.manage(Shell {
                file,
                servers: Mutex::new(list),
                granted: Mutex::new(HashSet::new()),
                roots: Mutex::new(vec![]),
                notes: Mutex::new(HashMap::new()),
            });
            let handle = app.handle().clone();
            // The window starts on the picker page, which connects to the current server by itself (servers, then
            // connect: the check, the permissions, the navigation).
            main_window(&handle)?;
            #[cfg(desktop)]
            menu(&handle)?;
            #[cfg(desktop)]
            start_sharing(app)?;
            #[cfg(desktop)]
            start_runner(app)?;
            update::schedule(&handle);

            // A click on a system notification: the window comes forward on what it is about.
            let h = handle.clone();
            app.notification().on_action(move |ev| {
                if ev.action_id() != "tap" {
                    return;
                }
                show_main(&h);
                let id = ev
                    .notification()
                    .and_then(|n| shell(&h).notes.lock().unwrap().get(&n.id()).copied());
                let on_server = h
                    .get_webview_window(MAIN)
                    .and_then(|w| w.url().ok())
                    .is_some_and(|u| current_server(&h).is_some_and(|s| same_origin(&s, &u)));
                if let (Some(id), true) = (id, on_server) {
                    // #/n/ID: the route the push notifications open too (notifiche.js viewNotification).
                    let _ = h
                        .get_webview_window(MAIN)
                        .unwrap()
                        .eval(format!("location.hash = '#/n/{id}'"));
                }
            })?;

            // organizer:// is reserved for later: for now a link only opens (or brings forward) the app.
            use tauri_plugin_deep_link::DeepLinkExt;
            #[cfg(any(windows, target_os = "linux"))]
            let _ = app.deep_link().register_all(); // macOS and the installers register it from the bundle
            let h = handle.clone();
            app.deep_link().on_open_url(move |_| show_main(&h));
            Ok(())
        })
        .on_window_event(|w, ev| {
            // macOS: closing the window hides it, like the other Mac apps; the app stays connected (notifications
            // keep arriving) until ⌘Q, and the Dock icon brings it back.
            #[cfg(target_os = "macos")]
            if let tauri::WindowEvent::CloseRequested { api, .. } = ev {
                if w.label() == MAIN {
                    api.prevent_close();
                    let _ = w.hide();
                }
            }
            let _ = (w, ev);
        })
        .build(tauri::generate_context!())
        .expect("error while building the app")
        .run(|app, ev| {
            #[cfg(target_os = "macos")]
            if let tauri::RunEvent::Reopen { .. } = ev {
                show_main(app);
            }
            // Quitting: the agents' runs in progress stop and are ended on the server ("cancelled"), a few seconds
            // at most.
            #[cfg(desktop)]
            if let tauri::RunEvent::Exit = ev {
                let r = agents_runner(app);
                tauri::async_runtime::block_on(r.shutdown(std::time::Duration::from_secs(5)));
            }
            let _ = (app, ev);
        });
}
