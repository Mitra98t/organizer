package webpage

// The cleaning and the addresses against Node's own functions (server/webpage.js, the URL class): the same inputs
// must give the same text. Node's answers are in testdata/node.json with the inputs they were given, recorded with
// NODE_GOLDEN=1 (see internal/golden): when the cases below change, record again while Node is there.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"organizer/internal/config"
	"organizer/internal/golden"
)

const nodeScript = `
const input = JSON.parse(require('fs').readFileSync(0, 'utf8'));
(async () => {
  const w = await import(process.env.WEBPAGE_JS);
  const abs = (u, b) => { try { return new URL(u, b ?? undefined).href; } catch { return null; } };
  const out = {
    urls: input.urls.map(([u, b]) => abs(u, b)),
    clean: input.pages.map(([html, base, sheets, saved]) => w.cleanPage(html, base, { sheets: new Map(Object.entries(sheets)), savedAt: saved || null })),
    fixCss: input.css.map(c => w.fixCss(c)),
    absCss: input.css.map(c => w.absCss(c, 'https://s.example/css/main.css')),
    needs: input.pages.map(([html]) => w.needsScripts(html)),
    preview: input.pages.map(([html, base]) => w.preview(w.cleanPage(html, base, {}))),
    decode: input.bytes.map(([b64, type]) => w.decodeHtml(Buffer.from(b64, 'base64'), type)),
  };
  process.stdout.write(JSON.stringify(out));
})();
`

type nodeOut struct {
	URLs    []*string `json:"urls"`
	Clean   []string  `json:"clean"`
	FixCss  []string  `json:"fixCss"`
	AbsCss  []string  `json:"absCss"`
	Needs   []bool    `json:"needs"`
	Preview []string  `json:"preview"`
	Decode  []string  `json:"decode"`
}

var urlCases = [][2]any{
	{"http://a/^|{}`\"<>!$()*[]@x y", nil}, {"HTTP://ExAmple.COM:80", nil}, {"http://0x7f.1/", nil}, {"http://2130706433", nil},
	{"http://[::ffff:1.2.3.4]/", nil}, {"data:text/x,a b?c d#e f", nil}, {"/s.css", "about:blank"}, {"#x", "about:blank"},
	{"mailto:A B", nil}, {"http://a/b/../c/./d/..", nil}, {"http://user:p@ss@h/", nil},
	{"//cdn.example/x.css", "https://site.example/a/b"}, {"http://münchen.de/", nil}, {"http://a/?q=a b'c\"", nil},
	{"javascript:alert(1)", nil}, {"  http://a/\tb\n", nil}, {"http://a/%2e%2E/x", nil}, {"http://a:65536/", nil},
	{"http://a b/", nil}, {"http://a%41/", nil}, {"foo://Host/x", nil}, {"http://[::1]:8080/", nil}, {"http://1.2.3/", nil},
	{"http://999999999999/", nil}, {"http://a.b.0x1g/", nil}, {"img/bg.png", "https://shop.example/css/s.css"},
	{"../i.png", "https://s.example/css/m.css"}, {"?page=2", "https://s.example/list?page=1#top"},
	{"#frag", "https://s.example/a?b"}, {"", "https://s.example/a?b#c"}, {"https:other.example/x", "https://s.example/"},
	{"http:/x", "https://s.example/a/b"}, {"\\\\cdn.example\\x", "https://s.example/"}, {"file:///etc/passwd", nil},
	{"https://s.example:443/x", nil}, {"https://s.example:0443/x", nil}, {"ws://s.example:80/", nil},
	{"https://[2001:DB8:0:0:1:0:0:1]/", nil}, {"https://[1:0:0:2:0:0:0:3]/", nil}, {"https://xn--mnchen-3ya.de/", nil},
	{"https://EXAMPLE.com./a", nil}, {"https://s.example/%7euser/ä", nil}, {"https://s.example/a#b c\"", nil},
	{"//", "https://s.example/"}, {"///x", "https://s.example/"}, {"x:", nil}, {"https://", nil},
	{"https://0/", nil}, {"https://0x/", nil}, {"https://08/", nil}, {"https://1.2.3.4.5/", nil}, {"https://256.1/", nil},
	{"blob:https://s.example/uuid", nil}, {"https://a.example/b/c/../../../d", nil}, {"https://s.example/a/./b/.", nil},
}

