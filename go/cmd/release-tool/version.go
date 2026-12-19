package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The project's version is the VERSION file at the repository's root: the Go server reads it next to the app (and
// make go-build and the Dockerfile stamp it in the binary), the contract tests compare /api/info with it, and the
// release workflow checks the tag against it.
//
// The native app cannot read it: Tauri takes its version only as a literal or as the path of a JSON file with a
// "version" key, and Cargo only as a literal. So tauri.conf.json and Cargo.toml (with Cargo.lock's line of the app's
// crate) hold a copy, written by `release-tool set-version V` and checked by `release-tool check` and the tests
// (TestTheRepositoryAgrees): a copy that differs fails go test, CI and the release, and native/src-tauri/build.rs
// refuses to build the app.

// Version is the project's version: VERSION, one line, semver.
func Version(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		return "", fmt.Errorf("no VERSION at the root: %w", err)
	}
	v := strings.TrimSpace(string(b))
	if !semverRe.MatchString(v) {
		return "", fmt.Errorf("VERSION is not a semver version: %q", v)
	}
	return v, nil
}

// copyOf is a file that holds a copy of the version: where (relative to the root), the pattern whose first match's
// group 1 is the version.
type copyOf struct {
	path string
	re   *regexp.Regexp
}

// copies: the native app's files with the version written in them.
var copies = []copyOf{
	// The top-level "version" of tauri.conf.json: the first one in the file, two spaces in (the bundles, Android's
	// versionName and versionCode).
	{"native/src-tauri/tauri.conf.json", regexp.MustCompile(`(?m)^  "version": "([^"]*)"`)},
	// [package]'s version, the first line of the file that starts with version.
	{"native/src-tauri/Cargo.toml", regexp.MustCompile(`(?m)^version = "([^"]*)"`)},
	// The app's own crate in the lock file (a build with --locked fails when it differs from Cargo.toml).
	{"native/src-tauri/Cargo.lock", regexp.MustCompile(`(?m)^name = "organizer-app"\nversion = "([^"]*)"`)},
}

// Mismatch is a file whose copy of the version is not VERSION's.
type Mismatch struct{ Path, Found string }

// CheckVersion is VERSION, the files whose copy differs (none when all agree), and an error when a file cannot be
// read, has no version where it should, or CHANGELOG.md has no section for the version.
func CheckVersion(root string) (string, []Mismatch, error) {
	v, err := Version(root)
	if err != nil {
		return "", nil, err
	}
	var bad []Mismatch
	for i, c := range copies {
		b, err := os.ReadFile(filepath.Join(root, c.path))
		if err != nil {
			return v, nil, err
		}
		m := c.re.FindSubmatch(b)
		if m == nil {
			return v, nil, fmt.Errorf("%s: no version where it should be", c.path)
		}
		if i == 0 {
			// tauri.conf.json parsed too: the line found must be the top-level key, the one Tauri reads.
			var conf struct{ Version string }
			if err := json.Unmarshal(b, &conf); err != nil {
				return v, nil, fmt.Errorf("%s: %w", c.path, err)
			}
			if conf.Version != string(m[1]) {
				return v, nil, fmt.Errorf("%s: the top-level version is not the first \"version\" line", c.path)
			}
		}
		if string(m[1]) != v {
			bad = append(bad, Mismatch{c.path, string(m[1])})
		}
	}
	changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		return v, bad, err
	}
	if NotesOf(string(changelog), v) == "" {
		return v, bad, fmt.Errorf("CHANGELOG.md has no section for %s", v)
	}
	return v, bad, nil
}

// SetVersion writes v in VERSION and in every copy.
func SetVersion(root, v string) error {
	if !semverRe.MatchString(v) {
		return fmt.Errorf("not a semver version: %q", v)
	}
	// Every copy is found before anything is written, so a file without one leaves the repository as it was.
	out := map[string][]byte{}
	for _, c := range copies {
		p := filepath.Join(root, c.path)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		loc := c.re.FindSubmatchIndex(b)
		if loc == nil {
			return fmt.Errorf("%s: no version where it should be", c.path)
		}
		nb := append(append(append([]byte{}, b[:loc[2]]...), v...), b[loc[3]:]...)
		out[p] = nb
	}
	for p, b := range out {
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(root, "VERSION"), []byte(v+"\n"), 0o644)
}
