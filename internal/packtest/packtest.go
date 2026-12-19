// Package packtest runs the sample commands in a pack's test files against the
// pack's grammar and compares each result with what the case expects.
package packtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Suite is one test file, tests/commands.yaml or similar.
type Suite struct {
	Schema  string `yaml:"schema"`
	Pack    string `yaml:"pack"`
	Grammar string `yaml:"grammar"`
	Cases   []Case `yaml:"cases"`

	// File is the test file's path. Set by Load.
	File string `yaml:"-"`
}

// Case is one sample command and the result it must produce.
type Case struct {
	Name    string            `yaml:"name"`
	Args    []string          `yaml:"args"`
	Hints   map[string]string `yaml:"hints"`
	Expect  string            `yaml:"expect"`
	Command string            `yaml:"command"`
	Target  *TargetWant       `yaml:"target"`
	// Secondary is the secondary target (D56) an accepted case must
	// resolve: its kind, and its value, or no value when the command must
	// name none (an issue number, a query).
	Secondary   *TargetWant `yaml:"secondary_target"`
	BackendArgs []string    `yaml:"backend_args"`
	Reason      string      `yaml:"reason"`
	// Tool and ToolArguments (MCP packs) are the tool an accepted
	// case must call and the arguments object it must send, compared as
	// JSON values when given.
	Tool          string         `yaml:"tool"`
	ToolArguments map[string]any `yaml:"tool_arguments"`
	// Settings (D140) are the connection settings the case is parsed
	// with, by name: each a setting of the pack's connection.settings and
	// one of its values. With none, the connection has every default.
	Settings map[string]string `yaml:"settings"`
}

// TargetWant is the target an accepted case must resolve.
type TargetWant struct {
	Kind  string `yaml:"kind"`
	Value string `yaml:"value"`
}

// Result is the outcome of one case.
type Result struct {
	Suite string
	Case  string
	OK    bool
	// Problem says what differed, when OK is false.
	Problem string
}

