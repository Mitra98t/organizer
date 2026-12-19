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
		t.Error("neither file")
	}
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name": "organizer", "version": "0.35.0-rc.5"}`), 0o644)
	if v, err := Version(dir); v != "0.35.0-rc.5" || err != nil {
		t.Errorf("package.json: %q %v", v, err)
	}
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("0.36.0\n"), 0o644)
	if v, err := Version(dir); v != "0.36.0" || err != nil {
		t.Errorf("VERSION first: %q %v", v, err)
	}
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("next\n"), 0o644)
	if _, err := Version(dir); err == nil {
		t.Error("a VERSION that is not semver")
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
