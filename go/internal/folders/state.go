// Package folders: connected folders (port of server/folders.js and server/folderstate.js). A folder of somebody's
// computer (typically a file server, SMB or NFS, mounted there) browsed from Organizer and moved to and from the
// inventory's items.
//
// Organizer never connects to the file server and knows neither its address nor its password: the computer where it
// is mounted runs "org files run" (cli/lib/cmd-files.js, cli/lib/foldershare.js), which keeps a connection open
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

// link is the open connection of the computer that has a folder.
type link struct {
	s      *stream
	userID int64
}

// links: "workspace:folder" → the connection of the computer that has the folder.
var links = map[string]*link{}

func linkKey(ws, id int64) string { return fmt.Sprintf("%d:%d", ws, id) }

// Online: the computer that has the folder is connected now.
func Online(ws, id int64) bool {
	mu.Lock()
	defer mu.Unlock()
	_, ok := links[linkKey(ws, id)]
	return ok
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
