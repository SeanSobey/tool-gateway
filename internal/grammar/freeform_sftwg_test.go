package grammar

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestFreeFormLengthAndUsernameShape checks two things the sf and twg
// grammars decide about values: a query is at most 4000 characters, and
// an email-shaped --target-org value is passed on exactly as given. The
// grammar cannot tell a username from an alias shaped like one; sf looks
// the value up as an alias first (architecture.md section 9).
func TestFreeFormLengthAndUsernameShape(t *testing.T) {
	load := func(id string) *pack.Grammar {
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
	sf, twg := load("sf"), load("twg")
	q := "SELECT Id FROM Account WHERE Name LIKE '%" + strings.Repeat("x", 4000-43) + "%'"
	if len(q) != 4000 {
		t.Fatalf("query length %d", len(q))
	}
	req, err := Parse(sf, []string{"data", "query", "-o", "dev.user@example.test", "-q", q}, nil)
	if err != nil || req.BackendArgs[len(req.BackendArgs)-1] != q {
		t.Fatalf("a 4000-character query with %% and quotes: %v", err)
	}
	var r *Refusal
	if _, err := Parse(sf, []string{"data", "query", "-o", "dev.user@example.test", "-q", q + "x"}, nil); !errors.As(err, &r) || r.Reason != OutOfRange {
		t.Errorf("a 4001-character query: %v", err)
	}
	for _, args := range [][]string{{"jira", "workitem", "query", q + "x", "-s", "jira.example.test"}, {"confluence", "search", "query", q + "x", "-s", "jira.example.test"}} {
		if _, err := Parse(twg, args, nil); !errors.As(err, &r) || r.Reason != OutOfRange {
			t.Errorf("%s with 4001 characters: %v", args[1], err)
		}
	}
	// Email-shaped: accepted and passed exactly; the whitelist sees this
	// string and nothing else. Not email-shaped: refused.
	for _, v := range []string{"dev.user@example.test", "my-alias@example.test"} {
		req, err := Parse(sf, []string{"sobject", "list", "-o", v}, nil)
		if err != nil || req.Target.Value != v || strings.Join(req.BackendArgs, " ") != "sobject list --target-org "+v {
			t.Errorf("%s: %+v %v", v, req, err)
		}
	}
	for _, v := range []string{"example-dev-org", "my-alias", "dev.user@localhost"} {
		if _, err := Parse(sf, []string{"sobject", "list", "-o", v}, nil); !errors.As(err, &r) || r.Reason != BadFormat {
			t.Errorf("%s: %v", v, err)
		}
	}
}
