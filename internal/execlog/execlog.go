// Package execlog records one entry per request the core handles, allowed or
// not, through a small interface. The records are rows of the
// `execution` table, written through a handle bound to the request's tenant.
//
// Field names follow docs/data-model.md section 8. Arguments are logged as
// parsed and rebuilt, after redaction; raw input and output bodies are never
// logged.
package execlog

import (
	"context"
	"errors"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Decisions.
const (
	Allow   = "allow"
	Deny    = "deny"
	Refused = "refused" // not in the grammar
	Limited = "limited" // a limit was reached: concurrency, rate or a scope budget
	// Approval (D153): the request needs a person's approval, and a pending
	// request was made (or one with the same binding reused); nothing ran.
	Approval = "approval"
)

// Decision sources: which step produced the decision.
const (
	SourceGrammar        = "grammar"
	SourceReadOnly       = "read_only"
	SourceCommandSetting = "command_setting"
	SourcePolicy         = "policy"
	SourceWhitelist      = "whitelist"
	SourceLimit          = "limit"
	SourceGateway        = "gateway"
	SourceScope          = "scope" // the scope a scope token carries
	// SourceWriteClass (D146): a write of a pack whose writes are off
	// (config.yaml writes.enabled). It stands where the read-only rule
	// stands for execute and deploy.
	SourceWriteClass = "write_class"
	// SourceApproval (D153): the approval step, after the limits: a request
	// that needs a person's approval and has no approved one to use, or a
	// person with too many pending requests (limited).
	SourceApproval = "approval"
)

// Statuses.
const (
	StatusOK           = "ok"
	StatusBackendError = "backend_error" // the backend ran and exited non-zero
	StatusTimeout      = "timeout"
	StatusOutputLimit  = "output_limit" // stopped because the output limit was reached
	StatusNotRun       = "not_run"
	StatusCanceled     = "canceled" // the client went away and the backend was stopped
)

// Record is one request: a row of the execution table.
type Record = storage.Execution

// Store keeps execution records.
type Store interface {
	// Append adds one record. It is safe to call from several goroutines.
	// The record's TenantID chooses the tenant it is written to.
	Append(r *Record) error
	// Close releases the store.
	Close() error
}

// DB is a Store that writes to the execution table. Each Append is its own
// write transaction and returns only once the row is committed, so a
// record is never held only in memory.
type DB struct {
	Store storage.Store
	// Timeout bounds one write, including waiting for the write lock.
	Timeout time.Duration
}

// NewDB returns a Store that writes to db.
func NewDB(db storage.Store) *DB { return &DB{Store: db, Timeout: 30 * time.Second} }

// Append writes one row through a handle bound to the record's tenant.
func (d *DB) Append(r *Record) error {
	if r.TenantID == "" {
		return errors.New("execution record without a tenant")
	}
	ctx, cancel := context.WithTimeout(context.Background(), d.Timeout)
	defer cancel()
	return d.Store.Write(ctx, func(tx storage.Tx) error {
		return tx.Tenant(r.TenantID).InsertExecution(r)
	})
}

// Close does nothing: the database belongs to the caller.
func (d *DB) Close() error { return nil }

// NewID returns a sortable unique id.
func NewID() string { return ids.New() }
