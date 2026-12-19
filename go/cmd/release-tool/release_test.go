package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const changelog = `# Changelog

## 0.35.0-rc.5 — 2026-12-18

- **Agents** on this computer.
- Fixes.

## 0.35.0-rc.4 — 2026-12-17

- Older.
`

func TestNotes(t *testing.T) {
	if got := NotesOf(changelog, "0.35.0-rc.5"); got != "- **Agents** on this computer.\n- Fixes." {
		t.Errorf("rc.5: %q", got)
	}
	if got := NotesOf(changelog, "0.35.0-rc.4"); got != "- Older." {
		t.Errorf("the last section: %q", got)
	}
	if NotesOf(changelog, "0.35.0") != "" || NotesOf(changelog, "0.35.0-rc") != "" {
		t.Error("a version without a section, or a prefix of one, has no notes")
	}
	if NotesOf("## v1.2.3\n\nwith v\n", "1.2.3") != "with v" {
		t.Error("a title with v")
	}
}

func TestPlatforms(t *testing.T) {
	for name, want := range map[string][]string{
		"Organizer_0.35.0_universal.app.tar.gz": {"darwin-aarch64", "darwin-x86_64", "darwin-aarch64-app", "darwin-x86_64-app"},
		"Organizer_x64.app.tar.gz":              {"darwin-x86_64", "darwin-x86_64-app"},
		"Organizer_aarch64.app.tar.gz":          {"darwin-aarch64", "darwin-aarch64-app"},
		"Organizer_0.35.0_amd64.AppImage":       {"linux-x86_64", "linux-x86_64-appimage"},
		"Organizer_0.35.0_arm64.deb":            {"linux-aarch64-deb"},
		"Organizer-0.35.0-1.x86_64.rpm":         {"linux-x86_64-rpm"},
		"Organizer_0.35.0_x64-setup.exe":        {"windows-x86_64", "windows-x86_64-nsis"},
		"Organizer_0.35.0_x64_en-US.msi":        {"windows-x86_64-msi"},
		"Organizer_0.35.0_android.apk":          {"android"},
		"Organizer_0.35.0_universal.dmg":        nil,
	} {
		if got := PlatformsOf(name); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

func TestManifest(t *testing.T) {
	dir := t.TempDir()
	for name, sig := range map[string]string{
		"Organizer_0.35.0-rc.5_universal.app.tar.gz": "sig-mac\n",
		"Organizer_0.35.0-rc.5_amd64.AppImage":       "sig-appimage",
		"Organizer_0.35.0-rc.5_amd64.deb":            "sig-deb",
		"Organizer_0.35.0-rc.5_x64-setup.exe":        "sig-win",
		"Organizer_0.35.0-rc.5_android.apk":          "sig-apk",
		"Organizer_0.35.0-rc.5_universal.dmg":        "", // no .sig: not in the manifest
	} {
		os.WriteFile(filepath.Join(dir, name), []byte("bytes"), 0o644)
		if sig != "" {
			os.WriteFile(filepath.Join(dir, name+".sig"), []byte(sig), 0o644)
		}
	}
	date := time.Date(2026, 12, 18, 10, 30, 0, 123e6, time.UTC)
	m, err := MakeManifest("0.35.0-rc.5", "v0.35.0-rc.5", "someone/organizer", dir, date, "notes")
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.35.0-rc.5" || m.PubDate != "2026-12-18T10:30:00Z" || m.Notes != "notes" {
		t.Errorf("manifest: %+v", m)
	}
	mac := m.Platforms["darwin-aarch64"]
	if mac.Signature != "sig-mac" || mac.URL != "https://github.com/someone/organizer/releases/download/v0.35.0-rc.5/Organizer_0.35.0-rc.5_universal.app.tar.gz" {
		t.Errorf("mac: %+v", mac)
	}
	if m.Platforms["darwin-x86_64"] != mac || m.Platforms["android"].Signature != "sig-apk" ||
		m.Platforms["linux-x86_64-deb"].Signature != "sig-deb" || m.Platforms["linux-x86_64"].Signature != "sig-appimage" ||
		m.Platforms["windows-x86_64"].Signature != "sig-win" {
		t.Errorf("platforms: %+v", m.Platforms)
	}
	if len(m.Platforms) != 10 {
		t.Errorf("%d platforms: %v", len(m.Platforms), m.Platforms)
	}
	if _, err := MakeManifest("v1", "v1", "a/b", dir, date, ""); err == nil {
		t.Error("not semver")
	}
	if _, err := MakeManifest("1.0.0", "v1.0.0", "a/b", t.TempDir(), date, ""); err == nil {
		t.Error("nothing signed")
	}
}

func TestVersion(t *testing.T) {
	dir := t.TempDir()
	if _, err := Version(dir); err == nil {
		t.Error("no VERSION")
	}
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("0.36.0\n"), 0o644)
	if v, err := Version(dir); v != "0.36.0" || err != nil {
		t.Errorf("VERSION: %q %v", v, err)
	}
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("next\n"), 0o644)
	if _, err := Version(dir); err == nil {
		t.Error("a VERSION that is not semver")
	}
}

