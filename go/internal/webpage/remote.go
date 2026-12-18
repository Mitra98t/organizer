// Package webpage: web pages and PDFs from external links (port of server/webpage.js and server/remote.js).
//
// remote.js: PDFs from external links (e.g. datasheets on a distributor's site): the browser cannot read them
// directly from another domain, so the server downloads them and passes them to the viewer.
// Protections: only http/https to public addresses (the server must not become a way to reach machines on the local
// network, unless REMOTE_ALLOW_LAN=1), redirects re-checked one by one, limited time and size, PDFs only.
//
// One protection more than Node: the connection goes to the very addresses that were checked. Node looked the name up
// to check it and fetch() looked it up again to connect, so a name answering first with a public address and then
// with 127.0.0.1 (DNS rebinding) got through; here the checked addresses are pinned for the connection.
package webpage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/util"
)

const (
	timeoutDefault = 25 * time.Second
	maxRedirects   = 4
	// siteError: the external site did not give the file (down, refused, timed out): 424, not 502. Behind Cloudflare
	// a 502 from the app is replaced by Cloudflare's own error page, and the reason written here would never reach
	// the app.
	siteError = 424
)

func maxBytesDefault() int64 { return int64(config.RemoteMaxMB * 1048576) }

// IsPrivate: an address of the local network, of this machine or not meant for the internet. remote.js isPrivate()
// for IPv4; for IPv6 also what Node's string checks let through: multicast, site-local, and the IPv4 addresses
// carried inside IPv6 (IPv4-compatible ::a.b.c.d, NAT64 64:ff9b::/96, 6to4 2002::/16) when that IPv4 is private.
func IsPrivate(ip netip.Addr) bool {
	ip = ip.Unmap() // ::ffff:a.b.c.d is the IPv4 address
	if ip.Is4() {
		b := ip.As4()
		a, c := b[0], b[1]
		return a == 0 || a == 10 || a == 127 || a >= 224 ||
			(a == 100 && c >= 64 && c <= 127) || // CGNAT (Tailscale too)
			(a == 169 && c == 254) || (a == 172 && c >= 16 && c <= 31) || (a == 192 && c == 168)
	}
	if !ip.Is6() {
		return true
	}
	b := ip.As16()
	switch {
	case ip.IsUnspecified() || ip.IsLoopback():
		return true
	case b[0]&0xfe == 0xfc: // fc00::/7 unique local
		return true
	case b[0] == 0xfe && b[1]&0x80 == 0x80: // fe80::/10 link-local, fec0::/10 site-local
		return true
	case b[0] == 0xff: // multicast
		return true
	}
	embedded := func(off int) bool {
		return IsPrivate(netip.AddrFrom4([4]byte{b[off], b[off+1], b[off+2], b[off+3]}))
	}
	zero := func(from, to int) bool {
		for _, x := range b[from:to] {
			if x != 0 {
				return false
			}
		}
		return true
	}
	switch {
	case zero(0, 12): // ::a.b.c.d (IPv4-compatible, deprecated)
		return embedded(12)
	case b[0] == 0 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && zero(4, 12): // 64:ff9b::/96 NAT64
		return embedded(12)
	case b[0] == 0x20 && b[1] == 0x02: // 2002::/16 6to4
		return embedded(2)
	}
	return false
}

// lookup is the name resolution, replaced by the tests.
var lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	return ips, err
}

// dialAddr is where a checked address is reached (the tests send the documentation addresses to a local server).
var dialAddr = func(a netip.Addr, port string) string { return net.JoinHostPort(a.Unmap().String(), port) }

// checked is an address that passed CheckURL, with the IP addresses its name had then.
type checked struct {
	url   *URL
	addrs []netip.Addr
}

// CheckURL is remote.js checkUrl(): the address parsed, http/https without credentials, its name resolved, and no
// private address among the results (unless REMOTE_ALLOW_LAN=1). The addresses are kept for the connection.
func CheckURL(raw string) checked {
	u := ParseURL(raw, nil)
	if u == nil {
		util.Fail(400, "Invalid link")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Username != "" || u.Password != "" {
		util.Fail(400, "Only http/https links are allowed")
	}
	// Node gave url.hostname to dns.lookup, which does not understand "[::1]" (an IPv6 address in a link was never
	// reachable there); without the brackets it is the address itself, checked like the others.
	name := strings.TrimSuffix(strings.TrimPrefix(u.Hostname(), "["), "]")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addrs, err := lookup(ctx, name)
	if err != nil || len(addrs) == 0 {
		util.Fail(siteError, "Address {host} not reachable", map[string]any{"host": u.Hostname()})
	}
	if !config.RemoteAllowLAN {
		for _, a := range addrs {
			if IsPrivate(a) {
				util.Fail(403, "Links to the local network are not loaded by the server")
			}
		}
	}
	return checked{url: u, addrs: addrs}
}

// FetchOpts are fetchPublic's options.
type FetchOpts struct {
	Accept   string
	MaxBytes int64
	Timeout  time.Duration
	TooLarge string // the 413 message, with {mb}
}

// Fetched is what was downloaded: the bytes, the final address, the Content-Type.
type Fetched struct {
	Buf  []byte
	URL  string
	Type string
}

// pinnedClient connects only to the addresses checked for the name (each tried in turn), never to what a second
// lookup would say. No proxy from the environment (Node's fetch used none) and no redirects followed by itself.
func pinnedClient(c checked) (*http.Client, *http.Transport) {
	port := c.url.Port
	if port == "" {
		port = specialPorts[c.url.Scheme]
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var last error
			for _, a := range c.addrs {
				conn, err := dialer.DialContext(ctx, "tcp", dialAddr(a, port))
				if err == nil {
					return conn, nil
				}
				last = err
			}
			return nil, last
		},
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, tr
}

// why is the reason Node gave in "The site does not answer ({why})": its fetch said "fetch failed" for anything
// that went wrong on the network, "terminated" when the body broke off.
func why(ctx context.Context, err error, fallback string) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return "timed out"
	}
	return fallback
}

