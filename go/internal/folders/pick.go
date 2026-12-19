package folders

import (
	"fmt"
	"time"

	"organizer/internal/api"
	"organizer/internal/db"
	"organizer/internal/util"
)

// ---------- connecting one from the app ----------
// The computers of a person that serve folders (the desktop app, or any program following PROTOCOL.md), and the
// folder asked for on one of them: the window to choose it opens there, on its screen, and only who is in front of it
// can answer.
// So whoever got into an account from far away cannot connect a folder by themselves, and the browser never says
// which folder to take.

type computer struct {
	s      *stream
	userID int64
	host   string
	pick   bool  // it can open the window to choose a folder
	bound  int64 // the workspace its token is bound to (0 = none)
	token  int64 // the API token it was opened with: revoking the token ends it
}

var (
	// "user:host" → its connections, the newest last: two programs on the same computer (the desktop app and the CLI
	// of 0.35), or a connection lost and not noticed yet. The newest live one is used; when it goes the one before it
	// takes over.
	computers     = map[string][]*computer{}
	computerOrder []string // the keys in the order they came (Node's Map: the list of the app)
)

type pickReq struct {
	id      string
	userID  int64
	ws      int64
	key     string
	host    string
	pc      *computer // the connection the window was asked on
	status  string    // waiting | done | error
	name    string
	folder  any // the folder's id, or nil
	message string
	timer   *time.Timer
}

var picks = map[string]*pickReq{}

// pickWait: the window there stays open this long; pickKept: how long the app can read how it ended.
var (
	pickWait = 5 * time.Minute
	pickKept = 60 * time.Second
)

var PICK_PROBLEMS = map[string]string{
	"cancelled": "No folder chosen on {host}",
	"whole":     "Not the whole computer nor your home: choose a folder inside",
	"failed":    "The folder could not be connected: see the log of the Organizer desktop app on {host}",
}

func computerKey(userID int64, host string) string { return fmt.Sprintf("%d:%s", userID, host) }

