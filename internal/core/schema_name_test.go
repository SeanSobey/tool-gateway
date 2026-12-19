package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// TestCommandHashesUnchanged: every command of the repository's packs
// (glab, sf, twg; gcx, rd and m365; sqlcmd and psql; each recorded when it
// was added) keeps the schema_hash recorded
// in testdata/command_hashes.json, computed before the stored schema gained
// each flag's key: the key is in the stored schema only, so no
// command is marked changed. Every stored flag carries its key.
func TestCommandHashesUnchanged(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "command_hashes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	packs, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, p := range packs {
		g, err := p.Grammar()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range g.Commands {
			key := p.ID + " " + c.Path
			row := commandRow(c)
			if w, ok := want[key]; !ok || row.SchemaHash != w {
				t.Errorf("%s: schema_hash %s, recorded %s", key, row.SchemaHash, w)
			}
			seen++
			var stored struct {
				Flags []struct {
					Name string `json:"name"`
					Long string `json:"long"`
				} `json:"flags"`
			}
			if err := json.Unmarshal(row.Schema, &stored); err != nil || len(stored.Flags) != len(c.AllFlags) {
				t.Fatalf("%s: stored schema %s: %v", key, row.Schema, err)
			}
			for i, f := range stored.Flags {
				if f.Name == "" || f.Name != c.AllFlags[i].Name || f.Long != c.AllFlags[i].Long {
					t.Errorf("%s: stored flag %d is %+v, want name %q", key, i, f, c.AllFlags[i].Name)
				}
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d commands in the packs, %d recorded", seen, len(want))
	}
}

func commandRowFor(t *testing.T, packs []*pack.Pack, id, path string) *storage.Command {
	t.Helper()
	for _, p := range packs {
		if p.ID != id {
			continue
		}
		g, _ := p.Grammar()
		if c := g.FindCommand(path); c != nil {
			return commandRow(c)
		}
	}
	t.Fatalf("no %s %s", id, path)
	return nil
}

// TestStoredSchemaGetsFlagNames: a command row stored before flags carried
// their key gets it when the mirror next runs (it rewrites every row's
// stored schema at each start), with its hash and review state unchanged.
func TestStoredSchemaGetsFlagNames(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	ctx := context.Background()
	var before *storage.Command
	e.write(func(tx storage.Tx) error {
		p := tx.Platform()
		cmd, err := p.FindCommand("fake", "echo")
		if err != nil {
			return err
		}
		// The schema as earlier cores stored it: flags without "name".
		var stored map[string]any
		_ = json.Unmarshal(cmd.Schema, &stored)
		for _, f := range stored["flags"].([]any) {
			delete(f.(map[string]any), "name")
		}
		cmd.Schema, _ = json.Marshal(stored)
		cmd.ReviewState = storage.ReviewReviewed
		before = cmd
		return p.UpdateCommand(cmd)
	})
	if strings.Contains(string(before.Schema), `"name"`) {
		t.Fatal("the old-style row still has names")
	}
	if err := e.core.mirror(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var after *storage.Command
	_ = e.core.DB().Read(ctx, func(tx storage.Tx) error {
		var err error
		after, err = tx.Platform().FindCommand("fake", "echo")
		return err
	})
	if !strings.Contains(string(after.Schema), `"name":"repo","long":"--repo"`) {
		t.Errorf("the mirror did not add the keys: %s", after.Schema)
	}
	if after.SchemaHash != before.SchemaHash || after.ReviewState != storage.ReviewReviewed {
		t.Errorf("hash %s -> %s, review %s", before.SchemaHash, after.SchemaHash, after.ReviewState)
	}
}
