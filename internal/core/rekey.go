package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// rekeyReason is the reason of the environment.rekey events.
const rekeyReason = "short environment ids (D85)"

// rekeyRandom draws a new id when the derived one is taken; a test replaces
// it.
var rekeyRandom = policy.NewEnvironmentID

// RekeyEnvironments gives every environment whose id is not the short form
// (the sortable ids of before D85) a short one, at start-up, in one write
// transaction (decision D85):
//
//   - The new id is policy.DerivedEnvironmentID of the old one, the same on
//     every core, unless that is an environment's id or label (case aside),
//     when a random one is drawn under the same rules; the event says which.
//   - Every row that names the old id moves to the new one
//     (storage.PlatformScope.RekeyEnvironments: the one, transactional
//     exception to the append-only and never-changed guards).
//   - One environment.rekey event per environment, in the same
//     transaction, before {id: old}, after {id: new, label, id_source}.
//     Past audit events keep the ids they recorded: the chain is never
//     rewritten.
//
// A database whose ids are all short is not written to, so a second start
// changes nothing. It returns how many environments were re-keyed.
func RekeyEnvironments(ctx context.Context, db storage.Store, actorID string, now time.Time) (int, error) {
	n := 0
	err := db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		all, err := p.PlatformEnvironments()
		if err != nil {
			return err
		}
		taken := map[string]bool{} // ids and labels, lower case
		var old []*storage.Environment
		for _, e := range all {
			taken[strings.ToLower(e.ID)] = true
			taken[strings.ToLower(e.Label)] = true
			if !policy.IsEnvironmentID(e.ID) {
				old = append(old, e)
			}
		}
		if len(old) == 0 {
			return nil
		}
		newIDs := map[string]string{}
		source := map[string]string{}
		for _, e := range old {
			id, src := policy.DerivedEnvironmentID(e.ID), "derived"
			for i := 0; taken[id]; i++ {
				if i == 16 {
					return errors.New("no free short id for environment " + e.ID)
				}
				if id, err = rekeyRandom(); err != nil {
					return err
				}
				src = "random"
			}
			taken[id] = true
			newIDs[e.ID], source[e.ID] = id, src
		}
		if err := p.RekeyEnvironments(newIDs); err != nil {
			return err
		}
		for _, e := range old {
			ev := &storage.AuditEvent{ID: ids.New(), ActorPersonID: actorID, Action: storage.ActionEnvironmentRekey, ObjectKind: "environment",
				ObjectID: newIDs[e.ID], Before: redact.JSON(map[string]string{"id": e.ID}),
				After:  redact.JSON(map[string]string{"id": newIDs[e.ID], "label": e.Label, "id_source": source[e.ID]}),
				Reason: rekeyReason, At: now}
			if err := p.AppendAudit(ev); err != nil {
				return err
			}
		}
		n = len(old)
		return nil
	})
	return n, err
}
