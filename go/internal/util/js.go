package util

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	canonRe      = regexp.MustCompile(`\[\[(\w+):t(\d+)\]\]`)
	gzipRe       = regexp.MustCompile(`\bgzip\b`)
	decimalRe    = regexp.MustCompile(`^[+-]?(\d+\.?\d*([eE][+-]?\d+)?|\.\d+([eE][+-]?\d+)?)$`)
	errMalformed = errors.New("URI malformed")
)

func validUTF8(s string) bool { return utf8.ValidString(s) }

// Obj is a decoded JSON object, as the handlers receive request bodies (await body() in Node). The methods follow
// what the Node code wrote: b.name !== undefined is Has, str(b.name, 80) is Str, +b.id is Num, a bare `if (b.x)` is
// Truthy. Numbers are float64, like JavaScript's.
type Obj map[string]any

// Has is `o[k] !== undefined` (a null value is there).
func (o Obj) Has(k string) bool { _, ok := o[k]; return ok }

// Get is o[k] (nil for undefined or null).
func (o Obj) Get(k string) any { return o[k] }

// Str is str(o[k], max).
func (o Obj) Str(k string, max ...int) string { return Str(o[k], max...) }

// Num is +o[k]: undefined is NaN, null is 0.
func (o Obj) Num(k string) float64 {
	v, ok := o[k]
	if !ok {
		return math.NaN()
	}
	return JSNumber(v)
}

// Truthy is `if (o[k])`.
func (o Obj) Truthy(k string) bool { return Truthy(o[k]) }

// IsNull is `o[k] === null`.
func (o Obj) IsNull(k string) bool { v, ok := o[k]; return ok && v == nil }

// Obj is o[k] when it is an object (otherwise nil, like reading a field of a non-object).
func (o Obj) Obj(k string) Obj {
	if m, ok := o[k].(map[string]any); ok {
		return Obj(m)
	}
	return nil
}

// Array is o[k] when it is an array (Array.isArray), otherwise nil.
func (o Obj) Array(k string) []any {
	if a, ok := o[k].([]any); ok {
		return a
	}
	return nil
}

// Truthy is JavaScript truthiness for decoded JSON values.
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case int:
		return x != 0
	case int64:
		return x != 0
	case string:
		return x != ""
	}
	return true
}

// JSString is String(v) for decoded JSON values and the numbers Go code passes around.
func JSString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return NumberToString(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = JSString(e)
			}
		}
		return strings.Join(parts, ",")
	case map[string]any, Obj:
		return "[object Object]"
	}
	return ""
}

// NumberToString is Number.prototype.toString() (radix 10): shortest round-trip digits, exponent outside
// 1e-7 .. 1e21.
func NumberToString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddddde±xx
	mant, exp, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	k := len(digits)
	x, _ := strconv.Atoi(exp)
	n := x + 1
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	es := "+"
	if n-1 < 0 {
		es = "-"
	}
	ab := n - 1
	if ab < 0 {
		ab = -ab
	}
	if k == 1 {
		return sign + digits + "e" + es + strconv.Itoa(ab)
	}
	return sign + digits[:1] + "." + digits[1:] + "e" + es + strconv.Itoa(ab)
}

// JSNumber is Number(v) (and unary +v).
func JSNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		return StringToNumber(x)
	case []any:
		return StringToNumber(JSString(x))
	}
	return math.NaN()
}

// StringToNumber is Number(s) for a string: trimmed, ” is 0, 0x/0o/0b prefixes, Infinity, decimal literals;
// anything else is NaN.
func StringToNumber(s string) float64 {
	s = Trim(s)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			n := 0.0
			for _, c := range s[2:] {
				d, err := strconv.ParseInt(string(c), base, 64)
				if err != nil {
					return math.NaN()
				}
				n = n*float64(base) + float64(d)
			}
			return n
		}
	}
	switch s {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if !decimalRe.MatchString(s) {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f
}

// Num is +s for a path parameter or a query value.
func Num(s string) float64 { return StringToNumber(s) }

// JSSpace is JavaScript's \s as a Go regexp class (Go's \s is ASCII only): use it where a Node regexp had \s and
// the text may hold other spaces.
const JSSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// IsJSSpace: the characters String.prototype.trim removes (WhiteSpace and LineTerminator).
func IsJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// Trim is String.prototype.trim.
func Trim(s string) string { return strings.TrimFunc(s, IsJSSpace) }

// Len16 is a string's .length (UTF-16 code units).
func Len16(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// Slice16 is s.slice(start, end) in UTF-16 code units. A surrogate pair cut in half becomes U+FFFD, as Node writes
// such a string to SQLite.
func Slice16(s string, start, end int) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	n := len(s)
	if !ascii {
		n = Len16(s)
	}
	if start < 0 {
		start = max(n+start, 0)
	}
	if end < 0 {
		end = max(n+end, 0)
	}
	start, end = min(start, n), min(end, n)
	if start >= end {
		return ""
	}
	if ascii {
		return s[start:end]
	}
	if start == 0 && end == n {
		return s
	}
	u := utf16.Encode([]rune(s))
	return string(utf16.Decode(u[start:end]))
}
