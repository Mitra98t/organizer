// Package golden: what the Node server answered and made, recorded in testdata files while it was in the repository,
// so the tests that compared Go with Node keep running. Node is gone: the files are frozen, they document Node's
// behaviour. A change on purpose to what one of them checks is made in the file by hand, and reviewed like code
// (go/README.md, "Node's answers, recorded").
package golden

import (
	"encoding/json"
	"os"
	"testing"
)

// Read is a golden file; a missing one fails the test.
func Read(t testing.TB, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (a file recorded from the Node server: it cannot be recorded again)", err)
	}
	return data
}

// ReadJSON decodes a golden file into v.
func ReadJSON(t testing.TB, file string, v any) {
	t.Helper()
	if err := json.Unmarshal(Read(t, file), v); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
}
