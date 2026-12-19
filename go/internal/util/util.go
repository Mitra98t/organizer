// Package util: small helpers shared by every module (port of server/util.js), plus the few JavaScript semantics
// the Node server relied on without saying so (String(), Number(), trim, slicing by UTF-16 units), so that the Go
// server cuts, converts and compares texts exactly as Node did.
package util

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"organizer/internal/config"
)

// HttpError is an error for the client: status, an English message (translated when sent, see i18n) and its
// placeholders.
type HttpError struct {
	Status  int
	Message string
	Vars    map[string]any
}

func (e *HttpError) Error() string { return e.Message }

// Fail stops the request with an HttpError, like Node's fail(): it panics and the router recovers it and answers
// {"error": "..."} with the status. vars are optional placeholders ({name} in the message).
func Fail(status int, message string, vars ...map[string]any) {
	e := &HttpError{Status: status, Message: message}
	if len(vars) > 0 {
		e.Vars = vars[0]
	}
	panic(e)
}

// Now is an instant as Node's new Date().toISOString(): UTC, milliseconds, "Z".
func Now() string { return ISO(time.Now()) }

// ISO formats t as toISOString() does.
func ISO(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// NowMs is Date.now().
func NowMs() int64 { return time.Now().UnixMilli() }

// ParseISO is Date.parse for the instants the server writes (ISO 8601); NaN-like failures give ok = false.
func ParseISO(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Bool is util.js bool(): 1 or 0 by JavaScript truthiness.
func Bool(v any) int {
	if Truthy(v) {
		return 1
	}
	return 0
}

// Str is util.js str(): String(v).trim() cut to max UTF-16 units (default 2000); null and undefined give ”.
func Str(v any, max ...int) string {
	n := 2000
	if len(max) > 0 {
		n = max[0]
	}
	if v == nil {
		return ""
	}
	return Slice16(Trim(JSString(v)), 0, n)
}

// CanonRefs: links as they are stored, [[mail:206]], also when written with a t before the number ([[mail:t206]],
// which the readers of links accept too).
func CanonRefs(s string) string { return canonRe.ReplaceAllString(s, "[[$1:$2]]") }

// WantsGzip: compressed (gzip) when the client accepts it and it is worth it. Behind the tunnel every answer
// crosses the home line, and JSON shrinks 5-8 times.
func WantsGzip(r *http.Request) bool {
	return r != nil && gzipRe.MatchString(r.Header.Get("Accept-Encoding"))
}

// JSON is JSON.stringify for the values the server builds: no HTML escaping (Go escapes <, >, & by default, Node
// does not, and stored JSON must stay byte-identical between the two).
func JSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// SendJSON answers with JSON (util.js sendJson): gzip over 1024 characters when the client accepts it.
// headers are added (or override) after Content-Type and Cache-Control.
func SendJSON(w http.ResponseWriter, r *http.Request, status int, data any, headers ...map[string]string) {
	body := []byte(JSON(data))
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	for _, extra := range headers {
		for k, v := range extra {
			h.Set(k, v)
		}
	}
	// Node compares the length of the string (UTF-16 units), not of the bytes.
	if Len16(string(body)) > 1024 && WantsGzip(r) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		zw.Write(body)
		zw.Close()
		body = buf.Bytes()
		h.Set("Content-Encoding", "gzip")
		h.Set("Vary", "Accept-Encoding")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r == nil || r.Method != http.MethodHead {
		w.Write(body)
	}
}

// ParseCookies is util.js parseCookies: name=value pairs split on ';', values URI-decoded (a malformed value
// throws in Node: here it stays as it is, the session simply is not found).
func ParseCookies(header string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(header, ";") {
		i := strings.IndexByte(part, '=')
		if i > 0 {
			v := strings.TrimSpace(part[i+1:])
			if d, err := DecodeURIComponent(v); err == nil {
				v = d
			}
			out[strings.TrimSpace(part[:i])] = v
		}
	}
	return out
}

// ClientIP is the client's address. Behind Cloudflare Tunnel every request comes from the tunnel container: the
// real address is in the header named by CLIENT_IP_HEADER (cf-connecting-ip), when present.
func ClientIP(r *http.Request) string {
	if h := config.ClientIPHeader; h != "" {
		if v := strings.TrimSpace(strings.Split(r.Header.Get(h), ",")[0]); v != "" {
			return v
		}
	}
	return RemoteAddr(r)
}

// RemoteAddr is Node's req.socket.remoteAddress: the address without the port (IPv4 clients on a dual-stack socket
// are written ::ffff:1.2.3.4 by Node; Go gives 1.2.3.4).
func RemoteAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// IsHTTPS: reached over HTTPS directly or through a proxy that says so (the tunnel, Caddy).
func IsHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// DecodeURIComponent is JavaScript's decodeURIComponent: %XX sequences must be valid UTF-8, '+' stays '+'.
func DecodeURIComponent(s string) (string, error) {
	if !strings.Contains(s, "%") {
		return s, nil
	}
	d, err := url.PathUnescape(s)
	if err != nil {
		return "", err
	}
	if !validUTF8(d) {
		return "", &url.Error{Op: "decode", URL: s, Err: errMalformed}
	}
	return d, nil
}

// EncodeURIComponent is JavaScript's encodeURIComponent.
func EncodeURIComponent(s string) string {
	const keep = "-_.!~*'()"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(keep, c) >= 0 {
			b.WriteByte(c)
		} else {
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)>>4, 16)) + strings.ToUpper(strconv.FormatInt(int64(c)&15, 16)))
		}
	}
	return b.String()
}
