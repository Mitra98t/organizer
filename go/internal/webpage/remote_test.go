package webpage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"organizer/internal/config"
	"organizer/internal/util"
)

func TestIsPrivate(t *testing.T) {
	for _, c := range []struct {
		ip      string
		private bool
	}{
		{"0.0.0.0", true}, {"10.1.2.3", true}, {"127.0.0.1", true}, {"127.255.255.254", true}, {"100.64.0.1", true},
		{"100.127.255.255", true}, {"100.128.0.1", false}, {"100.63.255.255", false}, {"169.254.169.254", true},
		{"172.16.0.1", true}, {"172.31.255.255", true}, {"172.32.0.1", false}, {"172.15.0.1", false}, {"192.168.1.10", true},
		{"192.169.0.1", false}, {"224.0.0.1", true}, {"255.255.255.255", true}, {"8.8.8.8", false}, {"93.184.216.34", false},
		// IPv6
		{"::", true}, {"::1", true}, {"fc00::1", true}, {"fd12:3456::1", true}, {"fe80::1", true}, {"febf::1", true},
		{"fec0::1", true}, {"ff02::1", true}, {"2001:db8::1", false}, {"2606:4700::6810:84e5", false},
		// IPv4 inside IPv6: mapped, compatible, NAT64, 6to4
		{"::ffff:127.0.0.1", true}, {"::ffff:10.0.0.1", true}, {"::ffff:8.8.8.8", false}, {"::ffff:7f00:1", true},
		{"::127.0.0.1", true}, {"::8.8.8.8", false}, {"64:ff9b::192.168.0.1", true}, {"64:ff9b::8.8.8.8", false},
		{"2002:c0a8:0101::1", true}, {"2002:0808:0808::1", false},
	} {
		if got := IsPrivate(netip.MustParseAddr(c.ip)); got != c.private {
			t.Errorf("IsPrivate(%s) = %v, want %v", c.ip, got, c.private)
		}
	}
}

// failOf runs fn and returns the HttpError it failed with (nil when it did not fail).
func failOf(fn func()) (e *util.HttpError) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if he, ok := r.(*util.HttpError); ok {
			e = he
			return
		}
		e = &util.HttpError{Status: 500, Message: fmt.Sprint(r)}
	}()
	fn()
	return nil
}

// fakeDNS answers the names of the tests (and counts the lookups); the rest is not found.
func fakeDNS(t *testing.T, names map[string][]string) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	old := lookup
	lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		n.Add(1)
		if ip, err := netip.ParseAddr(host); err == nil {
			return []netip.Addr{ip}, nil
		}
		var out []netip.Addr
		for _, s := range names[host] {
			out = append(out, netip.MustParseAddr(s))
		}
		if len(out) == 0 {
			return nil, errors.New("no such host")
		}
		return out, nil
	}
	t.Cleanup(func() { lookup = old })
	return &n
}

// sendTo makes the connections to the public documentation addresses of the tests go to a local server.
func sendTo(t *testing.T, srv *httptest.Server, public ...string) {
	t.Helper()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	old := dialAddr
	dialAddr = func(a netip.Addr, p string) string {
		for _, s := range public {
			if a == netip.MustParseAddr(s) {
				return net.JoinHostPort("127.0.0.1", port)
			}
		}
		return old(a, p)
	}
	t.Cleanup(func() { dialAddr = old })
}

func lan(t *testing.T, on bool) {
	old := config.RemoteAllowLAN
	config.RemoteAllowLAN = on
	t.Cleanup(func() { config.RemoteAllowLAN = old })
}

func TestCheckURL(t *testing.T) {
	lan(t, false)
	fakeDNS(t, map[string][]string{"wiki.lan.test": {"192.168.1.10"}, "both.test": {"198.51.100.7", "10.0.0.5"},
		"public.test": {"198.51.100.7"}, "v6local.test": {"fd00::5"}})
	for _, c := range []struct {
		url    string
		status int
		msg    string
	}{
		{"http://127.0.0.1:9/", 403, "Links to the local network are not loaded by the server"},
		{"http://192.168.1.10/wiki", 403, ""},
		{"http://0x7f.1/", 403, ""},     // 127.0.0.1 written in hex
		{"http://2130706433/", 403, ""}, // and as one number
		{"http://[::1]/", 403, ""},      // IPv6 loopback
		{"http://[::ffff:7f00:1]/", 403, ""},
		{"http://wiki.lan.test/", 403, ""},
		{"http://both.test/", 403, ""}, // one private address among the answers is enough
		{"http://v6local.test/", 403, ""},
		{"file:///etc/passwd", 400, "Only http/https links are allowed"},
		{"ftp://public.test/x", 400, "Only http/https links are allowed"},
		{"http://user:pw@public.test/", 400, "Only http/https links are allowed"},
		{"not a link", 400, "Invalid link"},
		{"http://nowhere.test/", 424, "Address {host} not reachable"},
		{"https://public.test/a.pdf", 0, ""},
	} {
		e := failOf(func() { CheckURL(c.url) })
		switch {
		case c.status == 0 && e != nil:
			t.Errorf("%s: refused %d %s", c.url, e.Status, e.Message)
		case c.status != 0 && (e == nil || e.Status != c.status || (c.msg != "" && e.Message != c.msg)):
			t.Errorf("%s: %+v, want %d %s", c.url, e, c.status, c.msg)
		}
	}
	// REMOTE_ALLOW_LAN=1: the local network is allowed.
	lan(t, true)
	if e := failOf(func() { CheckURL("http://192.168.1.10/wiki") }); e != nil {
		t.Errorf("with REMOTE_ALLOW_LAN: %v", e)
	}
}

