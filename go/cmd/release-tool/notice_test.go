package main

// The app's notice for servers without native support (native/src-tauri/src/notice.js, injected by the app into its
// window), run here in a small stand-in of the page with goja, a JavaScript engine in pure Go (no browser, no Node):
// which servers get it and which do not. It is tested here, with the other things a release of the app ships; in
// the real webview: native/AUDIT.md.

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dop251/goja"
)

type page struct {
	url    string
	info   map[string]any
	marker bool   // native.js loaded
	lang   string // navigator.language
	frame  bool   // a frame, not the top window
}

// harness makes the page's globals: window is the global object; location and URL are resolved with net/url.
const harness = `
var window = globalThis;
var body = [];
var timers = [];
function el() {
  return { style: {}, setAttribute: function () {}, append: function () { this.kids = Array.prototype.slice.call(arguments); },
    remove: function () { body.splice(body.indexOf(this), 1); } };
}
function mkURL(rel, base) {
  var o = __resolve(String(rel), base === undefined ? '' : String(base));
  if (o.error) throw new TypeError(o.error);
  o.toString = function () { return this.href; };
  return o;
}
globalThis.URL = function (rel, base) { return mkURL(rel, base); };
globalThis.location = mkURL(PAGE);
globalThis.navigator = { language: LANG };
globalThis.document = { readyState: 'complete', body: { append: function (e) { body.push(e); } }, createElement: el,
  getElementById: function () { return null; } };
globalThis.sessionStorage = { getItem: function () { return null; }, setItem: function () {} };
globalThis.setTimeout = function (f) { timers.push(f); };
globalThis.addEventListener = function () {};
globalThis.fetch = async function (u) {
  if (String(u) !== mkURL('api/info', PAGE).href) throw new Error('fetched ' + u);
  return { ok: true, json: async function () { return INFO; } };
};
if (MARKER) globalThis.__organizerNative = true;
globalThis.top = FRAME ? {} : globalThis;
`

// run runs notice.js on the page: the banner's text, or "" when it shows none.
func run(t *testing.T, script string, p page) string {
	t.Helper()
	vm := goja.New()
	vm.Set("__resolve", func(rel, base string) map[string]any {
		u, err := url.Parse(rel)
		if err == nil && base != "" {
			var b *url.URL
			if b, err = url.Parse(base); err == nil {
				u = b.ResolveReference(u)
			}
		}
		if err != nil || u.Scheme == "" {
			return map[string]any{"error": "Invalid URL: " + rel}
		}
		return map[string]any{"href": u.String(), "protocol": u.Scheme + ":", "hostname": u.Hostname()}
	})
	info, _ := json.Marshal(p.info)
	if p.lang == "" {
		p.lang = "en-US"
	}
	vm.Set("PAGE", p.url)
	vm.Set("LANG", p.lang)
	vm.Set("MARKER", p.marker)
	vm.Set("FRAME", p.frame)
	if _, err := vm.RunString("var INFO = " + string(info) + ";" + harness); err != nil {
		t.Fatalf("harness: %v", err)
	}
	if _, err := vm.RunString(script); err != nil {
		t.Fatalf("notice.js: %v", err)
	}
	// The timers (the check, a few seconds after the load), each to its end: goja runs the promises' jobs when
	// RunString returns, so the outcome is read by the next one.
	if _, err := vm.RunString(`var done = false, failed = null;
(async function () { for (var i = 0; i < timers.length; i++) await timers[i](); })().then(function () { done = true; }, function (e) { failed = String(e); });`); err != nil {
		t.Fatalf("timers: %v", err)
	}
	v, err := vm.RunString(`JSON.stringify({ done: done, failed: failed, text: body.length ? body[0].kids[0].textContent : '' })`)
	if err != nil {
		t.Fatalf("timers: %v", err)
	}
	var out struct {
		Done   bool
		Failed *string
		Text   string
	}
	json.Unmarshal([]byte(v.String()), &out)
	if out.Failed != nil || !out.Done {
		t.Fatalf("the check did not end: %+v", out)
	}
	return out.Text
}

func TestNotice(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "native", "src-tauri", "src", "notice.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	const server = "https://organizer.example.com/"

	// An older server, its UI without native.js: the notice, with its version, in the system's language.
	text := run(t, script, page{url: server, info: map[string]any{"app": "organizer", "version": "0.34.0", "api": 1}})
	if !strings.Contains(text, "This server (Organizer 0.34.0) does not support the app's native features yet") {
		t.Errorf("older server: %q", text)
	}
	it := run(t, script, page{url: server, info: map[string]any{"app": "organizer", "version": "0.34.0"}, lang: "it-IT"})
	if !strings.Contains(it, "Questo server (Organizer 0.34.0) non supporta ancora") {
		t.Errorf("older server, in Italian: %q", it)
	}

	// Servers with native support, and pages that are not the server's UI: nothing.
	for name, p := range map[string]page{
		"the Go server (minApp)": {url: server, info: map[string]any{"app": "organizer", "version": "0.35.0", "minApp": "0.35.0-rc.5"}},
		"native.js loaded":       {url: server, info: map[string]any{"app": "organizer", "version": "0.35.0"}, marker: true},
		"something else":         {url: server, info: map[string]any{"app": "something-else"}},
		"the picker":             {url: "tauri://localhost/index.html", info: map[string]any{"app": "organizer"}},
		"the picker on Windows":  {url: "http://tauri.localhost/index.html", info: map[string]any{"app": "organizer"}},
		"a frame":                {url: server, info: map[string]any{"app": "organizer", "version": "0.34.0"}, frame: true},
	} {
		if text := run(t, script, p); text != "" {
			t.Errorf("%s: %q", name, text)
		}
	}
}
