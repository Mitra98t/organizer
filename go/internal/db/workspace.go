package db

import (
	"context"
	"database/sql"
	"errors"
)

// WS is the workspace a piece of work runs in, with its database: what Node did with withWorkspace() and the `db`
// proxy (AsyncLocalStorage). The router gives each request its own (api.Ctx.WS); background work makes one with
// Workspace(). Its queries go to the open transaction when there is one (Tx), otherwise to the pool, so helper
// functions can take a *WS and work inside or outside a transaction, as Node's did with `db`.
// A WS belongs to one goroutine (one request).
type WS struct {
	ID   int64
	File string
	db   *DB
	tx   *sql.Tx
	// Locking (the router's scope of a request): from its first write the request holds the workspace's writer
	// until Release, after the history has been written. Node served one request at a time, so what a request
	// changed in the items (item_dirty) was written in the history with its author; with requests in parallel another
	// request's flush could take those items and give them its own author. Reads never wait, and a request waits
	// only once it starts writing (an upload's body is read before).
	Locking bool
	holding bool
}

// hold takes the workspace's writer for the rest of the request (once).
func (w *WS) hold() {
	if w.Locking && !w.holding {
		w.db.writer.Lock()
		w.holding = true
	}
}

// Release lets the next request write in the workspace (the router, at the very end of the request).
func (w *WS) Release() {
	if w != nil && w.holding {
		w.holding = false
		w.db.writer.Unlock()
	}
}

// Workspace opens (and migrates, the first time) the workspace's database: withWorkspace(ws, …) in Node.
func Workspace(id int64, file string) *WS { return &WS{ID: id, File: file, db: OpenDataDB(file)} }

// ErrNoWorkspace is Node's "No active workspace for this operation": a route without a workspace that touched the
// workspace's data.
var ErrNoWorkspace = errors.New("No active workspace for this operation")

func (w *WS) runner() runner {
	if w == nil {
		panic(ErrNoWorkspace)
	}
	if w.tx != nil {
		return w.tx
	}
	return w.db.sql
}

func (w *WS) Exec(query string, args ...any) Result {
	r := w.runner()
	w.hold()
	return execOn(r, query, args)
}
func (w *WS) Get(query string, args ...any) *Row   { return getOn(w.runner(), query, args) }
func (w *WS) All(query string, args ...any) []*Row { return allOn(w.runner(), query, args, 0) }

// FreshID is a number never used before in table (mail_topics, mail_threads; see v36): SQLite gives the highest
// one again when that row is deleted. Call it inside the transaction that inserts the row with that id.
func (w *WS) FreshID(table string) int64 {
	n := max(w.Get("SELECT COALESCE(MAX(id), 0) AS n FROM "+table).Int("n"),
		w.Get("SELECT n FROM id_floor WHERE tbl = ?", table).Int("n")) + 1
	w.Exec("INSERT INTO id_floor (tbl, n) VALUES (?, ?) ON CONFLICT DO UPDATE SET n = MAX(n, excluded.n)", table, n)
	return n
}

// DB is the workspace's database itself (the pool), e.g. to hand to code that takes a *DB.
func (w *WS) DB() *DB {
	if w == nil {
		panic(ErrNoWorkspace)
	}
	return w.db
}

// InTx: a transaction is open.
func (w *WS) InTx() bool { return w != nil && w.tx != nil }

// Tx is db.js tx(): fn runs in a transaction (BEGIN IMMEDIATE) and everything that goes through w in the meantime
// is part of it. Committed when fn returns, rolled back when it panics. A transaction inside another fails, as in
// SQLite ("cannot start a transaction within a transaction").
func (w *WS) Tx(fn func()) {
	if w == nil {
		panic(ErrNoWorkspace)
	}
	if w.tx != nil {
		fail(errors.New("cannot start a transaction within a transaction"), "BEGIN IMMEDIATE")
	}
	w.hold()
	t, err := w.db.sql.BeginTx(context.Background(), nil)
	if err != nil {
		fail(err, "BEGIN IMMEDIATE")
	}
	w.tx = t
	done := false
	defer func() {
		w.tx = nil
		if !done {
			t.Rollback()
		}
	}()
	fn()
	if err := t.Commit(); err != nil {
		fail(err, "COMMIT")
	}
	done = true
}
