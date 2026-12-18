// Organizer as a native app: a window that shows the UI of the person's own Organizer server (so app and server never
// drift apart: the UI comes from the server at every start), plus what a browser cannot do, through Tauri's IPC.
//
// - The first time a bundled page (ui/index.html) asks for the server's address, checks it (GET api/info) and
//   remembers it with the others used before; then the window goes there. Cookies, the live events and the service
//   worker work as in the browser: the UI and the API have the same origin.
// - The native commands are granted at runtime to that server's origin only (grant()): no other site can call them,
//   and the window does not go to other sites (allowed()): their links open in the system browser.
mod folders;
mod servers;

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
    if current_server(app).is_some_and(|s| same_origin(&s, url)) {
        return true;
    }
    #[cfg(target_os = "android")]
    let _ = app.opener().open_url(url.as_str(), None::<&str>);
    false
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
        .permission("allow-change-server");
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
        .on_navigation(move |u| allowed(&a, u));
    #[cfg(desktop)]
    let builder = {
        let (b, c) = (app.clone(), app.clone());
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
                if let tauri::webview::DownloadEvent::Finished {
                    path: Some(p),
                    success: true,
                    ..
                } = ev
                {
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

/// Checks the server (unless force: e.g. offline, the UI can still open from the service worker's cache), remembers
/// it, grants it the native commands and takes the window there.
#[tauri::command]
async fn connect(app: AppHandle, url: String, force: bool) -> Result<(), Problem> {
    let base = servers::normalize(&url)?;
    let version = if force {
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
    {
        let sh = shell(&app);
        let mut list = sh.servers.lock().unwrap();
        list.use_server(base.as_str(), version);
        list.save(&sh.file).map_err(fail)?;
    }
    grant(&app, &servers::origin(&base)).map_err(fail)?;
    let w = app.get_webview_window(MAIN).ok_or_else(|| fail("no window".into()))?;
    w.navigate(base).map_err(|e| fail(e.to_string()))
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
}

#[tauri::command]
fn info() -> Info {
    Info {
        version: env!("CARGO_PKG_VERSION"),
        platform: std::env::consts::OS,
        folders: cfg!(desktop),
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
    builder
        .plugin(tauri_plugin_deep_link::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_opener::init())
        .invoke_handler(tauri::generate_handler![
            servers,
            connect,
            forget,
            info,
            notify,
            pick_folder,
            read_file,
            change_server
        ])
        .setup(|app| {
            let file = app.path().app_config_dir()?.join("servers.json");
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
            let _ = (app, ev);
        });
}
