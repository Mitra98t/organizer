// Package appicons: the app icons drawn on the fly (port of server/appicons.js; the descriptions are in
// public/js/appicons.js, here as icons.json): SVG for the browser tab and PNG (180 for iPhone/iPad, 192 and 512 for
// installation, 512 "maskable" for Android, which crops it to its own shape). The PNGs are rasterised from distances
// to the shapes (soft edges), with the same arithmetic as Node, so the pixels are the same. Once drawn they stay in
// memory.
//
//	GET /icons/app/ID.svg · /icons/app/ID-180.png · -192.png · -512.png · -512-maskable.png
//	GET /manifest.webmanifest?icon=ID  → the manifest with those icons
//
// The base icons in public/icons (the static manifest's, the first opening's, the source of the native app's
// `cargo tauri icon`) are committed files, drawn by hand with the first version and never generated from here: the
// Node script that could redraw them (tools/make-icons.js) went with Node. Changing them is editing icon.svg and
// exporting the PNGs at 180, 192 and 512 with any SVG tool.
package appicons

//go:generate go run gen.go

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/util"
)

// Icon is one description of public/js/appicons.js. Bg2 (a gradient towards the bottom) and Box may be empty.
type Icon struct {
	ID    string  `json:"id"`
	Glyph string  `json:"glyph"`
	Bg    string  `json:"bg"`
	Bg2   *string `json:"bg2"`
	Box   *string `json:"box"`
	Mark  string  `json:"mark"`
}

//go:embed icons.json
var iconsJSON []byte

// Icons are the app icons, in the app's order.
var Icons = func() []Icon {
	var out []Icon
	if err := json.Unmarshal(iconsJSON, &out); err != nil {
		panic(err)
	}
	return out
}()

// ByID is iconById(): nil when there is none.
func ByID(id string) *Icon {
	for i := range Icons {
		if Icons[i].ID == id {
			return &Icons[i]
		}
	}
	return nil
}

// ---------- PNG ----------

func chunk(buf *bytes.Buffer, typ string, data []byte) {
	binary.Write(buf, binary.BigEndian, uint32(len(data)))
	td := append([]byte(typ), data...)
	buf.Write(td)
	binary.Write(buf, binary.BigEndian, crc32.ChecksumIEEE(td))
}

func png(size int, pixel func(x, y, px float64) [3]float64) []byte {
	stride := size*4 + 1
	raw := make([]byte, size*stride)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			c := pixel((float64(x)+0.5)/float64(size), (float64(y)+0.5)/float64(size), 1/float64(size))
			o := y*stride + 1 + x*4
			raw[o], raw[o+1], raw[o+2], raw[o+3] = byte(c[0]), byte(c[1]), byte(c[2]), 255
		}
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(size))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(size))
	copy(ihdr[8:], []byte{8, 6, 0, 0, 0})
	var z bytes.Buffer
	w, _ := zlib.NewWriterLevel(&z, 9)
	w.Write(raw)
	w.Close()
	var out bytes.Buffer
	out.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	chunk(&out, "IHDR", ihdr)
	chunk(&out, "IDAT", z.Bytes())
	chunk(&out, "IEND", nil)
	return out.Bytes()
}

// ---------- shapes (coordinates 0..1) ----------

func rgb(c string) [3]float64 {
	c = strings.TrimPrefix(c, "#")
	var out [3]float64
	for i := range out {
		if 2*i+2 <= len(c) {
			v, _ := strconv.ParseUint(c[2*i:2*i+2], 16, 8)
			out[i] = float64(v)
		}
	}
	return out
}

