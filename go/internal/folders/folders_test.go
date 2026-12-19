package folders

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"organizer/internal/apitest"
	_ "organizer/internal/core"
	_ "organizer/internal/entries"
	"organizer/internal/util"
)

func errorOf(v any) string { s, _ := apitest.Path(v, "error").(string); return s }

// The paths and names sent to the computer: never outside the folder, never a name a file server refuses.
func TestCleanPathAndName(t *testing.T) {
	fails := func(fn func()) (st int) {
		defer func() {
			if he, ok := recover().(*util.HttpError); ok {
				st = he.Status
			}
		}()
		fn()
		return 0
	}
	for in, want := range map[any]string{nil: "", "": "", "/": "", "./Boards//a.txt": "Boards/a.txt", `Boards\Relè; rev B\x.pdf`: "Boards/Relè; rev B/x.pdf", 42.0: "42"} {
		if got := cleanPath(in, true); got != want {
			t.Errorf("cleanPath(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"..", "a/../../b", `..\outside.txt`, "a/b\x01c", strings.Repeat("a/", 1001)} {
		if st := fails(func() { cleanPath(bad, true) }); st != 400 {
			t.Errorf("cleanPath(%q): %d", bad, st)
		}
	}
	if st := fails(func() { cleanPath("./", false) }); st != 400 {
		t.Errorf("an empty file path: %d", st)
	}
	for in, want := range map[string]string{"report: v2?.pdf": "report v2 .pdf", "  ..hidden.  ": "hidden", "a/b\\c": "a b c", "two 　spaces": "two spaces"} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []any{nil, "", " . ", "///"} {
		if st := fails(func() { cleanName(bad) }); st != 400 {
			t.Errorf("cleanName(%q): %d", bad, st)
		}
	}
	if got := util.Len16(cleanName(strings.Repeat("😀", 150))); got != 200 {
		t.Errorf("a long name: %d UTF-16 units", got)
	}
}

// fakePC is a fake computer with the desktop app: it keeps the folder's stream open and answers each request with answer
// (nil: no answer at all).
type fakePC struct {
	t      *testing.T
	c      *apitest.Client
	res    *http.Response
	answer func(job map[string]any) any
	events chan string // the events that are not jobs: "gone", …
}

func connect(t *testing.T, c *apitest.Client, ids string, answer func(job map[string]any) any) *fakePC {
	t.Helper()
	res := c.Do("GET", "/api/folders/link?ids="+ids, nil)
	if res.StatusCode != 200 {
		t.Fatalf("link: %d", res.StatusCode)
	}
	pc := &fakePC{t: t, c: c, res: res, answer: answer, events: make(chan string, 10)}
	go pc.read()
	t.Cleanup(pc.close)
	return pc
}

func (pc *fakePC) close() { pc.res.Body.Close() }

func (pc *fakePC) read() {
	sc := bufio.NewScanner(pc.res.Body)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = line[7:]
		case strings.HasPrefix(line, "data: "):
			var data map[string]any
			json.Unmarshal([]byte(line[6:]), &data)
			if event == "job" {
				go pc.reply(data)
			} else {
				pc.events <- event
			}
		}
	}
}

func (pc *fakePC) reply(job map[string]any) {
	out := pc.answer(job)
	if out == nil {
		return
	}
	id := job["id"].(string)
	// The server may close an answer it no longer waits for (a piece read ahead and not needed, a request that timed
	// out) without reading it: the real computer shrugs, and so does this one.
	var res *http.Response
	var err error
	if b, ok := out.([]byte); ok {
		res, err = pc.c.Try("POST", "/api/folders/jobs/"+id, b, map[string]string{"Content-Type": "application/octet-stream"})
	} else {
		res, err = pc.c.Try("POST", "/api/folders/jobs/"+id, out)
	}
	if err == nil {
		res.Body.Close()
	}
}

// files answers like the desktop app over files kept in memory.
func files(c *apitest.Client, fs map[string][]byte) func(job map[string]any) any {
	return func(job map[string]any) any {
		p, _ := job["path"].(string)
		switch job["op"] {
		case "ls":
			var entries []map[string]any
			for name, data := range fs {
				entries = append(entries, map[string]any{"name": name, "dir": false, "size": len(data), "mtime": 1700000000000})
			}
			return map[string]any{"entries": entries}
		case "stat":
			data, ok := fs[p]
			if !ok {
				return map[string]any{"problem": "missing"}
			}
			return map[string]any{"name": p, "dir": false, "size": len(data), "mtime": 1700000000000}
		case "read":
			data := fs[p]
			at, n := int(job["offset"].(float64)), int(job["length"].(float64))
			return data[at : at+n]
		case "write":
			res := c.Do("GET", "/api/folders/jobs/"+job["id"].(string)+"/data", nil)
			data, _ := io.ReadAll(res.Body)
			res.Body.Close()
			name := strings.Trim(p+"/"+job["name"].(string), "/")
			fs[name] = data
			return map[string]any{"path": name}
		}
		return map[string]any{"problem": "whatever the computer says"}
	}
}

