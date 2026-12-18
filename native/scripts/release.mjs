#!/usr/bin/env node
// The release workflow's helper (.github/workflows/release.yml), plain Node, no dependencies:
//
//   node native/scripts/release.mjs notes VERSION
//       the section of CHANGELOG.md for VERSION ("## 0.35.0-rc.5 — 2026-12-18" up to the next "## "), without its
//       title: the release's notes and the "what's new" of the app's update dialog
//   node native/scripts/release.mjs manifest --version V --tag T --repo OWNER/NAME --dir DIR [--date ISO]
//       the updater manifest (Tauri's latest.json format) of the artifacts in DIR: every file with a .sig next to
//       it becomes the entry of its platform, with the release's download URL and the signature
//   node native/scripts/release.mjs stamp VERSION
//       writes VERSION into native/src-tauri/Cargo.toml (the app's only version: tauri.conf.json has none), so the
//       app built from a tag is that tag's version
//
// Platforms (Tauri's updater picks "{os}-{arch}-{installer}" for the bundle it was installed from, then
// "{os}-{arch}"): the macOS universal .app.tar.gz serves darwin-aarch64 and darwin-x86_64; the AppImage
// linux-x86_64; .deb and .rpm their own; the NSIS -setup.exe windows-x86_64; .msi its own; the APK "android" (the
// app looks for that one on Android, src/update.rs).
import { readFileSync, readdirSync, existsSync, writeFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '../..');
const SEMVER = /^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/;

export function notesOf(changelog, version) {
  const lines = changelog.split('\n');
  const start = lines.findIndex(l => new RegExp(`^## v?${version.replace(/[.+-]/g, '\\$&')}(\\s|$)`).test(l));
  if (start < 0) return '';
  const end = lines.findIndex((l, i) => i > start && /^## /.test(l));
  return lines.slice(start + 1, end < 0 ? undefined : end).join('\n').trim();
}

// file name → the manifest's platform keys.
export function platformsOf(name) {
  if (name.endsWith('.app.tar.gz')) {
    if (/universal/i.test(name)) return ['darwin-aarch64', 'darwin-x86_64', 'darwin-aarch64-app', 'darwin-x86_64-app'];
    if (/x64|x86_64/i.test(name)) return ['darwin-x86_64', 'darwin-x86_64-app'];
    return ['darwin-aarch64', 'darwin-aarch64-app'];
  }
  const arch = /aarch64|arm64/i.test(name) ? 'aarch64' : 'x86_64';
  if (name.endsWith('.AppImage')) return [`linux-${arch}`, `linux-${arch}-appimage`];
  if (name.endsWith('.deb')) return [`linux-${arch}-deb`];
  if (name.endsWith('.rpm')) return [`linux-${arch}-rpm`];
  if (name.endsWith('-setup.exe')) return [`windows-${arch}`, `windows-${arch}-nsis`];
  if (name.endsWith('.msi')) return [`windows-${arch}-msi`];
  if (name.endsWith('.apk')) return ['android'];
  return [];
}

export function manifest({ version, tag, repo, dir, date = new Date().toISOString(), notes = '' }) {
  if (!SEMVER.test(version)) throw new Error(`not a semver version: ${version}`);
  const platforms = {};
  for (const name of readdirSync(dir).sort()) {
    const sig = join(dir, `${name}.sig`);
    if (name.endsWith('.sig') || !existsSync(sig)) continue;
    const keys = platformsOf(name);
    if (!keys.length) continue;
    const entry = {
      signature: readFileSync(sig, 'utf8').trim(),
      url: `https://github.com/${repo}/releases/download/${encodeURIComponent(tag)}/${encodeURIComponent(name)}`,
    };
    // The first file of a platform wins: an explicit entry ("-deb") is never taken by a generic one.
    for (const k of keys) platforms[k] ??= entry;
  }
  if (!Object.keys(platforms).length) throw new Error(`no signed artifact in ${dir}`);
  return { version, notes, pub_date: date.replace(/\.\d+Z$/, 'Z'), platforms };
}

// The [package] version line of Cargo.toml (the first `version = "…"` at the start of a line).
export function stamp(cargoToml, version) {
  if (!SEMVER.test(version)) throw new Error(`not a semver version: ${version}`);
  let done = false;
  const out = cargoToml.replace(/^version = "[^"]*"/m, () => { done = true; return `version = "${version}"`; });
  if (!done) throw new Error('no version in Cargo.toml');
  return out;
}

function args(list) {
  const out = {};
  for (let i = 0; i < list.length; i += 2) out[list[i].replace(/^--/, '')] = list[i + 1];
  return out;
}

const [cmd, ...rest] = process.argv.slice(2);
if (import.meta.url === `file://${process.argv[1]}`) {
  const changelog = () => readFileSync(join(ROOT, 'CHANGELOG.md'), 'utf8');
  if (cmd === 'notes') {
    const text = notesOf(changelog(), rest[0] || '');
    if (!text) {
      console.error(`CHANGELOG.md has no section for ${rest[0]}`);
      process.exit(1);
    }
    console.log(text);
  } else if (cmd === 'stamp') {
    const file = join(ROOT, 'native/src-tauri/Cargo.toml');
    writeFileSync(file, stamp(readFileSync(file, 'utf8'), rest[0] || ''));
    console.log(`Cargo.toml: version ${rest[0]}`);
  } else if (cmd === 'manifest') {
    const a = args(rest);
    for (const k of ['version', 'tag', 'repo', 'dir']) {
      if (!a[k]) { console.error(`--${k} missing`); process.exit(2); }
    }
    const m = manifest({ ...a, notes: notesOf(changelog(), a.version) });
    console.log(JSON.stringify(m, null, 2));
  } else {
    console.error('usage: release.mjs notes VERSION | stamp VERSION | manifest --version V --tag T --repo OWNER/NAME --dir DIR [--date ISO]');
    process.exit(2);
  }
}