func clamp(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func mix(a, b [3]float64, t float64) [3]float64 {
	var out [3]float64
	for i := range a {
		out[i] = a[i] + (b[i]-a[i])*t
	}
	return out
}

func segDist(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := clamp(((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy))
	return math.Hypot(px-ax-t*dx, py-ay-t*dy)
}

func roundBoxDist(px, py, cx, cy, half, r float64) float64 {
	qx, qy := math.Abs(px-cx)-(half-r), math.Abs(py-cy)-(half-r)
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
}

func polyDist(x, y float64, pts [][2]float64) float64 {
	d := math.Inf(1)
	for i := 1; i < len(pts); i++ {
		d = math.Min(d, segDist(x, y, pts[i-1][0], pts[i-1][1], pts[i][0], pts[i][1]))
	}
	return d
}

// The same shapes as the SVG (which uses 0..100).
var (
	check    = [][2]float64{{0.37, 0.51}, {0.46, 0.6}, {0.66, 0.38}}
	bigCheck = [][2]float64{{0.3, 0.52}, {0.44, 0.66}, {0.71, 0.36}}
)

func pixelOf(icon *Icon, maskable bool) func(x, y, px float64) [3]float64 {
	bg, mark := rgb(icon.Bg), rgb(icon.Mark)
	var bg2, box *[3]float64
	if icon.Bg2 != nil {
		v := rgb(*icon.Bg2)
		bg2 = &v
	}
	if icon.Box != nil {
		v := rgb(*icon.Box)
		box = &v
	}
	// Android "maskable" icons crop the edges: the drawing shrinks towards the centre (safe zone).
	k := 1.0
	if maskable {
		k = 0.78
	}
	return func(x0, y0, px0 float64) [3]float64 {
		c := bg
		if bg2 != nil {
			c = mix(bg, *bg2, y0)
		}
		x, y, px := 0.5+(x0-0.5)/k, 0.5+(y0-0.5)/k, px0/k
		paint := func(col [3]float64, d float64) { c = mix(c, col, clamp(-d/px+0.5)) }
		switch icon.Glyph {
		case "check":
			paint(mark, polyDist(x, y, bigCheck)-0.045)
		case "dot":
			paint(mark, math.Hypot(x-0.5, y-0.5)-0.17)
		case "ring":
			paint(mark, math.Abs(math.Hypot(x-0.5, y-0.5)-0.25)-0.03)
		case "tile":
			paint(mark, roundBoxDist(x, y, 0.5, 0.5, 0.24, 0.08))
			paint(bg, polyDist(x, y, check)-0.0375)
		default:
			var b [3]float64 // a classic icon without a box: undefined in Node, NaN, black
			if box != nil {
				b = *box
			} else {
				b = [3]float64{math.NaN(), math.NaN(), math.NaN()}
			}
			paint(b, math.Abs(roundBoxDist(x, y, 0.5, 0.5, 0.22, 0.1))-0.0225)
			paint(mark, polyDist(x, y, check)-0.0375)
		}
		for i, v := range c {
			if v != v {
				v = 0 // NaN written into a Buffer is 0
			}
			c[i] = math.Round(v)
		}
		return c
	}
}

func n(f float64) string { return util.NumberToString(f) }

// SVG is iconSvg().
func SVG(icon *Icon) string {
	fill, grad := icon.Bg, ""
	if icon.Bg2 != nil {
		fill = "url(#g)"
		grad = `<defs><linearGradient id="g" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="` + icon.Bg +
			`"/><stop offset="1" stop-color="` + *icon.Bg2 + `"/></linearGradient></defs>`
	}
	line := func(pts [][2]float64, w float64, color string) string {
		parts := make([]string, len(pts))
		for i, p := range pts {
			parts[i] = n(p[0]*100) + " " + n(p[1]*100)
		}
		return `<path d="M` + strings.Join(parts, " ") + `" fill="none" stroke="` + color + `" stroke-width="` + n(w) +
			`" stroke-linecap="round" stroke-linejoin="round"/>`
	}
	var glyph string
	switch icon.Glyph {
	case "check":
		glyph = line(bigCheck, 9, icon.Mark)
	case "dot":
		glyph = `<circle cx="50" cy="50" r="17" fill="` + icon.Mark + `"/>`
	case "ring":
		glyph = `<circle cx="50" cy="50" r="25" fill="none" stroke="` + icon.Mark + `" stroke-width="6"/>`
	case "tile":
		glyph = `<rect x="26" y="26" width="48" height="48" rx="8" fill="` + icon.Mark + `"/>` + line(check, 7.5, icon.Bg)
	default:
		box := "undefined"
		if icon.Box != nil {
			box = *icon.Box
		}
		glyph = `<rect x="28" y="28" width="44" height="44" rx="10" fill="none" stroke="` + box + `" stroke-width="4.5"/>` + line(check, 7.5, icon.Mark)
	}
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">` + grad + `<rect width="100" height="100" rx="22" fill="` +
		fill + `"/>` + glyph + "</svg>\n"
}

// PNG is iconPng().
func PNG(icon *Icon, size int, maskable bool) []byte { return png(size, pixelOf(icon, maskable)) }

// ---------- HTTP ----------

var (
	cacheMu sync.Mutex
	cache   = map[string][]byte{}
	sizes   = map[float64]bool{180: true, 192: true, 512: true}
	iconRe  = regexp.MustCompile(`^\/icons\/app\/([a-z0-9-]+?)(?:-(\d+)(-maskable)?)?\.(svg|png)$`)
)

// Serve answers if the path is an icon or the manifest with a chosen icon (serveAppIcon); otherwise false.
func Serve(w http.ResponseWriter, u *url.URL, publicDir string) bool {
	if u.Path == "/manifest.webmanifest" && u.Query().Has("icon") {
		icon := ByID(u.Query().Get("icon"))
		if icon == nil {
			return false
		}
		data, err := os.ReadFile(filepath.Join(publicDir, "manifest.webmanifest"))
		if err != nil {
			panic(err)
		}
		v, err := db.ParseJSON(data)
		if err != nil {
			panic(err)
		}
		m, ok := v.(*db.Row)
		if !ok {
			panic("manifest.webmanifest is not an object")
		}
		entry := func(src, sizes, typ, purpose string) *db.Row {
			return db.NewRow("src", src, "sizes", sizes, "type", typ, "purpose", purpose)
		}
		m.Set("icons", []any{
			entry("icons/app/"+icon.ID+"-192.png", "192x192", "image/png", "any"),
			entry("icons/app/"+icon.ID+"-512.png", "512x512", "image/png", "any"),
			entry("icons/app/"+icon.ID+"-512-maskable.png", "512x512", "image/png", "maskable"),
			entry("icons/app/"+icon.ID+".svg", "any", "image/svg+xml", "any"),
		})
		m.Set("background_color", icon.Bg)
		send(w, "application/manifest+json", []byte(stringify(m, "")), "no-cache")
		return true
	}
	hit := iconRe.FindStringSubmatch(u.Path)
	if hit == nil {
		return false
	}
	id, size, maskable, ext := hit[1], hit[2], hit[3], hit[4]
	icon := ByID(id)
	if icon == nil || (ext == "png" && !sizes[util.Num(size)]) || (ext == "svg" && size != "") {
		return false
	}
	key := u.Path
	cacheMu.Lock()
	body, ok := cache[key]
	cacheMu.Unlock()
	if !ok {
		if ext == "svg" {
			body = []byte(SVG(icon))
		} else {
			body = PNG(icon, int(util.Num(size)), maskable != "")
		}
		cacheMu.Lock()
		cache[key] = body
		cacheMu.Unlock()
	}
	typ := "image/png"
	if ext == "svg" {
		typ = "image/svg+xml"
	}
	send(w, typ, body, "public, max-age=604800")
	return true
}

func send(w http.ResponseWriter, typ string, body []byte, cacheControl string) {
	h := w.Header()
	h.Set("Content-Type", typ)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", cacheControl)
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(200)
	w.Write(body)
}

// stringify is JSON.stringify(v, null, 2) for parsed JSON (objects as *db.Row).
func stringify(v any, indent string) string {
	inner := indent + "  "
	switch x := v.(type) {
	case *db.Row:
		keys := x.Keys()
		if len(keys) == 0 {
			return "{}"
		}
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = inner + quote(k) + ": " + stringify(x.Get(k), inner)
		}
		return "{\n" + strings.Join(parts, ",\n") + "\n" + indent + "}"
	case []any:
		if len(x) == 0 {
			return "[]"
		}
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = inner + stringify(e, inner)
		}
		return "[\n" + strings.Join(parts, ",\n") + "\n" + indent + "]"
	case string:
		return quote(x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "null"
		}
		return util.NumberToString(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	}
	return "null"
}

// quote is a JSON string as JSON.stringify writes it.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte("0123456789abcdef"[r>>4])
				b.WriteByte("0123456789abcdef"[r&15])
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func init() {
	api.Static(func(w http.ResponseWriter, r *http.Request, u *url.URL) bool {
		return Serve(w, u, filepath.Join(config.AppRoot, "public"))
	})
}
