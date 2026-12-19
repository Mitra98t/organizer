// Command release-tool is the release workflow's helper for the native app (.github/workflows/release.yml), in Go so
// that neither the workflow nor native/ needs Node:
//
//	release-tool version
//	    the project's version: the VERSION file at the repository's root, else package.json's "version"
//	release-tool notes VERSION
//	    the section of CHANGELOG.md for VERSION ("## 0.35.0-rc.5 — 2026-12-18" up to the next "## "), without its
//	    title: the release's notes and the "what's new" of the app's update dialog
//	release-tool manifest --version V --tag T --repo OWNER/NAME --dir DIR [--date ISO]
//	    the updater manifest (Tauri's latest.json format) of the artifacts in DIR: every file with a .sig next to it
//	    becomes the entry of its platform, with the release's download URL and the signature
//
// The repository's root is the first folder, from the current one up, that has CHANGELOG.md (`--root` to say it).
// Run it from go/: `go run ./cmd/release-tool notes 0.35.0`.
//
// Platforms (Tauri's updater picks "{os}-{arch}-{installer}" for the bundle it was installed from, then
// "{os}-{arch}"): the macOS universal .app.tar.gz serves darwin-aarch64 and darwin-x86_64; the AppImage
// linux-x86_64; .deb and .rpm their own; the NSIS -setup.exe windows-x86_64; .msi its own; the APK "android" (the app
// looks for that one on Android, native/src-tauri/src/update.rs).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var semverRe = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// Version is the project's version: VERSION (one line) when the root has it, else package.json's.
func Version(root string) (string, error) {
	if b, err := os.ReadFile(filepath.Join(root, "VERSION")); err == nil {
		v := strings.TrimSpace(string(b))
		if !semverRe.MatchString(v) {
			return "", fmt.Errorf("VERSION is not a semver version: %q", v)
		}
		return v, nil
	}
	b, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return "", errors.New("neither VERSION nor package.json at the root")
	}
	var p struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return "", fmt.Errorf("package.json: %w", err)
	}
	if !semverRe.MatchString(p.Version) {
		return "", fmt.Errorf("package.json's version is not semver: %q", p.Version)
	}
	return p.Version, nil
}

// NotesOf is CHANGELOG.md's section for version, without its title ("" when there is none).
func NotesOf(changelog, version string) string {
	lines := strings.Split(changelog, "\n")
	title := regexp.MustCompile(`^## v?` + regexp.QuoteMeta(version) + `(\s|$)`)
	start := -1
	for i, l := range lines {
		if title.MatchString(l) {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "## ") {
			end = i
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines[start+1:end], "\n"))
}

var (
	universalRe = regexp.MustCompile(`(?i)universal`)
	x64Re       = regexp.MustCompile(`(?i)x64|x86_64`)
	armRe       = regexp.MustCompile(`(?i)aarch64|arm64`)
)

// PlatformsOf: an artifact's file name → the manifest's platform keys.
func PlatformsOf(name string) []string {
	if strings.HasSuffix(name, ".app.tar.gz") {
		switch {
		case universalRe.MatchString(name):
			return []string{"darwin-aarch64", "darwin-x86_64", "darwin-aarch64-app", "darwin-x86_64-app"}
		case x64Re.MatchString(name):
			return []string{"darwin-x86_64", "darwin-x86_64-app"}
		default:
			return []string{"darwin-aarch64", "darwin-aarch64-app"}
		}
	}
	arch := "x86_64"
	if armRe.MatchString(name) {
		arch = "aarch64"
	}
	switch {
	case strings.HasSuffix(name, ".AppImage"):
		return []string{"linux-" + arch, "linux-" + arch + "-appimage"}
	case strings.HasSuffix(name, ".deb"):
		return []string{"linux-" + arch + "-deb"}
	case strings.HasSuffix(name, ".rpm"):
		return []string{"linux-" + arch + "-rpm"}
	case strings.HasSuffix(name, "-setup.exe"):
		return []string{"windows-" + arch, "windows-" + arch + "-nsis"}
	case strings.HasSuffix(name, ".msi"):
		return []string{"windows-" + arch + "-msi"}
	case strings.HasSuffix(name, ".apk"):
		return []string{"android"}
	}
	return nil
}

