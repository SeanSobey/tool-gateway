package grammar

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// The json type, formats and the mapping of a parsed command
// onto an MCP tool's arguments.

func mcpCommand() *pack.Command {
	cmd := &pack.Command{Path: "search", Tool: "demo_search", Operation: "read", Risk: "low", FreeForm: true,
		Target: pack.Target{Required: true, From: []string{"flag:space"}}}
	cmd.Flags = []*pack.Flag{
		{Long: "--space", Spec: pack.Spec{Type: pack.TypeString, Target: "space"}},
		{Long: "--query", Spec: pack.Spec{Type: pack.TypeJSON, FreeForm: true, JSONSchema: &pack.JSONSchema{Type: pack.JSONTypes{"object"}}}},
		{Long: "--item-id", Property: "item_id", Spec: pack.Spec{Type: pack.TypeString}},
		{Long: "--label", Repeatable: true, Spec: pack.Spec{Type: pack.TypeInt}},
		{Long: "--all", Spec: pack.Spec{Type: pack.TypeBool}},
		{Long: "--folder", Spec: pack.Spec{Type: pack.TypeString}},
	}
	for _, f := range cmd.Flags {
		f.Name = strings.TrimPrefix(f.Long, "--")
	}
	cmd.AllFlags = cmd.Flags
	return cmd
}

func mcpGrammar() *pack.Grammar {
	return &pack.Grammar{Commands: []*pack.Command{mcpCommand()}, Adapter: pack.AdapterMCP,
		Targets: []pack.TargetKind{{Kind: "space", HasEnvironments: true}}}
}

func TestJSONType(t *testing.T) {
	g := mcpGrammar()
	ok := map[string]string{
		`{}`:                                    `{}`,
		` { "a" : [ 1 , 2 ] } `:                 `{"a":[1,2]}`,
		`{"size": 1.0}`:                         `{"size":1.0}`,
		`{"tags": ["a","b"], "x": {"y": null}}`: `{"tags":["a","b"],"x":{"y":null}}`,
		`{"query": "--help"}`:                   `{"query":"--help"}`,
	}
	for in, want := range ok {
		r, err := Parse(g, []string{"search", "--space", "c", "--query", in}, nil)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if r.Values["--query"][0] != want {
			t.Errorf("%s: canonical %s, want %s", in, r.Values["--query"][0], want)
		}
	}
	bad := []string{
		`[]`,            // an array where the schema says object
		`"text"`,        // a string
		`{"a":1,"a":2}`, // a key twice
		`{} {}`,         // two values
		`{"a":`,         // cut short
		`{'a':1}`,       // not JSON
		strings.Repeat("[", 70) + strings.Repeat("]", 70),                     // too deep (and not an object)
		`{"a":` + strings.Repeat(`{"b":`, 70) + `1` + strings.Repeat("}", 71), // too deep
	}
	for _, in := range bad {
		_, err := Parse(g, []string{"search", "--space", "c", "--query", in}, nil)
		if r, ok := err.(*Refusal); !ok || r.Reason != BadFormat {
			t.Errorf("%.40q: %v, want bad_format", in, err)
		}
		if err != nil && strings.Contains(err.Error(), in) && len(in) > 4 {
			t.Errorf("the refusal quotes the query %.40q", in)
		}
	}
	// A property of another type is the server's to judge: only the
	// top-level type is checked (D50).
	if _, err := Parse(g, []string{"search", "--space", "c", "--query", `{"size": "3", "tags": [1]}`}, nil); err != nil {
		t.Errorf("nested types were checked: %v", err)
	}
}

func TestToolArguments(t *testing.T) {
	g := mcpGrammar()
	r, err := Parse(g, []string{"search", "--space", "logs", "--query", `{"size": 2}`, "--item-id", "x-1",
		"--label", "07", "--label", "8", "--all=false", "--folder", "app-*"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.Commands[0]
	got, err := ToolArguments(cmd, r.Values)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"all":false,"folder":"app-*","item_id":"x-1","label":[7,8],"query":{"size":2},"space":"logs"}`
	if string(got) != want {
		t.Errorf("arguments %s\nwant %s", got, want)
	}
	// A value set after the parse is checked as the parser checks it.
	for _, bad := range []map[string][]string{
		{"--label": {"1e9"}},
		{"--query": {"[]"}},
		{"--space": {"a", "b"}},
		{"--nothing": {"x"}},
		{"--label": {"x"}},
	} {
		if _, err := ToolArguments(cmd, bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	if got, _ := ToolArguments(cmd, map[string][]string{}); string(got) != "{}" {
		t.Errorf("no values: %s", got)
	}
}
