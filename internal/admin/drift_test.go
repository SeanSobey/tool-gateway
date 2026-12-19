package admin

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// The contract-drift tests read the real files (the packs, the Go source,
// api/openapi.yaml) and fail when the contract falls behind the code: a
// target kind a pack declares but TargetKind does not list, an error code a
// handler can send but the contract never names, or a field of the stored
// command schema that FlagSpec or ArgumentSpec does not describe.

func repoPath(parts ...string) string {
	return filepath.Join(append([]string{"..", ".."}, parts...)...)
}

func readContract(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(repoPath("api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// contractSchema is one schema under components.schemas, as far as these
// tests read it.
type contractSchema struct {
	Enum       []string                  `yaml:"enum"`
	Required   []string                  `yaml:"required"`
	Properties map[string]contractSchema `yaml:"properties"`
}

func contractSchemas(t *testing.T) map[string]contractSchema {
	t.Helper()
	var doc struct {
		Components struct {
			Schemas map[string]contractSchema `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(readContract(t), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Components.Schemas
}

// TestContractTargetKinds checks that every target kind a pack under packs/
// declares, names as a secondary kind or as a flag's or argument's target,
// is in components.schemas.TargetKind.enum.
func TestContractTargetKinds(t *testing.T) {
	packs, err := pack.LoadDir(repoPath("packs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) == 0 {
		t.Fatal("no packs loaded from packs/")
	}
	declared := map[string]string{} // kind -> where it was first seen
	note := func(kind, where string) {
		if kind != "" && declared[kind] == "" {
			declared[kind] = where
		}
	}
	for _, pk := range packs {
		for _, tk := range pk.Targets {
			note(tk.Kind, pk.ID+" targets")
			note(tk.Parent, pk.ID+" targets (parent)")
		}
		for _, ref := range pk.Grammars {
			if ref.Grammar == nil {
				continue
			}
			for _, cmd := range ref.Grammar.Commands {
				where := pk.ID + " " + cmd.Path
				note(cmd.SecondaryKind(), where+" (secondary)")
				for _, a := range cmd.Arguments {
					note(a.Target, where+" argument "+a.Name)
				}
				for _, f := range cmd.AllFlags {
					note(f.Target, where+" flag "+f.Long)
				}
			}
		}
	}
	enum := map[string]bool{}
	for _, k := range contractSchemas(t)["TargetKind"].Enum {
		enum[k] = true
	}
	if len(enum) == 0 {
		t.Fatal("components.schemas.TargetKind.enum is empty or missing")
	}
	for kind, where := range declared {
		if !enum[kind] {
			t.Errorf("target kind %q (%s) is not in components.schemas.TargetKind.enum", kind, where)
		}
	}
}

// codeHelpers are the functions and closures that build an admin API error
// from a code, with the position of the code argument. A call to one of them
// is where a handler's error code is read from.
var codeHelpers = map[string]int{
	"errf":          1, // internal/admin: errf(status, code, format, ...)
	"unprocessable": 0, // internal/admin: 422
	"notFoundErr":   0, // internal/admin: 404
	"refused":       1, // internal/core reads.go: the /me reads
	"bad":           0, // internal/core scopecheck.go: closure in checkScope, 422
	"deny":          1, // internal/core http.go: closure in the guard, the admin API's shape under /api/v1/
}

// codeTypes are the error types a code is written into directly, with the
// field that holds it and, for a positional literal, its index.
var codeTypes = map[string]struct {
	field string
	index int
}{
	"Refusal":     {"Code", -1}, // admin.Refusal, from the core's callbacks
	"apiError":    {"code", -1},
	"authFailure": {"code", 0}, // internal/core auth.go, sent by the guard
}

// uncontractedCodes are codes the source can produce that need not appear
// in the contract, each with the reason. Keep it short.
var uncontractedCodes = map[string]string{
	// callerReads answers 501 not_available only when the API is built
	// without Options.Reads, and the onboarding reads without
	// Options.RunRead; the core always passes both (core.go), so a client
	// of a running core never gets it.
	"not_available": "only an API built without Options.Reads or Options.RunRead sends it; the core never is",
}

// TestContractErrorCodes checks that every error code the admin API can
// send, read from the source of internal/admin and of the core's callbacks
// and guard (internal/core), appears in api/openapi.yaml inside a
// backticked span (the contract writes codes as `code` or `409 code`).
func TestContractErrorCodes(t *testing.T) {
	wireConsts := packageConsts(t, repoPath("internal", "wire"))
	codes := map[string]string{} // code -> first place it is produced
	helperSeen := map[string]bool{}
	for _, dir := range []string{repoPath("internal", "admin"), repoPath("internal", "core")} {
		own := packageConsts(t, dir)
		fset := token.NewFileSet()
		for _, file := range goFiles(t, dir) {
			f, err := parser.ParseFile(fset, file, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			named := namedFuncLits(f)
			var stack []ast.Node
			ast.Inspect(f, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				stack = append(stack, n)
				var expr ast.Expr
				var what string
				switch n := n.(type) {
				case *ast.CallExpr:
					id, ok := n.Fun.(*ast.Ident)
					if !ok {
						return true
					}
					i, ok := codeHelpers[id.Name]
					if !ok || len(n.Args) <= i {
						return true
					}
					expr, what = n.Args[i], id.Name+"()"
					helperSeen[id.Name] = true
				case *ast.CompositeLit:
					name := typeName(n.Type)
					ct, ok := codeTypes[name]
					if !ok {
						return true
					}
					expr, what = codeField(n, ct.field, ct.index), name+"{}"
					if expr == nil {
						return true // no code given: the zero value, never sent
					}
				default:
					return true
				}
				pos := fset.Position(expr.Pos())
				where := filepath.Base(pos.Filename) + ":" + strconv.Itoa(pos.Line)
				code, ok := resolveCode(expr, own, wireConsts)
				switch {
				case ok:
					if codes[code] == "" {
						codes[code] = where
					}
				case passesThrough(expr, stack, named):
				default:
					t.Errorf("%s: the code passed to %s cannot be read from the source; pass a literal or a constant, or list the new helper in codeHelpers", where, what)
				}
				return true
			})
		}
	}
	for name := range codeHelpers {
		if !helperSeen[name] {
			t.Errorf("no call to %s found; update codeHelpers", name)
		}
	}
	if len(codes) < 20 {
		t.Fatalf("found only %d codes; the scan is not reading the handlers", len(codes))
	}
	contract := string(readContract(t))
	for code, where := range codes {
		if _, ok := uncontractedCodes[code]; ok {
			continue
		}
		re := regexp.MustCompile("`[^`\n]*\\b" + regexp.QuoteMeta(code) + "\\b[^`\n]*`")
		if !re.MatchString(contract) {
			t.Errorf("error code %q (%s) does not appear in api/openapi.yaml", code, where)
		}
	}
	for code := range uncontractedCodes {
		if codes[code] == "" {
			t.Errorf("uncontractedCodes lists %q, which the source no longer produces", code)
		}
	}
}

func goFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range matches {
		if !strings.HasSuffix(m, "_test.go") {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no Go files in %s", dir)
	}
	return out
}

// packageConsts returns the package-level string constants of the Go files
// in dir.
func packageConsts(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	fset := token.NewFileSet()
	for _, file := range goFiles(t, dir) {
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if v, err := strconv.Unquote(lit.Value); err == nil {
							out[name.Name] = v
						}
					}
				}
			}
		}
	}
	return out
}

// namedFuncLits maps each closure assigned to a name (name:= func...) to
// that name.
func namedFuncLits(f *ast.File) map[*ast.FuncLit]string {
	out := map[*ast.FuncLit]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != len(as.Rhs) {
			return true
		}
		for i, r := range as.Rhs {
			if fl, ok := r.(*ast.FuncLit); ok {
				if id, ok := as.Lhs[i].(*ast.Ident); ok {
					out[fl] = id.Name
				}
			}
		}
		return true
	})
	return out
}

func typeName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.UnaryExpr:
		return typeName(e.X)
	}
	return ""
}

func codeField(lit *ast.CompositeLit, field string, index int) ast.Expr {
	for i, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == field {
				return kv.Value
			}
			continue
		}
		if i == index {
			return el
		}
	}
	return nil
}

// resolveCode reads a code that is a string literal, a constant of the
// package or a constant of internal/wire.
func resolveCode(e ast.Expr, own, wire map[string]string) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			v, err := strconv.Unquote(e.Value)
			return v, err == nil
		}
	case *ast.Ident:
		v, ok := own[e.Name]
		return v, ok
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok && x.Name == "wire" {
			v, ok := wire[e.Sel.Name]
			return v, ok
		}
	}
	return "", false
}

// passesThrough reports whether a code that is not a literal is one the
// scan may skip: a helper handing on its own parameter, or an error
// rebuilt from another error's code (e.code, rf.Code, fail.code), whose
// code was read where that error was built.
func passesThrough(e ast.Expr, stack []ast.Node, named map[*ast.FuncLit]string) bool {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		return sel.Sel.Name == "code" || sel.Sel.Name == "Code"
	}
	if _, ok := e.(*ast.Ident); !ok {
		return false
	}
	for i := len(stack) - 1; i >= 0; i-- {
		switch fn := stack[i].(type) {
		case *ast.FuncLit:
			_, ok := codeHelpers[named[fn]]
			return ok
		case *ast.FuncDecl:
			_, ok := codeHelpers[fn.Name.Name]
			return ok
		}
	}
	return false
}

// TestContractCommandSchema checks that FlagSpec and ArgumentSpec, and the
// command's schema object, describe exactly the JSON fields of the stored
// schema the mirror writes (storedFlag, schemaArgument and schemaStored in
// internal/core/mirror.go), and that the fields always written (no
// omitempty) are the ones the contract marks required.
func TestContractCommandSchema(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, repoPath("internal", "core", "mirror.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	structs := map[string]*ast.StructType{}
	ast.Inspect(f, func(n ast.Node) bool {
		if ts, ok := n.(*ast.TypeSpec); ok {
			if st, ok := ts.Type.(*ast.StructType); ok {
				structs[ts.Name.Name] = st
			}
		}
		return true
	})
	schemas := contractSchemas(t)
	command := schemas["Command"].Properties["schema"]
	for _, c := range []struct {
		goType, contract string
		schema           contractSchema
	}{
		{"storedFlag", "FlagSpec", schemas["FlagSpec"]},
		{"schemaArgument", "ArgumentSpec", schemas["ArgumentSpec"]},
		{"schemaStored", "Command.schema", command},
	} {
		fields := map[string]bool{} // json name -> always written
		jsonFields(t, structs, c.goType, fields)
		if len(fields) == 0 {
			t.Errorf("%s not found in mirror.go", c.goType)
			continue
		}
		var always, required []string
		for name, all := range fields {
			if _, ok := c.schema.Properties[name]; !ok && schemaGaps[c.contract+"."+name] == "" {
				t.Errorf("%s.%s is in the stored schema (%s) but not in the contract", c.contract, name, c.goType)
			}
			if all {
				always = append(always, name)
			}
		}
		for name := range c.schema.Properties {
			if _, ok := schemaGaps[c.contract+"."+name]; ok {
				t.Errorf("schemaGaps lists %s.%s, which the contract now has; remove the entry", c.contract, name)
			}
			if _, ok := fields[name]; !ok {
				t.Errorf("%s.%s is in the contract but the stored schema (%s) never writes it", c.contract, name, c.goType)
			}
		}
		required = append(required, c.schema.Required...)
		sort.Strings(always)
		sort.Strings(required)
		if !reflect.DeepEqual(always, required) {
			t.Errorf("%s: required %v, but %s always writes %v", c.contract, required, c.goType, always)
		}
	}
}

// schemaGaps are fields the stored schema writes that the contract does not
// describe yet, each with the reason. An entry the contract has caught up
// with fails the test, so the list only shrinks.
var schemaGaps = map[string]string{
	// Found by this test: schemaArgument embeds schemaSpec, whose
	// json_schema FlagSpec describes but ArgumentSpec does not. Adding
	// a property was outside the change that added the test (descriptions
	// and enums only); left for a decision.
	"ArgumentSpec.json_schema": "contract gap found by this test, pending a decision",
}

// jsonFields adds the JSON fields of a struct in mirror.go to out, following
// embedded structs, with whether each is always written (no omitempty).
func jsonFields(t *testing.T, structs map[string]*ast.StructType, name string, out map[string]bool) {
	t.Helper()
	st := structs[name]
	if st == nil {
		return
	}
	for _, fld := range st.Fields.List {
		tag := ""
		if fld.Tag != nil {
			s, _ := strconv.Unquote(fld.Tag.Value)
			tag = reflect.StructTag(s).Get("json")
		}
		if len(fld.Names) == 0 && tag == "" {
			emb := typeName(fld.Type)
			if structs[emb] == nil {
				t.Errorf("%s embeds %s, which is not a struct in mirror.go; extend the test", name, emb)
			}
			jsonFields(t, structs, emb, out)
			continue
		}
		if tag == "-" {
			continue
		}
		if tag == "" {
			t.Errorf("%s has a field without a json tag; the test cannot tell its name", name)
			continue
		}
		jname, opts, _ := strings.Cut(tag, ",")
		out[jname] = !strings.Contains(","+opts+",", ",omitempty,")
	}
}
