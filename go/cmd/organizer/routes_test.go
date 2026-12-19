package main

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"

	"organizer/internal/api"
)

// Node took the first route that matched, in its registration order; Go registers in package init order. No path
// may match two routes of the same method, so the order never matters.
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

// The routes of the Node server (testdata/node-routes.txt) and those registered here. With -v it lists what is
// still to port; ORGANIZER_ALL_ROUTES=1 makes the missing ones an error (when the port is complete).
func TestRoutesAsInNode(t *testing.T) {
	f, err := os.Open("testdata/node-routes.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	nodeRoutes := map[string]string{} // "METHOD pattern" → file
	var order []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		p := strings.Fields(line)
		nodeRoutes[p[0]+" "+p[1]] = p[2]
		order = append(order, p[0]+" "+p[1])
	}
	have := map[string]bool{}
	for _, r := range api.Routes() {
		k := r.Method + " " + r.Pattern
		have[k] = true
		if _, ok := nodeRoutes[k]; !ok {
			t.Logf("only in Go: %s", k)
		}
	}
	missing := 0
	for _, k := range order {
		if !have[k] {
			missing++
			t.Logf("to port: %s (%s)", k, nodeRoutes[k])
		}
	}
	t.Logf("%d of %d Node routes ported", len(order)-missing, len(order))
	if missing > 0 && os.Getenv("ORGANIZER_ALL_ROUTES") == "1" {
		t.Errorf("%d routes of the Node server are missing", missing)
	}
}
