package core

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// A command with no arguments or flags still has both lists in its stored
// schema: the admin UI reads them without checking.
func TestCommandRowSchemaAlwaysHasLists(t *testing.T) {
	t.Parallel()
	row := commandRow(&pack.Command{Path: "version", Operation: "read", Risk: "low"})
	if got, want := string(row.Schema), `{"arguments":[],"flags":[]}`; got != want {
		t.Fatalf("schema = %s, want %s", got, want)
	}
}

// The stored schema holds only arguments and flags, but schema_hash covers
// the whole grammar entry, so a change to a command's risk, operation or
// target still marks it changed for review.
func TestCommandRowHashCoversWholeEntry(t *testing.T) {
	t.Parallel()
	base := func() *pack.Command {
		return &pack.Command{Path: "mr list", Operation: "read", Risk: "low",
			Flags:    []*pack.Flag{{Long: "--repo", Spec: pack.Spec{Type: "string"}}},
			AllFlags: []*pack.Flag{{Long: "--repo", Spec: pack.Spec{Type: "string"}}}}
	}
	want := commandRow(base())
	changes := map[string]func(*pack.Command){
		"risk":      func(c *pack.Command) { c.Risk = "high" },
		"operation": func(c *pack.Command) { c.Operation = "write" },
		"target":    func(c *pack.Command) { c.Target.Required = true },
		"flag":      func(c *pack.Command) { c.AllFlags[0].Forbidden = "no" },
	}
	for name, change := range changes {
		c := base()
		change(c)
		got := commandRow(c)
		if got.SchemaHash == want.SchemaHash {
			t.Errorf("%s change kept schema_hash %s", name, got.SchemaHash)
		}
		if name != "flag" && string(got.Schema) != string(want.Schema) {
			t.Errorf("%s change altered the stored schema: %s", name, got.Schema)
		}
	}
	if again := commandRow(base()); again.SchemaHash != want.SchemaHash {
		t.Errorf("same command, different hash: %s and %s", again.SchemaHash, want.SchemaHash)
	}
}

// TestCommandRowHashCoversContentAndFrom (D146, D149): a content flag's
// rules and an added flag's from are in schema_hash, so a change to either
// sends the command back to review; the stored schema shows a content
// flag's rules on that flag (FlagSpec.content) and nothing else changes in
// it. A command with neither keeps the hash it had before they existed.
func TestCommandRowHashCoversContentAndFrom(t *testing.T) {
	t.Parallel()
	plain := func() *pack.Command {
		repo := &pack.Flag{Long: "--repo", Spec: pack.Spec{Type: "string", Format: "project-path", Target: "repository"}}
		title := &pack.Flag{Long: "--title", Spec: pack.Spec{Type: "string"}}
		return &pack.Command{Path: "mr create", Operation: "write", Risk: "high", Target: pack.Target{Required: true, From: []string{"flag:repo"}},
			AddedFlags: []*pack.AddedFlag{{Long: "--yes"}}, Flags: []*pack.Flag{repo, title}, AllFlags: []*pack.Flag{repo, title}}
	}
	// Pinned before content and from existed: unchanged.
	if got, want := commandRow(plain()).SchemaHash, "sha256:99f6394a4b03fbf52429a140043eb321d13cadae841c6c2703b2f270701eef7a"; got != want {
		t.Errorf("a command with no content or from: schema_hash %s, want %s", got, want)
	}
	withContent := func(rules *pack.ContentRules) *pack.Command {
		c := plain()
		c.AllFlags[1].Content = rules
		return c
	}
	base := withContent(&pack.ContentRules{MaxBytes: 8192, RefusedLineStart: []string{"/"}, RefusedValues: []string{"-"}})
	want := commandRow(base)
	if want.SchemaHash == commandRow(plain()).SchemaHash {
		t.Error("marking a flag content kept schema_hash")
	}
	plainSchema := string(commandRow(plain()).Schema)
	if strings.Contains(plainSchema, `"content"`) ||
		string(want.Schema) != strings.Replace(plainSchema, `"long":"--title","type":"string"}`, `"long":"--title","type":"string","content":{"max_bytes":8192,"refused_line_start":["/"],"refused_values":["-"]}}`, 1) {
		t.Errorf("the stored schema should show the content rules on --title and change nothing else:\n%s\n%s", plainSchema, want.Schema)
	}
	for name, rules := range map[string]*pack.ContentRules{
		"max_bytes":          {MaxBytes: 4096, RefusedLineStart: []string{"/"}, RefusedValues: []string{"-"}},
		"refused_line_start": {MaxBytes: 8192, RefusedValues: []string{"-"}},
		"refused_values":     {MaxBytes: 8192, RefusedLineStart: []string{"/"}},
	} {
		if got := commandRow(withContent(rules)); got.SchemaHash == want.SchemaHash {
			t.Errorf("a change of %s kept schema_hash", name)
		}
	}
	if again := commandRow(withContent(&pack.ContentRules{MaxBytes: 8192, RefusedLineStart: []string{"/"}, RefusedValues: []string{"-"}})); again.SchemaHash != want.SchemaHash {
		t.Error("the same content rules, another hash")
	}
	from := plain()
	from.AddedFlags = append(from.AddedFlags, &pack.AddedFlag{Long: "--head", From: "repo"})
	other := plain()
	other.AddedFlags = append(other.AddedFlags, &pack.AddedFlag{Long: "--head", From: "title"})
	if a, b := commandRow(from).SchemaHash, commandRow(other).SchemaHash; a == b || a == commandRow(plain()).SchemaHash {
		t.Error("an added flag's from is not in schema_hash")
	}
}

// TestCommandRowHashCoversSideEffectFree (D153): marking a write's flag
// side_effect_free (a dry run, exempt from approval) changes schema_hash,
// so the command goes back to review, and shows in the stored schema; a
// command without one keeps its hash.
func TestCommandRowHashCoversSideEffectFree(t *testing.T) {
	t.Parallel()
	cmd := func(dry bool) *pack.Command {
		repo := &pack.Flag{Long: "--repo", Spec: pack.Spec{Type: "string", Format: "project-path", Target: "repository"}}
		d := &pack.Flag{Long: "--dry-run", SideEffectFree: dry, Spec: pack.Spec{Type: "bool"}}
		return &pack.Command{Path: "page update", Operation: "write", Risk: "high", Target: pack.Target{Required: true, From: []string{"flag:repo"}},
			Flags: []*pack.Flag{repo, d}, AllFlags: []*pack.Flag{repo, d}}
	}
	plain, marked := commandRow(cmd(false)), commandRow(cmd(true))
	if plain.SchemaHash == marked.SchemaHash {
		t.Error("side_effect_free is not in schema_hash")
	}
	if strings.Contains(string(plain.Schema), "side_effect_free") || !strings.Contains(string(marked.Schema), `"side_effect_free":true`) {
		t.Errorf("stored schemas:\n%s\n%s", plain.Schema, marked.Schema)
	}
}
