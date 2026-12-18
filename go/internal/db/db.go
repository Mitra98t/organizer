// Package db: the SQLite databases (port of server/db.js). accounts.db holds users, sessions and workspaces (see
// package accounts); each workspace has its own data file (organizer.db for the first, ws-<id>.db for the others),
// all in DATA_DIR. The schema and the migrations are the Node server's, verbatim, and the version is kept in the same
// place (PRAGMA user_version), so the Node and the Go server can open the same data folder.
//
// The API mirrors node:sqlite's synchronous one: Exec, Get, All panic on errors (like Node throws), and the router
// turns the panic into the JSON error (a constraint failure becomes 409, as in index.js).
//
// Node used a single connection per file, one request at a time; here each file has a pool of connections, so
// requests run in parallel: reads go on during a write (WAL), writers wait for each other (busy_timeout). A
// transaction holds one connection: everything in it must go through the Q it hands out (or the request's WS,
// which follows its transaction by itself). Writing through the pool while a transaction of the same request is
// open waits for that very transaction and fails after busy_timeout.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"modernc.org/sqlite"

	"organizer/internal/config"
)

// Q is what runs SQL: a database (*DB, the pool), a transaction, a workspace scope (*WS). Arguments are positional
// (?) or, with a single P, named ($uid in the SQL, P{"uid": 1}), like node:sqlite's .run(...) and .run({ uid }).
type Q interface {
	Exec(query string, args ...any) Result
	Get(query string, args ...any) *Row
	All(query string, args ...any) []*Row
}

// P holds named parameters: P{"uid": 3} binds $uid (also :uid and @uid).
type P map[string]any

// Result of Exec: node:sqlite's { changes, lastInsertRowid }.
type Result struct {
	Changes      int64
	LastInsertID int64
}

// Error is a failed statement: the router answers 409 when it is a constraint failure, 500 otherwise.
type Error struct {
	Err   error
	Query string
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

var constraintRe = regexp.MustCompile(`(?i)constraint`)

// IsConstraint: a SQLite error whose message mentions a constraint (index.js: ERR_SQLITE_ERROR + /constraint/i).
func IsConstraint(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && constraintRe.MatchString(err.Error())
}

// DB is one SQLite file.
type DB struct {
	sql  *sql.DB
	File string // as given to Open: a name inside DATA_DIR, or an absolute path
	// writer: one request at a time writes in a workspace (WS.Locking), from its first write until its end.
	writer sync.Mutex
}

// OpenSqlite opens a file of DATA_DIR (or an absolute path) with the server's pragmas: WAL, foreign keys, 5 seconds
// of patience when another writer holds the lock. Transactions start with BEGIN IMMEDIATE (like tx() in db.js).
func OpenSqlite(file string) *DB {
	path := file
	if !filepath.IsAbs(path) {
		path = filepath.Join(config.DataDir, file)
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Set("_txlock", "immediate")
	conn, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		panic(err)
	}
	conn.SetMaxOpenConns(8)
	conn.SetMaxIdleConns(8)
	conn.SetConnMaxIdleTime(0)
	// Fails now (not at the first query) when the file cannot be opened.
	if err := conn.Ping(); err != nil {
		panic(fmt.Errorf("opening %s: %w", path, err))
	}
	return &DB{sql: conn, File: file}
}

// Close closes every connection: the last one folds the WAL into the main file.
func (d *DB) Close() error { return d.sql.Close() }

// SQL is the underlying database/sql handle, for what this package does not cover (streaming rows, backups).
func (d *DB) SQL() *sql.DB { return d.sql }

type runner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// bindArgs converts the arguments as node:sqlite would see them: a P becomes named parameters, integral numbers
// are bound as integers (Node binds every number as a double; SQLite stores them the same in INTEGER columns),
// booleans as 1/0, NaN as NULL.
func bindArgs(args []any) []any {
	if len(args) == 1 {
		if p, ok := args[0].(P); ok {
			out := make([]any, 0, len(p))
			for k, v := range p {
				out = append(out, sql.Named(k, bindValue(v)))
			}
			return out
		}
	}
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = bindValue(a)
	}
	return out
}

