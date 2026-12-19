// Package ids makes the sortable unique text ids the core gives every row.
package ids

import (
	"crypto/rand"
	"strings"
	"sync"
	"time"
)

// crockford is the alphabet of sortable ids.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	mu       sync.Mutex
	lastMS   uint64
	lastRand [10]byte
)

// New returns a sortable unique id: 48 bits of milliseconds since 1970 and
// 80 random bits, in Crockford base 32 (26 characters, the ULID layout).
// Ids made by one process are strictly increasing: within one millisecond
// the random part of the previous id is incremented, as ULID's monotonic
// rule does.
func New() string {
	var b [16]byte
	ms := uint64(time.Now().UnixMilli())
	mu.Lock()
	if ms <= lastMS {
		ms = lastMS
		for i := len(lastRand) - 1; i >= 0; i-- {
			lastRand[i]++
			if lastRand[i] != 0 {
				break
			}
		}
	} else {
		lastMS = ms
		_, _ = rand.Read(lastRand[:])
	}
	copy(b[6:], lastRand[:])
	mu.Unlock()
	return encode(b, ms)
}

// Floor returns the lowest id New could make at t: its milliseconds and
// no random bits. Every id made at or after t sorts at or above it, so it
// bounds an index range by time.
func Floor(t time.Time) string {
	var b [16]byte
	ms := t.UnixMilli()
	if ms < 0 {
		ms = 0
	}
	return encode(b, uint64(ms))
}

// encode writes ms into the first six bytes of b and returns b in
// Crockford base 32.
func encode(b [16]byte, ms uint64) string {
	for i := 5; i >= 0; i-- {
		b[i] = byte(ms)
		ms >>= 8
	}
	var sb strings.Builder
	// 128 bits as 26 characters of 5 bits, the first carrying 3 bits.
	sb.WriteByte(crockford[b[0]>>5])
	acc := uint64(b[0] & 0x1f)
	bits := 5
	idx := 1
	for sb.Len() < 26 {
		for bits < 5 && idx < len(b) {
			acc = acc<<8 | uint64(b[idx])
			bits += 8
			idx++
		}
		if bits >= 5 {
			bits -= 5
			sb.WriteByte(crockford[(acc>>uint(bits))&0x1f])
		} else {
			sb.WriteByte(crockford[(acc<<uint(5-bits))&0x1f])
			bits = 0
		}
	}
	return sb.String()
}

// Valid reports whether s has the shape of an id from New.
func Valid(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune(crockford, rune(s[i])) {
			return false
		}
	}
	return true
}