// fakeRoot is a repository with the files that hold the version, all at v.
func fakeRoot(t *testing.T, v string) string {
	dir := t.TempDir()
	files := map[string]string{
		"VERSION":      v + "\n",
		"CHANGELOG.md": "# Changelog\n\n## " + v + " — 2026-12-19\n- Something.\n",
		"native/src-tauri/tauri.conf.json": `{
  "productName": "Organizer",
  "version": "` + v + `",
  "plugins": { "x": { "version": "9.9.9" } }
}
`,
		"native/src-tauri/Cargo.toml": "[package]\nname = \"organizer-app\"\nversion = \"" + v + "\" # a comment\n\n[dependencies]\nserde = { version = \"1\" }\n",
		"native/src-tauri/Cargo.lock": "[[package]]\nname = \"aho\"\nversion = \"1.0.0\"\n\n[[package]]\nname = \"organizer-app\"\nversion = \"" + v + "\"\ndependencies = []\n",
	}
	for name, text := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
	}
	return dir
}

func TestCheckAndSetVersion(t *testing.T) {
	dir := fakeRoot(t, "0.36.0-rc.1")
	if v, bad, err := CheckVersion(dir); v != "0.36.0-rc.1" || len(bad) != 0 || err != nil {
		t.Fatalf("all agree: %q %v %v", v, bad, err)
	}
	// VERSION alone changed: every copy differs.
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("0.36.0-rc.2\n"), 0o644)
	if _, bad, _ := CheckVersion(dir); len(bad) != 3 || bad[0].Found != "0.36.0-rc.1" {
		t.Errorf("VERSION changed by hand: %v", bad)
	}
	if err := SetVersion(dir, "0.36.0-rc.2"); err != nil {
		t.Fatal(err)
	}
	_, bad, err := CheckVersion(dir)
	if len(bad) != 0 || err == nil || !strings.Contains(err.Error(), "CHANGELOG.md has no section") {
		t.Errorf("after set-version, without the changelog's section: %v %v", bad, err)
	}
	lock, _ := os.ReadFile(filepath.Join(dir, "native/src-tauri/Cargo.lock"))
	cargo, _ := os.ReadFile(filepath.Join(dir, "native/src-tauri/Cargo.toml"))
	conf, _ := os.ReadFile(filepath.Join(dir, "native/src-tauri/tauri.conf.json"))
	if !strings.Contains(string(lock), "name = \"aho\"\nversion = \"1.0.0\"") ||
		!strings.Contains(string(cargo), "version = \"0.36.0-rc.2\" # a comment") ||
		!strings.Contains(string(cargo), "serde = { version = \"1\" }") ||
		!strings.Contains(string(conf), `"version": "9.9.9"`) {
		t.Errorf("set-version changed only the version's lines:\n%s\n%s\n%s", lock, cargo, conf)
	}
	if err := SetVersion(dir, "next"); err == nil {
		t.Error("not semver")
	}
	// A copy where the version cannot be found: nothing is written.
	os.WriteFile(filepath.Join(dir, "native/src-tauri/Cargo.lock"), []byte("[[package]]\n"), 0o644)
	if err := SetVersion(dir, "0.36.0"); err == nil {
		t.Error("a lock file without the app's crate")
	}
	if v, _ := Version(dir); v != "0.36.0-rc.2" {
		t.Errorf("VERSION written although a copy was missing: %s", v)
	}
}

// The repository itself: VERSION, tauri.conf.json, Cargo.toml and Cargo.lock say the same version, and CHANGELOG.md
// has its section. When this fails: go run ./cmd/release-tool set-version "$(cat ../VERSION)".
func TestTheRepositoryAgrees(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	v, bad, err := CheckVersion(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range bad {
		t.Errorf("%s says %s, VERSION %s: go run ./cmd/release-tool set-version %s", m.Path, m.Found, v, v)
	}
}

// The command as the workflow runs it, on the repository's own files.
func TestCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the command")
	}
	out, err := exec.Command("go", "run", ".", "version").CombinedOutput()
	if err != nil {
		t.Fatalf("version: %v %s", err, out)
	}
	v := strings.TrimSpace(string(out))
	if !semverRe.MatchString(v) {
		t.Errorf("the project's version: %q", v)
	}
	if out, err := exec.Command("go", "run", ".", "notes", "0.0.0-not-there").CombinedOutput(); err == nil {
		t.Errorf("notes of a version without a section: %s", out)
	}
}
