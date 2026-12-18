package mail

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

// JSUpper is String.prototype.toUpperCase: the full Unicode mapping ("ß" → "SS"), which Go's strings.ToUpper
// does not do. A Caser keeps state, so each call makes its own.
func JSUpper(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return cases.Upper(language.Und).String(s)
		}
	}
	return strings.ToUpper(s)
}

// JSLower is String.prototype.toLowerCase (full mapping, final sigma).
func JSLower(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return cases.Lower(language.Und).String(s)
		}
	}
	return strings.ToLower(s)
}

var (
	unsafeNameRe = regexp.MustCompile(`[^\w.\-()+]+`)
	leadingDotRe = regexp.MustCompile(`^[._]+`)
	nameExtRe    = regexp.MustCompile(`^(.*?)(\.[^.]*)?$`)
)

// SafeNames: file names safe for the command line and file:// URLs (no spaces, commas, quotes), each different
// from the others (case aside): "Offerta é.pdf" → "Offerta_e.pdf", a second "a.pdf" → "a-2.pdf".
func SafeNames(names []string) []string {
	seen := map[string]bool{}
	out := make([]string, len(names))
	for i, n := range names {
		if n == "" {
			n = "allegato"
		}
		// NFKD, then without the combining accents (U+0300–U+036F): "é" → "e".
		s := strings.Map(func(r rune) rune {
			if r >= 0x300 && r <= 0x36f {
				return -1
			}
			return r
		}, norm.NFKD.String(n))
		s = leadingDotRe.ReplaceAllString(unsafeNameRe.ReplaceAllString(s, "_"), "")
		if s == "" {
			s = "allegato"
		}
		m := nameExtRe.FindStringSubmatch(s)
		base, ext := m[1], m[2]
		for k := 2; seen[strings.ToLower(s)]; k++ {
			s = base + "-" + strconv.Itoa(k) + ext
		}
		seen[strings.ToLower(s)] = true
		out[i] = s
	}
	return out
}
