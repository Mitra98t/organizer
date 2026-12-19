package folders

import (
	"bufio"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"organizer/internal/apitest"
)

// eventually waits (up to 2 s) for cond.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func names(t *testing.T, c *apitest.Client) string {
	t.Helper()
	st, v := c.Obj("GET", "/api/folders/1/ls", nil)
	if st != 200 {
		return fmt.Sprint(st, " ", errorOf(v))
	}
	var out []string
	for _, e := range v["entries"].([]any) {
		out = append(out, e.(map[string]any)["name"].(string))
	}
	return strings.Join(out, ",")
}

// Two computers serve the same folder: the newest is asked; when it goes the one before it takes over, and what was
// sent to the one that went fails at once.
func TestTwoComputersOneFolder(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	fede.Obj("POST", "/api/folders", map[string]any{"name": "Archive", "host": "lab-pc"})

	first := connect(t, fede, "1", files(fede, map[string][]byte{"first.txt": []byte("1")}))
	if got := names(t, fede); got != "first.txt" {
		t.Fatalf("one computer: %s", got)
	}
	answer := make(chan bool)
	second := connect(t, fede, "1", func(job map[string]any) any {
		if <-answer {
			return map[string]any{"entries": []any{map[string]any{"name": "second.txt", "dir": false, "size": 1, "mtime": 0}}}
		}
		return nil
	})
	go func() { answer <- true }()
	if got := names(t, fede); got != "second.txt" {
		t.Fatalf("the newest is asked: %s", got)
	}

	// The newest goes while a request waits for it: that request fails now, the folder stays online.
	done := make(chan string)
	go func() { done <- names(t, fede) }()
	eventually(t, "the request sent", func() bool { mu.Lock(); defer mu.Unlock(); return len(jobs) == 1 })
	second.close()
	go func() { answer <- false }()
	select {
	case got := <-done:
		if !strings.HasPrefix(got, "409 The folder is not connected now") {
			t.Errorf("the request sent to the computer that went: %s", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request waited for its time limit")
	}
	eventually(t, "the older one takes over", func() bool { return names(t, fede) == "first.txt" })
	if !Online(1, 1) {
		t.Error("offline with a computer still there")
	}
	first.close()
	eventually(t, "offline", func() bool { return !Online(1, 1) })
}

// computerStream opens the stream of a computer (as the desktop app or org do) and gives its events.
func computerStream(t *testing.T, c *apitest.Client, host string) (*http.Response, chan string) {
	t.Helper()
	res := c.Do("GET", "/api/folders/computer?host="+host+"&pick=1", nil)
	if res.StatusCode != 200 {
		t.Fatalf("computer: %d", res.StatusCode)
	}
	events := make(chan string, 10)
	go func() {
		defer close(events)
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "event: ") {
				events <- sc.Text()[7:]
			}
		}
	}()
	t.Cleanup(func() { res.Body.Close() })
	if <-events != "hello" {
		t.Fatal("no hello")
	}
	return res, events
}

// The same computer twice (the desktop app and org): the window to choose a folder opens on the newest; when it goes
// the older one is still there.
func TestComputerTwice(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, t1 := fede.Obj("POST", "/api/tokens", map[string]any{"name": "org"})
	_, t2 := fede.Obj("POST", "/api/tokens", map[string]any{"name": "desktop app"})
	_, older := computerStream(t, s.WithToken(t1["token"].(string)), "lab-pc")
	newerRes, newer := computerStream(t, s.WithToken(t2["token"].(string)), "lab-pc")
	if _, v := fede.JSON("GET", "/api/folders/computers", nil); len(v.([]any)) != 1 {
		t.Fatalf("one computer: %v", v)
	}
	_, p := fede.Obj("POST", "/api/folders/pick", map[string]any{"host": "lab-pc"})
	if ev := <-newer; ev != "pick" {
		t.Fatalf("the newest is asked: %s", ev)
	}
	newerRes.Body.Close()
	eventually(t, "the window asked there is over", func() bool {
		_, v := fede.Obj("GET", "/api/folders/pick/"+p["id"].(string), nil)
		return v["status"] == "error"
	})
	if _, v := fede.JSON("GET", "/api/folders/computers", nil); apitest.Path(v, 0, "host") != "lab-pc" {
		t.Fatalf("the older one is still there: %v", v)
	}
	fede.Obj("POST", "/api/folders/pick", map[string]any{"host": "lab-pc"})
	if ev := <-older; ev != "pick" {
		t.Errorf("then the older one is asked: %s", ev)
	}
}

// Revoking a token ends the streams opened with it at once (a computer that served folders, the computer's own).
func TestRevokedTokenEndsStreams(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	fede.Obj("POST", "/api/folders", map[string]any{"name": "Archive", "host": "lab-pc"})
	_, tok := fede.Obj("POST", "/api/tokens", map[string]any{"name": "org"})
	_, other := fede.Obj("POST", "/api/tokens", map[string]any{"name": "laptop"})
	cli := s.WithToken(tok["token"].(string))
	connect(t, cli, "1", files(cli, map[string][]byte{}))
	_, comp := computerStream(t, cli, "lab-pc")
	connect(t, s.WithToken(other["token"].(string)), "1", files(cli, map[string][]byte{}))
	if st, _ := fede.JSON("DELETE", fmt.Sprintf("/api/tokens/%v", other["id"]), nil); st != 204 {
		t.Fatalf("revoke: %d", st)
	}
	eventually(t, "one link left", func() bool { mu.Lock(); defer mu.Unlock(); return len(links["1:1"]) == 1 })
	if st, _ := fede.JSON("DELETE", fmt.Sprintf("/api/tokens/%v", tok["id"]), nil); st != 204 {
		t.Fatalf("revoke: %d", st)
	}
	eventually(t, "offline", func() bool { return !Online(1, 1) })
	select {
	case _, open := <-comp:
		if open {
			t.Error("an event after the revoke")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the computer's stream is still open")
	}
	if _, v := fede.JSON("GET", "/api/folders/computers", nil); len(v.([]any)) != 0 {
		t.Errorf("computers: %v", v)
	}
}
