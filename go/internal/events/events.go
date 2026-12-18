// Package events: real-time notifications via Server-Sent Events (port of server/events.js). At every change the
// clients read /api/sync again. Each connection belongs to a workspace and only gets that workspace's changes.
// Also the connections of the Thunderbird extension (one or more per user), which events.js kept too.
package events

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"organizer/internal/util"
)

var (
	mu      sync.Mutex
	rev     = time.Now().UnixMilli()
	clients = map[*Client]bool{}
	mailExt = map[int64]map[*Client]bool{} // user id → open connections of the extension
)

// Rev is the data's revision: it grows at every change (part of the sync ETag).
func Rev() int64 {
	mu.Lock()
	defer mu.Unlock()
	return rev
}

// Client is an open stream. Messages are queued and written by the request's own goroutine.
type Client struct {
	UserID     int64
	WsID       int64
	ExtVersion string // the Thunderbird extension's version (X-Organizer-Ext, since 1.5)
	out        chan string
	done       chan struct{}
	once       sync.Once
}

func (c *Client) send(msg string) {
	select {
	case c.out <- msg:
	default: // a client that does not read: it reads everything again at the next change anyway
	}
}

func (c *Client) close() { c.once.Do(func() { close(c.done) }) }

// Omit is the `by` of a change without an author (Node's undefined: the key is left out).
var Omit = &struct{}{}

// Bump tells the clients that something changed. by: who changed it (nil = null, Omit = no key); wsID 0 = a change
// that concerns everyone (e.g. accounts): every client is told.
func Bump(by any, wsID int64) {
	mu.Lock()
	defer mu.Unlock()
	rev++
	data := `{"rev":` + strconv.FormatInt(rev, 10)
	if by != Omit {
		data += `,"by":` + util.JSON(by)
	}
	msg := "event: change\ndata: " + data + "}\n\n"
	for c := range clients {
		if wsID == 0 || c.WsID == wsID {
			c.send(msg)
		}
	}
	for l := range listeners {
		if wsID == 0 || l.wsID == wsID {
			select {
			case l.ch <- struct{}{}:
			default: // already told: one wake-up is enough
			}
		}
	}
}

// listener is someone in the server waiting for a change (the MCP inbox's long-poll).
type listener struct {
	wsID int64
	ch   chan struct{}
}

var listeners = map[*listener]bool{}

// Listen: ch gets a signal at each change of the workspace (changes that come close together may give one signal);
// stop ends it. For code in the server that waits for something new without a stream of its own.
func Listen(wsID int64) (ch <-chan struct{}, stop func()) {
	l := &listener{wsID: wsID, ch: make(chan struct{}, 1)}
	mu.Lock()
	listeners[l] = true
	mu.Unlock()
	return l.ch, func() {
		mu.Lock()
		delete(listeners, l)
		mu.Unlock()
	}
}

func streamHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
}

// serve writes c's messages until the client goes away or is dropped, with a comment every 25 seconds so that
// proxies keep the connection open.
func serve(w http.ResponseWriter, r *http.Request, c *Client, first string) {
	flusher, _ := w.(http.Flusher)
	write := func(s string) bool {
		if _, err := w.Write([]byte(s)); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	if !write(first) {
		return
	}
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c.done:
			// Dropped: what is queued goes out, then the stream ends (the client reconnects and reads again).
			for {
				select {
				case m := <-c.out:
					write(m)
				default:
					return
				}
			}
		case m := <-c.out:
			if !write(m) {
				return
			}
		case <-heartbeat.C:
			if !write(": ping\n\n") {
				return
			}
		}
	}
}

func newClient(userID, wsID int64) *Client {
	return &Client{UserID: userID, WsID: wsID, out: make(chan string, 1024), done: make(chan struct{})}
}

