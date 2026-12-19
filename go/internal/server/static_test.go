package server

import "testing"

// The static files' ETag carries mtimeMs.toString(36): the expected values are what V8 (the browsers') prints.
func TestRadix36(t *testing.T) {
	for _, c := range []struct {
		n    float64
		want string
	}{
		{1797626071272.123, "mxtg5drc.4fh"},
		{1734512345678.5, "m4tnv7f2.i"},
		{1734512345678.999999, "m4tnv7f3"},
		{0.1, "0.3lllllllllm"},
		{123456789.987654321, "21i3v9.zk"},
		{1766000000000.0001, "mjaeswzk"},
		{1, "1"},
		{35.99999999999999, "z.zzzzzzzzz"},
	} {
		if got := toRadix36(c.n); got != c.want {
			t.Errorf("%v: %q, want %q", c.n, got, c.want)
		}
	}
}

func TestResolveDots(t *testing.T) {
	for in, want := range map[string]string{
		"/":                 "/",
		"/a/b/../c":         "/a/c",
		"/a/./b/":           "/a/b/",
		"/../../etc/passwd": "/etc/passwd",
		"/a/%2e%2E/b":       "/b",
		"/a/b/..":           "/a/",
		"/api/items/x%2Fy":  "/api/items/x%2Fy",
	} {
		if got := resolveDots(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
