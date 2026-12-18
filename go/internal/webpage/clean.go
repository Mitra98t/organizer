package webpage

// Web pages in the app: the little browser for an item's link and link documents, shown like a PDF with notes.
// The server downloads the page (only public addresses, see remote.go), takes the scripts away, puts the style
// sheets inside it and gives it to the app, which shows it in a frame without scripts (sandbox).
//
// The page is drawn at a fixed width (WIDTH in docview.js) and as tall as its content, without its own scroll:
// units tied to the window's height (vh) and fixed or sticky elements would grow or repeat with it, so they become
// pixels of a VIEW_H window and normal elements.
//
// The cleaning is webpage.js's, regexp by regexp and in the same order, so a page saved by the Go server is the
// one Node saved.

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/htmlindex"

	"organizer/internal/util"
)

const (
	pageMax  = 6 * 1048576
	cssMax   = 2 * 1048576
	cssFiles = 30
	viewH    = 900 // px of the window the page is drawn for (1vh = 9px)
	viewW    = 1280
)

// ---------- cleaning ----------

var attrRes = map[string]*regexp.Regexp{}
var setAttrRes = map[string]*regexp.Regexp{}

func attrRe(name string) *regexp.Regexp {
	if re, ok := attrRes[name]; ok {
		return re
	}
	panic("webpage: attribute regexp not prepared: " + name)
}

func init() {
	for _, n := range []string{"http-equiv", "charset", "name", "rel", "href", "media", "style", "data-src", "data-lazy-src",
		"data-original", "data-srcset", "data-lazy-srcset", "src", "srcset", "loading", "content"} {
		q := regexp.QuoteMeta(n)
		attrRes[n] = jsre(`(?i)\s` + q + `\s*=\s*("([^"]*)"|'([^']*)'|([^\s>]+))`)
		setAttrRes[n] = jsre(`(?i)\s` + q + `\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)`)
	}
}

// attr is the value of an attribute in a tag; ok false when the tag does not have it (undefined).
func attr(tag, name string) (string, bool) {
	idx := attrRe(name).FindStringSubmatchIndex(tag)
	if idx == nil {
		return "", false
	}
	g := groups{tag, idx}
	for i := 2; i <= 4; i++ {
		if v, ok := g.get(i); ok {
			return v, true
		}
	}
	return "", false
}

// attrS is attr(tag, name) || ” as a string.
func attrS(tag, name string) string { v, _ := attr(tag, name); return v }

var entReplacer = []struct{ from, to string }{{"&amp;", "&"}, {"&quot;", `"`}, {"&#39;", "'"}, {"&apos;", "'"}, {"&lt;", "<"}, {"&gt;", ">"}}

func decodeEnt(s string) string {
	for _, r := range entReplacer {
		s = strings.ReplaceAll(s, r.from, r.to)
	}
	return s
}

func escAttr(s string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;").Replace(s)
}

func escHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

var tagEndRe = jsre(`\s*\/?>$`)

func setAttr(tag, name, value string) string {
	re := setAttrRes[name]
	v := " " + name + `="` + escAttr(value) + `"`
	if re.MatchString(tag) {
		return replaceStr(re, tag, false, v) // a string replacement: "$&" in the value is expanded, as in Node
	}
	return replaceFn(tagEndRe, tag, false, func(g groups) string { return v + g.str(0) })
}

func dropAttr(tag, name string) string { return setAttrRes[name].ReplaceAllString(tag, "") }

