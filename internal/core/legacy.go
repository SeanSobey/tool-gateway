package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// importReason is the reason recorded on imported connections.
const importReason = "imported from config.yaml written by an earlier version of tg"

// importLegacy imports's config.yaml connections into the local
// person's individual tenant, once, with an audit event per connection. The
// import is recorded by those audit events: once any exists, a config.yaml
// that still lists connections is refused like any unknown field.
func (c *Core) importLegacy(ctx context.Context, conns []config.Connection, strictErr error) error {
	now := time.Now()
	var tenantName string
	imported := 0
	already := false
	err := c.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		n, err := p.CountAuditAction(storage.ActionConnectionImport)
		if err != nil {
			return err
		}
		if n > 0 {
			already = true
			return nil
		}
		tenant, err := individualTenant(p, c.local)
		if err != nil {
			return err
		}
		tenantName = tenant.Name
		ts := tx.Tenant(tenant.ID)
		for _, lc := range conns {
			ps := c.byID[lc.Pack]
			active, err := ts.ActiveConnections(lc.Pack, "")
			if err != nil {
				return err
			}
			if len(active) > 0 {
				c.logger.Printf("config.yaml: the connection for pack %s was not imported: the tenant already has one", lc.Pack)
				continue
			}
			cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: storage.ProviderHost}
			if err := ts.InsertCredentialRef(cred); err != nil {
				return err
			}
			conn := &storage.Connection{ID: ids.New(), PackID: lc.Pack, Name: freeConnectionName(ts, lc.Pack),
				UpstreamURL: lc.Host, CredentialRefID: cred.ID, BackendVersionID: ps.view().hostVersionID,
				Settings: []byte("{}"), Status: storage.StatusActive, LastHealthStatus: storage.HealthNotChecked, CreatedAt: now}
			if conn.BackendVersionID == "" {
				// The CLI was not found this time; pin the latest host
				// version seen, if any.
				versions, err := p.ListBackendVersions(lc.Pack)
				if err != nil {
					return err
				}
				for _, v := range versions {
					if v.Origin == storage.OriginHost {
						conn.BackendVersionID = v.ID
					}
				}
			}
			if err := ts.InsertConnection(conn); err != nil {
				return err
			}
			if err := ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: c.local.ID, Action: storage.ActionConnectionImport,
				ObjectKind: "connection", ObjectID: conn.ID, After: redact.JSON(conn), Reason: importReason, At: now}); err != nil {
				return err
			}
			imported++
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("importing the connections in config.yaml: %w", err)
	}
	if already {
		return fmt.Errorf("%v\nthe connections in config.yaml were imported into the database when this core first started; remove the connections field and manage connections with tg admin connection", strictErr)
	}
	msg := fmt.Sprintf("imported %d connection(s) from config.yaml into tenant %s; remove the connections field from config.yaml, which the next start refuses (tg admin connection list shows them)", imported, tenantName)
	c.logger.Print(msg)
	c.addNotice(msg)
	return nil
}

// individualTenant returns the individual tenant a person administers,
// preferring their default tenant.
func individualTenant(p storage.PlatformScope, person *storage.Person) (*storage.Tenant, error) {
	ms, err := p.MembershipsOf(person.ID)
	if err != nil {
		return nil, err
	}
	var found *storage.Tenant
	for _, m := range ms {
		t, err := p.GetTenant(m.TenantID)
		if err != nil {
			return nil, err
		}
		if t.Kind != storage.TenantIndividual || m.Role != storage.RoleAdmin {
			continue
		}
		if found == nil || t.ID == person.DefaultTenantID {
			found = t
		}
	}
	if found == nil {
		return nil, errors.New("the local person has no individual tenant")
	}
	return found, nil
}

// freeConnectionName returns base, or base with a number added, whichever
// no connection of the tenant has yet.
func freeConnectionName(ts storage.TenantScope, base string) string {
	conns, err := ts.ListConnections(storage.Page{})
	if err != nil {
		return base + "-" + ids.New()
	}
	taken := map[string]bool{}
	for _, c := range conns {
		taken[c.Name] = true
	}
	name := base
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}
