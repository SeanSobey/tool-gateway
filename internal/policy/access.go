package policy

import (
	"errors"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Whitelist entry access (D146 to D149, migration 0011). An entry is a read
// entry (the default, and every entry written before 0011) or a write entry;
// see Entry.Grants for how a request counts them.

// ErrInvalidAccess is CheckAccess's refusal.
var ErrInvalidAccess = errors.New(`access must be "read" or "write", in lower case`)

// CheckAccess checks an entry's access as given: storage.AccessRead or
// storage.AccessWrite exactly. Case matters ("Write" is refused), and an
// empty value is refused: a caller that means the default leaves the field
// out.
func CheckAccess(access string) error {
	switch access {
	case storage.AccessRead, storage.AccessWrite:
		return nil
	}
	return ErrInvalidAccess
}

// CheckWriteEntry checks the target of a write entry (D149, D153), after
// the entry passed the checks every entry passes (its kind's level and
// pattern). Its pattern is exact, except in the platform's ceiling, an entry
// of the platform's own policy for every tenant or for one tenant (ceiling
// true); a tenant's or a profile's entry, and a platform profile's, is
// always exact.
//
// A primary write entry names one target (a project path); the ceiling may
// also name whole segments ending in "/*" (group/*). A suffix pattern
// (D150, "*@<domain>") is never a write entry.
//
// A secondary write entry (one with a parent: a Jira project key or a
// Confluence page id inside a site, D153) names one key; the ceiling may
// also hold "*" (every key of the kind in that parent). "*" anywhere else is
// refused, so a tenant always names the projects and pages it writes in.
// It returns the error to show, or nil. The evaluator runs the same check
// on every stored write entry, so one that reached the database some other
// way lets nothing through.
func CheckWriteEntry(kind, parent, pattern string, ceiling bool) error {
	if parent != "" {
		if pattern == AnySecondary {
			if ceiling {
				return nil
			}
			return errors.New(`is "*"; a tenant's or a profile's write entry inside a parent target names one key exactly ("*" only in the platform's whitelist for tenants, D153)`)
		}
		if err := CheckSecondaryPattern(pattern); err != nil {
			return err
		}
		return nil
	}
	if IsSuffixPattern(kind, pattern) {
		return errors.New("is a suffix pattern; a write entry names one target exactly")
	}
	if strings.HasSuffix(pattern, "/*") && !ceiling {
		return errors.New("ends in /*; a tenant's or a profile's write entry names one target exactly (group/* only in the platform's whitelist for tenants, D149)")
	}
	return nil
}
