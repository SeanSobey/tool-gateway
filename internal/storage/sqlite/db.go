// Package sqlite is the SQLite implementation of package storage, through
// database/sql and the pure-Go driver modernc.org/sqlite, so it builds with
// CGO_ENABLED=0.
//
// The database is one file, opened in WAL mode with foreign keys on and a
// busy timeout. Writes go through a single connection, one transaction at a
// time, and each write transaction starts with BEGIN IMMEDIATE so a second
// process waits for the lock instead of failing half-way. Reads use a small
// pool of read-only connections and do not block writes.
//
// Every statement in this package is plain SQL with ? parameters; nothing is
// built from input.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
	sqlitedrv "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// BusyTimeout is how long a statement waits for another process's lock.
const BusyTimeout = 15 * time.Second

// DB is an open SQLite database. It implements storage.Store.
type DB struct {
	path string
	w    *sql.DB // one connection: every write goes through it
	r    *sql.DB // read-only connections
	wmu  sync.Mutex
}

var _ storage.Store = (*DB)(nil)

// Open opens (creating if needed) the database file at path, readable only
// by the current user on Unix, and applies any migrations it lacks. It
// refuses a database migrated by a newer core with storage.ErrTooNew.
func Open(path string) (*DB, error) { return openDB(path, 0) }

// OpenUpTo opens the database like Open but applies migrations only up to
// version max. It exists so tests can build a database as an earlier stage
// left it and check the upgrade; the core always uses Open.
func OpenUpTo(path string, max int) (*DB, error) { return openDB(path, max) }

func openDB(path string, max int) (*DB, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()

	pragmas := fmt.Sprintf("_pragma=busy_timeout(%d)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)", BusyTimeout.Milliseconds())
	w, err := sql.Open("sqlite", path+"?"+pragmas+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)
	w.SetConnMaxIdleTime(0)
	if err := setWAL(w); err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	r, err := sql.Open("sqlite", path+"?"+pragmas+"&_pragma=query_only(1)")
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(8)
	r.SetMaxIdleConns(8)
	db := &DB{path: path, w: w, r: r}
	if err := db.migrate(context.Background(), max); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// setWAL switches the file to WAL mode, which then stays set in the file.
// Switching does not wait on the busy timeout when another process holds a
// lock, so it is retried here for as long as the busy timeout.
func setWAL(w *sql.DB) error {
	deadline := time.Now().Add(BusyTimeout)
	for {
		var mode string
		err := w.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode)
		if err == nil {
			if !strings.EqualFold(mode, "wal") {
				return fmt.Errorf("the database could not be put in WAL mode (it is in %s mode)", mode)
			}
			return nil
		}
		var se *sqlitedrv.Error
		busy := errors.As(err, &se) && (se.Code()&0xff == sqlite3.SQLITE_BUSY || se.Code()&0xff == sqlite3.SQLITE_LOCKED)
		if !busy || time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Close closes both pools.
func (db *DB) Close() error {
	return errors.Join(db.w.Close(), db.r.Close())
}

// Read runs fn in a read transaction on a read-only connection.
func (db *DB) Read(ctx context.Context, fn func(storage.Tx) error) error {
	q, err := db.r.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = q.Rollback() }()
	if err := fn(&tx{q: q}); err != nil {
		return err
	}
	return q.Commit()
}

// Write runs fn in a write transaction. Only one runs at a time in this
// process, and BEGIN IMMEDIATE makes other processes wait their turn.
func (db *DB) Write(ctx context.Context, fn func(storage.Tx) error) error {
	db.wmu.Lock()
	defer db.wmu.Unlock()
	q, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = q.Rollback() }()
	if err := fn(&tx{q: q, write: true}); err != nil {
		return err
	}
	return q.Commit()
}

// SchemaVersion is the highest migration applied.
func (db *DB) SchemaVersion(ctx context.Context) (int, error) {
	var v sql.NullInt64
	err := db.r.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migration`).Scan(&v)
	return int(v.Int64), err
}

// migration is one numbered .sql file.
type migration struct {
	version int
	name    string
	sql     string
}

// Migrations returns the embedded migrations in order.
func migrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	seen := map[int]bool{}
	for _, e := range entries {
		name := e.Name()
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || v <= 0 || !strings.HasSuffix(name, ".sql") {
			return nil, fmt.Errorf("migration %s is not named NNNN_name.sql", name)
		}
		if seen[v] {
			return nil, fmt.Errorf("two migrations are numbered %d", v)
		}
		seen[v] = true
		data, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: name, sql: string(data)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// Latest is the highest migration this build knows.
func Latest() int {
	ms, err := migrations()
	if err != nil || len(ms) == 0 {
		return 0
	}
	return ms[len(ms)-1].version
}

// migrate applies the missing migrations in order, all in one write
// transaction, and records each in schema_migration. Two processes that
// start together serialise on the transaction: the second finds nothing to
// do.
func (db *DB) migrate(ctx context.Context, max int) error {
	ms, err := migrations()
	if err != nil {
		return err
	}
	db.wmu.Lock()
	defer db.wmu.Unlock()
	q, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = q.Rollback() }()
	if _, err := q.Exec(`CREATE TABLE IF NOT EXISTS schema_migration (
    version     INTEGER PRIMARY KEY,
    name        TEXT NOT NULL,
    applied_at  TEXT NOT NULL
)`); err != nil {
		return err
	}
	var current sql.NullInt64
	if err := q.QueryRow(`SELECT MAX(version) FROM schema_migration`).Scan(&current); err != nil {
		return err
	}
	latest := 0
	if len(ms) > 0 {
		latest = ms[len(ms)-1].version
	}
	if int(current.Int64) > latest {
		return fmt.Errorf("%w: it is at version %d and this core knows up to %d; use a newer tg", storage.ErrTooNew, current.Int64, latest)
	}
	for _, m := range ms {
		if m.version <= int(current.Int64) || (max > 0 && m.version > max) {
			continue
		}
		if _, err := q.Exec(m.sql); err != nil {
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
		if _, err := q.Exec(`INSERT INTO schema_migration (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, storage.FormatTime(time.Now())); err != nil {
			return err
		}
	}
	return q.Commit()
}

// tx is one transaction.
type tx struct {
	q     *sql.Tx
	write bool
}

func (t *tx) Platform() storage.PlatformScope { return &platform{t: t} }

func (t *tx) Tenant(tenantID string) storage.TenantScope {
	return &tenantScope{t: t, id: tenantID, policyRows: policyRows{t: t, owner: tenantID}}
}

// exec runs a statement and maps constraint errors.
func (t *tx) exec(query string, args ...any) (sql.Result, error) {
	if !t.write {
		return nil, errorWriteInRead
	}
	res, err := t.q.Exec(query, args...)
	return res, mapErr(err)
}

// mapErr turns a unique-constraint failure into storage.ErrConflict.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var se *sqlitedrv.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return fmt.Errorf("%w: %v", storage.ErrConflict, err)
		}
	}
	return err
}

// one checks that a statement changed exactly one row.
func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return storage.ErrNotFound
	}
	return nil
}

// notFound maps sql.ErrNoRows to storage.ErrNotFound.
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ErrNotFound
	}
	return err
}
