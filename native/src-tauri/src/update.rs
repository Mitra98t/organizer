// App updates (docs/design/UPDATES.md). The UI comes from the server, so a server release reaches the app at once; an
// app release is needed only when the native part changes. Releases are built by GitHub Actions
// (.github/workflows/release.yml) and published on GitHub Releases, with a manifest per channel in the release
// `updater`: latest.json (stable: versions without -rc) and latest-preview.json (rc versions too).
//
// - At the start and every 6 hours the manifest of the chosen channel is read (Tauri's updater plugin). A newer
//   version: the page shows a dialog in the window (native.js: version, what's new, Update / Later). Later: asked
//   again at the next start, or after 24 hours.
// - Desktop: Update downloads (with progress), checks the signature (minisign, the public key in tauri.conf.json;
//   the signature also binds the version, requireSignedVersion), installs and restarts.
// - Android: the same check and download of the release's APK (verified the same way), then the system installer,
//   which asks the person to confirm (src/mobile.rs).
// - The server's /api/info gives minApp, the oldest app it works with: an older app shows *update required*.
// The channel is kept in updates.json in the app's config folder.
use serde::{Deserialize, Serialize};
use std::{
    fs,
    path::PathBuf,
    sync::Mutex,
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tauri::{AppHandle, Manager, Url};

/// Where the releases are, for the person (the page links it when the app cannot update itself).
pub const RELEASES: &str = "https://github.com/Mitra98t/organizer/releases";
/// The release that holds the manifests (the release workflow replaces them at each tag).
const MANIFESTS: &str = "https://github.com/Mitra98t/organizer/releases/download/updater/";
pub const EVERY: Duration = Duration::from_secs(6 * 3600);
const LATER: Duration = Duration::from_secs(24 * 3600);

#[derive(Serialize, Deserialize, Clone, Copy, PartialEq, Eq, Debug, Default)]
#[serde(rename_all = "lowercase")]
pub enum Channel {
    #[default]
    Stable,
    Preview,
}

impl Channel {
    pub fn manifest(self) -> Url {
        let file = match self {
            Channel::Stable => "latest.json",
            Channel::Preview => "latest-preview.json",
        };
        Url::parse(MANIFESTS).unwrap().join(file).unwrap()
    }
}

#[derive(Serialize, Deserialize, Default, Debug, PartialEq)]
struct Settings {
    #[serde(default)]
    channel: Channel,
}

/// A release newer than the app, as the manifest says.
#[derive(Serialize, Clone, Debug, PartialEq)]
pub struct Release {
    pub version: String,
    pub notes: String, // the tag's section of CHANGELOG.md
    pub date: Option<String>,
}

#[derive(Serialize, Clone, Copy, Debug, Default)]
pub struct Progress {
    pub done: u64,
    pub total: Option<u64>,
}

/// What the page shows (native.js): the dialog, the progress, the card in Settings → App.
#[derive(Serialize, Clone, Debug)]
#[serde(rename_all = "camelCase")]
pub struct Status {
    pub version: &'static str,
    pub channel: Channel,
    /// This build can install an update by itself (desktop, Android).
    pub can_install: bool,
    pub checking: bool,
    pub checked_at: Option<u64>, // ms since the epoch
    pub error: Option<String>,
    pub available: Option<Release>,
    /// The current server's minApp, and whether this app is older (update required).
    pub min_app: Option<String>,
    pub required: bool,
    /// Show the dialog now: an update not put off with Later, or required.
    pub prompt: bool,
    /// While updating: "download", "install" (desktop: then the app restarts), "installer" (Android: the system's
    /// installer is open), "permission" (Android: allow the app to install apps first).
    pub phase: Option<&'static str>,
    pub progress: Option<Progress>,
    pub releases: &'static str,
}

#[derive(Default)]
struct Inner {
    settings: Settings,
    checking: bool,
    checked_at: Option<u64>,
    error: Option<String>,
    update: Option<tauri_plugin_updater::Update>,
    min_app: Option<String>,
    later_until: Option<u64>, // only for this run: the next start asks again
    phase: Option<&'static str>,
    progress: Option<Progress>,
}

pub struct Updates {
    file: PathBuf,
    inner: Mutex<Inner>,
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

/// remote is newer than current (semver: 0.35.0-rc.2 < 0.35.0-rc.10 < 0.35.0). Not a version: false.
pub fn newer(remote: &str, current: &str) -> bool {
    match (semver::Version::parse(remote), semver::Version::parse(current)) {
        (Ok(r), Ok(c)) => r > c,
        _ => false,
    }
}

/// Whether the dialog shows: always when required, otherwise for an update not put off, never while updating.
fn prompt(required: bool, available: bool, later_until: Option<u64>, updating: bool, now: u64) -> bool {
    !updating && (required || (available && later_until.is_none_or(|t| now >= t)))
}

fn release_of(u: &tauri_plugin_updater::Update) -> Release {
    Release {
        version: u.version.clone(),
        notes: u.body.clone().unwrap_or_default(),
        date: u.date.map(|d| d.date().to_string()),
    }
}

impl Updates {
    pub fn new(file: PathBuf) -> Self {
        let settings = fs::read(&file)
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default();
        Updates {
            file,
            inner: Mutex::new(Inner {
                settings,
                ..Default::default()
            }),
        }
    }

    pub fn status(&self) -> Status {
        let i = self.inner.lock().unwrap();
        let available = i.update.as_ref().map(release_of);
        let required = i.min_app.as_deref().is_some_and(|min| newer(min, crate::VERSION));
        Status {
            version: crate::VERSION,
            channel: i.settings.channel,
            can_install: cfg!(any(desktop, target_os = "android")),
            checking: i.checking,
            checked_at: i.checked_at,
            error: i.error.clone(),
            prompt: prompt(
                required,
                available.is_some(),
                i.later_until,
                i.phase.is_some(),
                now_ms(),
            ),
            available,
            min_app: i.min_app.clone(),
            required,
            phase: i.phase,
            progress: i.progress,
            releases: RELEASES,
        }
    }

    /// The current server's minApp (from its /api/info), None for a server that does not say.
    pub fn set_min_app(&self, min: Option<String>) {
        self.inner.lock().unwrap().min_app = min.filter(|m| semver::Version::parse(m).is_ok());
    }

    /// A check starts (the channel to read), unless one is running or an update is being installed.
    fn begin_check(&self) -> Option<Channel> {
        let mut i = self.inner.lock().unwrap();
        if i.checking || i.phase.is_some() {
            return None;
        }
        i.checking = true;
        Some(i.settings.channel)
    }

    fn end_check(&self, found: Result<Option<tauri_plugin_updater::Update>, String>) {
        let mut i = self.inner.lock().unwrap();
        i.checking = false;
        i.checked_at = Some(now_ms());
        match found {
            Ok(u) => {
                i.update = u;
                i.error = None;
            }
            // A release without this platform yet (still building), GitHub unreachable…: said in the card, the
            // dialog stays as it was.
            Err(e) => i.error = Some(e),
        }
    }

    /// The update to install; on Android again after the installer or its permission (the person comes back).
    fn begin_install(&self) -> Result<tauri_plugin_updater::Update, String> {
        let mut i = self.inner.lock().unwrap();
        if matches!(i.phase, Some("download" | "install")) {
            return Err("Already updating".into());
        }
        let u = i.update.clone().ok_or("No update to install")?;
        i.phase = Some("download");
        i.progress = Some(Progress::default());
        i.error = None;
        Ok(u)
    }

    fn end_install(&self, result: Result<&'static str, String>) {
        let mut i = self.inner.lock().unwrap();
        match result {
            Ok(phase) => i.phase = Some(phase),
            Err(e) => {
                i.phase = None;
                i.progress = None;
                i.error = Some(e);
            }
        }
    }

    fn progress(&self, n: usize, total: Option<u64>) {
        let mut i = self.inner.lock().unwrap();
        let p = i.progress.get_or_insert_with(Progress::default);
        p.done += n as u64;
        p.total = total;
    }

    fn set_phase(&self, phase: &'static str) {
        self.inner.lock().unwrap().phase = Some(phase);
    }

    pub fn later(&self) {
        self.inner.lock().unwrap().later_until = Some(now_ms() + LATER.as_millis() as u64);
    }

    pub fn set_channel(&self, channel: Channel) -> Result<(), String> {
        let mut i = self.inner.lock().unwrap();
        i.settings.channel = channel;
        i.update = None; // the other channel's answer is of no use
        if let Some(dir) = self.file.parent() {
            fs::create_dir_all(dir).map_err(|e| e.to_string())?;
        }
        let tmp = self.file.with_extension("json.tmp");
        fs::write(&tmp, serde_json::to_vec_pretty(&i.settings).unwrap()).map_err(|e| e.to_string())?;
        fs::rename(&tmp, &self.file).map_err(|e| e.to_string())
    }
}

fn updates(app: &AppHandle) -> tauri::State<'_, Updates> {
    app.state::<Updates>()
}

/// Debug builds only: the manifests from another place (ORGANIZER_TEST_MANIFESTS=http://127.0.0.1:9000/, the
/// channel's file name added), to try the dialog and the install against a local test release (native/AUDIT.md).
/// Release builds always read GitHub's.
fn test_manifest(channel: Channel) -> Option<Url> {
    if !cfg!(debug_assertions) {
        return None;
    }
    let base = Url::parse(&std::env::var("ORGANIZER_TEST_MANIFESTS").ok()?).ok()?;
    base.join(channel.manifest().path_segments()?.next_back()?).ok()
}

/// The updater for the channel. On Android the manifest's entry is "android" (the release's universal APK): the
/// plugin downloads and verifies it as on the desktop, the system installer installs it.
fn updater(app: &AppHandle, channel: Channel) -> Result<tauri_plugin_updater::Updater, String> {
    use tauri_plugin_updater::UpdaterExt;
    let b = app
        .updater_builder()
        .endpoints(vec![test_manifest(channel).unwrap_or_else(|| channel.manifest())])
        .map_err(|e| e.to_string())?
        .timeout(Duration::from_secs(60));
    #[cfg(target_os = "android")]
    let b = b.target("android");
    b.build().map_err(|e| e.to_string())
}

/// Reads the manifest of the channel now (and the current server's minApp again). Then, if the dialog is due, tells
/// the page (native.js) to ask for the status.
pub async fn check(app: &AppHandle) -> Status {
    let Some(channel) = updates(app).begin_check() else {
        return updates(app).status();
    };
    let found = match updater(app, channel) {
        Ok(u) => u.check().await.map_err(|e| e.to_string()),
        Err(e) => Err(e),
    };
    // The server may have been updated since the app connected (a new minApp).
    if let Some(base) = crate::current_server(app) {
        if let Ok(Ok(info)) = tauri::async_runtime::spawn_blocking(move || crate::servers::check(&base)).await {
            updates(app).set_min_app(info.min_app);
        }
    }
    updates(app).end_check(found);
    let status = updates(app).status();
    if status.prompt {
        tell_page(app);
    }
    status
}

/// The page asks for the status again and shows the dialog (native.js listens to this). Only on the server's
/// page: the picker has no dialog.
pub fn tell_page(app: &AppHandle) {
    if let Some(w) = app.get_webview_window(crate::MAIN) {
        let on_server = w
            .url()
            .ok()
            .zip(crate::current_server(app))
            .is_some_and(|(u, s)| u.origin() == s.origin());
        if on_server {
            let _ = w.eval("window.__organizerUpdate && window.__organizerUpdate()");
        }
    }
}

/// At the start and every 6 hours.
pub fn schedule(app: &AppHandle) {
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        // Not in the way of the first connection to the server.
        tokio::time::sleep(Duration::from_secs(5)).await;
        loop {
            check(&app).await;
            tokio::time::sleep(EVERY).await;
        }
    });
}

