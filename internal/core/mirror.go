package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// mirror records the loaded packs, their grammars and commands, and the
// host backend versions in the database, in one write transaction. Rows are
// updated by content hash: a command seen for the first time is `new`, one
// whose schema hash changed is `changed`, one that is no longer in any
// loaded grammar is `removed`. A command that comes back after being
// removed is `changed`. Nothing enforces the review state yet. The tool
// store's versions are mirrored last (toolstore.go).
func (c *Core) mirror(ctx context.Context, now time.Time) error {
	return c.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		names := make([]string, 0, len(c.byID))
		for id := range c.byID {
			names = append(names, id)
		}
		sort.Strings(names)
		for _, id := range names {
			if err := c.mirrorPack(p, c.byID[id], now); err != nil {
				return err
			}
		}
		// Packs no longer loaded: their commands are removed.
		rows, err := p.ListPacks()
		if err != nil {
			return err
		}
		for _, row := range rows {
			if c.byID[row.ID] != nil {
				continue
			}
			if err := markRemoved(p, row.ID, nil, now); err != nil {
				return err
			}
		}
		// The lock file's versions for this platform.
		return c.mirrorStore(p, now)
	})
}

func (c *Core) mirrorPack(p storage.PlatformScope, ps *packState, now time.Time) error {
	pk := ps.pack
	kinds := make([]string, 0, len(pk.Targets))
	for _, t := range pk.Targets {
		kinds = append(kinds, t.Kind)
	}
	if err := p.UpsertPack(&storage.Pack{ID: pk.ID, AdapterKind: pk.Adapter, Title: pk.Title, TargetKinds: kinds,
		ContentHash: packHash(pk), LoadedAt: now}); err != nil {
		return err
	}

	nv := *ps.view()
	if err := c.mirrorHost(p, ps, &nv, now); err != nil {
		return err
	}
	ps.pv.Store(&nv)

	// Grammars, by file.
	grammars, err := p.ListGrammars(pk.ID)
	if err != nil {
		return err
	}
	byFile := map[string]*storage.Grammar{}
	for _, g := range grammars {
		byFile[g.File] = g
	}
	for _, ref := range pk.Grammars {
		hash := fileHash(filepath.Join(pk.Dir, filepath.FromSlash(ref.File)))
		g := byFile[ref.File]
		if g == nil {
			g = &storage.Grammar{ID: ids.New(), PackID: pk.ID, File: ref.File, VersionRange: ref.Versions, ContentHash: hash, LoadedAt: now}
			if err := p.InsertGrammar(g); err != nil {
				return err
			}
		} else {
			g.VersionRange, g.ContentHash, g.LoadedAt = ref.Versions, hash, now
			if err := p.UpdateGrammar(g); err != nil {
				return err
			}
		}
		ps.grammarIDs[ref.File] = g.ID
	}

	// Commands, by path.
	existing, err := p.ListCommands(storage.CommandFilter{PackID: pk.ID})
	if err != nil {
		return err
	}
	byPath := map[string]*storage.Command{}
	for _, cmd := range existing {
		byPath[cmd.Path] = cmd
	}
	seen := map[string]bool{}
	for _, ref := range pk.Grammars {
		if ref.Grammar == nil {
			continue
		}
		for _, cmd := range ref.Grammar.Commands {
			if seen[cmd.Path] {
				continue
			}
			seen[cmd.Path] = true
			row := commandRow(cmd)
			row.PackID, row.GrammarID = pk.ID, ps.grammarIDs[ref.File]
			old := byPath[cmd.Path]
			switch {
			case old == nil:
				row.ID, row.ReviewState, row.FirstSeenAt, row.ChangedAt = ids.New(), storage.ReviewNew, now, now
				if err := p.InsertCommand(row); err != nil {
					return err
				}
				continue
			case old.SchemaHash != row.SchemaHash || old.ReviewState == storage.ReviewRemoved:
				row.ReviewState, row.ChangedAt = storage.ReviewChanged, now
			default:
				row.ReviewState, row.ChangedAt = old.ReviewState, old.ChangedAt
			}
			row.ID, row.FirstSeenAt = old.ID, old.FirstSeenAt
			if err := p.UpdateCommand(row); err != nil {
				return err
			}
		}
	}
	return markRemoved(p, pk.ID, seen, now)
}

