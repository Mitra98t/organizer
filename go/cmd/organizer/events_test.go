package main

import (
	"bufio"
	"net/http"
	"strings"
	"testing"
	"time"

	"organizer/internal/apitest"
)

// readEvent reads one Server-Sent Event (up to the blank line), skipping the comments.
func readEvent(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	done := make(chan string, 1)
	go func() {
		var lines []string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				done <- "EOF"
				return
			}
			line = strings.TrimRight(line, "\n")
			if line == "" && len(lines) > 0 {
				done <- strings.Join(lines, "\n")
				return
			}
			if line != "" && !strings.HasPrefix(line, ":") {
				lines = append(lines, line)
			}
		}
	}()
	select {
	case ev := <-done:
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
		return ""
	}
}

func TestEvents(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	res := fede.Do("GET", "/api/events", nil)
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" {
		t.Fatalf("stream: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	r := bufio.NewReader(res.Body)
	if ev := readEvent(t, r); !strings.HasPrefix(ev, "retry: 3000\nevent: change\ndata: {\"rev\":") {
		t.Fatalf("first event: %q", ev)
	}
	// A change in the workspace reaches the stream, with its author.
	if st, _ := fede.JSON("PATCH", "/api/workspaces/1", map[string]any{"name": "Lab"}); st != 204 {
		t.Fatalf("rename: %d", st)
	}
	if ev := readEvent(t, r); !strings.HasPrefix(ev, "event: change\ndata: {\"rev\":") || !strings.HasSuffix(ev, `,"by":1}`) {
		t.Fatalf("change: %q", ev)
	}
	// Removed from the workspace (here: the workspace deleted), the stream ends: the app reconnects.
	if st, _ := fede.JSON("DELETE", "/api/workspaces/1", map[string]any{"confirm": "Lab"}); st != 204 {
		t.Fatalf("delete: %d", st)
	}
	for {
		ev := readEvent(t, r)
		if ev == "EOF" {
			break
		}
	}
	// Without login: 401.
	if st, _ := s.Anon().JSON("GET", "/api/events", nil); st != http.StatusUnauthorized {
		t.Errorf("anon: %d", st)
	}
}
