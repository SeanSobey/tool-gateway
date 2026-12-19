package admin

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestContractMatchesRoutes checks that api/openapi.yaml, the contract,
// lists exactly the routes the API serves, each with the same x-tg-rule,
// and the same x-tg-scope (absent means a scope token is refused), and
// marks only what is not served as x-tg-implemented: false.
func TestContractMatchesRoutes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Rule        string `yaml:"x-tg-rule"`
			Scope       string `yaml:"x-tg-scope"`
			Implemented *bool  `yaml:"x-tg-implemented"`
			Security    *[]any `yaml:"security"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	contract := map[string]string{}
	var notBuilt []string
	for path, ops := range doc.Paths {
		for method, op := range ops {
			key := strings.ToUpper(method) + " " + path
			if op.Implemented != nil && !*op.Implemented {
				notBuilt = append(notBuilt, key)
				continue
			}
			scope := op.Scope
			if scope == "" {
				scope = "refused" // the contract names only the routes a scope token may call
			}
			contract[key] = op.Rule + " scope:" + scope
			// Only the operation that takes no token says so, with an empty
			// security list; every other one uses the default (bearer).
			if open := op.Security != nil && len(*op.Security) == 0; open != (op.Rule == "unauthenticated") {
				t.Errorf("%s: x-tg-rule %s with security %v", key, op.Rule, op.Security)
			}
		}
	}
	served := map[string]string{}
	for _, rt := range New(Options{}).Routes() {
		served[rt.Method+" "+rt.Pattern] = rt.Rule.String() + " scope:" + rt.Scope.String()
	}
	for key, rule := range served {
		if c, ok := contract[key]; !ok {
			t.Errorf("%s is served but not in the contract", key)
		} else if c != rule {
			t.Errorf("%s: contract says %s, code says %s", key, c, rule)
		}
	}
	for key := range contract {
		if _, ok := served[key]; !ok {
			t.Errorf("%s is in the contract but not served", key)
		}
	}
	sort.Strings(notBuilt)
	if len(notBuilt) > 0 { // every operation is served
		t.Errorf("marked not implemented: %v", notBuilt)
	}
}