var cssCases = []string{
	`a{min-height:calc(100vh - 2.5svh);width:10vmin}.b{position :fixed}.c{position:-webkit-sticky}`,
	`@import "x.css"; a{background:url('../i.png')} b{background:url(data:image/png;base64,AA)}`,
	`.x{height:33.335vh;top:-.5dvh;left:1.005vmax;w:0.001vh} .y{background:url( "img/a b.png" ) , url(#m)}`,
	`@import 'theme.css' screen; .z{width:expression(alert(1));height:100VH;position: STICKY}`,
	`.q{background:url( 'unterminated )}`,
}

var pageCases = [][4]any{
	{`<!doctype html><html><head><title>Board X</title>
<link rel="stylesheet" href="/s.css"><script>alert(1)</script><script src="/app.js"></script>
<meta http-equiv="refresh" content="0;url=/elsewhere"><base href="https://evil.example/"></head>
<body onload="steal()"><h1 style="height:50vh">Board X</h1><a href="javascript:alert(1)">bad</a> <a href="/next">next</a>
<img data-src="/i.png" src="data:image/gif;base64,R0lGOD" loading="lazy"><iframe src="/x"></iframe><object data="/y"></object>
<p>v1</p></body></html>`, "https://shop.example/board", map[string]string{"https://shop.example/s.css": ".a{height:100vh;background:url(bg.png)}</style><script>x</script>"}, ""},
	{`<html><head><title>Rotary encoder EC11 - Shop</title>
    <meta property="og:title" content="Rotary encoder EC11, 20 detents">
    <meta property="og:image" content="//img.shop.example/ec11.jpg">
    <meta property="og:site_name" content="Shop">
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Encoder EC11 <20 detents>",
      "image":["https://img.shop.example/ec11-side.jpg"],"offers":{"@type":"Offer","price":"1.20","priceCurrency":"EUR"}}</script>
    <script>window.app = 1</script></head>
    <body><noscript>Your browser does not support JavaScript!</noscript><div id="root"></div>
    <footer>Help · Returns · Privacy</footer></body></html>`, "https://www.shop.example/item/42.html", map[string]string{}, "2026-11-19T12:05:00.000Z"},
	{`<html><body><noscript>Enable JavaScript for comments</noscript><h1>Datasheet notes</h1>
    <p>` + strings.Repeat("The EC11 has 20 detents and a push switch. ", 20) + `</p><img src="a.png"><img src="b.png"><img src="c.png"></body></html>`, "https://blog.example/ec11", map[string]string{}, ""},
	{`<HTML><HEAD><META CHARSET="iso-8859-1"><meta name="Referrer" content="unsafe-url"><LINK REL="icon" HREF="/f.ico">
<link rel="alternate stylesheet" href="/alt.css"><link rel="stylesheet" media="print" href="p.css?a=1&amp;b=2"></HEAD>
<BODY ONCLICK='x()'><IFRAME src=x>a<iframe>b</IFRAME>c</iframe><Frameset><frame src=a></FRAMESET>
<img src="spacer.gif" data-lazy-src="/big.jpg" data-srcset="/big.jpg 1x, /big2.jpg 2x" loading=lazy>
<form action="javascript:void(0)" formaction='  javascript:x'><svg><a xlink:href="javascript:y">z</a></svg>
<div style="top:10vh;position:fixed">$&amp;</div><img data-src="/x-$&-$1.png" src=""><!-- comment <script> -->
<style>.a{height:20vh}</style><style data-x>.b{position:sticky}</style><embed src=x><noembed>n</noembed><portal src=p></portal>
</BODY></HTML>`, "https://legacy.example/dir/page.php?id=3", map[string]string{}, ""},
	{`plain text without tags`, "about:blank", map[string]string{}, ""},
	{`<p>short</p><noscript>please enable JS</noscript>`, "https://ex.example", map[string]string{}, ""},
	{`<html><head><meta property="og:description" content="A &amp; B &lt;ok&gt;"><meta name="description" content="second">
<script type='application/ld+json'>[{"@graph":[{"name":"Kit","image":{"url":"/k.png"},"offers":[{"lowPrice":3,"highPrice":5,"priceCurrency":"USD"}]}]}]</script>
<meta property="product:price:currency" content="EUR"></head><body></body></html>`, "https://www.kits.example/k", map[string]string{}, ""},
	{`<body><template data-ld>{"@type":["Thing","Product"],"name":{"x":1},"offers":"cheap"}</template></body>`, "http://[::1]:8080/p", map[string]string{}, ""},
}

