// Package golden: the Node server's answers recorded in testdata files, so the tests that compared Go with Node
// run without Node. While Node is in the repository, NODE_GOLDEN=1 records them again:
//
//	NODE_GOLDEN=1 go test ./...        (needs node; `make go-golden`)
//
// then `git diff` shows what Node answers differently now. With Node gone (server/ deleted) the files stay as the
// reference and this switch, with every branch of the tests behind it, goes away.
package golden

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Update tells whether the goldens are recorded again from Node (NODE_GOLDEN=1).
func Update() bool { return os.Getenv("NODE_GOLDEN") != "" }

// Node is the node executable, for recording; the test fails without it (recording was asked for).
func Node(t testing.TB) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("NODE_GOLDEN=1 needs node in the PATH")
	}
	return node
}

// Write saves data as a golden file (its folder made when missing).
func Write(t testing.TB, file string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Read is a golden file; a missing one fails the test with how to make it.
func Read(t testing.TB, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (record it with NODE_GOLDEN=1 while Node is in the repository)", err)
	}
	return data
}

// WriteJSON saves v as indented JSON (no HTML escaping: the texts stay readable in diffs).
func WriteJSON(t testing.TB, file string, v any) {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	Write(t, file, b.Bytes())
}

// ReadJSON decodes a golden file into v.
func ReadJSON(t testing.TB, file string, v any) {
	t.Helper()
	if err := json.Unmarshal(Read(t, file), v); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
}
