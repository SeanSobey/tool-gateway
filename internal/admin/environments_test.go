package admin

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
)

// TestNewEnvironmentIDAvoidsLabels: a drawn id that is an environment's id,
// any environment's label (case aside, retired ones too) or the new
// environment's own label is drawn again (D83), so an id a person types
// always names one environment.
func TestNewEnvironmentIDAvoidsLabels(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "tg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	existing := []*storage.Environment{
		{ID: "e7k2q9m4xa", Label: "UAT", Position: 1},
		{ID: "r3t1r3d000", Label: "Abcdefghij", Position: 2, Status: storage.EnvironmentRetired},
	}
	if err := db.Write(ctx, func(tx storage.Tx) error {
		for _, e := range existing {
			if err := tx.Platform().InsertEnvironment(e); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old := rawEnvironmentID
	t.Cleanup(func() { rawEnvironmentID = old })
	draws := []string{"e7k2q9m4xa", "abcdefghij", "newlabel00", "k1mn0pqrst"}
	n := 0
	rawEnvironmentID = func() (string, error) {
		id := draws[n%len(draws)]
		n++
		return id, nil
	}
	err = db.Read(ctx, func(tx storage.Tx) error {
		all, err := tx.Platform().PlatformEnvironments()
		if err != nil {
			return err
		}
		id, err := newEnvironmentID(tx.Platform(), all, "NewLabel00")
		if err != nil {
			return err
		}
		if id != "k1mn0pqrst" || n != 4 {
			t.Errorf("drew %q after %d draws; want k1mn0pqrst after 4 (an id, a retired label, the new label)", id, n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A source that only ever collides gives up instead of looping.
	rawEnvironmentID = func() (string, error) { return "e7k2q9m4xa", nil }
	err = db.Read(ctx, func(tx storage.Tx) error {
		all, _ := tx.Platform().PlatformEnvironments()
		_, err := newEnvironmentID(tx.Platform(), all, "x")
		if err == nil || !strings.Contains(err.Error(), "no free environment id") {
			t.Errorf("always colliding: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