var byteCases = [][2]string{
	{base64.StdEncoding.EncodeToString([]byte{0x63, 0x61, 0x66, 0xe8}), "text/html; charset=iso-8859-1"},
	{base64.StdEncoding.EncodeToString([]byte("<meta charset=\"windows-1251\">\xcf\xf0\xe8")), ""},
	{base64.StdEncoding.EncodeToString([]byte("\xef\xbb\xbfok \xe2\x82a \xff \xf0\x9f\x98")), "text/html"},
	{base64.StdEncoding.EncodeToString([]byte("x")), "text/html; charset=bogus-1"},
	{base64.StdEncoding.EncodeToString([]byte("<meta charset=shift_jis>\x93\xfa\x96\x7b")), ""},
	{base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 'h', 0, 'i', 0}), "text/html; charset=utf-16le"},
}

// recorded is testdata/node.json: the inputs and Node's answers to them.
type recorded struct {
	Input json.RawMessage `json:"input"`
	Out   nodeOut         `json:"out"`
}

func TestSameAsNode(t *testing.T) {
	var urls [][2]any
	urls = append(urls, urlCases...)
	var pages [][4]any
	pages = append(pages, pageCases...)
	in, _ := json.Marshal(map[string]any{"urls": urls, "pages": pages, "css": cssCases, "bytes": byteCases})
	file := filepath.Join("testdata", "node.json")
	if golden.Update() {
		cmd := exec.Command(golden.Node(t), "--disable-warning=ExperimentalWarning", "-e", nodeScript)
		cmd.Dir = config.AppRoot
		cmd.Env = append(os.Environ(), "DATA_DIR="+filepath.Join(t.TempDir(), "data"),
			"WEBPAGE_JS="+filepath.Join(config.AppRoot, "server", "webpage.js"))
		cmd.Stdin = bytes.NewReader(in)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		raw, err := cmd.Output()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, stderr.String())
		}
		var out nodeOut
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		golden.WriteJSON(t, file, recorded{Input: in, Out: out})
	}
	var rec recorded
	golden.ReadJSON(t, file, &rec)
	var a, b any
	json.Unmarshal(in, &a)
	json.Unmarshal(rec.Input, &b)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the cases changed since Node's answers were recorded: NODE_GOLDEN=1 go test ./internal/webpage (needs node)")
	}
	want := rec.Out
	for i, c := range urlCases {
		var got *string
		var base *URL
		ok := true
		if b, isStr := c[1].(string); isStr {
			if base = ParseURL(b, nil); base == nil {
				ok = false
			}
		}
		if ok {
			if u := ParseURL(c[0].(string), base); u != nil {
				h := u.Href()
				got = &h
			}
		}
		if (got == nil) != (want.URLs[i] == nil) || (got != nil && *got != *want.URLs[i]) {
			t.Errorf("URL %q base %v: got %v, node %v", c[0], c[1], deref(got), deref(want.URLs[i]))
		}
	}
	for i, c := range pageCases {
		sheets := c[2].(map[string]string)
		got := CleanPage(c[0].(string), c[1].(string), sheets, c[3].(string))
		if got != want.Clean[i] {
			t.Errorf("cleanPage %d:\n go: %s\nnode: %s", i, got, want.Clean[i])
		}
		if n := NeedsScripts(c[0].(string)); n != want.Needs[i] {
			t.Errorf("needsScripts %d: go %v, node %v", i, n, want.Needs[i])
		}
		if p := Preview(CleanPage(c[0].(string), c[1].(string), nil, ""), func(s string) string { return s }); p != want.Preview[i] {
			t.Errorf("preview %d:\n go: %s\nnode: %s", i, p, want.Preview[i])
		}
	}
	for i, c := range cssCases {
		if got := FixCss(c); got != want.FixCss[i] {
			t.Errorf("fixCss %d:\n go: %s\nnode: %s", i, got, want.FixCss[i])
		}
		if got := AbsCss(c, "https://s.example/css/main.css"); got != want.AbsCss[i] {
			t.Errorf("absCss %d:\n go: %s\nnode: %s", i, got, want.AbsCss[i])
		}
	}
	for i, c := range byteCases {
		b, _ := base64.StdEncoding.DecodeString(c[0])
		if got := DecodeHtml(b, c[1]); got != want.Decode[i] {
			t.Errorf("decodeHtml %d: go %q, node %q", i, got, want.Decode[i])
		}
	}
}

func deref(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}