// FetchPublic is remote.js fetchPublic(): downloads a public http/https address, redirects followed one by one (each
// checked again), limited time and size.
func FetchPublic(raw string, o FetchOpts) Fetched {
	if o.Accept == "" {
		o.Accept = "*/*"
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = maxBytesDefault()
	}
	if o.Timeout == 0 {
		o.Timeout = timeoutDefault
	}
	if o.TooLarge == "" {
		o.TooLarge = "PDF too large (max {mb} MB)"
	}
	target := CheckURL(raw)
	var res *http.Response
	var ctx context.Context
	var cancel context.CancelFunc
	for i := 0; ; i++ {
		// The time limit is for each request, body included (AbortSignal.timeout of each fetch).
		ctx, cancel = context.WithTimeout(context.Background(), o.Timeout)
		client, tr := pinnedClient(target)
		req, err := http.NewRequestWithContext(ctx, "GET", target.url.Href(), nil)
		if err != nil {
			cancel()
			util.Fail(siteError, "The site does not answer ({why})", map[string]any{"why": "fetch failed"})
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Organizer; document preview)")
		req.Header.Set("Accept", o.Accept)
		req.Header.Set("Accept-Language", "en,it;q=0.8,*;q=0.5")
		res, err = client.Do(req)
		tr.CloseIdleConnections()
		if err != nil {
			w := why(ctx, err, "fetch failed")
			cancel()
			util.Fail(siteError, "The site does not answer ({why})", map[string]any{"why": w})
		}
		loc := ""
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			loc = res.Header.Get("Location")
		}
		if loc == "" {
			break
		}
		res.Body.Close()
		cancel()
		if i >= maxRedirects {
			util.Fail(siteError, "Too many redirects")
		}
		next := ParseURL(loc, target.url)
		if next == nil {
			panic(errors.New("Invalid URL: " + loc)) // new URL(loc, url) threw a TypeError: a 500 in Node too
		}
		target = CheckURL(next.Href())
	}
	defer cancel()
	defer res.Body.Close()
	// 401/403/429: often a protection against automatic downloads (only the browser gets the page).
	if res.StatusCode < 200 || res.StatusCode > 299 {
		msg := "The site answered {status}"
		if res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 429 {
			msg = "The site does not let the server download the page ({status}): open the original link"
		}
		util.Fail(siteError, msg, map[string]any{"status": res.StatusCode})
	}
	mb := o.MaxBytes >> 20
	if n := util.Num(res.Header.Get("Content-Length")); n > float64(o.MaxBytes) {
		util.Fail(413, o.TooLarge, map[string]any{"mb": mb})
	}
	var buf bytes.Buffer
	chunk := make([]byte, 64<<10)
	for {
		n, err := res.Body.Read(chunk)
		buf.Write(chunk[:n])
		if int64(buf.Len()) > o.MaxBytes {
			util.Fail(413, o.TooLarge, map[string]any{"mb": mb})
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			util.Fail(siteError, "The site does not answer ({why})", map[string]any{"why": why(ctx, err, "terminated")})
		}
	}
	return Fetched{Buf: buf.Bytes(), URL: target.url.Href(), Type: res.Header.Get("Content-Type")}
}

func init() {
	api.Route("GET", "/api/docs/:id/remote", func(c *api.Ctx) any {
		d := c.WS.Get("SELECT url FROM documents WHERE id = ? AND deleted_at IS NULL AND url IS NOT NULL", util.Num(c.Params["id"]))
		if d == nil {
			util.Fail(404, "Document not found")
		}
		got := FetchPublic(d.Str("url"), FetchOpts{Accept: "application/pdf,*/*;q=0.8"})
		// Many sites answer with a page (login, anti-bot protection) instead of the file.
		if !bytes.Contains(got.Buf[:min(len(got.Buf), 1024)], []byte("%PDF-")) {
			util.Fail(415, "The link does not return a PDF (the site may show a page or an anti-bot protection)")
		}
		h := c.W.Header()
		h.Set("Content-Type", "application/pdf")
		h.Set("Content-Length", strconv.Itoa(len(got.Buf)))
		h.Set("Cache-Control", "private, max-age=600")
		h.Set("X-Content-Type-Options", "nosniff")
		c.W.WriteHeader(200)
		c.W.Write(got.Buf)
		return nil
	}, api.Area("documenti"))
}
