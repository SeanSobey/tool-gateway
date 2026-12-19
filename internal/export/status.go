package export

import (
	"context"
	"errors"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Status is where the export stands (GET /platform/export/status, tg admin
// export status). It holds no header value, no key and no record.
type Status struct {
	// Configured says config.yaml has export.otlp; Endpoint is its URL
	// (config refuses one with a user name or password).
	Configured bool    `json:"configured"`
	Endpoint   *string `json:"endpoint"`
	// Streams has the audit chain first, then each tenant's executions,
	// by tenant id. A stream export never started for is absent.
	Streams []StreamStatus `json:"streams"`
}

// StreamStatus is one cursor.
type StreamStatus struct {
	Stream     string  `json:"stream"`
	TenantID   *string `json:"tenant_id"`
	TenantName *string `json:"tenant_name"`
	// EnabledAt is when export first started for the stream.
	EnabledAt time.Time `json:"enabled_at"`
	// Position is the last seq shipped or skipped; Waiting counts the rows
	// after it.
	Position int64 `json:"position"`
	Waiting  int64 `json:"waiting"`
	// LastSuccessAt is when the endpoint last accepted a batch.
	LastSuccessAt *time.Time `json:"last_success_at"`
	// LastError is the last failure, redacted, and when it happened.
	LastError      *string    `json:"last_error"`
	LastErrorAt    *time.Time `json:"last_error_at"`
	SkippedBatches int64      `json:"skipped_batches"`
}

// ReadStatus reads every cursor: the audit chain's through the platform
// handle, each tenant's through that tenant's handle. cfg is export.otlp, or
// nil when export is not configured (cursors kept from an earlier
// configuration are still shown).
func ReadStatus(ctx context.Context, db storage.Store, cfg *config.OTLPConfig) (*Status, error) {
	st := &Status{Configured: cfg != nil, Streams: []StreamStatus{}}
	if cfg != nil && cfg.URL != nil {
		u := cfg.URL.String()
		st.Endpoint = &u
	}
	err := db.Read(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		c, err := p.GetExportCursor()
		switch {
		case err == nil:
			n, err := p.CountAuditAfter(c.Position)
			if err != nil {
				return err
			}
			st.Streams = append(st.Streams, streamStatus(c, n, nil))
		case !errors.Is(err, storage.ErrNotFound):
			return err
		}
		after := ""
		for {
			ts, err := p.ListTenants(storage.Page{After: after, Limit: 500})
			if err != nil {
				return err
			}
			if len(ts) > 500 {
				ts = ts[:500]
			}
			for _, t := range ts {
				after = t.ID
				th := tx.Tenant(t.ID)
				c, err := th.GetExportCursor()
				if errors.Is(err, storage.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				n, err := th.CountExecutionsAfter(c.Position)
				if err != nil {
					return err
				}
				st.Streams = append(st.Streams, streamStatus(c, n, t))
			}
			if len(ts) < 500 {
				return nil
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return st, nil
}

func streamStatus(c *storage.ExportCursor, waiting int64, t *storage.Tenant) StreamStatus {
	s := StreamStatus{Stream: c.Stream, EnabledAt: c.EnabledAt, Position: c.Position, Waiting: waiting,
		LastSuccessAt: c.LastSuccessAt, LastErrorAt: c.LastErrorAt, SkippedBatches: c.SkippedBatches}
	if t != nil {
		id, name := t.ID, t.Name
		s.TenantID, s.TenantName = &id, &name
	}
	if c.LastError != "" {
		e := c.LastError
		s.LastError = &e
	}
	return s
}
