package folders

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"

	"organizer/internal/apitest"
	_ "organizer/internal/tokens"
)

// "Connect a folder" from the app: asked of one's own computer, answered there, read back by the app.
func TestPick(t *testing.T) {
	s := apitest.Start(t)
	fede := s.Setup("fede", "test-password")
	_, tok := fede.Obj("POST", "/api/tokens", map[string]any{"name": "desktop app"})
	app := s.WithToken(tok["token"].(string))
	res := app.Do("GET", "/api/folders/computer?host=lab-pc&pick=1", nil)
	defer res.Body.Close()
	events := make(chan string, 10)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "data: ") {
				events <- sc.Text()[6:]
			}
		}
	}()
	<-events // hello
	if _, v := fede.JSON("GET", "/api/folders/computers", nil); apitest.Path(v, 0, "host") != "lab-pc" || apitest.Path(v, 0, "pick") != true {
		t.Fatalf("computers: %v", v)
	}
	if st, _ := app.JSON("POST", "/api/folders/pick", map[string]any{"host": "lab-pc"}); st != 403 {
		t.Errorf("with a token: %d", st)
	}
	if st, v := fede.JSON("POST", "/api/folders/pick", map[string]any{"host": "other-pc"}); st != 409 || errorOf(v) != "other-pc is no longer connected" {
		t.Errorf("another computer: %d %v", st, v)
	}
	_, p := fede.Obj("POST", "/api/folders/pick", map[string]any{"host": "lab-pc", "read_only": true})
	id, _ := p["id"].(string)
	var ev map[string]any
	json.Unmarshal([]byte(<-events), &ev)
	if ev["id"] != id || ev["workspace"] != 1.0 || ev["write"] != false {
		t.Fatalf("pick event: %v", ev)
	}
	if _, v := fede.Obj("GET", "/api/folders/pick/"+id, nil); len(v) != 1 || v["status"] != "waiting" {
		t.Errorf("waiting: %v", v)
	}
	if st, _ := fede.JSON("POST", "/api/folders/pick", map[string]any{"host": "lab-pc"}); st != 409 {
		t.Errorf("one window at a time: %d", st)
	}
	app.JSON("POST", "/api/folders/pick/"+id, map[string]any{"folder": 3, "name": "Archive"})
	if _, v := fede.Obj("GET", "/api/folders/pick/"+id, nil); v["status"] != "done" || v["name"] != "Archive" || v["folder"] != 3.0 || v["message"] != nil {
		t.Errorf("done: %v", v)
	}
	// Cancelled from the app: the window there closes; the message in the app's language.
	_, p = fede.Obj("POST", "/api/folders/pick", map[string]any{"host": "lab-pc"})
	<-events
	fede.JSON("DELETE", "/api/folders/pick/"+p["id"].(string), nil)
	if !strings.Contains(<-events, p["id"].(string)) {
		t.Error("no unpick")
	}
	_, v := fede.Obj("GET", "/api/folders/pick/"+p["id"].(string), nil, map[string]string{"X-Lang": "it"})
	if _, named := v["name"]; v["status"] != "error" || v["message"] == nil || v["message"] == "No folder chosen on lab-pc" || named {
		t.Errorf("cancelled: %v", v)
	}
}