func bindValue(v any) any {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) {
			return nil
		}
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return int64(x)
		}
		return x
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case *int64:
		if x == nil {
			return nil
		}
		return *x
	case *string:
		if x == nil {
			return nil
		}
		return *x
	}
	return v
}

func fail(err error, query string) { panic(&Error{Err: err, Query: query}) }

func execOn(r runner, query string, args []any) Result {
	res, err := r.ExecContext(context.Background(), query, bindArgs(args)...)
	if err != nil {
		fail(err, query)
	}
	ch, _ := res.RowsAffected()
	id, _ := res.LastInsertId()
	return Result{Changes: ch, LastInsertID: id}
}

func allOn(r runner, query string, args []any, limit int) []*Row {
	rows, err := r.QueryContext(context.Background(), query, bindArgs(args)...)
	if err != nil {
		fail(err, query)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		fail(err, query)
	}
	out := []*Row{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			fail(err, query)
		}
		out = append(out, &Row{cols: append([]string(nil), cols...), vals: vals})
		if limit > 0 && len(out) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		fail(err, query)
	}
	return out
}

func getOn(r runner, query string, args []any) *Row {
	if rows := allOn(r, query, args, 1); len(rows) > 0 {
		return rows[0]
	}
	return nil
}

func (d *DB) Exec(query string, args ...any) Result { return execOn(d.sql, query, args) }
func (d *DB) Get(query string, args ...any) *Row    { return getOn(d.sql, query, args) }
func (d *DB) All(query string, args ...any) []*Row  { return allOn(d.sql, query, args, 0) }

// Tx runs fn in a transaction (BEGIN IMMEDIATE): committed when fn returns, rolled back when it panics (the panic
// goes on). Everything in fn must use q.
func (d *DB) Tx(fn func(q Q)) {
	t, err := d.sql.BeginTx(context.Background(), nil)
	if err != nil {
		fail(err, "BEGIN IMMEDIATE")
	}
	done := false
	defer func() {
		if !done {
			t.Rollback()
		}
	}()
	fn(txQ{t})
	if err := t.Commit(); err != nil {
		fail(err, "COMMIT")
	}
	done = true
}

type txQ struct{ t *sql.Tx }

func (t txQ) Exec(query string, args ...any) Result { return execOn(t.t, query, args) }
func (t txQ) Get(query string, args ...any) *Row    { return getOn(t.t, query, args) }
func (t txQ) All(query string, args ...any) []*Row  { return allOn(t.t, query, args, 0) }

// Conn is one connection taken from the pool, for work that needs its own transaction statements or pragmas on
// the same connection (migrations: PRAGMA foreign_keys = OFF must be set outside the transaction, on the
// connection that runs it).
type Conn struct{ c *sql.Conn }

func (d *DB) Conn() *Conn {
	c, err := d.sql.Conn(context.Background())
	if err != nil {
		fail(err, "")
	}
	return &Conn{c}
}

func (c *Conn) Close() error                          { return c.c.Close() }
func (c *Conn) Exec(query string, args ...any) Result { return execOn(c.c, query, args) }
func (c *Conn) Get(query string, args ...any) *Row    { return getOn(c.c, query, args) }
func (c *Conn) All(query string, args ...any) []*Row  { return allOn(c.c, query, args, 0) }

// ---------- workspaces' databases ----------

var (
	openedMu sync.Mutex
	opened   = map[string]*DB{} // file → database, migrated
)

// OpenDataDB opens a workspace's database (once: then the same one), bringing it to the latest schema.
func OpenDataDB(file string) *DB {
	openedMu.Lock()
	defer openedMu.Unlock()
	if d, ok := opened[file]; ok {
		return d
	}
	d := OpenSqlite(file)
	Migrate(d)
	opened[file] = d
	return d
}

// CloseAll closes the workspaces' databases (at shutdown: SQLite folds the WAL into the main file, so backups of
// the folder stay a single .db per workspace).
func CloseAll() {
	openedMu.Lock()
	defer openedMu.Unlock()
	for f, d := range opened {
		d.Close()
		delete(opened, f)
	}
}

// UploadDir makes sure DATA_DIR/uploads exists (db.js creates it when loaded).
func EnsureDirs() {
	if err := os.MkdirAll(config.UploadDir, 0o755); err != nil {
		panic(err)
	}
}
