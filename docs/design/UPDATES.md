# App updates — design

Status: decided 2026-12-18, for the Tauri apps (`native/`).

## What needs an update

The app's window loads the UI from the person's own server: every server release reaches the app at once, like the
browser. An app update is needed only when the native part changes (connected folders, the agents' runner,
notifications, the shell itself): rarer, but it must be easy.

## Where releases come from

**GitHub Releases, built by GitHub Actions.** Pushing a tag `vX.Y.Z` (or `vX.Y.Z-rc.N`) runs a workflow that builds
macOS (arm64 + x86_64 or universal), Linux (deb, rpm, AppImage), Windows (msi/nsis) and Android (APK), signs the
updater artifacts and publishes a release with a `latest.json` manifest per channel. This also gives the Linux and
Windows builds that cannot be made on the owner's Mac.

- Desktop: Tauri's updater plugin; artifacts signed with the updater key (minisign). The private key lives only in the
  repository's Actions secrets (`TAURI_SIGNING_PRIVATE_KEY`, its password) and in a backup the owner keeps; the public
  key is in `tauri.conf.json`.
- Android: the APK of the release. Its signing key: **later** (owner's choice, 2026-12-18) — until then APKs are signed
  with the debug key, and moving to the release key will need one uninstall on each phone.
- macOS: signed with the app's own self-signed certificate (`~/.organizer-keys/macos-signing.p12`, in the Actions
  secrets), always the same, so the keychain keeps trusting the app across updates. Not notarized (it would need an
  Apple Developer account): the first open of a downloaded app needs System Settings → Privacy & Security → Open
  anyway; updates through the app do not.

## Channels

A setting in the app: **Channel — stable / preview**, default stable. Stable sees only versions without `-rc`;
preview sees rc versions too. Two manifests: `latest.json` (stable) and `latest-preview.json`.

## In the app

- At start and every 6 hours: fetch the manifest of the chosen channel; if newer than the app, show a dialog in the
  window (not a system notification): version, what's new (the release notes, from CHANGELOG.md), **Update** /
  **Later** (Later: asked again at the next start, or after 24 hours).
- Desktop: Update downloads with progress, verifies the signature, installs, restarts.
- Android: Update downloads the APK and opens the system installer (permission `REQUEST_INSTALL_PACKAGES`); Android
  asks the person to confirm.
- iOS: through the App Store / TestFlight, later.
- Settings → App: current version, channel, **Check now**.

## Server ↔ app compatibility

`GET /api/info` gains `minApp` (the oldest app version the server works with) and the app reports its version in a
header (`X-Organizer-App`). An app older than `minApp` shows *update required* instead of *available*: the server keeps
working in the browser in the meantime.
