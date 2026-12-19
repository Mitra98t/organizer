package main

import (
	"regexp"
	"testing"

	"organizer/internal/api"
)

// Routes are registered in package init order, which nobody controls: no path may match two routes of the same
// method, so the order never matters.
func TestRoutesAreNotAmbiguous(t *testing.T) {
	sample := regexp.MustCompile(`:(\w+)`)
	routes := api.Routes()
	for _, a := range routes {
		for _, b := range routes {
			if a == b || a.Method != b.Method {
				continue
			}
			if a.Pattern == b.Pattern {
				t.Errorf("%s %s registered twice", a.Method, a.Pattern)
			} else if a.Re.MatchString(sample.ReplaceAllString(b.Pattern, "X1")) {
				t.Errorf("%s %s also matches %s", a.Method, a.Pattern, b.Pattern)
			}
		}
	}
}