var (
	vhRe      = jsre(`(?i)(-?\d*\.?\d+)(?:s|d|l)?vh\b`)
	vminRe    = jsre(`(?i)(-?\d*\.?\d+)vmin\b`)
	vmaxRe    = jsre(`(?i)(-?\d*\.?\d+)vmax\b`)
	fixedRe   = jsre(`(?i)position\s*:\s*fixed`)
	stickyRe  = jsre(`(?i)position\s*:\s*(?:-webkit-)?sticky`)
	exprRe    = jsre(`(?i)expression\s*\(`)
	cssURLRe  = jsre(`(?i)url\(\s*(?:'([^'")]+)'|"([^'")]+)"|([^'")]+))\s*\)`)
	importRe  = jsre(`(?i)@import\s+(?:'([^'"]+)'|"([^'"]+)")`)
	dataOrRef = regexp.MustCompile(`(?i)^(data:|#)`)
)

func pxOf(re *regexp.Regexp, css string, k float64) string {
	return replaceFn(re, css, true, func(g groups) string {
		return util.NumberToString(toFixedNum(num(g.str(1))*k/100, 2)) + "px"
	})
}

// FixCss makes CSS fit for a page drawn as tall as its content (see above).
func FixCss(css string) string {
	css = pxOf(vhRe, css, viewH)
	css = pxOf(vminRe, css, math.Min(viewW, viewH))
	css = pxOf(vmaxRe, css, math.Max(viewW, viewH))
	css = fixedRe.ReplaceAllLiteralString(css, "position:absolute")
	css = stickyRe.ReplaceAllLiteralString(css, "position:relative")
	return exprRe.ReplaceAllLiteralString(css, "x(")
}

// AbsCss makes the addresses in a style sheet downloaded on its own absolute (the page's base is the page's address).
func AbsCss(css, base string) string {
	css = replaceFn(cssURLRe, css, true, func(g groups) string {
		u := g.str(1) + g.str(2) + g.str(3) // the one that matched
		if dataOrRef.MatchString(util.Trim(u)) {
			return g.str(0)
		}
		return `url("` + Abs(util.Trim(u), base) + `")`
	})
	return replaceFn(importRe, css, true, func(g groups) string {
		return `@import "` + Abs(g.str(1)+g.str(2), base) + `"`
	})
}

var (
	typeCharsetRe = regexp.MustCompile(`(?i)charset=["']?([\w-]+)`)
	metaCharsetRe = regexp.MustCompile(`(?i)<meta[^>]+charset=["']?([\w-]+)`)
)

func charsetOf(buf []byte, typ string) string {
	if m := typeCharsetRe.FindStringSubmatch(typ); m != nil {
		return m[1]
	}
	head := buf[:min(len(buf), 4096)]
	latin1 := make([]rune, len(head))
	for i, b := range head {
		latin1[i] = rune(b)
	}
	if m := metaCharsetRe.FindStringSubmatch(string(latin1)); m != nil {
		return m[1]
	}
	return "utf-8"
}

// DecodeHtml is new TextDecoder(charset).decode(buf): the charset of the Content-Type or of the page's <meta>,
// by the encoding standard's labels (iso-8859-1 is windows-1252…); an unknown one reads as UTF-8.
func DecodeHtml(buf []byte, typ string) string {
	label := strings.ToLower(util.Trim(charsetOf(buf, typ)))
	enc, err := htmlindex.Get(label)
	if err != nil {
		return decodeUTF8(buf)
	}
	canon, _ := htmlindex.Name(enc)
	switch canon {
	case "utf-8", "replacement": // TextDecoder refuses "replacement" (iso-2022-kr…): Node fell back to UTF-8

		return decodeUTF8(buf)
	case "utf-16le", "utf-16be":
		out, err := enc.NewDecoder().Bytes(buf)
		if err != nil {
			return decodeUTF8(buf)
		}
		return strings.TrimPrefix(string(out), "\uFEFF")
	}
	out, err := enc.NewDecoder().Bytes(buf)
	if err != nil {
		return decodeUTF8(buf)
	}
	return string(out)
}

