// Package golden: expected answers frozen in testdata files, which regression tests compare with what the server
// answers. They are never written by the tests: a change on purpose to what one of them checks is made in the file
// by hand, and its diff reviewed like code (go/README.md, "Recorded answers").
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
		t.Fatalf("%v (a frozen file of expected answers: it is written by hand, not by the tests)", err)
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