/// Update: download (progress in the status), verify, then install and restart (desktop) or open the system
/// installer (Android). An error leaves the dialog as it was, with the error.
pub async fn install(app: &AppHandle) -> Result<Status, String> {
    let update = updates(app).begin_install()?;
    let result = run(app, &update).await;
    updates(app).end_install(result.clone());
    result.map(|_| updates(app).status())
}

#[cfg(desktop)]
async fn run(app: &AppHandle, update: &tauri_plugin_updater::Update) -> Result<&'static str, String> {
    let (a, b) = (app.clone(), app.clone());
    update
        .download_and_install(
            move |n, total| updates(&a).progress(n, total),
            move || updates(&b).set_phase("install"),
        )
        .await
        .map_err(|e| e.to_string())?;
    // Windows: the installer has already closed the app. macOS and Linux: the new version starts now.
    app.restart()
}

#[cfg(target_os = "android")]
async fn run(app: &AppHandle, update: &tauri_plugin_updater::Update) -> Result<&'static str, String> {
    let (a, b) = (app.clone(), app.clone());
    let bytes = update
        .download(
            move |n, total| updates(&a).progress(n, total),
            move || updates(&b).set_phase("install"),
        )
        .await
        .map_err(|e| e.to_string())?;
    let android = crate::mobile::android(app);
    let dir = android.cache_dir()?.join("updates");
    let _ = fs::remove_dir_all(&dir); // the APKs of earlier updates
    fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    let apk = dir.join(format!("organizer-{}.apk", update.version));
    fs::write(&apk, bytes).map_err(|e| e.to_string())?;
    Ok(match android.install_apk(&apk)?.as_str() {
        "permission" => "permission",
        _ => "installer",
    })
}