// Entry is a platform of the manifest.
type Entry struct {
	Signature string `json:"signature"`
	URL       string `json:"url"`
}

// Manifest is Tauri's updater manifest (latest.json).
type Manifest struct {
	Version   string           `json:"version"`
	Notes     string           `json:"notes"`
	PubDate   string           `json:"pub_date"`
	Platforms map[string]Entry `json:"platforms"`
}

// MakeManifest is the manifest of the signed artifacts in dir (each file with name.sig next to it).
func MakeManifest(version, tag, repo, dir string, date time.Time, notes string) (*Manifest, error) {
	if !semverRe.MatchString(version) {
		return nil, fmt.Errorf("not a semver version: %s", version)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	m := &Manifest{Version: version, Notes: notes, PubDate: date.UTC().Format("2006-01-02T15:04:05Z"), Platforms: map[string]Entry{}}
	for _, name := range names {
		if strings.HasSuffix(name, ".sig") {
			continue
		}
		sig, err := os.ReadFile(filepath.Join(dir, name+".sig"))
		if err != nil {
			continue
		}
		keys := PlatformsOf(name)
		if len(keys) == 0 {
			continue
		}
		e := Entry{
			Signature: strings.TrimSpace(string(sig)),
			URL:       fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, url.PathEscape(tag), url.PathEscape(name)),
		}
		// The first file of a platform wins: an explicit entry ("-deb") is never taken by a generic one.
		for _, k := range keys {
			if _, ok := m.Platforms[k]; !ok {
				m.Platforms[k] = e
			}
		}
	}
	if len(m.Platforms) == 0 {
		return nil, fmt.Errorf("no signed artifact in %s", dir)
	}
	return m, nil
}

// findRoot is the first folder from here up with CHANGELOG.md.
func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "CHANGELOG.md")); err == nil {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.New("no CHANGELOG.md here or above: say --root")
		}
		dir = up
	}
}

func fail(code int, format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(code)
}

const usage = "usage: release-tool [--root DIR] version | notes VERSION | manifest --version V --tag T --repo OWNER/NAME --dir DIR [--date ISO]"

func main() {
	top := flag.NewFlagSet("release-tool", flag.ExitOnError)
	rootFlag := top.String("root", "", "the repository's root (default: found from here up)")
	top.Parse(os.Args[1:])
	args := top.Args()
	if len(args) == 0 {
		fail(2, usage)
	}
	root := *rootFlag
	if root == "" {
		r, err := findRoot()
		if err != nil {
			fail(2, "%v", err)
		}
		root = r
	}
	changelog := func() string {
		b, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
		if err != nil {
			fail(1, "%v", err)
		}
		return string(b)
	}
	switch args[0] {
	case "version":
		v, err := Version(root)
		if err != nil {
			fail(1, "%v", err)
		}
		fmt.Println(v)
	case "notes":
		if len(args) < 2 {
			fail(2, usage)
		}
		text := NotesOf(changelog(), args[1])
		if text == "" {
			fail(1, "CHANGELOG.md has no section for %s", args[1])
		}
		fmt.Println(text)
	case "manifest":
		fs := flag.NewFlagSet("manifest", flag.ExitOnError)
		version := fs.String("version", "", "the version")
		tag := fs.String("tag", "", "the release's tag")
		repo := fs.String("repo", "", "OWNER/NAME")
		dir := fs.String("dir", "", "the folder of the artifacts")
		date := fs.String("date", "", "the publication date (ISO), now by default")
		fs.Parse(args[1:])
		for name, v := range map[string]string{"version": *version, "tag": *tag, "repo": *repo, "dir": *dir} {
			if v == "" {
				fail(2, "--%s missing", name)
			}
		}
		when := time.Now()
		if *date != "" {
			t, err := time.Parse(time.RFC3339, *date)
			if err != nil {
				fail(2, "--date: %v", err)
			}
			when = t
		}
		m, err := MakeManifest(*version, *tag, *repo, *dir, when, NotesOf(changelog(), *version))
		if err != nil {
			fail(1, "%v", err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false) // the notes as they are: <, > and & need no escaping here
		enc.SetIndent("", "  ")
		enc.Encode(m)
	default:
		fail(2, usage)
	}
}
