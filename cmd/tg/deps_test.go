package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// testOnlyModules may be imported by tg's own _test.go files only (AGENTS.md,
// "Dependencies need a reason"). pflag must never reach the tg binary. The
// OTLP proto types and protobuf do reach it, through the otlploghttp
// exporter, which needs them; tg's own code never imports them: only the
// export's tests do, to decode what a fake receiver got (D104).
var testOnlyModules = []string{"github.com/spf13/pflag", "go.opentelemetry.io/proto/slim/otlp", "google.golang.org/protobuf"}

// TestPflagIsTestOnly checks every non-test Go file under cmd and internal
// for an import of a test-only module. It looks at tg's own imports only,
// not at what a dependency pulls into the binary.
func TestPflagIsTestOnly(t *testing.T) {
	root := filepath.Join("..", "..")
	files := 0
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			files++
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				for _, m := range testOnlyModules {
					if p == m || strings.HasPrefix(p, m+"/") {
						t.Errorf("%s imports %s, which is for tests only", path, p)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 50 {
		t.Fatalf("only %d Go files found; the walk is looking in the wrong place", files)
	}
}