func TestFilesThroughTheComputer(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	if _, f := fede.Obj("POST", "/api/folders", map[string]any{"name": "Archive", "host": "lab-pc", "write": true}); f["id"] != 1.0 {
		t.Fatalf("folder: %v", f)
	}
	if st, v := fede.JSON("GET", "/api/folders/1/ls", nil); st != 409 || errorOf(v) != "The folder is not connected now: lab-pc must be on, with the Organizer desktop app running" {
		t.Fatalf("offline: %d %v", st, v)
	}
	big := make([]byte, 2*CHUNK+123)
	for i := range big {
		big[i] = byte(i * 7)
	}
	fs := map[string][]byte{"big.bin": big, "note.txt": []byte("hello")}
	connect(t, fede, "1", files(fede, fs))
	if _, v := fede.JSON("GET", "/api/folders", nil); apitest.Path(v, 0, "online") != true {
		t.Fatalf("online: %v", v)
	}

	if _, v := fede.Obj("GET", "/api/folders/1/ls?path=./", nil); v["path"] != "" || len(v["entries"].([]any)) != 2 || v["cut"] != false {
		t.Errorf("ls: %v", v)
	}
	res := fede.Do("GET", "/api/folders/1/file?path=big.bin", nil)
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !bytes.Equal(got, big) || res.Header.Get("Content-Disposition") != `attachment; filename="big.bin"; filename*=UTF-8''big.bin` {
		t.Errorf("file in pieces: %d bytes, %v", len(got), res.Header)
	}
	res = fede.Do("GET", "/api/folders/1/file?path=note.txt&inline=1", nil)
	got, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if string(got) != "hello" || res.Header.Get("Content-Type") != "text/plain" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "inline;") {
		t.Errorf("inline: %q %v", got, res.Header)
	}
	if st, v := fede.JSON("GET", "/api/folders/1/file?path=nothing.txt", nil); st != 404 || errorOf(v) != "There is no such file or folder" {
		t.Errorf("missing: %d %v", st, v)
	}
	if st, v := fede.JSON("GET", "/api/folders/1/find?q=x", nil); st != 400 || errorOf(v) != "Write at least two characters" {
		t.Errorf("find: %d %v", st, v)
	}
	// A word the server does not know: "could not do it", never the computer's own text.
	if st, v := fede.JSON("GET", "/api/folders/1/find?q=xy", nil); st != 409 || errorOf(v) != "The computer that has the folder could not do it" {
		t.Errorf("unknown problem: %d %v", st, v)
	}

	// A new file: the body goes to the computer through the data route, once.
	st, v := fede.Obj("POST", "/api/folders/1/file?path=Boards&name=up:1.bin", []byte("new file"), map[string]string{"Content-Type": "application/octet-stream"})
	if st != 200 || v["path"] != "Boards/up 1.bin" || string(fs["Boards/up 1.bin"]) != "new file" {
		t.Errorf("write: %d %v", st, v)
	}
	if st, _ := fede.JSON("POST", "/api/folders/1/file?name=x", []byte{}, map[string]string{"Content-Type": "application/octet-stream"}); st != 400 {
		t.Errorf("empty file: %d", st)
	}

	// On an item: a copy (the file's bytes, its sha256) and a link (read there each time).
	_, it := fede.Obj("POST", "/api/items", map[string]any{"code": "SCH-042", "name": "Relay board"})
	_, cp := fede.Obj("POST", "/api/folders/1/to-item", map[string]any{"path": "big.bin", "item_id": it["id"], "kind": "firmware", "version": "2.0"})
	_, ln := fede.Obj("POST", "/api/folders/1/to-item", map[string]any{"path": "note.txt", "item_id": it["id"], "link": true})
	if cp["code"] != "SCH-042" || ln["code"] != "SCH-042" {
		t.Fatalf("to-item: %v %v", cp, ln)
	}
	_, sync := fede.Obj("GET", "/api/sync", nil)
	sum := sha256.Sum256(big)
	for _, d := range sync["docs"].([]any) {
		d := d.(map[string]any)
		switch d["id"] {
		case cp["id"]:
			if d["sha256"] != hex.EncodeToString(sum[:]) || d["size"] != float64(len(big)) || d["folder_id"] != nil {
				t.Errorf("copy: %v", d)
			}
		case ln["id"]:
			if d["folder_id"] != 1.0 || d["folder_path"] != "note.txt" || d["sha256"] != nil {
				t.Errorf("link: %v", d)
			}
		}
	}
	if apitest.Path(sync, "items", 0, "firmware") != "2.0" {
		t.Errorf("firmware: %v", sync["items"])
	}
	fs["note.txt"] = []byte("hello again")
	res = fede.Do("GET", fmt.Sprintf("/api/docs/%v/file", ln["id"]), nil)
	got, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if string(got) != "hello again" {
		t.Errorf("the link follows the file: %q", got)
	}
	// And back: the copy into the folder, with its name in the app.
	if _, v := fede.Obj("POST", "/api/folders/1/from-doc", map[string]any{"doc_id": cp["id"], "path": "Copies"}); v["path"] != "Copies/big.bin" || !bytes.Equal(fs["Copies/big.bin"], big) {
		t.Errorf("from-doc: %v", v)
	}
	if st, v := fede.JSON("POST", "/api/folders/1/from-doc", map[string]any{"doc_id": ln["id"]}); st != 400 || errorOf(v) != "This document is a link: there is no file to copy" {
		t.Errorf("from-doc of a link: %d %v", st, v)
	}
}

