package webpage

// What webpage.js did with JavaScript regular expressions and String.prototype.replace, in Go. The patterns are
// Node's, written once with jsre: there `\s` is JavaScript's whitespace (Unicode spaces too, Go's is ASCII only).
// Go has no backreferences: the two patterns that used one (<(iframe|…)>…</\1>, url(\1…\1)) are rewritten (see
// elementRe and absCss).
//
// One deliberate difference: Go's case-insensitive matching also folds the Kelvin sign (U+212A) with "k" and the long
// s (U+017F) with "s", JavaScript's (without the u flag) does not. On a page that writes <ſcript> or "javaſcript:"
// the Go server removes a bit more than Node did; no browser reads those as scripts anyway.

import (
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"organizer/internal/util"
)

// jsSpaceBody is JavaScript's \s as the inside of a character class.
const jsSpaceBody = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// jsre compiles a JavaScript pattern: \s and \S become JavaScript's whitespace.
func jsre(p string) *regexp.Regexp {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\' && i+1 < len(p):
			n := p[i+1]
			i++
			switch {
			case n == 's' && inClass:
				b.WriteString(jsSpaceBody)
			case n == 's':
				b.WriteString("[" + jsSpaceBody + "]")
			case n == 'S' && !inClass:
				b.WriteString("[^" + jsSpaceBody + "]")
			default:
				b.WriteByte('\\')
				b.WriteByte(n)
			}
		case c == '[' && !inClass:
			inClass = true
			b.WriteByte(c)
			if i+1 < len(p) && p[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
		case c == ']' && inClass:
			inClass = false
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return regexp.MustCompile(b.String())
}

// groups are a match's submatches, with ok false for those that did not take part (undefined in JavaScript).
type groups struct {
	s   string
	idx []int
}

func (g groups) get(i int) (string, bool) {
	if 2*i+1 >= len(g.idx) || g.idx[2*i] < 0 {
		return "", false
	}
	return g.s[g.idx[2*i]:g.idx[2*i+1]], true
}

// str is the group's text ("" when undefined).
func (g groups) str(i int) string { s, _ := g.get(i); return s }

// replaceFn is s.replace(re, fn): every match (global) or the first one.
func replaceFn(re *regexp.Regexp, s string, global bool, fn func(g groups) string) string {
	n := -1
	if !global {
		n = 1
	}
	all := re.FindAllStringSubmatchIndex(s, n)
	if len(all) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, idx := range all {
		b.WriteString(s[last:idx[0]])
		b.WriteString(fn(groups{s, idx}))
		last = idx[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// replaceStr is s.replace(re, str) with a string: JavaScript expands $$, $&, $`, $' and $1…$99 in it.
func replaceStr(re *regexp.Regexp, s string, global bool, repl string) string {
	return replaceFn(re, s, global, func(g groups) string { return jsExpand(repl, g) })
}

func jsExpand(repl string, g groups) string {
	if !strings.Contains(repl, "$") {
		return repl
	}
	ngroups := len(g.idx)/2 - 1
	var b strings.Builder
	for i := 0; i < len(repl); i++ {
		c := repl[i]
		if c != '$' || i+1 >= len(repl) {
			b.WriteByte(c)
			continue
		}
		n := repl[i+1]
		switch {
		case n == '$':
			b.WriteByte('$')
			i++
		case n == '&':
			b.WriteString(g.s[g.idx[0]:g.idx[1]])
			i++
		case n == '`':
			b.WriteString(g.s[:g.idx[0]])
			i++
		case n == '\'':
			b.WriteString(g.s[g.idx[1]:])
			i++
		case n >= '0' && n <= '9':
			// Two digits when they name a group, otherwise one; $0 and groups beyond the pattern stay as text.
			if i+2 < len(repl) && repl[i+2] >= '0' && repl[i+2] <= '9' {
				k := int(n-'0')*10 + int(repl[i+2]-'0')
				if k >= 1 && k <= ngroups {
					b.WriteString(g.str(k))
					i += 2
					continue
				}
			}
			k := int(n - '0')
			if k >= 1 && k <= ngroups {
				b.WriteString(g.str(k))
				i++
				continue
			}
			b.WriteByte('$')
		default:
			b.WriteByte('$')
		}
	}
	return b.String()
}

// elementRe is /<(names)\b[\s\S]*?<\/\1\s*>/gi: an element with its content, up to the first closing tag of the same
// name (JavaScript's backreference, case-insensitive like the rest of the pattern).
type elementRe struct {
	open  *regexp.Regexp
	close map[string]*regexp.Regexp
}

func newElementRe(names ...string) *elementRe {
	e := &elementRe{open: regexp.MustCompile(`(?i)<(` + strings.Join(names, "|") + `)\b`), close: map[string]*regexp.Regexp{}}
	for _, n := range names {
		e.close[n] = jsre(`(?i)</` + n + `\s*>`)
	}
	return e
}

// replace replaces every element with repl.
func (e *elementRe) replace(s, repl string) string {
	var b strings.Builder
	last, pos := 0, 0
	for pos <= len(s) {
		m := e.open.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		start, end := pos+m[0], pos+m[1]
		name := strings.ToLower(s[pos+m[2] : pos+m[3]])
		c := e.close[name].FindStringIndex(s[end:])
		if c == nil {
			// No closing tag: no match here, the search goes on from the next character (as the regexp engine does).
			pos = start + 1
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(repl)
		last = end + c[1]
		pos = last
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// toFixedNum is +(x).toFixed(digits): rounded on the exact value of x, halves away from zero, as JavaScript does.
func toFixedNum(x float64, digits int) float64 {
	if x != x || x >= 1e21 || x <= -1e21 {
		return x
	}
	neg := x < 0
	if neg {
		x = -x
	}
	exact := new(big.Float).SetPrec(2000).SetFloat64(x)
	scaled := new(big.Float).SetPrec(2000).Mul(exact, new(big.Float).SetPrec(2000).SetFloat64(pow10(digits)))
	scaled.Add(scaled, big.NewFloat(0.5).SetPrec(2000))
	n, _ := scaled.Int(nil) // floor of x·10^d + ½: the nearest integer, the larger one on a tie
	s := n.String()
	if len(s) <= digits {
		s = strings.Repeat("0", digits-len(s)+1) + s
	}
	out := s[:len(s)-digits] + "." + s[len(s)-digits:]
	if neg {
		out = "-" + out
	}
	f, _ := strconv.ParseFloat(out, 64)
	return f
}

func pow10(n int) float64 {
	p := 1.0
	for range n {
		p *= 10
	}
	return p
}

// num is Number(s) of a regexp's digits.
func num(s string) float64 { return util.StringToNumber(s) }
