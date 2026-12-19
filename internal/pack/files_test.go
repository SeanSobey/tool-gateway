package pack_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// The wr fixture's file flags, as the edits below find them.
const (
	wrBodyFile = "{long: --body-file, type: file, file: {direction: in, kinds: [text], max_bytes: 2097152}}"
	wrGetOut   = "{long: --output-file, short: -O, type: file, file: {direction: out, kinds: [json, html], max_bytes: 2097152}}"
	wrPutHead  = "  - path: confluence page put\n    summary: Replace one Confluence page's body from a file, shaped like twg confluence content update.\n    operation: write\n"
	wrGetHead  = "  - path: confluence page get\n    summary: Read one Confluence page, into a file.\n    operation: read\n"
)

// TestFileFlags (D148, D153; pack-format.md section 16): a flag of type file
// carries a file block (direction in or out, kinds the direction takes, each
// once, max_bytes 1 to 2 MiB); it is never positional, repeatable,
// gateway_only, a target, a format, a default or free_form; a file going in
// is only a write's, a file coming out a read's or a write's, never an
// execute's; an added flag or a result template never copies one.
func TestFileFlags(t *testing.T) {
	t.Run("the fixture's file flags load", func(t *testing.T) {
		p, err := loadWritesWith(t, writesGrammar(t))
		if err != nil {
			t.Fatal(err)
		}
		g, _ := p.Grammar()
		put := g.FindCommand("confluence page put")
		for _, c := range []struct {
			long, dir string
			kinds     []string
		}{{"--body-file", "in", []string{"text"}}, {"--edits-file", "in", []string{"json"}}, {"--output-file", "out", []string{"json", "html"}}} {
			f := put.FlagByLong(c.long)
			if f == nil || f.Type != pack.TypeFile || f.File == nil || f.File.Direction != c.dir || !slices.Equal(f.File.Kinds, c.kinds) || f.File.MaxBytes != 2<<20 {
				t.Errorf("%s: %+v", c.long, f)
			}
		}
		if f := g.FindCommand("confluence page get").FlagByShort("-O"); f == nil || f.File == nil || f.File.Direction != "out" {
			t.Errorf("get -O: %+v", f)
		}
	})
	for _, tc := range []struct{ name, flag, want string }{
		{"no file block", "{long: --body-file, type: file}", "a file value needs a file block"},
		{"a file block on a string", "{long: --body-file, type: string, file: {direction: in, kinds: [text], max_bytes: 10}}", "is only for type file"},
		{"no direction", "{long: --body-file, type: file, file: {kinds: [text], max_bytes: 10}}", "is not in or out"},
		{"a direction sideways", "{long: --body-file, type: file, file: {direction: sideways, kinds: [text], max_bytes: 10}}", "is not in or out"},
		{"html going in", "{long: --body-file, type: file, file: {direction: in, kinds: [html], max_bytes: 10}}", `"html" is not a kind a file going in may be`},
		{"an unknown kind", "{long: --body-file, type: file, file: {direction: in, kinds: [exe], max_bytes: 10}}", `"exe" is not a kind`},
		{"no kinds", "{long: --body-file, type: file, file: {direction: in, kinds: [], max_bytes: 10}}", "at least one kind is needed"},
		{"a kind twice", "{long: --body-file, type: file, file: {direction: in, kinds: [text, text], max_bytes: 10}}", `"text" is listed twice`},
		{"no max_bytes", "{long: --body-file, type: file, file: {direction: in, kinds: [text]}}", "max_bytes: is required, 1 to 2097152"},
		{"max_bytes over 2 MiB", "{long: --body-file, type: file, file: {direction: in, kinds: [text], max_bytes: 2097153}}", "max_bytes: is required, 1 to 2097152"},
		{"repeatable", "{long: --body-file, type: file, repeatable: true, file: {direction: in, kinds: [text], max_bytes: 10}}", "a file flag is given once by the caller"},
		{"gateway_only", "{long: --body-file, type: file, gateway_only: true, file: {direction: in, kinds: [text], max_bytes: 10}}", "a file flag is given once by the caller"},
		{"a format", "{long: --body-file, type: file, format: confluence-id, file: {direction: in, kinds: [text], max_bytes: 10}}", "a file value cannot name a target, have a format"},
		{"a target", "{long: --body-file, type: file, target: page, file: {direction: in, kinds: [text], max_bytes: 10}}", "a file value cannot name a target"},
		{"a default", "{long: --body-file, type: file, default_from: \"hint:git_branch\", file: {direction: in, kinds: [text], max_bytes: 10}}", "a file value cannot name a target, have a format or a default"},
		{"free_form", "{long: --body-file, type: file, free_form: true, file: {direction: in, kinds: [text], max_bytes: 10}}", "be free_form"},
		{"content", "{long: --body-file, type: file, content: {max_bytes: 10}, file: {direction: in, kinds: [text], max_bytes: 10}}", "be content"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWritesWith(t, writesGrammar(t, [2]string{wrBodyFile, tc.flag}))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("a positional file", func(t *testing.T) {
		g := writesGrammar(t, [2]string{wrPutHead + "    risk: high\n    cache_seconds: 0\n    target:\n      required: true\n      from: [flag:site]\n      secondary: {kind: page, required: true, from: [argument:id]}\n    arguments:\n      - {name: id, type: string, required: true, format: confluence-id, target: page}\n",
			wrPutHead + "    risk: high\n    cache_seconds: 0\n    target:\n      required: true\n      from: [flag:site]\n      secondary: {kind: page, required: true, from: [argument:id]}\n    arguments:\n      - {name: id, type: string, required: true, format: confluence-id, target: page}\n      - {name: body, type: file, file: {direction: in, kinds: [text], max_bytes: 10}}\n"})
		_, err := loadWritesWith(t, g)
		if err == nil || !strings.Contains(err.Error(), "an argument cannot be a file") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a file going in on a read", func(t *testing.T) {
		_, err := loadWritesWith(t, writesGrammar(t, [2]string{wrGetOut, "{long: --output-file, short: -O, type: file, file: {direction: in, kinds: [json], max_bytes: 10}}"}))
		if err == nil || !strings.Contains(err.Error(), "flag --output-file is a file going in, which only a write's flag may be") {
			t.Fatalf("got %v", err)
		}
	})
	for _, op := range []string{"execute", "deploy"} {
		t.Run("a file on a command that is "+op, func(t *testing.T) {
			_, err := loadWritesWith(t, writesGrammar(t, [2]string{wrGetHead, strings.Replace(wrGetHead, "operation: read", "operation: "+op, 1)}))
			if err == nil || !strings.Contains(err.Error(), "flag --output-file is a file, which only a read's or a write's flag may be") {
				t.Fatalf("got %v", err)
			}
		})
	}
	t.Run("an added flag copied from a file flag", func(t *testing.T) {
		g := writesGrammar(t, [2]string{wrPutHead + "    risk: high\n    cache_seconds: 0\n",
			wrPutHead + "    risk: high\n    cache_seconds: 0\n    added_flags:\n      - {long: --source, from: body-file}\n"})
		_, err := loadWritesWith(t, g)
		if err == nil || !strings.Contains(err.Error(), "flag --body-file is a file; an added flag takes") {
			t.Fatalf("got %v", err)
		}
	})
}
