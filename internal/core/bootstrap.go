package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// LocalUser is the operating-system account the core runs as. ExternalID is
// stable (the SID on Windows, the uid on Linux); DisplayName is the account
// name. Neither is written anywhere but the database.
type LocalUser struct {
	ExternalID  string
	DisplayName string
}

// CurrentUser returns the account the process runs as.
func CurrentUser() (*LocalUser, error) {
	u, err := user.Current()
	if err != nil {
		if runtime.GOOS == "windows" {
			return nil, err
		}
		// Without cgo, a uid missing from /etc/passwd (as in some
		// containers) is still a stable identifier.
		name := os.Getenv("USER")
		if name == "" {
			name = "uid-" + strconv.Itoa(os.Getuid())
		}
		return &LocalUser{ExternalID: strconv.Itoa(os.Getuid()), DisplayName: name}, nil
	}
	name := u.Username
	if i := strings.LastIndex(name, `\`); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		name = "user"
	}
	return &LocalUser{ExternalID: u.Uid, DisplayName: name}, nil
}

// bootstrapReason is the reason recorded on the audit events of first start.
const bootstrapReason = "first start of the local core"

// Bootstrap makes sure the local person and their individual tenant exist,
// creating what is missing in one write transaction with an audit event for
// each row. On a database that already has them it writes nothing. Two
// cores starting together are serialised by the write transaction, so the
// rows are created once.
//
// It creates no environment (D83): a fresh core has none until a team's
// policy bundle brings its list or a platform administrator adds them, and
// a core that has some keeps them as they are.
//
// The person is made platform administrator when the platform has none.
func Bootstrap(ctx context.Context, db storage.Store, u *LocalUser, now time.Time) (*storage.Person, error) {
	if u == nil || u.ExternalID == "" || u.DisplayName == "" {
		return nil, errors.New("the local user has no identifier or name")
	}
	var person *storage.Person
	err := db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		audit := func(scope interface {
			AppendAudit(*storage.AuditEvent) error
		}, actor, action, kind, id string, after any) error {
			return scope.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: actor, Action: action,
				ObjectKind: kind, ObjectID: id, After: redact.JSON(after), Reason: bootstrapReason, At: now})
		}

		var err error
		person, err = p.FindPersonByExternalID(u.ExternalID)
		if errors.Is(err, storage.ErrNotFound) {
			admins, err := p.CountPlatformAdmins()
			if err != nil {
				return err
			}
			person = &storage.Person{ID: ids.New(), DisplayName: u.DisplayName, ExternalID: u.ExternalID,
				IsPlatformAdmin: admins == 0, Status: storage.StatusActive}
			if err := p.InsertPerson(person); err != nil {
				return err
			}
			if err := audit(p, person.ID, storage.ActionPersonCreate, "person", person.ID, person); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}

		ms, err := p.MembershipsOf(person.ID)
		if err != nil {
			return err
		}
		if len(ms) == 0 {
			name, err := freeTenantName(p, person.DisplayName)
			if err != nil {
				return err
			}
			t := &storage.Tenant{ID: ids.New(), Kind: storage.TenantIndividual, Name: name, Status: storage.StatusActive, CreatedAt: now}
			if err := p.InsertTenant(t); err != nil {
				return err
			}
			ts := tx.Tenant(t.ID)
			if err := audit(ts, person.ID, storage.ActionTenantCreate, "tenant", t.ID, t); err != nil {
				return err
			}
			m := &storage.Membership{PersonID: person.ID, Role: storage.RoleAdmin, Since: now}
			if err := ts.AddMembership(m); err != nil {
				return err
			}
			if err := audit(ts, person.ID, storage.ActionMembershipCreate, "membership", person.ID, m); err != nil {
				return err
			}
			if person.DefaultTenantID == "" {
				before := *person
				if err := p.SetDefaultTenant(person.ID, t.ID); err != nil {
					return err
				}
				person.DefaultTenantID = t.ID
				if err := p.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: person.ID, Action: storage.ActionPersonDefault,
					ObjectKind: "person", ObjectID: person.ID, Before: redact.JSON(before), After: redact.JSON(person),
					Reason: bootstrapReason, At: now}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return person, nil
}

// freeTenantName returns base, or base with a number added, whichever no
// tenant has yet.
func freeTenantName(p storage.PlatformScope, base string) (string, error) {
	for i := 1; i < 1000; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		_, err := p.FindTenantByName(name)
		if errors.Is(err, storage.ErrNotFound) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("no free tenant name")
}
