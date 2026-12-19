package sqlite

import (
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The OpenTelemetry export's cursors (migration 0009, D107). A tenant's
// handle reaches its executions' cursor, the platform's handle the audit
// chain's; both go through these helpers with the stream and tenant fixed by
// the handle, never by the caller.

const exportCursorCols = `stream, tenant_id, position, last_hash, enabled_at, last_success_at, last_error, last_error_at, skipped_batches, refusing`

// exportKey is the WHERE clause that picks one cursor: a tenant's for the
// execution stream, the one with no tenant for the audit stream.
const exportKey = `stream = ? AND COALESCE(tenant_id, '') = ?`

func scanExportCursor(s scanner) (*storage.ExportCursor, error) {
	c := &storage.ExportCursor{}
	err := s.Scan(&c.Stream, strCol{&c.TenantID}, &c.Position, &c.LastHash, timeCol{&c.EnabledAt},
		ptrTimeCol{&c.LastSuccessAt}, strCol{&c.LastError}, ptrTimeCol{&c.LastErrorAt}, &c.SkippedBatches, boolCol{&c.Refusing})
	return orNil(c, err)
}

func getExportCursor(t *tx, stream, tenantID string) (*storage.ExportCursor, error) {
	c, err := scanExportCursor(t.q.QueryRow(`SELECT `+exportCursorCols+` FROM export_cursor WHERE `+exportKey, stream, tenantID))
	return c, notFound(err)
}

func createExportCursor(t *tx, stream, tenantID string, position int64, lastHash string, at time.Time) error {
	_, err := t.exec(`INSERT INTO export_cursor (stream, tenant_id, position, last_hash, enabled_at, skipped_batches)
VALUES (?, ?, ?, ?, ?, 0)`, stream, nullStr(tenantID), position, lastHash, ts(at))
	return err
}

// advanceExportCursor moves a cursor from a.From to a.To in one statement:
// the position, the last hash, and either the time of the success (ending
// a refusal episode) or one more skipped batch with its error (starting or
// continuing one). It changes nothing when the cursor is not at a.From.
func advanceExportCursor(t *tx, stream, tenantID string, a storage.ExportAdvance) error {
	if a.Skipped {
		return one(t.exec(`UPDATE export_cursor SET position = ?, last_hash = ?, skipped_batches = skipped_batches + 1,
    last_error = ?, last_error_at = ?, refusing = 1
WHERE `+exportKey+` AND position = ?`, a.To, a.LastHash, a.Error, ts(a.At), stream, tenantID, a.From))
	}
	return one(t.exec(`UPDATE export_cursor SET position = ?, last_hash = ?, last_success_at = ?, refusing = 0
WHERE `+exportKey+` AND position = ?`, a.To, a.LastHash, ts(a.At), stream, tenantID, a.From))
}

func noteExportError(t *tx, stream, tenantID, msg string, at time.Time) error {
	return one(t.exec(`UPDATE export_cursor SET last_error = ?, last_error_at = ? WHERE `+exportKey, msg, ts(at), stream, tenantID))
}

func (p *platform) AuditAfter(seq int64, limit int) ([]*storage.AuditEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	return collect(p.t.q, scanAudit, `SELECT `+auditCols+` FROM audit_event WHERE seq > ? ORDER BY seq LIMIT ?`, seq, limit)
}

func (p *platform) CountAuditAfter(seq int64) (int64, error) {
	var n int64
	err := p.t.q.QueryRow(`SELECT COUNT(*) FROM audit_event WHERE seq > ?`, seq).Scan(&n)
	return n, err
}

func (p *platform) GetExportCursor() (*storage.ExportCursor, error) {
	return getExportCursor(p.t, storage.ExportAudit, "")
}

func (p *platform) CreateExportCursor(position int64, lastHash string, at time.Time) error {
	return createExportCursor(p.t, storage.ExportAudit, "", position, lastHash, at)
}

func (p *platform) AdvanceExportCursor(a storage.ExportAdvance) error {
	return advanceExportCursor(p.t, storage.ExportAudit, "", a)
}

func (p *platform) NoteExportError(msg string, at time.Time) error {
	return noteExportError(p.t, storage.ExportAudit, "", msg, at)
}
