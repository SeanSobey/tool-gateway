package discover

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// FormatMCP is an MCP server's tools/list result, as captured: the
// result object ({"tools": [...]}), a JSON-RPC response holding it, or a
// capture file with "tools" beside other fields. Each tool becomes one
// command and each property of its input schema one flag.
const FormatMCP = "mcp"

// Flag types an MCP listing adds to bool, string and enum.
const (
	TypeInt  = "int"
	TypeJSON = "json"
)

// MCPOptions say how tool names become command words.
type MCPOptions struct {
	// Prefix is cut from the start of every tool name that has it
	// (demo_ for demo_search, giving search).
	Prefix string
	// Map gives the command words of a tool by name, where the rule
	// (cut the prefix, lower case, _ and spaces to dashes) gives none or
	// the wrong ones.
	Map map[string]string
}

type mcpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations *struct {
		ReadOnlyHint    *bool `json:"readOnlyHint"`
		DestructiveHint *bool `json:"destructiveHint"`
	} `json:"annotations"`
}

type mcpSchema struct {
	Type                 json.RawMessage       `json:"type"`
	Properties           map[string]*mcpSchema `json:"properties"`
	Required             []string              `json:"required"`
	Items                *mcpSchema            `json:"items"`
	Enum                 []json.RawMessage     `json:"enum"`
	Minimum              *float64              `json:"minimum"`
	Maximum              *float64              `json:"maximum"`
	AdditionalProperties json.RawMessage       `json:"additionalProperties"`
	Description          string                `json:"description"`
}

// types reads a schema's type: one name or a list.
func (s *mcpSchema) types() []string {
	if s == nil || len(s.Type) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(s.Type, &one) == nil {
		return []string{one}
	}
	var many []string
	if json.Unmarshal(s.Type, &many) == nil {
		return many
	}
	return nil
}

var camelRe = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// kebab turns a property or tool name into tg's spelling: projectId and
// project_id both give project-id.
func kebab(name string) string {
	s := camelRe.ReplaceAllString(name, "$1-$2")
	s = strings.ToLower(s)
	s = strings.Map(func(r rune) rune {
		if r == '_' || r == ' ' || r == '.' {
			return '-'
		}
		return r
	}, s)
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	return strings.Trim(s, "-")
}

