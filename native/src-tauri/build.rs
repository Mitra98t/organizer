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
    // the agents' runner (desktop; refused on phones)
    "runner",
    "runner_on",
    "runner_off",
    "runner_agent",
    "runner_folder",
    "runner_folder_remove",
    "runner_import",
    "runner_poke",
    "runner_cancel",
    // app updates: the dialog and the card in Settings → App
    "update_status",
    "update_check",
    "update_install",
    "update_later",
    "update_channel",
];

fn main() {
    // The app's version is the project's (package.json, the git tag's): tauri.conf.json points there for the bundles
    // (Android's versionName and versionCode too), and the Rust side gets the same as ORGANIZER_VERSION.
    // A VERSION file at the root, when there is one, says it (it will replace package.json), as the release tool
    // reads it (go/cmd/release-tool).
    let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
    let file = root.join("VERSION");
    let pkg = root.join("package.json");
    println!("cargo:rerun-if-changed={}", file.display());
    println!("cargo:rerun-if-changed={}", pkg.display());
    let version = match std::fs::read_to_string(&file) {
        Ok(v) => v.trim().to_string(),
        Err(_) => {
            let text = std::fs::read_to_string(&pkg).expect("VERSION or package.json");
            let json: serde_json::Value = serde_json::from_str(&text).expect("package.json is JSON");
            json["version"]
                .as_str()
                .expect("package.json has a version")
                .to_string()
        }
    };
    println!("cargo:rustc-env=ORGANIZER_VERSION={version}");
    tauri_build::try_build(
        tauri_build::Attributes::new().app_manifest(tauri_build::AppManifest::new().commands(COMMANDS)),
    )
    .expect("failed to run tauri-build");
}
