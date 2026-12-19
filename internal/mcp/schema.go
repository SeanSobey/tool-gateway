package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"unicode/utf8"
)

// Schema is the small part of JSON Schema the server's tools use for their
// input (D58): objects with named properties and no others, strings,
// integers, booleans and arrays, with bounds. The schema a tool shows in
// tools/list is the one its arguments are checked against, so the two
// cannot drift apart. Validate is strict: a property the schema does not
// name, a property given twice, null, a wrong type, a number that is not a
// whole number, and a value out of bounds are all refused.
type Schema struct {
	Type        string             `json:"type"`
	Description string             `json:"description,omitempty"`
	Properties  map[string]*Schema `json:"properties,omitempty"`
	Required    []string           `json:"required,omitempty"`
	// AdditionalProperties is always false on an object.
	AdditionalProperties *bool    `json:"additionalProperties,omitempty"`
	Items                *Schema  `json:"items,omitempty"`
	Enum                 []string `json:"enum,omitempty"`
	MinLength            *int     `json:"minLength,omitempty"`
	MaxLength            *int     `json:"maxLength,omitempty"`
	// Pattern is a regular expression a string must match whole (RE2
	// syntax, anchored by the writer of the schema).
	Pattern  string `json:"pattern,omitempty"`
	Minimum  *int   `json:"minimum,omitempty"`
	Maximum  *int   `json:"maximum,omitempty"`
	MinItems *int   `json:"minItems,omitempty"`
	MaxItems *int   `json:"maxItems,omitempty"`
}

// Object is a closed object schema: only the named properties.
func Object(props map[string]*Schema, required ...string) *Schema {
	no := false
	if props == nil {
		props = map[string]*Schema{}
	}
	return &Schema{Type: "object", Properties: props, Required: required, AdditionalProperties: &no}
}

// String is a string of 1 to max characters.
func String(desc string, max int) *Schema {
	one := 1
	return &Schema{Type: "string", Description: desc, MinLength: &one, MaxLength: &max}
}

// Enum is one of the given strings.
func Enum(desc string, values ...string) *Schema {
	return &Schema{Type: "string", Description: desc, Enum: values}
}

// Integer is a whole number from min to max.
func Integer(desc string, min, max int) *Schema {
	return &Schema{Type: "integer", Description: desc, Minimum: &min, Maximum: &max}
}

// Array is a list of 1 to max items, each matching items.
func Array(desc string, items *Schema, max int) *Schema {
	one := 1
	return &Schema{Type: "array", Description: desc, Items: items, MinItems: &one, MaxItems: &max}
}

// Validate checks one JSON value against the schema.
func (s *Schema) Validate(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := s.check(dec, "arguments"); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("arguments: more than one JSON value")
	}
	return nil
}

func (s *Schema) check(dec *json.Decoder, path string) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%s: not valid JSON", path)
	}
	if tok == nil {
		return fmt.Errorf("%s: null is not accepted", path)
	}
	switch s.Type {
	case "object":
		if d, ok := tok.(json.Delim); !ok || d != '{' {
			return fmt.Errorf("%s: must be an object", path)
		}
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return fmt.Errorf("%s: not valid JSON", path)
			}
			key, _ := kt.(string)
			if seen[key] {
				return fmt.Errorf("%s: property %q is given twice", path, printable(key))
			}
			seen[key] = true
			sub := s.Properties[key]
			if sub == nil {
				return fmt.Errorf("%s: unknown property %q", path, printable(key))
			}
			if err := sub.check(dec, path+"."+key); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("%s: not valid JSON", path)
		}
		for _, r := range s.Required {
			if !seen[r] {
				return fmt.Errorf("%s: property %q is required", path, r)
			}
		}
	case "array":
		if d, ok := tok.(json.Delim); !ok || d != '[' {
			return fmt.Errorf("%s: must be an array", path)
		}
		n := 0
		for dec.More() {
			if err := s.Items.check(dec, fmt.Sprintf("%s[%d]", path, n)); err != nil {
				return err
			}
			n++
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("%s: not valid JSON", path)
		}
		if s.MinItems != nil && n < *s.MinItems {
			return fmt.Errorf("%s: needs at least %d items", path, *s.MinItems)
		}
		if s.MaxItems != nil && n > *s.MaxItems {
			return fmt.Errorf("%s: takes at most %d items", path, *s.MaxItems)
		}
	case "string":
		v, ok := tok.(string)
		if !ok {
			return fmt.Errorf("%s: must be a string", path)
		}
		n := utf8.RuneCountInString(v)
		if s.MinLength != nil && n < *s.MinLength {
			return fmt.Errorf("%s: must not be empty", path)
		}
		if s.MaxLength != nil && n > *s.MaxLength {
			return fmt.Errorf("%s: is at most %d characters", path, *s.MaxLength)
		}
		if len(s.Enum) > 0 && !contains(s.Enum, v) {
			return fmt.Errorf("%s: must be one of %v", path, s.Enum)
		}
		if s.Pattern != "" {
			re, err := regexp.Compile(s.Pattern)
			if err != nil || !re.MatchString(v) {
				return fmt.Errorf("%s: does not have the form %s", path, s.Pattern)
			}
		}
	case "integer":
		num, ok := tok.(json.Number)
		if !ok {
			return fmt.Errorf("%s: must be a whole number", path)
		}
		v, err := strconv.ParseInt(num.String(), 10, 64)
		if err != nil {
			return fmt.Errorf("%s: must be a whole number", path)
		}
		if s.Minimum != nil && v < int64(*s.Minimum) {
			return fmt.Errorf("%s: is at least %d", path, *s.Minimum)
		}
		if s.Maximum != nil && v > int64(*s.Maximum) {
			return fmt.Errorf("%s: is at most %d", path, *s.Maximum)
		}
	case "boolean":
		if _, ok := tok.(bool); !ok {
			return fmt.Errorf("%s: must be true or false", path)
		}
	default:
		return fmt.Errorf("%s: the schema has an unknown type", path)
	}
	return nil
}
