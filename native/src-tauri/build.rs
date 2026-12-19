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
    // The app's version is the project's: the VERSION file at the root (the git tag's), which the Rust side gets as
    // ORGANIZER_VERSION. Tauri reads a version only as a literal in tauri.conf.json (the bundles, Android's
    // versionName and versionCode), and Cargo only as Cargo.toml's: both are copies written by
    // `go run ./cmd/release-tool set-version V` (from go/). A copy that differs stops the build here, so no app goes
    // out saying one version in its bundle and another to the server.
    let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
    let file = root.join("VERSION");
    println!("cargo:rerun-if-changed={}", file.display());
    println!("cargo:rerun-if-changed=tauri.conf.json");
    let version = std::fs::read_to_string(&file)
        .expect("VERSION at the repository's root")
        .trim()
        .to_string();
    let conf: serde_json::Value = serde_json::from_str(
        &std::fs::read_to_string("tauri.conf.json").expect("tauri.conf.json"),
    )
    .expect("tauri.conf.json is JSON");
    for (what, found) in [
        ("tauri.conf.json", conf["version"].as_str().unwrap_or("")),
        ("Cargo.toml", env!("CARGO_PKG_VERSION")),
    ] {
        assert!(
            found == version,
            "{what} says {found:?} but VERSION {version:?}: run `go run ./cmd/release-tool set-version {version}` in go/"
        );
    }
    println!("cargo:rustc-env=ORGANIZER_VERSION={version}");
    tauri_build::try_build(
        tauri_build::Attributes::new().app_manifest(tauri_build::AppManifest::new().commands(COMMANDS)),
    )
    .expect("failed to run tauri-build");
}