#[cfg(target_os = "ios")]
async fn run(_: &AppHandle, _: &tauri_plugin_updater::Update) -> Result<&'static str, String> {
    Err("Updates come from the App Store".into())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn compares_versions_as_semver() {
        assert!(newer("0.35.0", "0.35.0-rc.5"));
        assert!(newer("0.35.0-rc.10", "0.35.0-rc.5"));
        assert!(newer("0.36.0-rc.1", "0.35.0"));
        assert!(!newer("0.35.0-rc.5", "0.35.0-rc.5"));
        assert!(!newer("0.34.9", "0.35.0-rc.1"));
        assert!(!newer("v0.36", "0.35.0")); // not a version: never newer
    }

    #[test]
    fn the_dialog_shows_when_due() {
        let now = 1_000;
        assert!(prompt(false, true, None, false, now));
        assert!(!prompt(false, false, None, false, now));
        assert!(!prompt(false, true, Some(now + 1), false, now)); // Later, not yet 24 hours
        assert!(prompt(false, true, Some(now), false, now));
        assert!(prompt(true, false, Some(now + 1), false, now)); // required: Later does not hide it
        assert!(!prompt(true, true, None, true, now)); // already updating
    }

    #[test]
    fn manifests_per_channel() {
        assert_eq!(
            Channel::Stable.manifest().as_str(),
            "https://github.com/Mitra98t/organizer/releases/download/updater/latest.json"
        );
        assert!(Channel::Preview
            .manifest()
            .as_str()
            .ends_with("/updater/latest-preview.json"));
        assert_eq!(serde_json::to_string(&Channel::Preview).unwrap(), "\"preview\"");
    }

    #[test]
    fn keeps_the_channel() {
        let dir = std::env::temp_dir().join(format!("organizer-updates-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let file = dir.join("updates.json");
        let u = Updates::new(file.clone());
        assert_eq!(u.status().channel, Channel::Stable);
        u.set_channel(Channel::Preview).unwrap();
        assert_eq!(Updates::new(file).status().channel, Channel::Preview);
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn min_app_says_when_an_update_is_required() {
        let u = Updates::new(std::env::temp_dir().join("organizer-updates-none.json"));
        u.set_min_app(Some("999.0.0".into()));
        let s = u.status();
        assert!(s.required && s.prompt);
        u.set_min_app(Some("0.1.0".into()));
        assert!(!u.status().required);
        u.set_min_app(Some("not a version".into()));
        assert_eq!(u.status().min_app, None);
    }
}