// Time limits: a computer that does not answer, one that goes away while a request waits, too many requests.
func TestTimeouts(t *testing.T) {
	old := answerWait
	answerWait = 300 * time.Millisecond
	defer func() { answerWait = old }()
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	fede.Obj("POST", "/api/folders", map[string]any{"name": "Archive", "host": "lab-pc"})

	silent := connect(t, fede, "1", func(map[string]any) any { return nil })
	start := time.Now()
	if st, v := fede.JSON("GET", "/api/folders/1/ls", nil); st != 409 || errorOf(v) != "lab-pc does not answer: the file server may be slow or not reachable" {
		t.Errorf("no answer: %d %v", st, v)
	}
	if d := time.Since(start); d < answerWait || d > 5*answerWait {
		t.Errorf("waited %v", d)
	}
	mu.Lock()
	left := len(jobs)
	mu.Unlock()
	if left != 0 {
		t.Errorf("%d jobs left", left)
	}

	// Gone while a request waits: told at once, not after the time limit.
	answerWait = time.Minute
	go func() {
		time.Sleep(200 * time.Millisecond)
		silent.close()
	}()
	start = time.Now()
	if st, v := fede.JSON("GET", "/api/folders/1/ls", nil); st != 409 || errorOf(v) != "The folder is not connected now: lab-pc must be on, with the Organizer desktop app running" {
		t.Errorf("connection lost: %d %v", st, v)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("waited %v", d)
	}
	for i := 0; i < 100 && Online(1, 1); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if Online(1, 1) {
		t.Fatal("still online")
	}

	// Too many requests waiting for one folder.
	connect(t, fede, "1", func(map[string]any) any { return nil })
	done := make(chan int, maxJobs)
	for range maxJobs {
		go func() { st, _ := fede.JSON("GET", "/api/folders/1/ls", nil); done <- st }()
	}
	for i := 0; i < 200; i++ {
		mu.Lock()
		n := len(jobs)
		mu.Unlock()
		if n == maxJobs {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st, v := fede.JSON("GET", "/api/folders/1/ls", nil); st != 429 || errorOf(v) != "Too many requests to the folder: try again shortly" {
		t.Errorf("too many: %d %v", st, v)
	}
	// An answer too late finds nothing.
	mu.Lock()
	var j *job
	for _, x := range jobs {
		j = x
		break
	}
	mu.Unlock()
	finish(j, outcome{err: notConnected("lab-pc")})
	if st, v := fede.JSON("POST", "/api/folders/jobs/"+j.id, map[string]any{"entries": []any{}}); st != 404 || errorOf(v) != "Request expired" {
		t.Errorf("late answer: %d %v", st, v)
	}
	mu.Lock()
	var rest []*job
	for _, x := range jobs {
		rest = append(rest, x)
	}
	mu.Unlock()
	for _, x := range rest {
		finish(x, outcome{err: notConnected("lab-pc")})
	}
	for range maxJobs {
		if st := <-done; st != 409 {
			t.Errorf("a request waiting: %d", st)
		}
	}
}

// Private to whoever connected it, until shared; seen is not managed; the link documents follow the folder.
func TestShareVisibility(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, inv := fede.Obj("POST", "/api/admin/invites", nil)
	marco := s.Register(inv["code"].(string), "marco", "marco-password")
	_, me := marco.Obj("GET", "/api/me", nil)
	marcoID := apitest.Path(me, "user", "id")

	fede.Obj("POST", "/api/folders", map[string]any{"name": "Archive", "host": "lab-pc"})
	connect(t, fede, "1", files(fede, map[string][]byte{"note.txt": []byte("hello")}))
	_, it := fede.Obj("POST", "/api/items", map[string]any{"code": "SCH-042"})
	_, ln := fede.Obj("POST", "/api/folders/1/to-item", map[string]any{"path": "note.txt", "item_id": it["id"], "link": true})
	doc := fmt.Sprintf("/api/docs/%v/file", ln["id"])

	if _, v := marco.JSON("GET", "/api/folders", nil); len(v.([]any)) != 0 {
		t.Errorf("seen before sharing: %v", v)
	}
	for _, p := range []string{"/api/folders/1/ls", "/api/folders/1/file?path=note.txt"} {
		if st, _ := marco.JSON("GET", p, nil); st != 404 {
			t.Errorf("%s: %d", p, st)
		}
	}
	if st, v := marco.JSON("GET", doc, nil); st != 403 || !strings.HasPrefix(errorOf(v), "This document is in a connected folder") {
		t.Errorf("link document: %d %v", st, v)
	}
	_, sync := marco.Obj("GET", "/api/sync", nil)
	if apitest.Path(sync, "docs", 0, "folder_path") != nil || len(sync["folders"].([]any)) != 0 {
		t.Errorf("sync before sharing: %v %v", sync["docs"], sync["folders"])
	}

	if st, _ := fede.JSON("PUT", "/api/shares/folder/1", map[string]any{"users": []any{marcoID}}); st != 204 {
		t.Fatalf("share: %d", st)
	}
	_, sync = marco.Obj("GET", "/api/sync", nil)
	if apitest.Path(sync, "folders", 0, "online") != true || apitest.Path(sync, "docs", 0, "folder_path") != "note.txt" {
		t.Errorf("sync after sharing: %v %v", sync["folders"], sync["docs"])
	}
	shared := false
	for _, x := range sync["shares"].([]any) {
		x := x.(map[string]any)
		shared = shared || x["kind"] == "folder" && x["obj_id"] == 1.0 && x["user_id"] == marcoID
	}
	if !shared {
		t.Errorf("shares: %v", sync["shares"])
	}
	res := marco.Do("GET", doc, nil)
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(got) != "hello" {
		t.Errorf("link document once shared: %q", got)
	}
	if st, v := marco.JSON("DELETE", "/api/folders/1", nil); st != 403 || errorOf(v) != "Only whoever connected the folder can do this" {
		t.Errorf("seen, not managed: %d %v", st, v)
	}
	if st, _ := marco.JSON("GET", "/api/folders/link?ids=1", nil); st != 404 {
		t.Errorf("served by someone else: %d", st)
	}

	// Without the documents area (nor mail and chat, which need it): refused, and nothing in sync.
	fede.Obj("PATCH", fmt.Sprintf("/api/admin/users/%v", marcoID), map[string]any{"perms": map[string]any{"documenti": "none", "mail": "none", "chat": "none"}})
	if st, _ := marco.JSON("GET", "/api/folders", nil); st != 403 {
		t.Errorf("no documents area: %d", st)
	}
	_, sync = marco.Obj("GET", "/api/sync", nil)
	if len(sync["folders"].([]any)) != 0 {
		t.Errorf("sync without the area: %v", sync["folders"])
	}

	// Disconnected: the computer is told, nobody sees it, the shares are gone; connected again it comes back
	// private.
	if st, _ := fede.JSON("DELETE", "/api/folders/1", nil); st != 204 {
		t.Fatalf("delete: %d", st)
	}
	_, v := fede.Obj("POST", "/api/folders", map[string]any{"name": "archive", "host": "lab-pc"})
	if v["id"] != 1.0 || v["name"] != "archive" {
		t.Errorf("back: %v", v)
	}
	if st, v := fede.JSON("POST", "/api/folders", map[string]any{"name": "Archive", "host": "other-pc"}); st != 409 || errorOf(v) != "You already have a folder with this name, on lab-pc: choose another name" {
		t.Errorf("same name elsewhere: %d %v", st, v)
	}
	fede.Obj("PATCH", fmt.Sprintf("/api/admin/users/%v", marcoID), map[string]any{"perms": nil})
	if _, v := marco.JSON("GET", "/api/folders", nil); len(v.([]any)) != 0 {
		t.Errorf("shared again after coming back: %v", v)
	}
}
