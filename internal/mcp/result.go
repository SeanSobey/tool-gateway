package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Output is a tools/call result as the gateway prints it.
type Output struct {
	// Stdout is the result: its structured content as JSON when it has
	// any, else its text items, one after another, each ending with a
	// line break.
	Stdout []byte
	// Stderr says what was not shown (images, audio, resources), and for
	// a tool error holds the error's text items.
	Stderr []byte
	// IsError is the tool's own isError flag: the tool ran and failed.
	IsError bool
}

// MapResult turns a tools/call result into standard output and error:
// structured content as JSON (the specification makes it the canonical form
// when present; its text copy is then not repeated), otherwise text content
// as text. Content the gateway cannot print as text (image, audio, a
// resource or a link to one) is counted on standard error, not shown. When
// the tool reports an error, its text goes to standard error.
func MapResult(raw json.RawMessage) (*Output, error) {
	var res struct {
		Content           []json.RawMessage `json:"content"`
		StructuredContent json.RawMessage   `json:"structuredContent"`
		IsError           bool              `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, errors.New("the server's tools/call result is not a CallToolResult")
	}
	out := &Output{IsError: res.IsError}
	var text bytes.Buffer
	skipped := map[string]int{}
	for _, item := range res.Content {
		var c struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
		}
		if err := json.Unmarshal(item, &c); err != nil {
			skipped["unreadable"]++
			continue
		}
		if c.Type == "text" && c.Text != nil {
			text.WriteString(*c.Text)
			if !strings.HasSuffix(*c.Text, "\n") {
				text.WriteByte('\n')
			}
			continue
		}
		kind := c.Type
		if kind == "" {
			kind = "untyped"
		}
		skipped[printable(kind)]++
	}
	structured := len(bytes.TrimSpace(res.StructuredContent)) > 0 && string(bytes.TrimSpace(res.StructuredContent)) != "null"
	var note bytes.Buffer
	if len(skipped) > 0 {
		kinds := make([]string, 0, len(skipped))
		for k := range skipped {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		var parts []string
		for _, k := range kinds {
			parts = append(parts, fmt.Sprintf("%d %s", skipped[k], k))
		}
		fmt.Fprintf(&note, "tg: the result also held content that is not text, not shown: %s\n", strings.Join(parts, ", "))
	}
	switch {
	case res.IsError:
		out.Stderr = append(text.Bytes(), note.Bytes()...)
		if structured {
			out.Stdout = append(compactJSON(res.StructuredContent), '\n')
		}
	case structured:
		out.Stdout = append(compactJSON(res.StructuredContent), '\n')
		out.Stderr = note.Bytes()
	default:
		out.Stdout = text.Bytes()
		out.Stderr = note.Bytes()
	}
	return out, nil
}

func compactJSON(raw json.RawMessage) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return []byte(raw)
	}
	return buf.Bytes()
}