// myComputers: the user's computers that are connected, and allowed in the active workspace: per computer its
// newest such connection. Called with mu held.
func myComputers(user *api.User) []*computer {
	var out []*computer
	for _, k := range computerOrder {
		cs := computers[k]
		for i := len(cs) - 1; i >= 0; i-- {
			c := cs[i]
			if c.userID == user.ID && (c.bound == 0 || c.bound == user.WorkspaceID) && !c.s.ended() {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// endPick: how it ended, kept a minute for the app to read it. Called with mu held.
func endPick(p *pickReq, status, message string) {
	if p.timer != nil {
		p.timer.Stop()
	}
	p.status, p.message = status, message
	time.AfterFunc(pickKept, func() {
		mu.Lock()
		delete(picks, p.id)
		mu.Unlock()
	})
}

func pickOf(c *api.Ctx) *pickReq {
	mu.Lock()
	defer mu.Unlock()
	p := picks[c.Params["id"]]
	if p == nil || p.userID != c.User.ID {
		util.Fail(404, "Request expired")
	}
	return p
}

// pickRoutes are registered where folders.js had them (between the computer's routes and the files').
func pickRoutes() {
	api.Route("GET", "/api/folders/computer", func(c *api.Ctx) any {
		if c.User.Agent {
			util.Fail(403, "Agents cannot connect folders")
		}
		host := util.Str(c.Query["host"], 100)
		if host == "" {
			util.Fail(400, "The name is missing")
		}
		key := computerKey(c.User.ID, host)
		pc := &computer{s: newStream(), userID: c.User.ID, host: host, pick: c.Query["pick"] != "", bound: c.User.Bound, token: c.User.APIToken}
		mu.Lock()
		if computers[key] == nil {
			computerOrder = append(computerOrder, key)
		}
		computers[key] = append(computers[key], pc)
		mu.Unlock()
		pc.s.serve(c.W, c.R, "event: hello\ndata: {}\n\n")
		mu.Lock()
		defer mu.Unlock()
		// The window asked on this connection will not answer any more.
		for _, p := range picks {
			if p.pc == pc && p.status == "waiting" {
				endPick(p, "error", "{host} is no longer connected")
			}
		}
		var kept []*computer
		for _, x := range computers[key] {
			if x != pc {
				kept = append(kept, x)
			}
		}
		if len(kept) > 0 {
			computers[key] = kept
			return nil
		}
		delete(computers, key)
		for i, k := range computerOrder {
			if k == key {
				computerOrder = append(computerOrder[:i:i], computerOrder[i+1:]...)
				break
			}
		}
		return nil
	}, api.NoWS, api.Quiet, api.Bound)

	api.Route("GET", "/api/folders/computers", func(c *api.Ctx) any {
		mu.Lock()
		defer mu.Unlock()
		out := []*db.Row{}
		for _, pc := range myComputers(c.User) {
			out = append(out, db.NewRow("host", pc.host, "pick", pc.pick))
		}
		return out
	}, api.Area("documenti"))

	api.Route("POST", "/api/folders/pick", func(c *api.Ctx) any {
		if c.User.Agent || c.User.APIToken != 0 {
			util.Fail(403, "A folder is chosen from the app")
		}
		b := c.Body()
		mu.Lock()
		defer mu.Unlock()
		var pc *computer
		for _, x := range myComputers(c.User) {
			if h, ok := b.Get("host").(string); ok && h == x.host {
				pc = x
				break
			}
		}
		if pc == nil {
			util.Fail(409, "{host} is no longer connected", map[string]any{"host": hostOr(b.Str("host", 100))})
		}
		if !pc.pick {
			util.Fail(400, "The folder cannot be chosen from the app on {host}: connect it from there", map[string]any{"host": pc.host})
		}
		key := computerKey(c.User.ID, pc.host)
		for _, p := range picks {
			if p.key == key && p.status == "waiting" {
				util.Fail(409, "The window to choose the folder is already open on {host}", map[string]any{"host": pc.host})
			}
		}
		p := &pickReq{id: randomID(), userID: c.User.ID, ws: c.User.WorkspaceID, key: key, host: pc.host, pc: pc, status: "waiting"}
		p.timer = time.AfterFunc(pickWait, func() {
			mu.Lock()
			defer mu.Unlock()
			if p.status != "waiting" {
				return
			}
			pc.s.send("unpick", db.NewRow("id", p.id))
			endPick(p, "error", PICK_PROBLEMS["cancelled"])
		})
		picks[p.id] = p
		pc.s.send("pick", db.NewRow("id", p.id, "workspace", c.User.WorkspaceID, "write", !b.Truthy("read_only")))
		return db.NewRow("id", p.id)
	}, api.Quiet, api.Area("documenti"))

	api.Route("GET", "/api/folders/pick/:id", func(c *api.Ctx) any {
		p := pickOf(c)
		mu.Lock()
		defer mu.Unlock()
		// The keys Node left undefined are not sent.
		out := db.NewRow("status", p.status)
		if p.status == "done" {
			out.Set("name", p.name).Set("folder", p.folder)
		}
		if p.message != "" {
			out.Set("message", c.Tr(p.message, map[string]any{"host": p.host}))
		}
		return out
	}, api.Area("documenti"))

	// From the app: no longer wanted, the window there closes.
	api.Route("DELETE", "/api/folders/pick/:id", func(c *api.Ctx) any {
		p := pickOf(c)
		mu.Lock()
		defer mu.Unlock()
		if p.status != "waiting" {
			return nil
		}
		p.pc.s.send("unpick", db.NewRow("id", p.id))
		endPick(p, "error", PICK_PROBLEMS["cancelled"])
		return nil
	}, api.Quiet, api.Area("documenti"))

	// From the computer: how it ended.
	api.Route("POST", "/api/folders/pick/:id", func(c *api.Ctx) any {
		p := pickOf(c)
		b := c.Body()
		mu.Lock()
		defer mu.Unlock()
		if p.status != "waiting" {
			return nil
		}
		if b.Truthy("problem") {
			msg, ok := PICK_PROBLEMS[util.JSString(b.Get("problem"))]
			if !ok {
				msg = PICK_PROBLEMS["failed"]
			}
			endPick(p, "error", msg)
			return nil
		}
		// +b.folder || null
		var folder any
		if n := util.JSNumber(b.Get("folder")); n == n && n != 0 {
			folder = n
		}
		p.name, p.folder = b.Str("name", 100), folder
		endPick(p, "done", "")
		return nil
	}, api.NoWS, api.Quiet, api.Bound)
}
