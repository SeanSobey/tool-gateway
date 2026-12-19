package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// TimeFormat is how times are written to the database: UTC with a fixed
// width, so text order is time order in any engine.
const TimeFormat = "2006-01-02T15:04:05.000000000Z"

// FormatTime writes t in TimeFormat.
func FormatTime(t time.Time) string { return t.UTC().Format(TimeFormat) }

// ParseTime reads a time written by FormatTime.
func ParseTime(s string) (time.Time, error) { return time.Parse(TimeFormat, s) }

// AuditHash is the hash of one audit event: SHA-256, in hex, over a JSON
// array of every column except the hash itself, in a fixed order, with the
// previous row's hash last. Before and After are hashed as the exact text
// stored. Every engine computes it the same way, in Go.
func AuditHash(e *AuditEvent) string {
	var before, after *string
	if e.Before != nil {
		s := string(e.Before)
		before = &s
	}
	if e.After != nil {
		s := string(e.After)
		after = &s
	}
	fields := []any{
		e.Seq, e.ID, e.TenantID, e.ActorPersonID, e.Action, e.ObjectKind, e.ObjectID,
		before, after, e.Reason, FormatTime(e.At), e.PrevHash,
	}
	data, _ := json.Marshal(fields)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ChainAudit fills in an event's sequence number, previous hash and hash,
// given the last row of the chain (nil when the chain is empty). Stores call
// it inside the write transaction that appends the row.
func ChainAudit(e *AuditEvent, last *AuditEvent) {
	e.Seq, e.PrevHash = 1, ""
	if last != nil {
		e.Seq, e.PrevHash = last.Seq+1, last.Hash
	}
	e.At = e.At.UTC().Round(0)
	e.Hash = AuditHash(e)
}

// VerifyResult is what VerifyAudit found.
type VerifyResult struct {
	// Checked is how many rows were read.
	Checked int64 `json:"checked"`
	// OK is true when the whole chain holds.
	OK bool `json:"ok"`
	// BreakSeq is the sequence number of the first row that does not fit,
	// or of the row after which rows are missing.
	BreakSeq int64 `json:"break_seq,omitempty"`
	// Problem says what is wrong with that row.
	Problem string `json:"problem,omitempty"`
	// LastSeq and LastHash describe the last row read. Keeping them
	// somewhere else lets a later check see rows removed from the end,
	// which the chain alone cannot show.
	LastSeq  int64  `json:"last_seq"`
	LastHash string `json:"last_hash"`
}

var errStop = errors.New("stop")

// VerifyAudit walks the whole audit chain in sequence order and reports the
// first break: a gap in the sequence, a row whose previous hash is not the
// hash of the row before it, or a row whose content no longer gives its hash.
func VerifyAudit(p PlatformScope) (*VerifyResult, error) {
	res := &VerifyResult{OK: true}
	var prev *AuditEvent
	err := p.WalkAudit(func(e *AuditEvent) error {
		res.Checked++
		wantSeq, wantPrev := int64(1), ""
		if prev != nil {
			wantSeq, wantPrev = prev.Seq+1, prev.Hash
		}
		switch {
		case e.Seq != wantSeq:
			res.OK, res.BreakSeq = false, e.Seq
			res.Problem = fmt.Sprintf("sequence %d follows %d: rows are missing", e.Seq, wantSeq-1)
		case e.PrevHash != wantPrev:
			res.OK, res.BreakSeq = false, e.Seq
			res.Problem = "its previous hash is not the hash of the row before it"
		case AuditHash(e) != e.Hash:
			res.OK, res.BreakSeq = false, e.Seq
			res.Problem = "its content does not match its hash: the row was changed"
		}
		if !res.OK {
			return errStop
		}
		prev = e
		res.LastSeq, res.LastHash = e.Seq, e.Hash
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return nil, err
	}
	return res, nil
}
