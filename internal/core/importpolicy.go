package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Reasons recorded on the versions and audit events written at start.
const (
	platformPolicyReason = "first start with policy in the database: the platform allows every command of the packs loaded now; narrow it with tg admin policy rule add --platform"
	policyImportReason   = "imported from policy.yaml written by an earlier version of tg"
)

// ensurePlatformPolicy creates the platform's policy on the first start that
// finds none: version 1, with one rule per loaded pack allowing every
// command ("*") for every tenant, and no platform whitelist (no ceiling).
// The platform is a ceiling that starts open for the packs loaded now; a
// pack loaded later has no platform rule, so nothing of it is allowed until
// a platform administrator adds one. Tenants still allow nothing until
// their own policy does, and commands are disabled per tenant by default.
func (c *Core) ensurePlatformPolicy(ctx context.Context, now time.Time) error {
	return c.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		pp := p.PlatformPolicy()
		if _, err := pp.GetPolicy(); err == nil || !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		var packIDs []string
		for id := range c.byID {
			packIDs = append(packIDs, id)
		}
		sort.Strings(packIDs)
		var rules []*storage.Rule
		for _, id := range packIDs {
			rules = append(rules, &storage.Rule{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, PackID: id, CommandPattern: "*"})
		}
		pol, v, _, err := storage.WriteVersion(pp, storage.PlatformPolicyName, c.local.ID, platformPolicyReason, now, rules, nil)
		if err != nil {
			return err
		}
		if err := pp.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: c.local.ID, Action: storage.ActionPolicyCreate,
			ObjectKind: "policy", ObjectID: pol.ID, After: redact.JSON(pol), Reason: platformPolicyReason, At: now}); err != nil {
			return err
		}
		return pp.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: c.local.ID, Action: storage.ActionPolicyVersionCreate,
			ObjectKind: "policy_version", ObjectID: v.ID, After: redact.JSON(versionSummary(v, len(rules), 0, "created")), Reason: platformPolicyReason, At: now})
	})
}

func versionSummary(v *storage.PolicyVersion, rules, entries int, change string) map[string]any {
	return map[string]any{"policy_id": v.PolicyID, "version_id": v.ID, "number": v.Number, "rules": rules, "whitelist_entries": entries, "change": change}
}

// importPolicyFile imports policy.yaml once into the local person's
// individual tenant, as that tenant's policy version 1, in one write
// transaction with its audit events, and queues one notice. Once a
// policy.import event exists anywhere the file is ignored, with one line in
// the core log at each start. A file that does not load stops the core: it
// must be fixed or removed.
func (c *Core) importPolicyFile(ctx context.Context, packs map[string]*pack.Pack, now time.Time) error {
	path := filepath.Join(c.stateDir, state.PolicyFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", state.PolicyFile, err)
	}
	var done bool
	err = c.db.Read(ctx, func(tx storage.Tx) error {
		n, err := tx.Platform().CountAuditAction(storage.ActionPolicyImport)
		done = n > 0
		return err
	})
	if err != nil {
		return err
	}
	if done {
		c.logger.Printf("%s is ignored: it was imported into the database when an earlier start first saw it; policy is managed with tg admin policy", state.PolicyFile)
		return nil
	}
	file, err := policy.Parse(state.PolicyFile, data)
	if err == nil {
		err = file.CheckPacks(packs)
	}
	if err != nil {
		return fmt.Errorf("%v\n%s is imported into the database on the first start that sees it, and it does not load; fix it or remove it", err, state.PolicyFile)
	}
	sum := sha256.Sum256(data)
	var msg string
	err = c.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		tenant, err := individualTenant(p, c.local)
		if err != nil {
			return err
		}
		ts := tx.Tenant(tenant.ID)
		if _, err := ts.GetPolicy(); err == nil {
			// The tenant already has a policy: do not overwrite it.
			msg = fmt.Sprintf("%s was not imported because tenant %s already has a policy; the file is ignored from now on (tg admin policy show)", state.PolicyFile, tenant.Name)
			return ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: c.local.ID, Action: storage.ActionPolicyImport,
				ObjectKind: "tenant", ObjectID: tenant.ID, After: redact.JSON(map[string]any{"imported": false, "file_sha256": hex.EncodeToString(sum[:])}),
				Reason: policyImportReason, At: now})
		} else if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		keep, skipped := importable(file)
		skippedMsg := ""
		if len(skipped) > 0 {
			skippedMsg = fmt.Sprintf("; nothing was imported for pack %s, whose entries list different targets: one whitelist per tenant and pack would let every allowed command reach every listed target, so write its rules with tg admin policy rule add and tg admin whitelist add",
				strings.Join(skipped, ", "))
		}
		if len(keep.Allow) == 0 {
			msg = fmt.Sprintf("%s was not imported into tenant %s%s; the file is ignored from now on", state.PolicyFile, tenant.Name, skippedMsg)
			return ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: c.local.ID, Action: storage.ActionPolicyImport,
				ObjectKind: "tenant", ObjectID: tenant.ID, After: redact.JSON(map[string]any{"imported": false, "skipped_packs": skipped,
					"file_sha256": hex.EncodeToString(sum[:])}), Reason: policyImportReason, At: now})
		}
		res := applyFilePolicy(tx, tenant.ID, keep, c.local.ID, policyImportReason, storage.ActionPolicyImport, hex.EncodeToString(sum[:]), now)
		if res.err != nil {
			return res.err
		}
		msg = fmt.Sprintf("imported %s into tenant %s as its policy version 1 (%d rules, %d whitelist entries, %d commands enabled)%s; the file is ignored from now on and can be removed (tg admin policy show)",
			state.PolicyFile, tenant.Name, res.rules, res.entries, res.enabled, skippedMsg)
		return nil
	})
	if err != nil {
		return fmt.Errorf("importing %s: %w", state.PolicyFile, err)
	}
	c.logger.Print(msg)
	c.addNotice(msg)
	return nil
}

