package webjs

// The names of the inventory's versions: the app proposes the next one with public/js/semver.js, the server makes it
// with internal/history (BumpTag, its port). The same tags must give the same name.

import (
	"encoding/json"
	"testing"

	"organizer/internal/history"
	"organizer/internal/jsmod"
)

func TestSemverAsTheApp(t *testing.T) {
	vm := jsmod.New()
	m, err := vm.Require(JS("semver.js"))
	if err != nil {
		t.Fatal(err)
	}
	sets := [][]string{
		{}, {"draft"}, {"1.2.3"}, {"v2"}, {"V1.4"}, {"1.2.3", "1.10.0", "1.9.9"}, {"v1.0.0", "2.0.0"}, {"2.0", "v2.0.1", "x", ""},
		{"01.002.0003"}, {"1.2.3.4", "1.2.3-rc1", " 1.0.0", "1.0.0 "}, {"0.0.0"}, {"999999999.1.1"}, {"v0.9", "0.10"},
	}
	for _, tags := range sets {
		for _, bump := range []string{"patch", "minor", "major", "other", ""} {
			got, err := vm.Eval(`bump === '' ? s.bumpTag(tags) : s.bumpTag(tags, bump)`, map[string]any{"s": m, "tags": tags, "bump": bump})
			if err != nil {
				t.Fatal(err)
			}
			var js string
			json.Unmarshal(got, &js)
			goBump := bump
			if bump == "" {
				goBump = "minor" // the JS default
			}
			if g := history.BumpTag(tags, goBump); g != js {
				t.Errorf("bumpTag(%q, %q): app %q, server %q", tags, bump, js, g)
			}
		}
	}
}
