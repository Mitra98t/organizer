package main

// Data folders the Node server (0.35) made, recorded while it was in the repository (testdata/node/<name>/: its
// databases, uploads and the scenario's notes in meta.json), so the tests keep checking that Go opens and migrates
// what Node made. Node is gone: the files are the reference and are never recorded again. The databases were compacted
// (VACUUM INTO) and gzipped, as the other binary files (.bin); Node's VAPID keys were left out (Go makes its own).

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/golden"
)

// nodeData is a copy (in a temporary folder, the test may change it) of testdata/node/<name>/ and the notes the
// recording kept (meta.json: tokens, cookies, ids).
func nodeData(t *testing.T, name string) (string, map[string]any) {
	t.Helper()
	fixture := filepath.Join("testdata", "node", name)
	if _, err := os.Stat(fixture); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), name)
	loadFixture(t, fixture, dir)
	var meta map[string]any
	golden.ReadJSON(t, filepath.Join(dir, "meta.json"), &meta)
	os.Remove(filepath.Join(dir, "meta.json"))
	return dir, meta
}

// loadFixture copies a fixture into a data folder, the .gz files unpacked.
func loadFixture(t *testing.T, from, to string) {
	t.Helper()
	os.MkdirAll(to, 0o755)
	entries, _ := os.ReadDir(from)
	for _, e := range entries {
		src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
		if e.IsDir() {
			loadFixture(t, src, dst)
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(dst, ".gz") {
			r, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("%s: %v", src, err)
			}
			if data, err = io.ReadAll(r); err != nil {
				t.Fatalf("%s: %v", src, err)
			}
			dst = strings.TrimSuffix(dst, ".gz")
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