// decodeUTF8 is TextDecoder('utf-8'): the BOM dropped, each maximal invalid sequence one U+FFFD.
func decodeUTF8(b []byte) string {
	if len(b) >= 3 && b[0] == 0xef && b[1] == 0xbb && b[2] == 0xbf {
		b = b[3:]
	}
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || n > 1 {
			out.WriteRune(r)
			i += n
			continue
		}
		// The longest prefix of a valid sequence counts as one error (the encoding standard's "maximal subpart").
		out.WriteRune(utf8.RuneError)
		i += maximalSubpart(b[i:])
	}
	return out.String()
}

func maximalSubpart(b []byte) int {
	c := b[0]
	var need int
	lo, hi := byte(0x80), byte(0xbf)
	switch {
	case c >= 0xc2 && c <= 0xdf:
		need = 1
	case c == 0xe0:
		need, lo = 2, 0xa0
	case c >= 0xe1 && c <= 0xec, c == 0xee, c == 0xef:
		need = 2
	case c == 0xed:
		need, hi = 2, 0x9f
	case c == 0xf0:
		need, lo = 3, 0x90
	case c >= 0xf1 && c <= 0xf3:
		need = 3
	case c == 0xf4:
		need, hi = 3, 0x8f
	default:
		return 1
	}
	n := 1
	for k := 0; k < need && n < len(b); k++ {
		x := b[n]
		if x < lo || x > hi {
			break
		}
		lo, hi = 0x80, 0xbf
		n++
	}
	return n
}

var (
	commentRe     = regexp.MustCompile(`<!--[\s\S]*?-->`)
	ldJSONRe      = jsre(`(?i)<script\b[^>]*type\s*=\s*["']?application\/ld\+json["']?[^>]*>([\s\S]*?)<\/script\s*>`)
	scriptElRe    = jsre(`(?i)<script\b[\s\S]*?<\/script\s*>`)
	scriptTagRe   = jsre(`(?i)<script\b[^>]*>`)
	framesEl      = newElementRe("iframe", "frame", "frameset", "object", "applet", "portal", "noembed")
	framesTagRe   = jsre(`(?i)<\/?(iframe|frame|frameset|object|embed|applet|portal|base)\b[^>]*>`)
	metaTagRe     = jsre(`(?i)<meta\b[^>]*>`)
	referrerRe    = regexp.MustCompile(`(?i)^referrer$`)
	linkTagRe     = jsre(`(?i)<link\b[^>]*>`)
	stylesheetRe  = regexp.MustCompile(`\bstylesheet\b`)
	alternateRe   = regexp.MustCompile(`\balternate\b`)
	iconRe        = regexp.MustCompile(`\bicon\b`)
	stylesheetIRe = regexp.MustCompile(`(?i)\bstylesheet\b`)
	alternateIRe  = regexp.MustCompile(`(?i)\balternate\b`)
	closeStyleRe  = regexp.MustCompile(`(?i)<\/style`)
	styleElRe     = jsre(`(?i)(<style\b[^>]*>)([\s\S]*?)(<\/style\s*>)`)
	dataHrefRe    = regexp.MustCompile(`data-href=`)
	openTagRe     = jsre(`(?i)<([a-z][\w-]*)\b([^>]*)>`)
	onAttrRe      = jsre(`(?i)\s(on[a-z]+)\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)`)
	jsURLRe       = jsre(`(?i)\s(href|src|action|formaction|xlink:href|poster|data)\s*=\s*("\s*javascript:[^"]*"|'\s*javascript:[^']*'|javascript:[^\s>]+)`)
	styleFixRe    = regexp.MustCompile(`(?i)vh|vmin|vmax|fixed|sticky|expression`)
	imgSourceRe   = regexp.MustCompile(`(?i)^(img|source)$`)
	placeholderRe = regexp.MustCompile(`(?i)^data:|blank|placeholder|spacer|lazy`)
	headTagRe     = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	htmlTagRe     = regexp.MustCompile(`(?i)<html\b[^>]*>`)
	doctypeRe     = jsre(`(?i)^\s*<!doctype`)
)

