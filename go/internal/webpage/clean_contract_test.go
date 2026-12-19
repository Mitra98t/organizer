package webpage

// The assertions of the first tests of test/webpage.test.js (which called server/webpage.js directly), on the Go
// functions: what the cleaning must remove and keep, and the card of a page drawn by scripts. TestSameAsNode checks
// that the outputs are Node's; these say what they must contain, whoever made them.

import (
	"regexp"
	"strings"
	"testing"
)

const boardPage = `<!doctype html><html><head><title>Board X</title>
<link rel="stylesheet" href="/s.css"><script>alert(1)</script><script src="/app.js"></script>
<meta http-equiv="refresh" content="0;url=/elsewhere"><base href="https://evil.example/"></head>
<body onload="steal()"><h1 style="height:50vh">Board X</h1><a href="javascript:alert(1)">bad</a> <a href="/next">next</a>
<img data-src="/i.png" src="data:image/gif;base64,R0lGOD" loading="lazy"><iframe src="/x"></iframe><object data="/y"></object>
<p>v1</p></body></html>`

func mustMatch(t *testing.T, s, re, what string) {
	t.Helper()
	if !regexp.MustCompile(re).MatchString(s) {
		t.Errorf("%s: %s does not match in\n%s", what, re, s)
	}
}

func TestCleaningRemovesScriptsFramesHandlersRedirects(t *testing.T) {
	out := CleanPage(boardPage, "https://shop.example/board", map[string]string{"https://shop.example/s.css": ".a{height:100vh;background:url(bg.png)}"}, "")
	for _, bad := range []string{"<script", "alert(", "onload", "javascript:", "<iframe", "<object", "http-equiv", "evil.example"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q left in the cleaned page", bad)
		}
	}
	mustMatch(t, out, `<base href="https://shop\.example/board">`, "base")
	mustMatch(t, out, `<style data-href="https://shop\.example/s\.css">\.a\{height:900px;background:url\("https://shop\.example/bg\.png"\)\}</style>`, "the sheet inlined")
	mustMatch(t, out, `style="height:450px"`, "vh in a style attribute")
	mustMatch(t, out, `<img data-src="/i\.png" src="/i\.png">`, "lazy image loaded now, without loading=lazy")
	mustMatch(t, out, `(?i)^<!doctype html>`, "doctype")

	if got, want := FixCss("a{min-height:calc(100vh - 2.5svh);width:10vmin}.b{position :fixed}.c{position:-webkit-sticky}"),
		"a{min-height:calc(900px - 22.5px);width:90px}.b{position:absolute}.c{position:relative}"; got != want {
		t.Errorf("FixCss:\n got  %s\n want %s", got, want)
	}
	if got, want := AbsCss(`@import "x.css"; a{background:url('../i.png')} b{background:url(data:image/png;base64,AA)}`, "https://s.example/css/m.css"),
		`@import "https://s.example/css/x.css"; a{background:url("https://s.example/i.png")} b{background:url(data:image/png;base64,AA)}`; got != want {
		t.Errorf("AbsCss:\n got  %s\n want %s", got, want)
	}
	if got := DecodeHtml([]byte{0x63, 0x61, 0x66, 0xe8}, "text/html; charset=iso-8859-1"); got != "cafè" {
		t.Errorf("DecodeHtml: %q", got)
	}
}

func TestPageDrawnByScriptsBecomesACard(t *testing.T) {
	shop := CleanPage(`<html><head><title>Rotary encoder EC11 - Shop</title>
    <meta property="og:title" content="Rotary encoder EC11, 20 detents">
    <meta property="og:image" content="//img.shop.example/ec11.jpg">
    <meta property="og:site_name" content="Shop">
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Encoder EC11 <20 detents>",
      "image":["https://img.shop.example/ec11-side.jpg"],"offers":{"@type":"Offer","price":"1.20","priceCurrency":"EUR"}}</script>
    <script>window.app = 1</script></head>
    <body><noscript>Your browser does not support JavaScript!</noscript><div id="root"></div>
    <footer>Help · Returns · Privacy</footer></body></html>`, "https://www.shop.example/item/42.html", nil, "2026-11-19T12:05:00.000Z")
	if !NeedsScripts(shop) {
		t.Error("the shop's page needs its scripts")
	}
	if strings.Contains(shop, "window.app") {
		t.Error("its script is left")
	}
	card := Preview(shop, func(s string) string { return s })
	mustMatch(t, card, `<h1>Encoder EC11 &lt;20 detents&gt;</h1>`, "the JSON-LD name, escaped")
	mustMatch(t, card, `<p class="price">1\.20 EUR</p>`, "price")
	mustMatch(t, card, `src="https://img\.shop\.example/ec11-side\.jpg"`, "the JSON-LD image")
	mustMatch(t, card, `src="https://img\.shop\.example/ec11\.jpg"`, "og:image without the scheme")
	mustMatch(t, card, `data-saved="2026-11-19T12:05:00.000Z"`, "the date of the copy stays")
	if regexp.MustCompile(`(?i)<script`).MatchString(card) {
		t.Error("a script in the card")
	}
	// A normal page stays as it is.
	article := CleanPage(`<html><body><noscript>Enable JavaScript for comments</noscript><h1>Datasheet notes</h1>
    <p>`+strings.Repeat("The EC11 has 20 detents and a push switch. ", 20)+`</p><img src="a.png"><img src="b.png"><img src="c.png"></body></html>`,
		"https://blog.example/ec11", nil, "")
	if NeedsScripts(article) {
		t.Error("an article does not need scripts")
	}
}