// OpenStream serves GET /api/events: it returns when the connection closes.
func OpenStream(w http.ResponseWriter, r *http.Request, userID, wsID int64) {
	streamHeaders(w)
	c := newClient(userID, wsID)
	mu.Lock()
	first := "retry: 3000\nevent: change\ndata: {\"rev\":" + strconv.FormatInt(rev, 10) + "}\n\n"
	clients[c] = true
	mu.Unlock()
	defer func() {
		mu.Lock()
		delete(clients, c)
		mu.Unlock()
	}()
	serve(w, r, c, first)
}

// DropUser closes a person's connections (in one workspace, or in all with wsID 0): the client reconnects and reads
// again.
func DropUser(userID, wsID int64) {
	mu.Lock()
	defer mu.Unlock()
	for c := range clients {
		if c.UserID == userID && (wsID == 0 || c.WsID == wsID) {
			delete(clients, c)
			c.close()
		}
	}
}

// CloseAll ends every stream (at shutdown: the requests in progress can finish, the streams never would).
func CloseAll() {
	mu.Lock()
	defer mu.Unlock()
	for c := range clients {
		delete(clients, c)
		c.close()
	}
	for _, set := range mailExt {
		for c := range set {
			c.close()
		}
	}
}

// ---------- Thunderbird extension ----------
// Each user may have more than one connected (several computers). While there is one, "Send" goes through it; when
// it connects or disconnects the app updates.

// MailExtOn: the user has the extension connected.
func MailExtOn(userID int64) bool {
	mu.Lock()
	defer mu.Unlock()
	return len(mailExt[userID]) > 0
}

// MailExtVersion is the version of the connected extension (the most recent, if there are several); "" = before
// 1.5; nil = not connected.
func MailExtVersion(userID int64) any {
	mu.Lock()
	defer mu.Unlock()
	var best *string
	for c := range mailExt[userID] {
		v := c.ExtVersion
		if best == nil || compareNumeric(v, *best) > 0 {
			best = &v
		}
	}
	if best == nil {
		return nil
	}
	return *best
}

var chunkRe = regexp.MustCompile(`\d+|\D+`)

// compareNumeric is a.localeCompare(b, undefined, { numeric: true }) for version strings: runs of digits compare
// as numbers, the rest as text (case-insensitively first, as the locale does).
func compareNumeric(a, b string) int {
	pa, pb := chunkRe.FindAllString(a, -1), chunkRe.FindAllString(b, -1)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, y := pa[i], pb[i]
		nx, ex := strconv.ParseUint(x, 10, 64)
		ny, ey := strconv.ParseUint(y, 10, 64)
		if ex == nil && ey == nil {
			if nx != ny {
				if nx < ny {
					return -1
				}
				return 1
			}
			continue
		}
		if c := strings.Compare(strings.ToLower(x), strings.ToLower(y)); c != 0 {
			return c
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
	return len(pa) - len(pb)
}

// OpenMailExtStream serves the extension's stream (thunderbird): it returns when the connection closes.
func OpenMailExtStream(w http.ResponseWriter, r *http.Request, userID int64) {
	streamHeaders(w)
	c := newClient(userID, 0)
	c.ExtVersion = util.Slice16(r.Header.Get("X-Organizer-Ext"), 0, 20)
	mu.Lock()
	set := mailExt[userID]
	if set == nil {
		set = map[*Client]bool{}
		mailExt[userID] = set
	}
	set[c] = true
	firstOne := len(set) == 1
	mu.Unlock()
	if firstOne {
		Bump(userID, 0)
	}
	defer func() {
		mu.Lock()
		delete(set, c)
		empty := len(set) == 0
		mu.Unlock()
		if empty {
			Bump(userID, 0)
		}
	}()
	serve(w, r, c, "retry: 5000\nevent: hello\ndata: {}\n\n")
}

// NotifyMailExt sends the user's extensions an event: "outbox" (a mail to open), "watch" (the conversations to
// follow changed), "fetch" (an attachment to send), "open" (a mail to show), "read" (mails read or unread in
// Organizer).
func NotifyMailExt(userID int64, event string) {
	mu.Lock()
	defer mu.Unlock()
	for c := range mailExt[userID] {
		c.send("event: " + event + "\ndata: {}\n\n")
	}
}