// CleanPage is the page without scripts, frames, plugins and automatic redirects, with the addresses made absolute
// where needed. sheets: address → text of the style sheets already downloaded (put inside the page instead of the
// <link>). savedAt: the moment of a saved copy ("" for none).
func CleanPage(html, base string, sheets map[string]string, savedAt string) string {
	s := commentRe.ReplaceAllLiteralString(html, "")
	// Structured data (JSON-LD: name, images, price of a product) stays, as inert text in a <template>: the preview of
	// pages drawn by scripts reads it (see Preview).
	s = replaceFn(ldJSONRe, s, true, func(g groups) string {
		json := g.str(1)
		if util.Len16(json) < 200000 {
			return "<template data-ld>" + strings.ReplaceAll(json, "<", "\\"+"u003c") + "</template>"
		}
		return ""
	})
	s = scriptElRe.ReplaceAllLiteralString(s, "")
	s = scriptTagRe.ReplaceAllLiteralString(s, "")
	s = framesEl.replace(s, "")
	s = framesTagRe.ReplaceAllLiteralString(s, "")

	s = replaceFn(metaTagRe, s, true, func(g groups) string {
		tag := g.str(0)
		eq := strings.ToLower(attrS(tag, "http-equiv"))
		_, hasCharset := attr(tag, "charset")
		if eq != "" || hasCharset || referrerRe.MatchString(attrS(tag, "name")) {
			return ""
		}
		return tag
	})

	s = replaceFn(linkTagRe, s, true, func(g groups) string {
		tag := g.str(0)
		rel := strings.ToLower(attrS(tag, "rel"))
		href := attrS(tag, "href")
		if !stylesheetRe.MatchString(rel) || alternateRe.MatchString(rel) {
			if iconRe.MatchString(rel) {
				return tag
			}
			return ""
		}
		url := ""
		if href != "" {
			url = Abs(decodeEnt(href), base)
		}
		if url == "" {
			return ""
		}
		media := attrS(tag, "media")
		if css, ok := sheets[url]; ok {
			m := ""
			if media != "" {
				m = ` media="` + escAttr(media) + `"`
			}
			return "<style" + m + ` data-href="` + escAttr(url) + `">` +
				closeStyleRe.ReplaceAllLiteralString(FixCss(AbsCss(css, url)), `<\/style`) + "</style>"
		}
		return setAttr(tag, "href", url)
	})

	s = replaceFn(styleElRe, s, true, func(g groups) string {
		if dataHrefRe.MatchString(g.str(1)) {
			return g.str(0)
		}
		return g.str(1) + FixCss(g.str(2)) + g.str(3)
	})

	// Every opening tag: no on…= handlers, no javascript: addresses, styles fixed, images loaded "later" (by a
	// script that no longer runs) loaded now.
	s = replaceFn(openTagRe, s, true, func(g groups) string {
		t := onAttrRe.ReplaceAllLiteralString(g.str(0), "")
		t = jsURLRe.ReplaceAllString(t, ` ${1}="#"`)
		if style := attrS(t, "style"); style != "" && styleFixRe.MatchString(style) {
			t = setAttr(t, "style", FixCss(decodeEnt(style)))
		}
		if imgSourceRe.MatchString(g.str(1)) {
			lazy := firstOf(attrS(t, "data-src"), attrS(t, "data-lazy-src"), attrS(t, "data-original"))
			lazySet := firstOf(attrS(t, "data-srcset"), attrS(t, "data-lazy-srcset"))
			src := attrS(t, "src")
			if lazy != "" && (src == "" || placeholderRe.MatchString(src)) {
				t = setAttr(t, "src", decodeEnt(lazy))
			}
			if lazySet != "" {
				t = setAttr(t, "srcset", decodeEnt(lazySet))
			}
			t = dropAttr(t, "loading")
		}
		return t
	})

	head := headOf(base, savedAt)
	if headTagRe.MatchString(s) {
		s = replaceFn(headTagRe, s, false, func(g groups) string { return g.str(0) + head })
	} else if htmlTagRe.MatchString(s) {
		s = replaceFn(htmlTagRe, s, false, func(g groups) string { return g.str(0) + "<head>" + head + "</head>" })
	} else {
		s = "<head>" + head + "</head>" + s
	}
	if !doctypeRe.MatchString(s) {
		s = "<!DOCTYPE html>" + s
	}
	return s
}

