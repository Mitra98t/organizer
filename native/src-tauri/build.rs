// The app's own commands get permissions (allow-<command>) like the plugins' ones: with an app manifest Tauri checks
// them against the capabilities for every origin, the local picker page included, and nothing is allowed by default.
// The server's origin gets its permissions at runtime (see grant() in lib.rs), only once the user has chosen it.
const COMMANDS: &[&str] = &[
    // the local picker page (capabilities/picker.json)
    "servers",
    "connect",
    "forget",
    // the server's UI (public/js/native.js)
    "info",
    "notify",
    "pick_folder",
    "read_file",
    "change_server",
    // this computer's connected folders (desktop; refused on phones)
    "shares",
    "shares_on",
    "shares_off",
    "shares_disconnect",
    "shares_take_cli",
    "shares_reveal",
    // app updates: the dialog and the card in Settings → App
    "update_status",
    "update_check",
    "update_install",
    "update_later",
    "update_channel",
];

fn main() {
    tauri_build::try_build(
        tauri_build::Attributes::new().app_manifest(tauri_build::AppManifest::new().commands(COMMANDS)),
    )
    .expect("failed to run tauri-build");
}
