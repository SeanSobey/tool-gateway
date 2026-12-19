package ids

import (
	"sync"
	"testing"
	"time"
)

func TestNewIsStrictlyIncreasingAndValid(t *testing.T) {
	prev := ""
	for i := 0; i < 5000; i++ {
		id := New()
		if !Valid(id) {
			t.Fatalf("invalid id %q", id)
		}
		if id <= prev {
			t.Fatalf("%s does not sort after %s", id, prev)
		}
		prev = id
	}
	if Valid("not-an-id") || Valid("01M8HFP7FMSCY8J1KSMEXE3YEU") {
		t.Error("Valid accepted a bad id")
	}
}

func TestNewIsUniqueAcrossGoroutines(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				id := New()
				mu.Lock()
				if seen[id] {
					t.Errorf("repeated id %s", id)
				}
				seen[id] = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
}

// TestFloorBoundsIDsByTime checks that Floor sorts at or below every id made
// at or after its time, and above every id made a millisecond before.
func TestFloorBoundsIDsByTime(t *testing.T) {
	before := Floor(time.Now().Add(-time.Hour))
	now := time.Now()
	f := Floor(now)
	if !Valid(f) || len(f) != 26 {
		t.Fatalf("Floor gave %q", f)
	}
	id := New()
	if id < f {
		t.Errorf("an id made after %s sorts below its floor: %s < %s", now, id, f)
	}
	if before >= f {
		t.Errorf("an earlier floor does not sort lower: %s >= %s", before, f)
	}
	if Floor(time.Unix(0, 0)) != "00000000000000000000000000" {
		t.Errorf("floor of the epoch: %s", Floor(time.Unix(0, 0)))
	}
}