func TestRedirectsCheckedAgain(t *testing.T) {
	lan(t, false)
	var hits atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/to-lan":
			http.Redirect(w, r, "http://192.168.1.1/admin", http.StatusFound)
		case "/to-name":
			http.Redirect(w, r, "http://router.lan.test/", http.StatusMovedPermanently)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/ok":
			http.Redirect(w, r, "/sheet.pdf", http.StatusSeeOther)
		case "/sheet.pdf":
			w.Write([]byte("%PDF-1.4 the datasheet"))
		}
	}))
	defer site.Close()
	_, port, _ := net.SplitHostPort(site.Listener.Addr().String())
	fakeDNS(t, map[string][]string{"public.test": {"198.51.100.7"}, "router.lan.test": {"10.0.0.1"}})
	sendTo(t, site, "198.51.100.7")
	base := "http://public.test:" + port

	for _, p := range []string{"/to-lan", "/to-name"} {
		e := failOf(func() { FetchPublic(base+p, FetchOpts{}) })
		if e == nil || e.Status != 403 {
			t.Errorf("%s: %+v, want 403", p, e)
		}
	}
	e := failOf(func() { FetchPublic(base+"/loop", FetchOpts{}) })
	if e == nil || e.Status != 424 || e.Message != "Too many redirects" {
		t.Errorf("loop: %+v", e)
	}
	var got Fetched
	if e := failOf(func() { got = FetchPublic(base+"/ok", FetchOpts{}) }); e != nil {
		t.Fatal(e)
	}
	if string(got.Buf) != "%PDF-1.4 the datasheet" || got.URL != base+"/sheet.pdf" {
		t.Errorf("got %q from %s", got.Buf, got.URL)
	}
}

// DNS rebinding: the name answers a public address when checked; whatever a second lookup would say, the connection
// goes to the address that was checked.
func TestDNSRebindingPinned(t *testing.T) {
	lan(t, false)
	var hits atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("%PDF-1.4 internal"))
	}))
	defer local.Close()
	_, port, _ := net.SplitHostPort(local.Listener.Addr().String())

	// First lookup: public (TEST-NET-3, not routed); any later one: this machine, where the local server is.
	var n atomic.Int32
	old := lookup
	lookup = func(context.Context, string) ([]netip.Addr, error) {
		if n.Add(1) == 1 {
			return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	defer func() { lookup = old }()

	e := failOf(func() { FetchPublic("http://rebind.test:"+port+"/", FetchOpts{Timeout: 700 * time.Millisecond}) })
	if e == nil || e.Status != 424 {
		t.Fatalf("got %+v, want 424 (the public address does not answer)", e)
	}
	if hits.Load() != 0 {
		t.Fatal("the request reached 127.0.0.1: the address was looked up again")
	}
	if n.Load() != 1 {
		t.Errorf("%d lookups, want 1", n.Load())
	}

	// And a name only the fake resolver knows is reached through the checked address (no second lookup by the
	// HTTP client, which would not find it).
	lan(t, true)
	fakeDNS(t, map[string][]string{"only-here.test": {"127.0.0.1"}})
	var got Fetched
	if e := failOf(func() { got = FetchPublic("http://only-here.test:"+port+"/", FetchOpts{}) }); e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(string(got.Buf), "%PDF") {
		t.Errorf("got %q", got.Buf)
	}
}

func TestFetchLimits(t *testing.T) {
	lan(t, true)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			w.Write(make([]byte, 3<<20))
		case "/declared":
			w.Header().Set("Content-Length", "99999999")
			w.WriteHeader(200)
		case "/slow":
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			time.Sleep(2 * time.Second)
		case "/blocked":
			w.WriteHeader(403)
		case "/gone":
			w.WriteHeader(410)
		}
	}))
	defer site.Close()
	for _, c := range []struct {
		path, msg string
		status    int
		o         FetchOpts
	}{
		{"/big", "Page too large (max {mb} MB)", 413, FetchOpts{MaxBytes: 2 << 20, TooLarge: "Page too large (max {mb} MB)"}},
		{"/declared", "PDF too large (max {mb} MB)", 413, FetchOpts{MaxBytes: 1 << 20}},
		{"/slow", "The site does not answer ({why})", 424, FetchOpts{Timeout: 300 * time.Millisecond}},
		{"/blocked", "The site does not let the server download the page ({status}): open the original link", 424, FetchOpts{}},
		{"/gone", "The site answered {status}", 424, FetchOpts{}},
	} {
		e := failOf(func() { FetchPublic(site.URL+c.path, c.o) })
		if e == nil || e.Status != c.status || e.Message != c.msg {
			t.Errorf("%s: %+v", c.path, e)
			continue
		}
		if c.path == "/slow" && e.Vars["why"] != "timed out" {
			t.Errorf("why: %v", e.Vars["why"])
		}
	}
	e := failOf(func() { FetchPublic("http://127.0.0.1:1/", FetchOpts{}) })
	if e == nil || e.Status != 424 || e.Vars["why"] != "fetch failed" {
		t.Errorf("closed port: %+v", e)
	}
}

func TestRunToken(t *testing.T) {
	tok := RunToken(1, 2, 0)
	ws, doc, ok := ReadRunToken(tok)
	if !ok || ws != 1 || doc != 2 {
		t.Fatalf("%s: %v %v %v", tok, ws, doc, ok)
	}
	if _, _, ok := ReadRunToken(RunToken(1, 2, util.NowMs()-10*60e3)); ok {
		t.Error("expired after 5 minutes")
	}
	parts := strings.Split(tok, "x")
	if _, _, ok := ReadRunToken(parts[0] + "x3x" + parts[2] + "x" + parts[3]); ok {
		t.Error("another document's token")
	}
}
