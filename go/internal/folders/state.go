// Package folders: connected folders (port of server/folders.js and server/folderstate.js). A folder of somebody's
// computer (typically a file server, SMB or NFS, mounted there) browsed from Organizer and moved to and from the
// inventory's items.
//
// Organizer never connects to the file server and knows neither its address nor its password: the computer where it
// is mounted runs the Organizer desktop app (native/src-tauri/src/foldershare.rs), which keeps a connection open
// towards Organizer (an event stream), gets the requests on it (an event per request) and answers each with one call.
// So it works wherever Organizer runs, also behind the tunnel, while that computer is on. The computer decides what it
// gives: only what is inside the folder it was told to share, and nothing can overwrite, rename or delete a file
// (there is no such request). PROTOCOL.md describes the exchange for whoever writes another computer side.
package folders

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"organizer/internal/db"
	"organizer/internal/util"
	"organizer/internal/vis"
)

// mu guards everything kept in memory here: the connections of the computers (links, computers) and what is waiting
// for them (jobs, picks). Node had one thread; here each request has its own goroutine.
var mu sync.Mutex

// ---------- the streams towards the computers ----------

// stream is an open event stream to a computer. Messages are queued and written by the request's own goroutine,
// so whoever sends never waits for the network (Node's res.write did not either).
type stream struct {
	out  chan string
	done chan struct{} // closed when the connection is over (Node's res.writableEnded)
	once sync.Once
}

func newStream() *stream { return &stream{out: make(chan string, 512), done: make(chan struct{})} }

// send queues an event; false when the connection is over, or so far behind that it is as good as lost (the requests
// sent on it would only wait for their time limit).
func (s *stream) send(event string, data any) bool {
	if s.ended() {
		return false
	}
	select {
	case s.out <- "event: " + event + "\ndata: " + util.JSON(data) + "\n\n":
		return true
	default:
		return false
	}
}

func (s *stream) ended() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *stream) end() { s.once.Do(func() { close(s.done) }) }

// closing is closed at shutdown (CloseAll): every stream ends, as the requests in progress finish; the streams never
// would, and the server would wait its whole grace time for them.
var (
	closing     = make(chan struct{})
	closingOnce sync.Once
)

// CloseAll ends the streams towards the computers (at shutdown). They reconnect to the next server by themselves.
func CloseAll() { closingOnce.Do(func() { close(closing) }) }

// heartbeat: the computer takes a silence of 75 s for a dead connection (after a sleep, say); proxies too.
var heartbeat = 25 * time.Second

// serve writes the stream until the computer goes away: the headers and first are written at once, then the queued
// events and a comment every 25 seconds. It returns when the request's connection is closed.
func (s *stream) serve(w http.ResponseWriter, r *http.Request, first string) {
	defer s.end()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	write := func(m string) bool {
		if _, err := w.Write([]byte(m)); err != nil {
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
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.done: // ended from here (its token revoked)
			return
		case <-closing:
			return
		case m := <-s.out:
			if !write(m) {
				return
			}
		case <-tick.C:
			if !write(": ping\n\n") {
				return
			}
		}
	}
}

// ---------- what the rest of the server needs (folderstate.js) ----------

// link is the open connection of a computer that has some folders.
type link struct {
	s      *stream
	userID int64
	token  int64 // the API token it was opened with (0 = the session): revoking the token ends it
}

// links: "workspace:folder" → the connections of the computers that have the folder, the newest last. Two computers
// may serve the same folder (the same share mounted on both, the desktop app and org on one computer): the newest
// one is asked, and when it goes the one before it takes over, if it is still connected. Node kept only the newest,
// so the folder looked offline until the other one reconnected.
var links = map[string][]*link{}

func linkKey(ws, id int64) string { return fmt.Sprintf("%d:%d", ws, id) }

// liveLink is the connection that serves the folder now (nil = none). Called with mu held.
func liveLink(key string) *link {
	ls := links[key]
	for i := len(ls) - 1; i >= 0; i-- {
		if !ls[i].s.ended() {
			return ls[i]
		}
	}
	return nil
}

// dropLink takes l out of the folder's connections. Called with mu held.
func dropLink(key string, l *link) {
	var kept []*link
	for _, x := range links[key] {
		if x != l {
			kept = append(kept, x)
		}
	}
	if len(kept) == 0 {
		delete(links, key)
	} else {
		links[key] = kept
	}
}

// Online: a computer that has the folder is connected now.
func Online(ws, id int64) bool {
	mu.Lock()
	defer mu.Unlock()
	return liveLink(linkKey(ws, id)) != nil
}

// endStreamsOf ends the connections (folders and computers) a person opened with that token: it was revoked, and
// whoever holds it must not keep serving folders nor be asked to choose one.
func endStreamsOf(userID, tokenID int64) {
	mu.Lock()
	defer mu.Unlock()
	for _, ls := range links {
		for _, l := range ls {
			if l.userID == userID && l.token == tokenID {
				l.s.end()
			}
		}
	}
	for _, cs := range computers {
		for _, c := range cs {
			if c.userID == userID && c.token == tokenID {
				c.s.end()
			}
		}
	}
}

// FoldersSync is folderstate.js foldersSync: the folders the user sees (FVIS) with whether they are online, as
// /api/sync and GET /api/folders send them.
func FoldersSync(w *db.WS, ws, uid int64) []*db.Row {
	rows := w.All(`SELECT f.id, f.name, f.host, f.can_write, f.created_by, f.shared_all, f.created_at
  FROM folders f WHERE `+vis.FVIS+` ORDER BY f.name COLLATE NOCASE`, db.P{"uid": uid})
	for _, f := range rows {
		f.Set("online", Online(ws, f.Int("id")))
	}
	return rows
}
