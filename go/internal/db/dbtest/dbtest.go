// Package dbtest: helpers for the tests of the databases' schemas.
package dbtest

import (
	"os"
	"strings"
	"testing"

	"organizer/internal/db"
)

// CheckSchema compares the database's db.SchemaDump with a file (UPDATE_SCHEMA=1 writes the file instead).
func CheckSchema(t testing.TB, q db.Q, file string) {
	t.Helper()
	got := db.SchemaDump(q)
	if os.Getenv("UPDATE_SCHEMA") != "" {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got == string(want) {
		return
	}
	w, g := strings.Split(string(want), "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var x, y string
		if i < len(w) {
			x = w[i]
		}
		if i < len(g) {
			y = g[i]
		}
		if x != y {
			t.Fatalf("the schema differs from %s at line %d:\nwant %s\n got %s", file, i+1, x, y)
		}
	}
}
