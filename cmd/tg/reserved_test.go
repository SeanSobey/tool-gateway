package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// TestTopLevelWordsAreReserved reads main.go and fails when a word the
// switch in run handles (tg scope, tg ui, tg mcp...) is missing from
// pack.Reserved, so no pack can ever take a word tg itself uses (D58).
// Words that start with a dash (-h, --help) cannot be command words.
func TestTopLevelWordsAreReserved(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			// The switch on args[0].
			idx, ok := sw.Tag.(*ast.IndexExpr)
			if !ok {
				return true
			}
			if id, ok := idx.X.(*ast.Ident); !ok || id.Name != "args" {
				return true
			}
			for _, stmt := range sw.Body.List {
				for _, e := range stmt.(*ast.CaseClause).List {
					if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						w, err := strconv.Unquote(lit.Value)
						if err != nil {
							t.Fatal(err)
						}
						words = append(words, w)
					}
				}
			}
			return false
		})
	}
	if len(words) < 10 {
		t.Fatalf("found only %d top-level words in main.go's run: %v", len(words), words)
	}
	reserved := map[string]bool{}
	for _, w := range pack.Reserved {
		reserved[w] = true
	}
	for _, w := range words {
		if strings.HasPrefix(w, "-") {
			continue
		}
		if !reserved[w] {
			t.Errorf("tg handles the top-level word %q, which is missing from pack.Reserved", w)
		}
	}
	for _, w := range []string{"scope", "ui", "mcp", "whoami", "catalog", "simulate", "history", "policy", "whitelist"} {
		if !contains(words, w) {
			t.Errorf("main.go's run no longer handles %q; check this test still reads the right switch", w)
		}
	}
}
