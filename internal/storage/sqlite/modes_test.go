package sqlite

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// TestDatabaseFileModes (threat model A9): a new database file is
// created 0600, and SQLite's write-ahead log and shared-memory files beside
// it (tg.db-wal, tg.db-shm) are too, since SQLite gives them the database
// file's mode. Unix only: Windows has no mode bits, and the state folder
// there inherits the profile folder's per-user ACL. The Linux container run
// exercises it.
func TestDatabaseFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are Unix permissions; on Windows the state folder inherits the profile's per-user ACL")
	}
	db, path := open(t)
	// A write, so the write-ahead log holds something while the database
	// is open.
	write(t, db, func(tx storage.Tx) error {
		return tx.Platform().AppendAudit(&storage.AuditEvent{ID: ids.New(), Action: "x", ObjectKind: "x", ObjectID: "x", Reason: "a first event", At: time.Now()})
	})
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, want 0600", p, st.Mode().Perm())
		}
	}
}