// ReadMCP reads a captured tools/list result. Every tool must become a
// valid command path (after o's prefix and map) and every property a valid
// flag; two tools may not give the same path. Annotations are kept only as
// a hint for the reviewer: an MCP listing has no read or write marker the
// generator trusts (HasMarker is false), so a draft says read only for a
// tool a person names with --read.
func ReadMCP(data []byte, o MCPOptions) (*Listing, error) {
	var top struct {
		Tools  []mcpTool `json:"tools"`
		Result *struct {
			Tools []mcpTool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("not an MCP tool list: %w", err)
	}
	tools := top.Tools
	if tools == nil && top.Result != nil {
		tools = top.Result.Tools
	}
	if len(tools) == 0 {
		return nil, errors.New("the MCP tool list is empty")
	}
	l := &Listing{Format: FormatMCP, Commands: map[string]*Command{}}
	for _, t := range tools {
		if t.Name == "" {
			return nil, errors.New("a tool has no name")
		}
		path, ok := o.Map[t.Name]
		if !ok {
			path = kebab(strings.TrimPrefix(t.Name, o.Prefix))
		}
		if !validPath(path) {
			return nil, fmt.Errorf("tool %q does not make valid command words (%q); name them with --map %s=<words>", t.Name, path, t.Name)
		}
		if other := l.Commands[path]; other != nil {
			return nil, fmt.Errorf("tools %q and %q both make the command %q; name one with --map", other.Tool, t.Name, path)
		}
		c := &Command{Path: path, Tool: t.Name, Summary: firstSentence(t.Description), Access: AccessNone, Described: true,
			Description: t.Description}
		if t.Annotations != nil && t.Annotations.ReadOnlyHint != nil {
			v := *t.Annotations.ReadOnlyHint
			c.ReadOnlyHint = &v
		}
		var schema mcpSchema
		if len(bytes.TrimSpace(t.InputSchema)) > 0 {
			if err := json.Unmarshal(t.InputSchema, &schema); err != nil {
				return nil, fmt.Errorf("tool %q: the input schema is not a JSON schema: %v", t.Name, err)
			}
		}
		required := map[string]bool{}
		for _, r := range schema.Required {
			required[r] = true
		}
		longs := map[string]string{}
		for name, ps := range schema.Properties {
			f, err := mcpFlag(name, ps)
			if err != nil {
				return nil, fmt.Errorf("tool %q, property %q: %v", t.Name, name, err)
			}
			if other, dup := longs[f.Long]; dup {
				return nil, fmt.Errorf("tool %q: properties %q and %q both make the flag %s", t.Name, other, name, f.Long)
			}
			longs[f.Long] = name
			f.Required = required[name]
			c.Flags = append(c.Flags, f)
		}
		sortFlags(c.Flags)
		l.Commands[path] = c
	}
	return l, nil
}

var longFromRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// mcpFlag makes one flag from a property's schema: string, integer,
// number, boolean and enum by type; an array of those as a repeatable flag;
// an object, or an array of objects, as one json value with its declared
// types; anything else as a string, for the reviewer.
func mcpFlag(name string, s *mcpSchema) (*Flag, error) {
	long := kebab(name)
	if !longFromRe.MatchString(long) {
		return nil, fmt.Errorf("does not make a flag name")
	}
	f := &Flag{Long: "--" + long, Description: s.Description}
	if long != name {
		f.Property = name
	}
	types := s.types()
	scalar := func(t string, sch *mcpSchema) bool {
		switch t {
		case "string":
			if vals := enumStrings(sch); len(vals) > 0 {
				f.Type, f.Values = TypeEnum, vals
			} else {
				f.Type = TypeString
			}
		case "integer":
			f.Type = TypeInt
			f.Min, f.Max = bound(sch.Minimum), bound(sch.Maximum)
		case "number":
			// tg has no decimal type: a number is drafted as an int,
			// which refuses a fraction (narrower, never wider).
			f.Type, f.Number = TypeInt, true
			f.Min, f.Max = bound(sch.Minimum), bound(sch.Maximum)
		case "boolean":
			f.Type = TypeBool
		default:
			return false
		}
		return true
	}
	switch {
	case len(types) == 1 && types[0] == "array" && s.Items != nil && len(s.Items.types()) == 1 && s.Items.types()[0] != "object" && s.Items.types()[0] != "array":
		if !scalar(s.Items.types()[0], s.Items) || f.Type == TypeBool {
			f.Type, f.Values = TypeJSON, nil
			f.Schema = typeSchema(s)
		} else {
			f.Repeatable = true
		}
	case len(types) == 1 && (types[0] == "object" || types[0] == "array"):
		f.Type = TypeJSON
		f.Schema = typeSchema(s)
	case len(types) == 1 && scalar(types[0], s):
	default:
		f.Type = TypeString
		f.Untyped = true
	}
	return f, nil
}

// enumStrings returns a string enum's values, or nil.
func enumStrings(s *mcpSchema) []string {
	var out []string
	for _, raw := range s.Enum {
		var v string
		if json.Unmarshal(raw, &v) != nil || v == "" || strings.TrimSpace(v) != v {
			return nil
		}
		out = append(out, v)
	}
	return out
}

// bound turns a schema bound into a grammar bound: whole numbers only.
func bound(v *float64) *int {
	if v == nil || *v != math.Trunc(*v) || *v > 1e15 || *v < -1e15 {
		return nil
	}
	n := int(*v)
	return &n
}

// typeSchema keeps only a schema's top-level type (D50: the gateway checks
// the value's type, nothing else), as compact JSON.
func typeSchema(s *mcpSchema) string {
	out := map[string]any{}
	switch ts := s.types(); len(ts) {
	case 0:
	case 1:
		out["type"] = ts[0]
	default:
		out["type"] = ts
	}
	data, _ := json.Marshal(out)
	return string(data)
}