type applySummary struct {
	rules, entries, enabled int
	err                     error
}

// applyFilePolicy writes a policy file's content as a new version of a
// tenant's policy: each command pattern of an entry becomes an allow rule
// for the tenant, and each target pattern a whitelist entry of the tenant
// (duplicates once). The file tied targets to entries and the database keeps
// one whitelist per tenant, pack and kind, so the import passes it only the
// packs for which that changes nothing (importable). The read
// commands the patterns cover are marked reviewed (when new or changed) and
// enabled for the tenant, each with an audit event whose reason says where
// it came from, so a setup that worked keeps working. action is the audit
// action of the version (policy.import for the one-time import).
func applyFilePolicy(tx storage.Tx, tenantID string, file *policy.File, actorID, reason, action, fileSum string, now time.Time) applySummary {
	p, ts := tx.Platform(), tx.Tenant(tenantID)
	var rules []*storage.Rule
	var entries []*storage.WhitelistEntry
	seenRule, seenEntry := map[string]bool{}, map[string]bool{}
	patterns := map[string][]string{} // pack to command patterns
	for _, e := range file.Allow {
		for _, cmd := range e.Commands {
			key := e.Pack + "\n" + cmd
			if seenRule[key] {
				continue
			}
			seenRule[key] = true
			patterns[e.Pack] = append(patterns[e.Pack], cmd)
			rules = append(rules, &storage.Rule{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, SubjectID: tenantID,
				PackID: e.Pack, CommandPattern: cmd})
		}
		kinds := make([]string, 0, len(e.Targets))
		for k := range e.Targets {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			for _, pat := range e.Targets[kind] {
				key := e.Pack + "\n" + kind + "\n" + pat
				if seenEntry[key] {
					continue
				}
				seenEntry[key] = true
				entries = append(entries, &storage.WhitelistEntry{SubjectKind: storage.SubjectTenant, SubjectID: tenantID,
					PackID: e.Pack, TargetKind: kind, Pattern: pat})
			}
		}
	}
	pol, v, created, err := storage.WriteVersion(ts, storage.TenantPolicyName, actorID, reason, now, rules, entries)
	if err != nil {
		return applySummary{err: err}
	}
	if created {
		if err := ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: actorID, Action: storage.ActionPolicyCreate,
			ObjectKind: "policy", ObjectID: pol.ID, After: redact.JSON(pol), Reason: reason, At: now}); err != nil {
			return applySummary{err: err}
		}
	}
	after := versionSummary(v, len(rules), len(entries), "imported from a policy file")
	if fileSum != "" {
		after["file_sha256"] = fileSum
	}
	if err := ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: actorID, Action: action,
		ObjectKind: "policy_version", ObjectID: v.ID, After: redact.JSON(after), Reason: reason, At: now}); err != nil {
		return applySummary{err: err}
	}
	sum := applySummary{rules: len(rules), entries: len(entries)}
	packIDs := make([]string, 0, len(patterns))
	for id := range patterns {
		packIDs = append(packIDs, id)
	}
	sort.Strings(packIDs)
	for _, packID := range packIDs {
		cmds, err := p.ListCommands(storage.CommandFilter{PackID: packID})
		if err != nil {
			return applySummary{err: err}
		}
		for _, cmd := range cmds {
			if cmd.Operation != "read" || cmd.ExposesCredentials || cmd.ReviewState == storage.ReviewRemoved || !anyMatch(patterns[packID], cmd.Path) {
				continue
			}
			if cmd.ReviewState != storage.ReviewReviewed {
				before := *cmd
				cmd.ReviewState = storage.ReviewReviewed
				if err := p.UpdateCommand(cmd); err != nil {
					return applySummary{err: err}
				}
				if err := p.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: actorID, Action: storage.ActionCommandReview,
					ObjectKind: "command", ObjectID: cmd.ID, Before: redact.JSON(reviewView(&before)), After: redact.JSON(reviewView(cmd)),
					Reason: reason + ": the file allowed this command", At: now}); err != nil {
					return applySummary{err: err}
				}
			}
			// The import writes every-environment rows (design §2).
			cur, err := ts.GetCommandSetting(packID, cmd.Path, "")
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return applySummary{err: err}
			}
			if cur != nil && cur.Enabled {
				continue
			}
			at := now
			s := &storage.CommandSetting{PackID: packID, CommandPath: cmd.Path, Enabled: true, ChangedBy: actorID, ChangedAt: &at}
			if err := ts.PutCommandSetting(s); err != nil {
				return applySummary{err: err}
			}
			if err := ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: actorID, Action: storage.ActionCommandEnable,
				ObjectKind: "command_setting", ObjectID: packID + " " + cmd.Path, Before: redact.JSON(cur), After: redact.JSON(s),
				Reason: reason + ": the file allowed this command", At: now}); err != nil {
				return applySummary{err: err}
			}
			sum.enabled++
		}
	}
	return sum
}