// firstOf is a || b || c on strings.
func firstOf(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func headOf(base, savedAt string) string {
	saved := ""
	if savedAt != "" {
		saved = ` data-saved="` + escAttr(savedAt) + `"`
	}
	return `<meta charset="utf-8"><base href="` + escAttr(base) + `"><meta name="referrer" content="no-referrer">` +
		`<meta name="organizer-page" content="` + escAttr(base) + `"` + saved + ">"
}

// ---------- pages drawn by scripts ----------
// Some sites (shops like AliExpress) send an empty page that their scripts fill in: without scripts only "Your
// browser does not support JavaScript!" is left. Then the app shows a card with what the page says about itself
// (title, images, price, description: Open Graph, JSON-LD), with the original page one click away.

var (
	invisibleEl = newElementRe("script", "style", "template", "noscript")
	anyTagRe    = regexp.MustCompile(`<[^>]+>`)
	spacesRe    = jsre(`\s+`)
	jsAskedRe   = jsre(`(?i)<noscript\b[^>]*>[\s\S]*?(javascript|enable js|abilita)[\s\S]*?<\/noscript>`)
	bodyRe      = regexp.MustCompile(`(?i)<body\b[^>]*>([\s\S]*)<\/body>`)
	imgTagRe    = regexp.MustCompile(`(?i)<img\b`)
)

func visibleText(html string) string {
	t := decodeEnt(anyTagRe.ReplaceAllLiteralString(invisibleEl.replace(html, " "), " "))
	return util.Trim(spacesRe.ReplaceAllLiteralString(t, " "))
}

// NeedsScripts: the page asks for JavaScript and shows (almost) nothing else, or it is empty: only a short page with
// no images.
func NeedsScripts(html string) bool {
	body := html
	if m := bodyRe.FindStringSubmatch(html); m != nil {
		body = m[1]
	}
	text := util.Len16(visibleText(body))
	images := len(imgTagRe.FindAllStringIndex(body, -1))
	return (jsAskedRe.MatchString(body) && images <= 2 && text < 4000) || (text < 40 && images == 0)
}

var metaKeyRes = map[string]*regexp.Regexp{}

func metaKeyRe(k string) *regexp.Regexp {
	if re, ok := metaKeyRes[k]; ok {
		return re
	}
	panic("webpage: meta regexp not prepared: " + k)
}

func init() {
	for _, k := range []string{"og:title", "twitter:title", "og:description", "twitter:description", "description",
		"og:site_name", "og:image", "og:image:url", "twitter:image", "product:price:amount", "og:price:amount",
		"product:price:currency", "og:price:currency"} {
		// The key goes in as it is, as in Node (none of these has a character special in a pattern but ".").
		metaKeyRes[k] = jsre(`(?i)<meta\b[^>]*(?:property|name|itemprop)\s*=\s*["']` + k + `["'][^>]*>`)
	}
}

func metaAll(html string, keys ...string) []string {
	var out []string
	for _, k := range keys {
		for _, m := range metaKeyRe(k).FindAllString(html, -1) {
			if v := util.Trim(decodeEnt(attrS(m, "content"))); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

func meta(html string, keys ...string) string {
	if all := metaAll(html, keys...); len(all) > 0 {
		return all[0]
	}
	return ""
}

var ldTemplateRe = regexp.MustCompile(`(?i)<template data-ld>([\s\S]*?)<\/template>`)

// ldOf is the product (or the page) in the JSON-LD kept by CleanPage.
func ldOf(html string) map[string]any {
	var all []map[string]any
	var walk func(x any)
	walk = func(x any) {
		switch v := x.(type) {
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			all = append(all, v)
			if util.Truthy(v["@graph"]) {
				walk(v["@graph"])
			}
		}
	}
	for _, m := range ldTemplateRe.FindAllStringSubmatch(html, -1) {
		var v any
		if json.Unmarshal([]byte(m[1]), &v) == nil { // not JSON: skipped
			walk(v)
		}
	}
	for _, x := range all {
		for _, t := range concat(orEmpty(x["@type"])) {
			if util.JSString(t) == "Product" {
				return x
			}
		}
	}
	for _, x := range all {
		if util.Truthy(x["name"]) && (util.Truthy(x["image"]) || util.Truthy(x["description"])) {
			return x
		}
	}
	return map[string]any{}
}

// orEmpty is `v || []`.
func orEmpty(v any) any {
	if util.Truthy(v) {
		return v
	}
	return []any{}
}

// concat is [].concat(v): the elements of an array, or the value alone.
func concat(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{v}
}

// field is x?.k for a JSON value.
func field(x any, k string) any {
	if m, ok := x.(map[string]any); ok {
		return m[k]
	}
	return nil
}

func urlsOf(v any) []string {
	var out []string
	for _, x := range concat(orEmpty(v)) {
		var u any = x
		if _, ok := x.(string); !ok {
			u = field(x, "url")
			if !util.Truthy(u) {
				u = field(x, "contentUrl")
			}
		}
		if s, ok := u.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// jsOr is a || b for JSON values.
func jsOr(a, b any) any {
	if util.Truthy(a) {
		return a
	}
	return b
}

// strictEq is a === b for JSON values (objects and arrays only equal to themselves: never, here).
func strictEq(a, b any) bool {
	switch a.(type) {
	case nil, string, float64, bool:
		return a == b
	}
	return false
}

func priceOf(html string, ld map[string]any) string {
	offers := concat(orEmpty(ld["offers"]))
	var offer any = map[string]any{}
	if len(offers) > 0 && util.Truthy(offers[0]) {
		offer = offers[0]
	}
	// offer.price ?? offer.lowPrice ?? meta(…)
	amount := field(offer, "price")
	if amount == nil {
		amount = field(offer, "lowPrice")
	}
	if amount == nil {
		amount = meta(html, "product:price:amount", "og:price:amount")
	}
	currency := jsOr(field(offer, "priceCurrency"), meta(html, "product:price:currency", "og:price:currency"))
	if amount == nil || amount == "" {
		return ""
	}
	hi := ""
	if high := field(offer, "highPrice"); util.Truthy(high) && !strictEq(high, amount) {
		hi = " – " + util.JSString(high)
	}
	cur := ""
	if util.Truthy(currency) {
		cur = " " + util.JSString(currency)
	}
	return util.JSString(amount) + hi + cur
}

var (
	pageMetaRe = regexp.MustCompile(`<meta name="organizer-page" content="([^"]*)"(?: data-saved="([^"]*)")?>`)
	titleRe    = regexp.MustCompile(`(?i)<title\b[^>]*>([\s\S]*?)<\/title>`)
	wwwRe      = regexp.MustCompile(`^www\.`)
	httpRe     = regexp.MustCompile(`(?i)^https?:`)
)

const previewStyle = `<style>
body{margin:0;background:#fff;color:#1d1d1f;font:16px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif}
main{max-width:980px;margin:0 auto;padding:40px 48px 56px}
.site{margin:0 0 6px;color:#6e6e73;font-size:14px}
h1{margin:0 0 12px;font-size:28px;line-height:1.25;font-weight:600}
.price{margin:0 0 20px;font-size:24px;font-weight:600}
.imgs{display:grid;grid-template-columns:repeat(auto-fill,minmax(220px,1fr));gap:12px;margin:0 0 20px}
.imgs img{width:100%;aspect-ratio:1;object-fit:contain;background:#f5f5f7;border-radius:10px}
.imgs img:only-child{grid-column:1/-1;max-height:640px;aspect-ratio:auto}
.desc{margin:0 0 24px;white-space:pre-wrap}
.note{margin:24px 0 0;padding-top:16px;border-top:1px solid #e5e5ea;color:#6e6e73;font-size:13px}
</style>`

// PreviewNote is the text under the card (translated by the caller).
const PreviewNote = "This site draws its page with scripts, which Organizer does not run: here is what the page says about itself. To see it whole, open the original page."

// Preview is the card of a page drawn by scripts; tr translates the note into the request's language.
func Preview(html string, tr func(string) string) string {
	page := pageMetaRe.FindStringSubmatch(html)
	base, saved := "", ""
	if page != nil {
		base = decodeEnt(page[1])
		if page[2] != "" {
			saved = decodeEnt(page[2])
		}
	}
	ld := ldOf(html)
	titleTag := ""
	if m := titleRe.FindStringSubmatch(html); m != nil {
		titleTag = m[1]
	}
	title := jsOr(jsOr(ld["name"], meta(html, "og:title", "twitter:title")), util.Trim(decodeEnt(titleTag)))
	description := jsOr(ld["description"], meta(html, "og:description", "twitter:description", "description"))
	host := ""
	if u := ParseURL(base, nil); u != nil {
		host = wwwRe.ReplaceAllLiteralString(u.Hostname(), "")
	}
	site := meta(html, "og:site_name")
	site = strings.TrimSuffix(site, ".")
	abs2 := func(u string) string {
		if strings.HasPrefix(u, "//") {
			u = "https:" + u
		}
		return Abs(u, base)
	}
	var images []string
	seen := map[string]bool{}
	for _, u := range append(urlsOf(ld["image"]), metaAll(html, "og:image", "og:image:url", "twitter:image")...) {
		a := abs2(u)
		if !httpRe.MatchString(a) || seen[a] {
			continue
		}
		seen[a] = true
		images = append(images, a)
	}
	if len(images) > 8 {
		images = images[:8]
	}
	price := priceOf(html, ld)

	var siteParts []string
	if site != "" && !strings.Contains(strings.ToLower(host), strings.ToLower(site)) {
		siteParts = append(siteParts, site)
	}
	if host != "" {
		siteParts = append(siteParts, host)
	}
	h1 := jsOr(jsOr(title, host), base)
	var b strings.Builder
	b.WriteString("<main>\n<p class=\"site\">" + escHTML(strings.Join(siteParts, " · ")) + "</p>\n")
	b.WriteString("<h1>" + escHTML(util.JSString(h1)) + "</h1>\n")
	if price != "" {
		b.WriteString(`<p class="price">` + escHTML(price) + "</p>")
	}
	b.WriteString("\n")
	if len(images) > 0 {
		b.WriteString(`<div class="imgs">`)
		for _, u := range images {
			b.WriteString(`<img src="` + escAttr(u) + `" alt="">`)
		}
		b.WriteString("</div>")
	}
	b.WriteString("\n")
	if util.Truthy(description) {
		b.WriteString(`<p class="desc">` + escHTML(util.JSString(description)) + "</p>")
	}
	b.WriteString("\n<p class=\"note\">" + escHTML(tr(PreviewNote)) + "</p>\n</main>")
	return "<!DOCTYPE html><html><head>" + headOf(base, saved) + "<title>" + escHTML(util.JSString(title)) + "</title>" +
		previewStyle + "</head><body>" + b.String() + "</body></html>"
}

// showable is the page, or its card when it is drawn by scripts.
func showable(html string, tr func(string) string) string {
	if NeedsScripts(html) {
		return Preview(html, tr)
	}
	return html
}
