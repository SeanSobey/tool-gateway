package pack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Error is a problem in one file, at one field.
type Error struct {
	File string // the file, as given to the loader
	Path string // the path of the field, for example commands[2].flags[0].values
	Msg  string
}

// Error formats the problem as "file: path: message".
func (e *Error) Error() string {
	switch {
	case e.Path == "":
		return fmt.Sprintf("%s: %s", e.File, e.Msg)
	default:
		return fmt.Sprintf("%s: %s: %s", e.File, e.Path, e.Msg)
	}
}

var unknownFieldRe = regexp.MustCompile(`^line (\d+): field (\S+) not found in type \S+$`)
var lineRe = regexp.MustCompile(`^line (\d+): (.*)$`)
var quotedRe = regexp.MustCompile("`([^`]*)`")

// DecodeStrict decodes one YAML document from data into out. Unknown fields,
// duplicate keys, an empty file and a second document are errors. Each error
// names the file and, where it can be found, the path of the field.
func DecodeStrict(file string, data []byte, out any) error {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return &Error{File: file, Msg: err.Error()}
	}
	if root.Kind == 0 || len(root.Content) == 0 {
		return &Error{File: file, Msg: "file is empty"}
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		var te *yaml.TypeError
		if errors.As(err, &te) {
			var errs []error
			for _, msg := range te.Errors {
				errs = append(errs, typeError(file, &root, msg))
			}
			return errors.Join(errs...)
		}
		return &Error{File: file, Msg: err.Error()}
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return &Error{File: file, Msg: "file holds more than one YAML document"}
	}
	return nil
}

// typeError turns one message of a yaml.TypeError into an Error with a field
// path, found by matching the line number against the parsed node tree.
func typeError(file string, root *yaml.Node, msg string) error {
	if m := unknownFieldRe.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		if path, ok := findKey(root, "", line, m[2]); ok {
			return &Error{File: file, Path: path, Msg: "unknown field"}
		}
		return &Error{File: file, Path: "line " + m[1], Msg: "unknown field " + m[2]}
	}
	if m := lineRe.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		want := ""
		if v := quotedRe.FindStringSubmatch(m[2]); v != nil {
			want = v[1]
		}
		if path, ok := findValue(root, "", line, want); ok {
			return &Error{File: file, Path: path, Msg: m[2]}
		}
	}
	return &Error{File: file, Msg: msg}
}

// findKey returns the path of the mapping key named key on the given line.
func findKey(n *yaml.Node, path string, line int, key string) (string, bool) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			if p, ok := findKey(c, path, line, key); ok {
				return p, true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			p := joinPath(path, k.Value)
			if k.Line == line && k.Value == key {
				return p, true
			}
			if q, ok := findKey(v, p, line, key); ok {
				return q, true
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if p, ok := findKey(c, fmt.Sprintf("%s[%d]", path, i), line, key); ok {
				return p, true
			}
		}
	}
	return "", false
}

// findValue returns the path of the first scalar value on the given line
// whose text is want, or of the first scalar on the line when want is empty.
func findValue(n *yaml.Node, path string, line int, want string) (string, bool) {
	match := func(v *yaml.Node) bool {
		return v.Line == line && v.Kind == yaml.ScalarNode && (want == "" || v.Value == want)
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			if p, ok := findValue(c, path, line, want); ok {
				return p, true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			p := joinPath(path, k.Value)
			if match(v) {
				return p, true
			}
			if q, ok := findValue(v, p, line, want); ok {
				return q, true
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			p := fmt.Sprintf("%s[%d]", path, i)
			if match(c) {
				return p, true
			}
			if q, ok := findValue(c, p, line, want); ok {
				return q, true
			}
		}
	}
	return "", false
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	if strings.ContainsAny(key, ". []") {
		return path + "[" + strconv.Quote(key) + "]"
	}
	return path + "." + key
}