// markRemoved sets review state `removed` on a pack's commands that are not
// in keep.
func markRemoved(p storage.PlatformScope, packID string, keep map[string]bool, now time.Time) error {
	cmds, err := p.ListCommands(storage.CommandFilter{PackID: packID})
	if err != nil {
		return err
	}
	for _, cmd := range cmds {
		if keep[cmd.Path] || cmd.ReviewState == storage.ReviewRemoved {
			continue
		}
		cmd.ReviewState, cmd.ChangedAt = storage.ReviewRemoved, now
		if err := p.UpdateCommand(cmd); err != nil {
			return err
		}
	}
	return nil
}

// packHash is the SHA-256 of pack.yaml and every grammar file, in order.
func packHash(p *pack.Pack) string {
	h := sha256.New()
	files := []string{filepath.Join(p.Dir, pack.FileName)}
	for _, ref := range p.Grammars {
		files = append(files, filepath.Join(p.Dir, filepath.FromSlash(ref.File)))
	}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		sum := sha256.Sum256(data)
		h.Write(sum[:])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func fileHash(path string) string {
	data, _ := os.ReadFile(path)
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// The command's grammar entry as JSON, in the grammar file's shape and field
// names. The shared flags it uses are written out in place, in rebuild
// order, so the entry stands alone and its hash changes when a shared flag
// does. schema_hash is the hash of the whole entry; the stored schema is
// only its arguments and flags (schemaStored), because the other fields
// have their own columns.
type schemaTarget struct {
	Required bool     `json:"required"`
	From     []string `json:"from,omitempty"`
	// Secondary is left out when the command has none, so the hashes of
	// commands without one are unchanged (D56).
	Secondary *schemaSecondary `json:"secondary,omitempty"`
}

type schemaSecondary struct {
	Kind     string   `json:"kind"`
	Required bool     `json:"required,omitempty"`
	From     []string `json:"from,omitempty"`
}

type schemaSpec struct {
	Type        string   `json:"type"`
	Values      []string `json:"values,omitempty"`
	Min         *int     `json:"min,omitempty"`
	Max         *int     `json:"max,omitempty"`
	MaxLength   *int     `json:"max_length,omitempty"`
	Format      string   `json:"format,omitempty"`
	Target      string   `json:"target,omitempty"`
	DefaultFrom string   `json:"default_from,omitempty"`
	FreeForm    bool     `json:"free_form,omitempty"`
	// JSONSchema is a json value's declared types; left out when
	// empty, so earlier hashes are unchanged.
	JSONSchema *pack.JSONSchema `json:"json_schema,omitempty"`
	// RefusedStart is a free-form value's refused starts (SQL packs); left
	// out when empty, so earlier hashes are unchanged.
	RefusedStart *pack.RefusedStart `json:"refused_start,omitempty"`
}

type schemaFlag struct {
	Long       string `json:"long"`
	Short      string `json:"short,omitempty"`
	Repeatable bool   `json:"repeatable,omitempty"`
	// MaxCount (D152): a repeatable flag's cap, in the hash (a change sends
	// the command back to review) and the stored schema; left out when 0, so
	// earlier hashes are unchanged.
	MaxCount    int    `json:"max_count,omitempty"`
	GatewayOnly bool   `json:"gateway_only,omitempty"`
	Forbidden   string `json:"forbidden,omitempty"`
	// Required: the caller must give the flag; left out
	// when false, so earlier hashes are unchanged.
	Required bool `json:"required,omitempty"`
	// The MCP property the flag fills and the value the gateway sets;
	// each left out when empty.
	Property     string `json:"property,omitempty"`
	GatewayValue string `json:"gateway_value,omitempty"`
	// SideEffectFree (D153): a write's dry-run switch, exempt from approval;
	// in the hash (a change sends the command back to review) and the stored
	// schema; left out when false, so earlier hashes are unchanged.
	SideEffectFree bool `json:"side_effect_free,omitempty"`
	// File (D153): a file flag's direction, kinds and size limit; in the
	// hash (a change sends the command back to review) and the stored
	// schema; left out for any other flag, so earlier hashes are unchanged.
	File *pack.FileRules `json:"file,omitempty"`
	schemaSpec
}

type schemaArgument struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	schemaSpec
}

// storedFlag is a flag as the stored schema shows it: the hashed flag and
// its key (Name: the shared_flags key, or the long name without dashes),
// which target.from and secondary.from entries (flag:<name>) refer to. The
// key is in the stored schema only, never in the hashed entry, so adding it
// changed no command's schema_hash.
type storedFlag struct {
	Name string `json:"name"`
	schemaFlag
	// Content is a content flag's rules (D149, pack-format.md section 16):
	// in the stored schema, so the admin contract's FlagSpec shows them; the
	// hash takes them from schemaCommand.Content, so writing them here
	// changed no command's schema_hash. Left out for any other flag.
	Content *pack.ContentRules `json:"content,omitempty"`
}

// schemaStored is the command's `schema` column and the admin API's
// Command.schema. Both lists are always present, empty or not.
type schemaStored struct {
	Arguments []schemaArgument `json:"arguments"`
	Flags     []storedFlag     `json:"flags"`
	// Tool is the MCP tool the command calls; left out for a CLI
	// command.
	Tool string `json:"tool,omitempty"`
}

type schemaCommand struct {
	Path               string           `json:"path"`
	Summary            string           `json:"summary,omitempty"`
	Operation          string           `json:"operation"`
	Risk               string           `json:"risk"`
	Target             schemaTarget     `json:"target"`
	Arguments          []schemaArgument `json:"arguments,omitempty"`
	Flags              []schemaFlag     `json:"flags,omitempty"`
	ExposesCredentials bool             `json:"exposes_credentials,omitempty"`
	NeedsLocalFiles    bool             `json:"needs_local_files,omitempty"`
	CacheSeconds       int              `json:"cache_seconds,omitempty"`
	FreeForm           bool             `json:"free_form,omitempty"`
	Tool               string           `json:"tool,omitempty"`
	// SQL packs: a command typed with no command words, and the flags the
	// gateway adds to its rebuilt list (D101). In the hash only (a change
	// sends the command back to review), not in the stored schema; each
	// left out when empty, so earlier hashes are unchanged.
	FlagsOnly  bool              `json:"flags_only,omitempty"`
	AddedFlags []*pack.AddedFlag `json:"added_flags,omitempty"`
	// D138: a backend template, in the hash only like the added flags, so
	// a changed endpoint sends the command back to review; left out when
	// there is none.
	Backend *pack.BackendTemplate `json:"backend,omitempty"`
	// D149: each content flag's rules, by long name, in the hash (the
	// stored schema shows them on the flag, storedFlag.Content), so a change
	// to them sends the command back to review; left out when the command has
	// none, so earlier hashes are unchanged. An added flag's from (D146)
	// is hashed with AddedFlags.
	Content map[string]*pack.ContentRules `json:"content,omitempty"`
}

func specJSON(s *pack.Spec) schemaSpec {
	return schemaSpec{Type: s.Type, Values: s.Values, Min: s.Min, Max: s.Max, MaxLength: s.MaxLength, Format: s.Format,
		Target: s.Target, DefaultFrom: s.DefaultFrom, FreeForm: s.FreeForm, JSONSchema: s.JSONSchema, RefusedStart: s.RefusedStart}
}

// commandRow builds the catalog row for one grammar command, without ids,
// review state or times.
func commandRow(cmd *pack.Command) *storage.Command {
	sc := schemaCommand{Path: cmd.Path, Summary: cmd.Summary, Operation: cmd.Operation, Risk: cmd.Risk,
		Target:             schemaTarget{Required: cmd.Target.Required, From: cmd.Target.From, Secondary: secondaryJSON(cmd)},
		ExposesCredentials: cmd.ExposesCredentials, NeedsLocalFiles: cmd.NeedsLocalFiles, CacheSeconds: cmd.CacheSeconds,
		FreeForm: cmd.FreeForm, Tool: cmd.Tool, FlagsOnly: cmd.FlagsOnly, AddedFlags: cmd.AddedFlags, Backend: cmd.Backend}
	for _, a := range cmd.Arguments {
		sc.Arguments = append(sc.Arguments, schemaArgument{Name: a.Name, Required: a.Required, schemaSpec: specJSON(&a.Spec)})
	}
	for _, f := range cmd.AllFlags {
		if f.Content != nil {
			if sc.Content == nil {
				sc.Content = map[string]*pack.ContentRules{}
			}
			sc.Content[f.Long] = f.Content
		}
		sc.Flags = append(sc.Flags, schemaFlag{Long: f.Long, Short: f.Short, Repeatable: f.Repeatable, MaxCount: f.MaxCount, GatewayOnly: f.GatewayOnly, Required: f.Required,
			Property: f.Property, GatewayValue: f.GatewayValue, SideEffectFree: f.SideEffectFree, File: f.File,
			Forbidden: f.Forbidden, schemaSpec: specJSON(&f.Spec)})
	}
	entry, _ := json.Marshal(sc)
	sum := sha256.Sum256(entry)
	// The stored schema is rewritten on every start (the mirror updates
	// every command row), so a row stored before a field was added here
	// gets it on the next start without its hash changing.
	stored := schemaStored{Arguments: sc.Arguments, Flags: []storedFlag{}, Tool: cmd.Tool}
	if stored.Arguments == nil {
		stored.Arguments = []schemaArgument{}
	}
	for i, f := range sc.Flags {
		stored.Flags = append(stored.Flags, storedFlag{Name: cmd.AllFlags[i].Name, schemaFlag: f, Content: cmd.AllFlags[i].Content})
	}
	schema, _ := json.Marshal(stored)

	// target_args: the target kind and where it comes from, as the draft
	// admin contract shapes it. kind is the first kind the sources name.
	var kind *string
	for _, src := range cmd.Target.From {
		k := sourceKind(cmd, src)
		if k != "" {
			kind = &k
			break
		}
	}
	from := cmd.Target.From
	if from == nil {
		from = []string{}
	}
	// secondary: the secondary target kind the command acts in inside its
	// target (D56), whether it must name one and where it comes from; null
	// for a command with none.
	type secondaryArgs struct {
		Kind     string   `json:"kind"`
		Required bool     `json:"required"`
		From     []string `json:"from"`
	}
	var secondary *secondaryArgs
	if s := cmd.Target.Secondary; s != nil {
		secondary = &secondaryArgs{Kind: s.Kind, Required: s.Required, From: append([]string{}, s.From...)}
	}
	targetArgs, _ := json.Marshal(struct {
		Kind      *string        `json:"kind"`
		Required  bool           `json:"required"`
		From      []string       `json:"from"`
		Secondary *secondaryArgs `json:"secondary"`
	}{kind, cmd.Target.Required, from, secondary})

	return &storage.Command{Path: cmd.Path, Operation: cmd.Operation, Risk: cmd.Risk, TargetArgs: targetArgs,
		ExposesCredentials: cmd.ExposesCredentials, NeedsLocalFiles: cmd.NeedsLocalFiles, CacheSeconds: cmd.CacheSeconds, FreeForm: cmd.FreeForm,
		Schema: schema, SchemaHash: "sha256:" + hex.EncodeToString(sum[:]), Description: cmd.Summary}
}

// sourceKind is the target kind a `target.from` source names, or "" for a
// hint, whose kind is the command's other sources'.
func sourceKind(cmd *pack.Command, src string) string {
	kind, name, _ := strings.Cut(src, ":")
	switch kind {
	case "flag":
		if f := cmd.FlagByName(name); f != nil {
			return f.Target
		}
	case "argument":
		if a := cmd.ArgumentByName(name); a != nil {
			return a.Target
		}
	}
	return ""
}

// secondaryJSON is the command's secondary target in the grammar's shape,
// or nil.
func secondaryJSON(cmd *pack.Command) *schemaSecondary {
	s := cmd.Target.Secondary
	if s == nil {
		return nil
	}
	return &schemaSecondary{Kind: s.Kind, Required: s.Required, From: s.From}
}

// mirrorHost records the host CLI as detected in nv, a view the caller
// stores afterwards (its version probed at start, or later by probeLate),
// and sets nv.hostVersionID: the row of its version is installed, and an
// installed row of another host version is retired, or failed when the CLI
// is gone. A CLI found but not probed yet changes nothing: its rows
// stay as they are until its version is read.
func (c *Core) mirrorHost(p storage.PlatformScope, ps *packState, nv *probeView, now time.Time) error {
	pk := ps.pack
	if nv.unprobed && nv.version == "" {
		return nil
	}
	versions, err := p.ListBackendVersions(pk.ID)
	if err != nil {
		return err
	}
	var host *storage.BackendVersion
	for _, v := range versions {
		if v.Origin != storage.OriginHost {
			continue
		}
		switch {
		case nv.exe != "" && v.Version == nv.version:
			host = v
		case v.Status == storage.VersionInstalled:
			// Another host version was seen before; the host has moved on
			// (retired) or the CLI is gone (failed).
			v.Status = storage.VersionRetired
			if nv.exe == "" {
				v.Status = storage.VersionFailed
			}
			if err := p.UpdateBackendVersion(v); err != nil {
				return err
			}
		}
	}
	if nv.exe != "" {
		checked := now
		if host == nil {
			host = &storage.BackendVersion{ID: ids.New(), PackID: pk.ID, Version: nv.version, Origin: storage.OriginHost,
				InstallPath: nv.exe, Status: storage.VersionInstalled, CheckedAt: &checked}
			if err := p.InsertBackendVersion(host); err != nil {
				return err
			}
		} else {
			host.InstallPath, host.Status, host.CheckedAt = nv.exe, storage.VersionInstalled, &checked
			if err := p.UpdateBackendVersion(host); err != nil {
				return err
			}
		}
		nv.hostVersionID = host.ID
	}
	return nil
}
