// Android: what Tauri does not give, from the app's own Kotlin plugin (gen/android/app/src/main/java/io/github/
// mitra98t/organizer/OrganizerPlugin.kt), called from Rust only: the webview's device cookie (wry cannot set cookies
// on Android), the device secret encrypted with a key of the Android Keystore, and the system installer for an
// update's APK. The server's page cannot call these: they are not commands of the app.
use crate::device::{self, Jar, Secrets};
use serde::Deserialize;
use serde_json::json;
use std::path::PathBuf;
use tauri::{
    plugin::{Builder, PluginHandle, TauriPlugin},
    Manager, Runtime, Url, Wry,
};

pub struct Android(PluginHandle<Wry>);

pub fn init() -> TauriPlugin<Wry> {
    Builder::new("organizer")
        .setup(|app, api| {
            let handle = api.register_android_plugin("io.github.mitra98t.organizer", "OrganizerPlugin")?;
            app.manage(Android(handle));
            Ok(())
        })
        .build()
}

pub fn android<R: Runtime>(app: &impl Manager<R>) -> tauri::State<'_, Android> {
    app.state::<Android>()
}

#[derive(Deserialize, Default)]
struct Found {
    #[serde(default)]
    value: Option<String>,
}

#[derive(Deserialize)]
struct Path {
    path: String,
}

#[derive(Deserialize)]
struct Opened {
    opened: String,
}

impl Android {
    fn call<T: serde::de::DeserializeOwned>(&self, cmd: &str, args: serde_json::Value) -> Result<T, String> {
        self.0.run_mobile_plugin(cmd, args).map_err(|e| e.to_string())
    }

    /// The app's cache folder, where an update's APK is downloaded (the FileProvider shares it).
    pub fn cache_dir(&self) -> Result<PathBuf, String> {
        self.call::<Path>("cacheDir", json!({})).map(|p| PathBuf::from(p.path))
    }

    /// Opens the system installer on the APK: "installer", or "permission" when Android first asks to allow the
    /// app to install apps (its Settings page opens).
    pub fn install_apk(&self, path: &std::path::Path) -> Result<String, String> {
        self.call::<Opened>("installApk", json!({ "path": path.to_string_lossy() }))
            .map(|o| o.opened)
    }
}

impl Secrets for Android {
    fn get(&self, origin: &str) -> Result<Option<String>, String> {
        self.call::<Found>("secretGet", json!({ "key": origin }))
            .map(|v| v.value)
    }

    fn set(&self, origin: &str, secret: &str) -> Result<(), String> {
        self.call::<serde_json::Value>("secretSet", json!({ "key": origin, "value": secret }))
            .map(|_| ())
    }

    fn delete(&self, origin: &str) -> Result<(), String> {
        self.call::<serde_json::Value>("secretDelete", json!({ "key": origin }))
            .map(|_| ())
    }
}

impl Jar for Android {
    fn get(&self, base: &Url) -> Option<String> {
        self.call::<Found>("getCookie", json!({ "url": base.as_str(), "name": device::COOKIE }))
            .ok()
            .and_then(|v| v.value)
    }

    fn set(&self, base: &Url, secret: &str) -> Result<(), String> {
        self.call::<serde_json::Value>(
            "setCookie",
            json!({ "url": base.as_str(), "name": device::COOKIE, "line": device::set_cookie_line(base, secret) }),
        )
        .map(|_| ())
    }
}
