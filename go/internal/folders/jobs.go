package folders

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"time"

	"organizer/internal/db"
	"organizer/internal/util"
)

// A file is read in pieces (CHUNK), so that a large one neither fills the memory nor hits the size limit of a proxy.
const CHUNK = 4 * 1048576

var (
	// answerWait: for an answer (a list, a piece of a file). FOLDER_WAIT_MS shortens it (the tests).
	answerWait = waitFromEnv()
	// writeWait: for a file to be written there.
	writeWait = 15 * time.Minute
	// replyIn: a copy that takes longer goes on by itself: a proxy closes a request left without an answer.
	replyIn = 80 * time.Second
)

// maxJobs: requests waiting at the same time, per folder.
const maxJobs = 40

func waitFromEnv() time.Duration {
	// +process.env.FOLDER_WAIT_MS || 25e3
	if n := util.Num(os.Getenv("FOLDER_WAIT_MS")); n == n && n != 0 {
		return time.Duration(n * float64(time.Millisecond))
	}
	return 25 * time.Second
}

// problem is what went wrong on the computer: it answers with one of these words, never with a text of its own.
type problem struct {
	status  int
	message string
}

var PROBLEMS = map[string]problem{
	"missing":   {404, "There is no such file or folder"},
	"denied":    {403, "The computer that has the folder is not allowed to read it"},
	"notdir":    {400, "It is not a folder"},
	"notfile":   {400, "It is not a file"},
	"readonly":  {403, "The folder is connected read only"},
	"unmounted": {409, "The folder is not there now on {host}: the file server is probably not mounted"},
	"changed":   {409, "The file changed while it was being read: try again"},
	"full":      {409, "There is no more space on the file server"},
	"failed":    {409, "The computer that has the folder could not do it"},
}

// source is the file a "write" request sends to the computer (GET /api/folders/jobs/:id/data), opened when the
// computer asks for it.
type source struct {
	open func() (io.ReadCloser, error)
	size int64
}

type outcome struct {
	v   any // a []byte (a piece of a file) or what the JSON answer was (*db.Row for an object)
	err error
}

// job is a request sent to a computer, waiting for its answer.
type job struct {
	id     string
	ws     int64
	folder int64
	host   string
	userID int64
	via    *link // the connection it was sent on
	source *source
	timer  *time.Timer
	ch     chan outcome // buffered: whoever answers never waits for a reader that may have left
}

var jobs = map[string]*job{} // id → job

// finish ends a job once: its answer or its error. A job already over (answered, timed out, its computer gone) is
// left alone.
func finish(j *job, o outcome) {
	mu.Lock()
	if jobs[j.id] != j {
		mu.Unlock()
		return
	}
	delete(jobs, j.id)
	mu.Unlock()
	j.timer.Stop()
	j.ch <- o
}

// result waits for the answer: the value, or the request fails with the job's error.
func (j *job) result() any {
	o := <-j.ch
	if o.err != nil {
		panic(o.err)
	}
	return o.v
}

func hostOr(h string) string {
	if h == "" {
		return "?"
	}
	return h
}

func notConnected(host string) *util.HttpError {
	return &util.HttpError{Status: 409, Message: "The folder is not connected now: {host} must be on, with the Organizer desktop app or org running", Vars: map[string]any{"host": hostOr(host)}}
}

func randomID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ask sends a request to the computer that has the folder: event "job" with {id, folder, op, ...args}. It fails at
// once when the computer is not connected or has too many requests waiting; the answer comes with job.result().
func ask(ws int64, f *db.Row, op string, args *db.Row, wait time.Duration, src *source) *job {
	mu.Lock()
	l := liveLink(linkKey(ws, f.Int("id")))
	if l == nil {
		mu.Unlock()
		panic(notConnected(f.Str("host")))
	}
	n := 0
	for _, j := range jobs {
		if j.ws == ws && j.folder == f.Int("id") {
			n++
		}
	}
	if n >= maxJobs {
		mu.Unlock()
		util.Fail(429, "Too many requests to the folder: try again shortly")
	}
	j := &job{id: randomID(), ws: ws, folder: f.Int("id"), host: f.Str("host"), userID: l.userID, via: l, source: src, ch: make(chan outcome, 1)}
	j.timer = time.AfterFunc(wait, func() {
		finish(j, outcome{err: &util.HttpError{Status: 409, Message: "{host} does not answer: the file server may be slow or not reachable",
			Vars: map[string]any{"host": hostOr(j.host)}}})
	})
	jobs[j.id] = j
	msg := db.NewRow("id", j.id, "folder", j.folder, "op", op)
	if args != nil {
		for _, k := range args.Keys() {
			msg.Set(k, args.Get(k))
		}
	}
	sent := l.s.send("job", msg)
	mu.Unlock()
	if !sent {
		finish(j, outcome{err: notConnected(j.host)})
	}
	return j
}

// rowOf is the answer as an object (Node read its fields whatever it was: a missing one is undefined).
func rowOf(v any) *db.Row {
	r, _ := v.(*db.Row)
	return r
}

type fileStat struct {
	size  float64
	mtime float64
}

func statOf(ws int64, f *db.Row, p string) fileStat {
	st := rowOf(ask(ws, f, "stat", db.NewRow("path", p), answerWait, nil).result())
	if st.Truthy("dir") {
		util.Fail(400, "It is not a file")
	}
	// +st.size || 0
	num := func(k string) float64 {
		n := util.JSNumber(st.Get(k))
		if n != n {
			return 0
		}
		return n
	}
	return fileStat{size: num("size"), mtime: num("mtime")}
}

// pieces reads the file in pieces, the next one asked while this one goes out.
type pieces struct {
	ws   int64
	f    *db.Row
	p    string
	st   fileStat
	at   float64
	next *job
}

func newPieces(ws int64, f *db.Row, p string, st fileStat) *pieces {
	it := &pieces{ws: ws, f: f, p: p, st: st}
	if st.size > 0 {
		it.next = it.get(0)
	}
	return it
}

func (it *pieces) get(at float64) *job {
	// An abandoned request (the reader left before it) is answered into its buffered channel and forgotten.
	return ask(it.ws, it.f, "read", db.NewRow("path", it.p, "offset", at, "length", min(CHUNK, it.st.size-at),
		"size", it.st.size, "mtime", it.st.mtime), answerWait, nil)
}

// Next is the next piece; false at the end. A piece missing or of the wrong length: the file changed meanwhile.
func (it *pieces) Next() ([]byte, bool) {
	if it.at >= it.st.size {
		return nil, false
	}
	buf, ok := it.next.result().([]byte)
	want := min(CHUNK, it.st.size-it.at)
	if !ok || float64(len(buf)) != want {
		pr := PROBLEMS["changed"]
		util.Fail(pr.status, pr.message)
	}
	it.at += want
	it.next = nil
	if it.at < it.st.size {
		it.next = it.get(it.at)
	}
	return buf, true
}

// Read makes the pieces an io.Reader (a copy into the inventory): the failure of a piece is the read's error.
type piecesReader struct {
	it  *pieces
	buf []byte
}

func (r *piecesReader) Read(p []byte) (n int, err error) {
	defer func() {
		if e := recover(); e != nil {
			if er, ok := e.(error); ok {
				err = er
			} else {
				panic(e)
			}
		}
	}()
	for len(r.buf) == 0 {
		b, ok := r.it.Next()
		if !ok {
			return 0, io.EOF
		}
		r.buf = b
	}
	n = copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}
