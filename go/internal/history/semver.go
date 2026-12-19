package history

import (
	"regexp"
	"strconv"
	"strings"

	"organizer/internal/util"
)

// Version names of the inventory in major.minor.patch (the same rules as public/js/semver.js, the app's).

// BUMPS are the parts of a version that can go up by one.
var BUMPS = []string{"patch", "minor", "major"}

var semverRe = regexp.MustCompile(`(?i)^(v?)(\d+)(?:\.(\d+))?(?:\.(\d+))?$`)

type semver struct {
	prefix string
	n      [3]float64
}

// parseSemver is semver(): the x.y.z of a version name (a "v" in front and missing parts are fine: v2 = 2.0.0).
// The parts are JavaScript numbers (+m[2]), so a huge one loses digits as it does in the app.
func parseSemver(tag string) *semver {
	m := semverRe.FindStringSubmatch(tag)
	if m == nil {
		return nil
	}
	s := &semver{prefix: m[1]}
	for i := 0; i < 3; i++ {
		if m[i+2] != "" {
			s.n[i], _ = strconv.ParseFloat(m[i+2], 64)
		}
	}
	return s
}

// topSemver is the highest x.y.z among the names (nil if none is one); the first of equal ones wins.
func topSemver(tags []string) *semver {
	var top *semver
	for _, t := range tags {
		s := parseSemver(t)
		if s == nil {
			continue
		}
		if top == nil {
			top = s
			continue
		}
		d := s.n[0] - top.n[0]
		if d == 0 {
			d = s.n[1] - top.n[1]
		}
		if d == 0 {
			d = s.n[2] - top.n[2]
		}
		if d > 0 {
			top = s
		}
	}
	return top
}

// BumpTag is the next version name: the highest x.y.z among the names with the part chosen up by one (the "v" in
// front is kept); the first one is 1.0.0. Being above all of them it never clashes.
func BumpTag(tags []string, bump string) string {
	top := topSemver(tags)
	if top == nil {
		return "1.0.0"
	}
	a, b, c := top.n[0], top.n[1], top.n[2]
	var n [3]float64
	switch bump {
	case "major":
		n = [3]float64{a + 1, 0, 0}
	case "patch":
		n = [3]float64{a, b, c + 1}
	default:
		n = [3]float64{a, b + 1, 0}
	}
	parts := make([]string, 3)
	for i, x := range n {
		parts[i] = util.NumberToString(x)
	}
	return top.prefix + strings.Join(parts, ".")
}
