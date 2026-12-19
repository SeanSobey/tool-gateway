package grammar

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Tests of the CLI packs (gcx, rd, m365): their formats, required
// flags, and the refusal of values a backend would read as a file name.

func loadRepoGrammar(t *testing.T, id string) *pack.Grammar {
	t.Helper()
	p, err := pack.Load(filepath.Join("..", "..", "packs", id))
	if err != nil {
		t.Fatal(err)
	}
	g, err := p.Grammar()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestCLIPackFormats(t *testing.T) {
	cases := map[string]struct{ good, bad []string }{
		"grafana-uid": {
			good: []string{"prom-uid1", "P1809F7CD0C75ACF3", "loki_uid", strings.Repeat("a", 40)},
			bad: []string{"", "-uid", strings.Repeat("a", 41), "uid/1", "https://grafana.example.test/x", "a b", "uid.1", "uid:1",
				"../uid", "uid%2F"},
		},
		"rundeck-project": {
			good: []string{"billing-uat", "Billing_UAT", "a+b", "p.1", "x"},
			bad:  []string{"", "-x", ".x", "a/b", "a b", "https://rundeck.example.test", "a:b", "@x", strings.Repeat("a", 101)},
		},
		"guid": {
			good: []string{"0b3f2c4e-1111-4222-8333-444455556666"},
			bad: []string{"0B3F2C4E-1111-4222-8333-444455556666", "{0b3f2c4e-1111-4222-8333-444455556666}", "0b3f2c4e11114222833344445555666",
				"0b3f2c4e-1111-4222-8333-44445555666", "0b3f2c4e-1111-4222-8333-4444555566667", "g b3f2c4e-1111-4222-8333-444455556666"},
		},
		"teams-channel-id": {
			good: []string{"19:a1b2c3d4e5f6@thread.tacv2", "19:a1b2c3d4e5f6a1b2c3d4e5f6-_x@thread.skype"},
			bad: []string{"19:a1b2@thread.v2", "General", "19:a b@thread.tacv2", "https://teams.example.test/l/channel/19%3aa1b2",
				"20:a1b2@thread.tacv2", "19:a1b2@thread.tacv2/x", "19:@thread.tacv2", "19:a1b2@thread.tacv2 "},
		},
	}
	for format, c := range cases {
		if !HasFormat(format) {
			t.Fatalf("no checker for %s", format)
		}
		for _, v := range c.good {
			if !CheckFormat(format, v) {
				t.Errorf("%s refused %q", format, v)
			}
		}
		for _, v := range c.bad {
			if CheckFormat(format, v) {
				t.Errorf("%s accepted %q", format, v)
			}
		}
	}
	for _, f := range pack.Formats {
		if !HasFormat(f) {
			t.Errorf("pack.Formats lists %s, which has no checker", f)
		}
	}
}

// TestRequiredFlags: a required flag must be given, a required bool must be
// true, and a rebuild after argument constraints that lost one fails, so
// what runs always carries the bound the grammar forces.
func TestRequiredFlags(t *testing.T) {
	g := loadRepoGrammar(t, "m365")
	var r *Refusal
	for _, args := range [][]string{
		{"teams", "team", "list"},
		{"teams", "team", "list", "--joined=false"},
		{"teams", "message", "list", "-i", "0b3f2c4e-1111-4222-8333-444455556666", "-c", "19:a1b2@thread.tacv2"},
	} {
		if _, err := Parse(g, args, nil); !errors.As(err, &r) || r.Reason != MissingArgument {
			t.Errorf("%v: %v", args, err)
		}
	}
	req, err := Parse(g, []string{"teams", "team", "list", "-j"}, nil)
	if err != nil || strings.Join(req.BackendArgs, " ") != "teams team list --joined" {
		t.Fatalf("with --joined: %+v %v", req, err)
	}
	cmd := g.FindCommand("teams team list")
	if _, err := Rebuild(cmd, map[string][]string{}, nil); err == nil || !strings.Contains(err.Error(), "--joined is required") {
		t.Errorf("a rebuild without --joined: %v", err)
	}
	if _, err := Rebuild(cmd, map[string][]string{"--joined": {"false"}}, nil); err == nil {
		t.Error("a rebuild with --joined=false passed")
	}
	if out, err := Rebuild(cmd, map[string][]string{"--joined": {"true"}}, nil); err != nil || strings.Join(out, " ") != "teams team list --joined" {
		t.Errorf("a rebuild with --joined: %v %v", out, err)
	}
	// The refusal lists the flag as required.
	_, err = Parse(g, []string{"teams", "team", "list"}, nil)
	if !errors.As(err, &r) || !strings.Contains(strings.Join(r.Accepts.Flags, "|"), "--joined, -j (required)") {
		t.Errorf("accepts %+v", r.Accepts)
	}
}

// TestAtFileValuesRefused: in a grammar with at_files (rd's picocli, m365),
// no value that starts with "@" reaches the backend, whether typed as a
// flag, an argument or a free-form filter, or set later by a constraint
// (CheckFlagValue is what rules use). A grammar without at_files (gcx) is
// not affected.
func TestAtFileValuesRefused(t *testing.T) {
	rd := loadRepoGrammar(t, "rd")
	var r *Refusal
	for _, args := range [][]string{
		{"jobs", "list", "-p", "@p.txt"},
		{"jobs", "list", "-p", "billing", "--job", "@args.txt"},
		{"jobs", "list", "-p", "billing", "--job=@args.txt"},
		{"nodes", "list", "-p", "billing", "--filter", "@filter"},
		{"executions", "query", "-p", "billing", "-j", "ok", "-j", "@more"},
	} {
		if _, err := Parse(rd, args, nil); !errors.As(err, &r) || r.Reason != BadFormat {
			t.Errorf("%v: %v", args, err)
		} else if strings.Contains(r.Message, "args.txt") || strings.Contains(r.Message, "@filter") {
			t.Errorf("the refusal quotes the value: %s", r.Message)
		}
	}
	// "@" inside a value is not a file name to picocli.
	if _, err := Parse(rd, []string{"jobs", "list", "-p", "billing", "--job", "a@b"}, nil); err != nil {
		t.Errorf("an inner @: %v", err)
	}
	job := rd.FindCommand("jobs list").FlagByLong("--job")
	if _, err := CheckFlagValue(job, "@x"); err == nil {
		t.Error("CheckFlagValue let @x through")
	}
	if _, err := Rebuild(rd.FindCommand("jobs list"), map[string][]string{"--project": {"billing"}, "--job": {"@x"}}, nil); err == nil {
		t.Error("Rebuild let @x through")
	}
	m365 := loadRepoGrammar(t, "m365")
	if _, err := Parse(m365, []string{"teams", "team", "list", "-j", "--query", "@q.txt"}, nil); !errors.As(err, &r) || r.Reason != BadFormat {
		t.Errorf("m365 --query @q.txt: %v", err)
	}
	gcx := loadRepoGrammar(t, "gcx")
	if _, err := Parse(gcx, []string{"logs", "query", `@{app="x"}`, "-d", "loki"}, nil); err != nil {
		t.Errorf("gcx has no argument files: %v", err)
	}
}

// TestCamelCaseFlags: m365's option names keep their case, exactly; another
// spelling is an unknown flag.
func TestCamelCaseFlags(t *testing.T) {
	g := loadRepoGrammar(t, "m365")
	var r *Refusal
	for _, spelling := range []string{"--teamid", "--TeamId", "--team-id"} {
		if _, err := Parse(g, []string{"teams", "channel", "list", spelling, "0b3f2c4e-1111-4222-8333-444455556666"}, nil); !errors.As(err, &r) || r.Reason != UnknownFlag {
			t.Errorf("%s: %v", spelling, err)
		}
	}
}
