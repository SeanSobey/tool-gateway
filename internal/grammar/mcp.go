package grammar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// The json value type MCP tools need, and the mapping of a parsed
// command onto a tool's arguments.

// maxJSONDepth bounds how deep a json value may nest.
const maxJSONDepth = 64

// checkJSON checks one json value: well-formed JSON, a single value with
// nothing after it, no object with a key twice (a server might read either
// one), at most maxJSONDepth deep, and of the top-level type its schema
// declares.
// It returns the value compacted, which is its canonical text. Nothing
// else about the value is looked at (D50).
func checkJSON(s *pack.JSONSchema, v string) (string, error) {
	dec := json.NewDecoder(strings.NewReader(v))
	dec.UseNumber()
	val, err := readJSON(dec, 0)
	if err != nil {
		return "", err
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", errors.New("holds more than one JSON value")
	}
	if s != nil {
		if err := typeCheck(s, val, "the value"); err != nil {
			return "", err
		}
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(v)); err != nil {
		return "", errors.New("is not valid JSON")
	}
	return buf.String(), nil
}

// readJSON reads one value from the token stream, refusing a repeated key.
func readJSON(dec *json.Decoder, depth int) (any, error) {
	if depth > maxJSONDepth {
		return nil, fmt.Errorf("nests deeper than %d levels", maxJSONDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, errors.New("is not valid JSON")
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := map[string]any{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, errors.New("is not valid JSON")
				}
				key, ok := kt.(string)
				if !ok {
					return nil, errors.New("is not valid JSON")
				}
				if _, dup := obj[key]; dup {
					return nil, fmt.Errorf("gives the key %q twice", key)
				}
				val, err := readJSON(dec, depth+1)
				if err != nil {
					return nil, err
				}
				obj[key] = val
			}
			if _, err := dec.Token(); err != nil {
				return nil, errors.New("is not valid JSON")
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				val, err := readJSON(dec, depth+1)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
			if _, err := dec.Token(); err != nil {
				return nil, errors.New("is not valid JSON")
			}
			return arr, nil
		}
		return nil, errors.New("is not valid JSON")
	default:
		return t, nil
	}
}

// jsonTypeOf names the JSON type of a decoded value. A number with no
// fraction (1 or 1.0) is both a number and an integer, as in JSON schema.
func jsonTypeOf(v any) []string {
	switch x := v.(type) {
	case nil:
		return []string{"null"}
	case bool:
		return []string{"boolean"}
	case string:
		return []string{"string"}
	case json.Number:
		if r, ok := new(big.Rat).SetString(x.String()); ok && r.IsInt() {
			return []string{"number", "integer"}
		}
		return []string{"number"}
	case []any:
		return []string{"array"}
	case map[string]any:
		return []string{"object"}
	}
	return nil
}

// typeCheck checks a decoded value against the top-level type of a
// schema, and nothing else.
func typeCheck(s *pack.JSONSchema, v any, where string) error {
	if len(s.Type) > 0 {
		match := false
		for _, have := range jsonTypeOf(v) {
			for _, want := range s.Type {
				match = match || have == want
			}
		}
		if !match {
			return fmt.Errorf("%s is not of type %s", where, strings.Join(s.Type, " or "))
		}
	}
	return nil
}

// ToolArguments builds the arguments object of an MCP tools/call from a
// command's canonical flag values by long name (Request.Values, after
// argument constraints, plus any value the gateway set): each flag fills
// its property, typed as the grammar says: a string, enum or date as a
// JSON string, an int as a JSON number, a bool as true or false,
// a json value as itself, and a repeatable flag as an array. Every value
// is checked again exactly as the parser checks it, so nothing set after
// the parse can carry a type the grammar does not allow. A name the
// command does not have is an error. The keys are sorted.
func ToolArguments(cmd *pack.Command, values map[string][]string) (json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	longs := make([]string, 0, len(values))
	for long := range values {
		longs = append(longs, long)
	}
	sort.Strings(longs)
	for _, long := range longs {
		vals := values[long]
		f := cmd.FlagByLong(long)
		if f == nil {
			return nil, fmt.Errorf("%s is not a flag of %q", long, cmd.Path)
		}
		if len(vals) == 0 {
			continue
		}
		if len(vals) > 1 && !f.Repeatable {
			return nil, fmt.Errorf("%s has %d values and is not repeatable", long, len(vals))
		}
		var items []json.RawMessage
		for _, v := range vals {
			canon, err := CheckFlagValue(f, v)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", long, err)
			}
			raw, err := jsonValue(f, canon)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", long, err)
			}
			items = append(items, raw)
		}
		prop := f.PropertyName()
		if _, dup := out[prop]; dup {
			return nil, fmt.Errorf("two flags fill property %q", prop)
		}
		if f.Repeatable {
			data, err := json.Marshal(items)
			if err != nil {
				return nil, err
			}
			out[prop] = data
		} else {
			out[prop] = items[0]
		}
	}
	return json.Marshal(out)
}

// jsonValue is the JSON form of one canonical value of a flag.
func jsonValue(f *pack.Flag, canon string) (json.RawMessage, error) {
	switch f.Type {
	case pack.TypeBool:
		if canon == "true" || canon == "false" {
			return json.RawMessage(canon), nil
		}
		return nil, fmt.Errorf("%q is not true or false", canon)
	case pack.TypeInt:
		return json.RawMessage(canon), nil
	case pack.TypeJSON:
		return json.RawMessage(canon), nil
	default:
		return json.Marshal(canon)
	}
}