func anyMatch(patterns []string, path string) bool {
	for _, pat := range patterns {
		if policy.MatchCommand(pat, path) {
			return true
		}
	}
	return false
}

// reviewView is the part of a command an audit event of a review shows.
func reviewView(c *storage.Command) map[string]any {
	return map[string]any{"pack_id": c.PackID, "path": c.Path, "operation": c.Operation, "review_state": c.ReviewState, "schema_hash": c.SchemaHash}
}

// importable splits a policy file into the packs whose import cannot widen
// what the file allowed and the packs it skips. The file ties target
// patterns to entries; the database keeps one whitelist per tenant, pack and
// target kind, so merging is safe only when every entry of a pack lists the
// same target patterns for every kind (an entry with no targets differs
// from one with targets). A pack that fails gets nothing: no rules, no
// whitelist entries and no commands enabled.
func importable(file *policy.File) (*policy.File, []string) {
	signature := func(e policy.FileEntry) string {
		kinds := make([]string, 0, len(e.Targets))
		for k := range e.Targets {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		var b strings.Builder
		for _, k := range kinds {
			pats := map[string]bool{}
			for _, p := range e.Targets[k] {
				pats[p] = true
			}
			list := make([]string, 0, len(pats))
			for p := range pats {
				list = append(list, p)
			}
			sort.Strings(list)
			fmt.Fprintf(&b, "%s=%s\n", k, strings.Join(list, "\x00"))
		}
		return b.String()
	}
	first := map[string]string{}
	bad := map[string]bool{}
	for _, e := range file.Allow {
		sig := signature(e)
		if prev, ok := first[e.Pack]; ok && prev != sig {
			bad[e.Pack] = true
		}
		if _, ok := first[e.Pack]; !ok {
			first[e.Pack] = sig
		}
	}
	keep := &policy.File{Schema: file.Schema}
	for _, e := range file.Allow {
		if !bad[e.Pack] {
			keep.Allow = append(keep.Allow, e)
		}
	}
	var skipped []string
	for p := range bad {
		skipped = append(skipped, p)
	}
	sort.Strings(skipped)
	return keep, skipped
}
