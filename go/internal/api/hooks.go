package api

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"

	"organizer/internal/db"
	"organizer/internal/perms"
)

// ---------- GET /api/sync ----------
// /api/sync answers one object with all the workspace's data the user can see. Each module adds its keys with
// Sync(name, fn) from its init; the core builds the request's SyncReq once and merges what every contribution
// returns. Two contributions may give the same key only to add up: numbers are summed (trashCount: each area counts
// its own) and lists are joined (shares: each area lists the shares of what it sends); anything else given twice is
// a bug and fails the request.

// SyncReq is what the contributions share, computed once per request as api.js did at the top of the route.
type SyncReq struct {
	C   *Ctx
	UID int64
	// Cutoff: entries done before it (30 days ago) are archived, not sent.
	Cutoff string
	// P binds $uid and $cutoff (Node's `p`).
	P db.P
	// Kinds is the SQL list of the entry kinds the user can read ('todo', 'note', 'mail'), or '' when none.
	Kinds string
	// Where selects the entries sent (alias e): visible, of a readable kind, open or done after Cutoff, or mails
	// awaiting a reply.
	Where string
	// OwnBots are the ids of the bots the user owns.
	OwnBots []int64
}

// Can: the user can read the area.
func (s *SyncReq) Can(area string) bool { return perms.Allows(s.C.Perms(), area) }

// All is api.js all(): the rows when the area can be read, otherwise an empty list.
func (s *SyncReq) All(area, query string, args ...any) []*db.Row {
	if !s.Can(area) {
		return []*db.Row{}
	}
	return s.C.WS.All(query, args...)
}

// SyncFunc gives a contribution's keys.
type SyncFunc func(s *SyncReq) map[string]any

type syncPart struct {
	name string
	fn   SyncFunc
}

var syncParts []syncPart

// Sync adds a contribution to /api/sync. name identifies it (the module's name); contributions run in the order of
// their names.
func Sync(name string, fn SyncFunc) {
	mu.Lock()
	defer mu.Unlock()
	for _, p := range syncParts {
		if p.name == name {
			panic("api.Sync: contribution registered twice: " + name)
		}
	}
	syncParts = append(syncParts, syncPart{name, fn})
	sort.SliceStable(syncParts, func(i, j int) bool { return syncParts[i].name < syncParts[j].name })
}

// BuildSync runs every contribution and merges their keys.
func BuildSync(s *SyncReq) map[string]any {
	mu.Lock()
	parts := append([]syncPart(nil), syncParts...)
	mu.Unlock()
	out := map[string]any{}
	for _, p := range parts {
		for k, v := range p.fn(s) {
			old, ok := out[k]
			if !ok {
				out[k] = v
				continue
			}
			out[k] = mergeSync(k, p.name, old, v)
		}
	}
	return out
}

func mergeSync(key, by string, a, b any) any {
	switch x := a.(type) {
	case int64:
		if y, ok := b.(int64); ok {
			return x + y
		}
	case []*db.Row:
		if y, ok := b.([]*db.Row); ok {
			return append(append([]*db.Row{}, x...), y...)
		}
	case []any:
		if y, ok := b.([]any); ok {
			return append(append([]any{}, x...), y...)
		}
	}
	panic(fmt.Sprintf("api.Sync: key %q given again by %q and not summable", key, by))
}

// ---------- other hooks ----------

var (
	afterWrite []func(c *Ctx)
	statics    []StaticFunc
	startup    []startTask
)

// AfterWrite runs fn at the end of every request that is not a GET and has a workspace, whether it went well or
// not, still in the request's workspace (index.js: the inventory history is written there, history.js
// flushHistory). A panic in fn is logged, not sent to the client.
func AfterWrite(fn func(c *Ctx)) {
	mu.Lock()
	defer mu.Unlock()
	afterWrite = append(afterWrite, fn)
}

// AfterWriteHooks are the registered AfterWrite functions.
func AfterWriteHooks() []func(c *Ctx) {
	mu.Lock()
	defer mu.Unlock()
	return append([]func(c *Ctx){}, afterWrite...)
}

// StaticFunc may answer a GET outside /api/ before the files of public/ (appicons.js: the app icons drawn on the
// fly): true when it answered.
type StaticFunc func(w http.ResponseWriter, r *http.Request, u *url.URL) bool

// Static registers a StaticFunc.
func Static(fn StaticFunc) {
	mu.Lock()
	defer mu.Unlock()
	statics = append(statics, fn)
}

// StaticHooks are the registered StaticFuncs.
func StaticHooks() []StaticFunc {
	mu.Lock()
	defer mu.Unlock()
	return append([]StaticFunc{}, statics...)
}

type startTask struct {
	name string
	fn   func()
}

// Startup runs fn once when the server starts, after the databases are open and before it listens (index.js:
// emptying the trash, links computed for old data…). Tasks run in the order of their names; a task that must
// repeat or wait starts its own goroutine. A panic is logged and the server starts anyway.
func Startup(name string, fn func()) {
	mu.Lock()
	defer mu.Unlock()
	startup = append(startup, startTask{name, fn})
	sort.SliceStable(startup, func(i, j int) bool { return startup[i].name < startup[j].name })
}

// StartupTasks are the registered tasks, in order: name and function.
func StartupTasks() (names []string, fns []func()) {
	mu.Lock()
	defer mu.Unlock()
	for _, t := range startup {
		names = append(names, t.name)
		fns = append(fns, t.fn)
	}
	return
}

// ---------- guards ----------

// GuardFunc sees every API request with a user, once the user is known and before the route's own checks (admin,
// workspace, area): it may change the user (the agents module narrows an agent's permissions there), refuse the
// request (util.Fail) and return a function called when the answer is over, with its status (nil = nothing to do).
type GuardFunc func(w http.ResponseWriter, r *http.Request, route *RouteDef, u *User) (done func(status int))

// BeforeFunc runs right before the handler, in the request's workspace when it has one: it may read the body
// (c.Body, read once and kept for the handler), stop the request (util.Fail) or answer it itself (true: the handler
// does not run).
type BeforeFunc func(c *Ctx) (answered bool)

var (
	guards  []GuardFunc
	befores []BeforeFunc
)

// Guard registers a GuardFunc (package agents: an agent's policy, so that the handlers need not know about it).
func Guard(fn GuardFunc) {
	mu.Lock()
	defer mu.Unlock()
	guards = append(guards, fn)
}

// Guards are the registered GuardFuncs.
func Guards() []GuardFunc {
	mu.Lock()
	defer mu.Unlock()
	return append([]GuardFunc{}, guards...)
}

// Before registers a BeforeFunc (package agents: who may talk to whom, the owner's approvals).
func Before(fn BeforeFunc) {
	mu.Lock()
	defer mu.Unlock()
	befores = append(befores, fn)
}

// BeforeHooks are the registered BeforeFuncs.
func BeforeHooks() []BeforeFunc {
	mu.Lock()
	defer mu.Unlock()
	return append([]BeforeFunc{}, befores...)
}