// Load reads and validates the test file at rel inside the pack's folder.
func Load(p *pack.Pack, rel string) (*Suite, error) {
	full := filepath.Join(p.Dir, filepath.FromSlash(rel))
	file := filepath.ToSlash(filepath.Clean(full))
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, &pack.Error{File: file, Msg: "cannot read: " + err.Error()}
	}
	s := &Suite{}
	if err := pack.DecodeStrict(file, data, s); err != nil {
		return nil, err
	}
	s.File = file

	var errs []error
	add := func(path, format string, a ...any) {
		errs = append(errs, &pack.Error{File: file, Path: path, Msg: fmt.Sprintf(format, a...)})
	}
	if s.Schema != pack.SchemaTests {
		add("schema", "must be %q, found %q", pack.SchemaTests, s.Schema)
	}
	if s.Pack != p.ID {
		add("pack", "must be the pack id %q, found %q", p.ID, s.Pack)
	}
	if grammarFor(p, s.Grammar) == nil {
		add("grammar", "%q is not a grammar listed in %s", s.Grammar, p.File)
	}
	if len(s.Cases) == 0 {
		add("cases", "at least one case is required")
	}
	names := map[string]bool{}
	for i, c := range s.Cases {
		cp := fmt.Sprintf("cases[%d]", i)
		if strings.TrimSpace(c.Name) == "" {
			add(cp+".name", "is required")
		} else if names[c.Name] {
			add(cp+".name", "%q is used twice", c.Name)
		}
		names[c.Name] = true
		for h := range c.Hints {
			if !contains(pack.Hints, h) {
				add(cp+".hints."+h, "unknown hint; known hints are %s", strings.Join(pack.Hints, ", "))
			}
		}
		for name, v := range c.Settings {
			if st := p.ConnectionSetting(name); st == nil {
				add(cp+".settings."+name, "is not one of the pack's connection settings (connection.settings)")
			} else if !contains(st.Values, v) {
				add(cp+".settings."+name, "%q is not one of %s", v, strings.Join(st.Values, ", "))
			}
		}
		switch c.Expect {
		case "accept":
			if c.Secondary != nil && c.Secondary.Kind == "" {
				add(cp+".secondary_target.kind", "is required")
			}
			if c.BackendArgs == nil {
				add(cp+".backend_args", "an accept case must give the backend arguments")
			}
			if c.Reason != "" {
				add(cp+".reason", "an accept case has no reason")
			}
		case "refuse":
			if !contains(grammar.Reasons, c.Reason) {
				add(cp+".reason", "%q is not a reason code; codes are %s", c.Reason, strings.Join(grammar.Reasons, ", "))
			}
			if c.Command != "" || c.Target != nil || c.Secondary != nil || c.BackendArgs != nil || c.Tool != "" || c.ToolArguments != nil {
				add(cp, "a refuse case gives only a reason")
			}
		default:
			add(cp+".expect", "%q is not accept or refuse", c.Expect)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return s, nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func grammarFor(p *pack.Pack, file string) *pack.Grammar {
	for _, g := range p.Grammars {
		if g.File == file {
			return g.Grammar
		}
	}
	return nil
}

// Run runs every case of s against the grammar it names.
func Run(p *pack.Pack, s *Suite) []Result {
	g := grammarFor(p, s.Grammar)
	var out []Result
	for _, c := range s.Cases {
		res := Result{Suite: s.File, Case: c.Name}
		if g == nil {
			res.Problem = "grammar not loaded"
		} else {
			res.Problem = Check(g, c)
		}
		res.OK = res.Problem == ""
		out = append(out, res)
	}
	return out
}

// Check runs one case against g and returns what differed, or "" when the
// result is as expected.
func Check(g *pack.Grammar, c Case) string {
	req, err := grammar.ParseWith(g, c.Args, c.Hints, c.Settings)
	var ref *grammar.Refusal
	if err != nil && !errors.As(err, &ref) {
		return "parser error: " + err.Error()
	}
	switch c.Expect {
	case "accept":
		if ref != nil {
			return "expected accept, got refusal " + ref.Error()
		}
		var problems []string
		if c.Command != "" && req.Command != c.Command {
			problems = append(problems, fmt.Sprintf("command: want %q, got %q", c.Command, req.Command))
		}
		if c.Target != nil {
			switch {
			case req.Target == nil:
				problems = append(problems, fmt.Sprintf("target: want %s %q, got none", c.Target.Kind, c.Target.Value))
			case req.Target.Kind != c.Target.Kind || req.Target.Value != c.Target.Value:
				problems = append(problems, fmt.Sprintf("target: want %s %q, got %s %q", c.Target.Kind, c.Target.Value, req.Target.Kind, req.Target.Value))
			}
		}
		if w := c.Secondary; w != nil {
			got := "none"
			if req.Secondary != nil {
				got = fmt.Sprintf("%s %q", req.Secondary.Kind, req.Secondary.Value)
			}
			switch {
			case req.SecondaryKind != w.Kind:
				problems = append(problems, fmt.Sprintf("secondary_target: want kind %s, the command acts in %q", w.Kind, req.SecondaryKind))
			case w.Value == "" && req.Secondary != nil:
				problems = append(problems, fmt.Sprintf("secondary_target: want none, got %s", got))
			case w.Value != "" && (req.Secondary == nil || req.Secondary.Value != w.Value):
				problems = append(problems, fmt.Sprintf("secondary_target: want %s %q, got %s", w.Kind, w.Value, got))
			}
		}
		if !equal(req.BackendArgs, c.BackendArgs) {
			problems = append(problems, fmt.Sprintf("backend_args: want %q, got %q", c.BackendArgs, req.BackendArgs))
		}
		if c.Tool != "" || c.ToolArguments != nil {
			problems = append(problems, checkTool(g, req, c)...)
		}
		return strings.Join(problems, "; ")
	default:
		if ref == nil {
			return fmt.Sprintf("expected refusal %s, got accept with %q", c.Reason, req.BackendArgs)
		}
		if ref.Reason != c.Reason {
			return fmt.Sprintf("expected refusal %s, got %s", c.Reason, ref.Error())
		}
		return ""
	}
}

// checkTool compares the MCP tool and arguments object an accepted case
// expects with what the gateway would send.
func checkTool(g *pack.Grammar, req *grammar.Request, c Case) []string {
	cmd := g.FindCommand(req.Command)
	if cmd == nil {
		return []string{"tool: the command is not in the grammar"}
	}
	var problems []string
	if c.Tool != "" && cmd.Tool != c.Tool {
		problems = append(problems, fmt.Sprintf("tool: want %q, got %q", c.Tool, cmd.Tool))
	}
	if c.ToolArguments != nil {
		got, err := grammar.ToolArguments(cmd, req.Values)
		if err != nil {
			return append(problems, "tool_arguments: "+err.Error())
		}
		want, err := json.Marshal(c.ToolArguments)
		if err != nil {
			return append(problems, "tool_arguments: "+err.Error())
		}
		var gv, wv any
		if json.Unmarshal(got, &gv) != nil || json.Unmarshal(want, &wv) != nil || !reflect.DeepEqual(gv, wv) {
			problems = append(problems, fmt.Sprintf("tool_arguments: want %s, got %s", want, got))
		}
	}
	return problems
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
