package execlog

import (
	"context"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
)

func TestNewIDSortsAndIsUnique(t *testing.T) {
	seen := map[string]bool{}
	var ids []string
	for i := 0; i < 200; i++ {
		id := NewID()
		if len(id) != 26 || seen[id] {
			t.Fatalf("bad or repeated id %q", id)
		}
		seen[id] = true
		ids = append(ids, id)
		if i%50 == 0 {
			time.Sleep(2 * time.Millisecond)
		}
	}
	a, b := ids[0], ids[len(ids)-1]
	if a[:10] > b[:10] {
		t.Errorf("time prefix does not sort: %s then %s", a, b)
	}
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	if sorted[0][:10] != a[:10] {
		t.Errorf("first id %s does not sort first", a)
	}
}

// TestDBAppendAndList replaces JSON Lines test: records are
// appended through the store and read back newest first, per tenant.
func TestDBAppendAndList(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "tg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tenant := &storage.Tenant{ID: NewID(), Kind: storage.TenantTeam, Name: "team-a", Status: storage.StatusActive, CreatedAt: time.Now()}
	if err := db.Write(context.Background(), func(tx storage.Tx) error { return tx.Platform().InsertTenant(tenant) }); err != nil {
		t.Fatal(err)
	}
	s := NewDB(db)
	for i := 0; i < 5; i++ {
		r := &Record{ID: NewID(), TenantID: tenant.ID, TraceID: "t", Decision: Allow, DecisionSource: SourcePolicy,
			DecisionReason: "ok", Status: StatusOK, ExitCode: i, StartedAt: time.Now(), Arguments: []string{"a", "--b"}}
		if err := s.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Append(&Record{ID: NewID(), Decision: Allow}); err == nil {
		t.Error("a record without a tenant was written")
	}
	var recs []*Record
	if err := db.Read(context.Background(), func(tx storage.Tx) error {
		var err error
		recs, err = tx.Tenant(tenant.ID).ListExecutions(storage.ExecutionFilter{Limit: 3})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(recs) != 4 || recs[0].ExitCode != 4 || recs[2].ExitCode != 2 || len(recs[0].Arguments) != 2 {
		t.Fatalf("recent: %+v", recs)
	}
}
