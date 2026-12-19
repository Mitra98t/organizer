// Package webjs: tests of the web app's own JavaScript (public/js) that the Node suite ran with node --test, now run
// from Go in goja (internal/jsmod): the text of received mails (mailtext.js), the next run of an agent's task as the
// app shows it (schedule.js, against the agents' Go schedule) and the names of versions (semver.js, against the
// history's Go port). The browser's code stays as it is; only the engine that tests it changed.
package webjs

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"organizer/internal/jsmod"
)

// JS is the path of a file of public/js.
func JS(name string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "public", "js", name)
}

// Expect evaluates each case's JavaScript expression (case[0]) with vars in scope and compares its JSON with case[1]
// as assert.deepEqual would (the same values, whatever the order of the keys); "undefined" when it gives nothing.
func Expect(t testing.TB, vm *jsmod.VM, vars map[string]any, cases [][2]string) {
	t.Helper()
	for _, c := range cases {
		got, err := vm.Eval(c[0], vars)
		if err != nil {
			t.Fatalf("%s: %v", c[0], err)
		}
		s := string(got)
		if got == nil {
			s = "undefined"
		}
		var a, b any
		json.Unmarshal([]byte(s), &a)
		json.Unmarshal([]byte(c[1]), &b)
		if (s == "undefined") != (c[1] == "undefined") || !reflect.DeepEqual(a, b) {
			t.Errorf("%s\n got  %s\n want %s", c[0], s, c[1])
		}
	}
}
