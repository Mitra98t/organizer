package util

import (
	"math"
	"testing"
)

// The expected values are what JavaScript prints.

func TestNumberToString(t *testing.T) {
	for _, c := range []struct {
		n    float64
		want string
	}{
		{0, "0"}, {1, "1"}, {-1, "-1"}, {0.1, "0.1"}, {1e21, "1e+21"}, {1e-7, "1e-7"}, {123456789012345680000, "123456789012345680000"},
		{1.5e-7, "1.5e-7"}, {0.000001, "0.000001"}, {1234.5678, "1234.5678"}, {1 << 53, "9007199254740992"}, {-2.5e30, "-2.5e+30"},
		{5e-324, "5e-324"}, {1.0 / 3, "0.3333333333333333"}, {100, "100"}, {1e20, "100000000000000000000"},
		{math.NaN(), "NaN"}, {math.Inf(-1), "-Infinity"},
	} {
		if got := NumberToString(c.n); got != c.want {
			t.Errorf("%v: %q, want %q", c.n, got, c.want)
		}
	}
}

func TestStringToNumber(t *testing.T) {
	for s, want := range map[string]string{
		"": "0", " 12 ": "12", "0x1A": "26", "0b11": "3", "0o17": "15", "1e3": "1000", "-1.5": "-1.5", ".5": "0.5", "5.": "5",
		"abc": "NaN", "Infinity": "Infinity", "-Infinity": "-Infinity", "12px": "NaN", "+7": "7", "- 7": "NaN",
		" \u00a0\ufeff42\u2028": "42", "1_000": "NaN", "0x": "NaN", "-0x10": "NaN",
	} {
		if got := NumberToString(StringToNumber(s)); got != want {
			t.Errorf("Number(%q) = %s, want %s", s, got, want)
		}
	}
}

func TestStr(t *testing.T) {
	for _, c := range []struct {
		in   any
		max  int
		want string
	}{
		{"héllo wörld 😀 ok", 7, "héllo w"},
		{"😀😀", 7, "😀😀"},
		{"  \u00a0trim me\ufeff ", 7, "trim me"},
		{"ab😀cd", 3, "ab�"}, // half a surrogate pair, as JavaScript writes it as UTF-8
		{nil, 10, ""},
		{12.5, 10, "12.5"},
		{true, 10, "true"},
		{[]any{"a", nil, 1.0}, 10, "a,,1"},
		{map[string]any{"a": 1.0}, 100, "[object Object]"},
	} {
		if got := Str(c.in, c.max); got != c.want {
			t.Errorf("str(%v, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

func TestJSONDoesNotEscapeHTML(t *testing.T) {
	if got := JSON(map[string]any{"a": "<b>&"}); got != `{"a":"<b>&"}` {
		t.Errorf("%s", got)
	}
}
