package grammar_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
)

// TestFilePlaceholders (D153): a file flag takes only the tg client's
// placeholder of its direction; the request names its file flags
// (Request.Files) and FilePositions finds each placeholder in the rebuilt
// list; a placeholder anywhere else (a flag, a positional, a content value,
// a hint) is refused, and so is a path, which only an old client or none
// would send. Hostile characters are built from code points.
func TestFilePlaceholders(t *testing.T) {
	_, g := loadWrites(t)
	put := []string{"confluence", "page", "put", "12345", "--site", "jira.example.test"}
	req, err := grammar.Parse(g, append(slices.Clone(put), "--output-file", "tg-out:2", "--body-file=tg-file:0", "-e", "tg-file:1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(req.Files, []string{"--body-file", "--edits-file", "--output-file"}) {
		t.Errorf("files %v", req.Files)
	}
	pos, err := grammar.FilePositions(g.FindCommand(req.Command), req)
	if err != nil {
		t.Fatal(err)
	}
	var at []string
	for _, i := range pos {
		at = append(at, req.BackendArgs[i])
	}
	if !slices.Equal(at, []string{"tg-file:0", "tg-file:1", "tg-out:2"}) {
		t.Errorf("positions %v in %q", pos, req.BackendArgs)
	}
	if req, err := grammar.Parse(g, put, nil); err != nil || req.Files != nil {
		t.Errorf("no files: %v %v", req, err)
	}

	for _, c := range []struct {
		name  string
		args  []string
		hints map[string]string
		quiet string
	}{
		{"a path", append(slices.Clone(put), "--body-file", "page.html"), nil, "page.html"},
		{"a path that climbs out", append(slices.Clone(put), "--body-file", "../../secret.txt"), nil, "secret"},
		{"a bidi control after the placeholder", append(slices.Clone(put), "--body-file", "tg-file:0"+rlo), nil, ""},
		{"an escape in the placeholder", append(slices.Clone(put), "--body-file", "tg-file:"+esc+"0"), nil, ""},
		{"a NUL after the placeholder", append(slices.Clone(put), "--body-file", "tg-file:0"+nul), nil, ""},
		{"a zero-width space in the placeholder", append(slices.Clone(put), "--body-file", "tg-"+zwsp+"file:0"), nil, ""},
		{"a full-width solidus in the placeholder", append(slices.Clone(put), "--body-file", "tg-file:0"+fwsl+"x"), nil, ""},
		{"the other direction", append(slices.Clone(put), "--output-file", "tg-file:0"), nil, ""},
		{"a placeholder in a plain flag", append(slices.Clone(put), "--title", "tg-out:0"), nil, ""},
		{"a placeholder as the page", []string{"confluence", "page", "put", "tg-file:0", "--site", "jira.example.test"}, nil, ""},
		{"a placeholder as content", []string{"jira", "comment", "create", "ABC-1", "--site", "jira.example.test", "--body", "tg-file:0"}, nil, ""},
		{"a placeholder as a content line", []string{"jira", "comment", "create", "ABC-1", "--site", "jira.example.test", "--body", "tg-out:0\nmore"}, nil, ""},
		{"a placeholder in a hint", []string{"mr", "list"}, map[string]string{"git_remote": "tg-file:0"}, ""},
	} {
		_, err := grammar.Parse(g, c.args, c.hints)
		var ref *grammar.Refusal
		if !asRefusal(err, &ref) || ref.Reason != grammar.BadFormat {
			t.Errorf("%s: %v, want bad_format", c.name, err)
			continue
		}
		if c.quiet != "" && strings.Contains(ref.Message, c.quiet) {
			t.Errorf("%s: the message quotes the value: %s", c.name, ref.Message)
		}
	}
	// A file flag's value cannot be fixed by anything but the client: the
	// value check used for rules' constraints refuses a path as well.
	f := g.FindCommand("confluence page put").FlagByLong("--body-file")
	if _, err := grammar.CheckFlagValue(f, "page.html"); err == nil {
		t.Error("CheckFlagValue took a path for a file flag")
	}
	if v, err := grammar.CheckFlagValue(f, "tg-file:3"); err != nil || v != "tg-file:3" {
		t.Errorf("CheckFlagValue: %q %v", v, err)
	}
}

// asRefusal is errors.As for a *grammar.Refusal.
func asRefusal(err error, ref **grammar.Refusal) bool {
	r, ok := err.(*grammar.Refusal)
	if ok {
		*ref = r
	}
	return ok
}
