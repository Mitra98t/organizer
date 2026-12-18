package server

import (
	"compress/gzip"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"organizer/internal/config"
	"organizer/internal/util"
)

var MIME = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json",
	".webmanifest": "application/manifest+json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".ico":         "image/x-icon",
	".mjs":         "text/javascript; charset=utf-8",
	".wasm":        "application/wasm",
	".pfb":         "application/octet-stream",
	".ttf":         "font/ttf",
}

// SECURITY_HEADERS go with every file of the app.
var SECURITY_HEADERS = map[string]string{
	"X-Content-Type-Options": "nosniff",
	"Referrer-Policy":        "same-origin",
	// wasm-unsafe-eval: PDF.js decodes some PDF images with WebAssembly. img-src https: the documents that are links
	// to an image are loaded by the browser from their site (the app's own texts never make <img> from what people
	// write). connect-src ipc:/ipc.localhost: the native app's fast channel to its own commands (Tauri); browsers never
	// use those schemes.
	"Content-Security-Policy": "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; img-src 'self' data: blob: https:; font-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; connect-src 'self' ipc: http://ipc.localhost; frame-ancestors 'none'; base-uri 'none'",
}

// PublicDir is the app's folder (public/ next to package.json).
func PublicDir() string { return filepath.Join(config.AppRoot, "public") }

var compressible = regexp.MustCompile(`^(text/|application/(javascript|json|manifest\+json)|image/svg)`)

func serveStatic(w http.ResponseWriter, r *http.Request, pathname string) {
	if r.Method != "GET" && r.Method != "HEAD" {
		util.Fail(405, "Method not allowed")
	}
	rel, err := util.DecodeURIComponent(pathname)
	if err != nil {
		panic(err) // URIError in Node: 500
	}
	if strings.HasSuffix(rel, "/") {
		rel += "index.html"
	}
	public := PublicDir()
	file := filepath.Join(public, filepath.Clean("/"+rel))
	if !strings.HasPrefix(file, public+string(filepath.Separator)) {
		util.Fail(404, "Not found")
	}
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		util.Fail(404, "Not found")
	}
	// The same ETag as Node's: W/"size-mtimeMs in base 36" (mtimeMs has a fractional part, written as V8 does).
	mt := st.ModTime()
	mtimeMs := float64(mt.Unix())*1e3 + float64(mt.Nanosecond())/1e6
	etag := `W/"` + strconv.FormatInt(st.Size(), 10) + "-" + toRadix36(mtimeMs) + `"`
	h := w.Header()
	for k, v := range SECURITY_HEADERS {
		h.Set(k, v)
	}
	ctype := MIME[filepath.Ext(file)]
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	h.Set("Content-Type", ctype)
	// private: Cloudflare (the tunnel) leaves it as it is. With no-cache alone it rewrites it into max-age=14400, and
	// the browsers keep the app of before for 4 hours after an update.
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", etag)
	base := filepath.Base(file)
	if base == "sw.js" {
		h.Set("Service-Worker-Allowed", "/")
	}
	// The worker that converts STEP files (OpenCascade compiled with embind) builds functions with new Function: it
	// needs unsafe-eval. A worker uses the policy of its own response, so it applies only there, not to the app.
	if base == "step-worker.js" {
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-eval' 'wasm-unsafe-eval'")
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(304)
		return
	}
	f, err := os.Open(file)
	if err != nil {
		util.Fail(404, "Not found")
	}
	defer f.Close()
	// Texts (scripts, styles, pages) compressed on the way: the first load goes through the home line too.
	if st.Size() > 1024 && compressible.MatchString(ctype) && util.WantsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		h.Set("Vary", "Accept-Encoding")
		w.WriteHeader(200)
		if r.Method == "HEAD" {
			return
		}
		zw := gzip.NewWriter(w)
		io.Copy(zw, f)
		zw.Close()
		return
	}
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	w.WriteHeader(200)
	if r.Method == "HEAD" {
		return
	}
	io.Copy(w, f)
}

// toRadix36 is Number.prototype.toString(36) as V8 writes it (DoubleToRadixCString), fractional digits included.
func toRadix36(value float64) string {
	const chars = "0123456789abcdefghijklmnopqrstuvwxyz"
	const radix = 36
	negative := value < 0
	if negative {
		value = -value
	}
	integer := math.Floor(value)
	fraction := value - integer
	// Fractional digits only up to the input's precision.
	delta := 0.5 * (math.Nextafter(value, math.Inf(1)) - value)
	delta = math.Max(math.Nextafter(0, 1), delta)
	var frac []byte
	if fraction >= delta {
		frac = append(frac, '.')
		for {
			fraction *= radix
			delta *= radix
			digit := int(fraction)
			frac = append(frac, chars[digit])
			fraction -= float64(digit)
			// Round to even.
			if fraction > 0.5 || (fraction == 0.5 && digit&1 == 1) {
				if fraction+delta > 1 {
					// Carry over the digits already written.
					for {
						last := len(frac) - 1
						if last == 0 { // back to the point: no fractional part
							integer++
							frac = frac[:0]
							break
						}
						c := frac[last]
						d := strings.IndexByte(chars, c)
						if d+1 < radix {
							frac[last] = chars[d+1]
							break
						}
						frac = frac[:last]
					}
					break
				}
			}
			if !(fraction >= delta) {
				break
			}
		}
	}
	// Integer digits; those beyond the double's precision are zeros.
	var intDigits []byte
	exponent := func(x float64) int {
		_, e := math.Frexp(x)
		return e - 53
	}
	for exponent(integer/radix) > 0 {
		integer /= radix
		intDigits = append(intDigits, '0')
	}
	for {
		rem := math.Mod(integer, radix)
		intDigits = append(intDigits, chars[int(rem)])
		integer = (integer - rem) / radix
		if integer <= 0 {
			break
		}
	}
	// Written backwards.
	for i, j := 0, len(intDigits)-1; i < j; i, j = i+1, j-1 {
		intDigits[i], intDigits[j] = intDigits[j], intDigits[i]
	}
	out := string(intDigits) + string(frac)
	if negative {
		out = "-" + out
	}
	return out
}
