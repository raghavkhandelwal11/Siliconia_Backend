// Package architecture checks how the code is divided (T10.6): each business
// module uses its own queries, and shared code never depends on a module.
package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/raghavkhandelwal11/Siliconia_Backend/internal/"

// owners says which module each file in db/queries belongs to.
var owners = map[string]string{
	"accounts": "auth", "admin": "admin", "audit": "platform/audit", "cart": "cart", "categories": "catalogue", "cleanup": "admin",
	"config": "admin", "electrons": "electrons", "fulfilment": "orders", "health": "admin", "issues": "issues", "launches": "launch",
	"legal": "admin", "membership": "membership", "notifications": "notify", "orders": "checkout",
	"payments": "payment", "payouts": "admin", "products": "product", "programmes": "programmes",
	"returns": "returns", "reviews": "reviews", "sellers": "seller", "shipping": "shipping",
	"stock": "stock", "webhooks": "platform/webhooks",
}

// shared queries may be used by any module: reading a setting.
var shared = []string{"GetConfig", "ListConfig"}

// allowed are uses of another module's queries. It is empty; keep it that way
// and call the owning module instead (its api.go lists what it offers).
var allowed = map[string][]string{}

// writers says which module may change a table when more than one query file
// does. Every other table is written from a single file, by its owner.
var writers = map[string][]string{
	// checkout creates and confirms orders; from then on orders runs them.
	"orders":      {"checkout"},
	"sub_orders":  {"checkout", "orders"},
	"order_items": {"checkout", "orders"},
}

// TestTablesHaveOneWriter keeps a module from changing another's tables, which
// the query check alone would miss: a query can be filed under any module.
// db/queries/cleanup.sql is left out: the retention job deletes old rows.
func TestTablesHaveOneWriter(t *testing.T) {
	files, _ := filepath.Glob("../../db/queries/*.sql")
	comment := regexp.MustCompile(`--.*`)
	write := regexp.MustCompile(`(?i)\b(?:INSERT\s+INTO|DELETE\s+FROM|UPDATE)\s+([a-z_]+)\b`)
	by := map[string][]string{}
	for _, f := range files {
		area := strings.TrimSuffix(filepath.Base(f), ".sql")
		if area == "cleanup" {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sql := comment.ReplaceAllString(string(raw), "")
		sql = regexp.MustCompile(`(?i)\bDO\s+UPDATE\b|\bFOR\s+(NO\s+KEY\s+)?UPDATE\b`).ReplaceAllString(sql, "")
		for _, m := range write.FindAllStringSubmatch(sql, -1) {
			if !slices.Contains(by[m[1]], owners[area]) {
				by[m[1]] = append(by[m[1]], owners[area])
			}
		}
	}
	if len(by) < 40 {
		t.Fatalf("only %d written tables found; the check no longer recognises them", len(by))
	}
	for table, modules := range by {
		if want := writers[table]; want != nil {
			for _, m := range modules {
				if !slices.Contains(want, m) {
					t.Errorf("%s changes %s, which belongs to %s", m, table, strings.Join(want, " and "))
				}
			}
		} else if len(modules) > 1 {
			t.Errorf("table %s is changed by %s: keep its writes in one module", table, strings.Join(modules, " and "))
		}
	}
}

type use struct{ pkg, query, at string }

// sources parses every non-test Go file under internal and cmd.
func sources(t *testing.T, visit func(pkg string, fset *token.FileSet, f *ast.File)) {
	t.Helper()
	fset := token.NewFileSet()
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			pkg := strings.TrimPrefix(filepath.ToSlash(filepath.Dir(path)), "../../")
			visit(strings.TrimPrefix(pkg, "internal/"), fset, f)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// isQueries recognises q, s.Q, q.WithTx(tx) and store.New(db).
func isQueries(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "q"
	case *ast.SelectorExpr:
		return x.Sel.Name == "Q"
	case *ast.CallExpr:
		s, ok := x.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		id, _ := s.X.(*ast.Ident)
		return s.Sel.Name == "WithTx" || (s.Sel.Name == "New" && id != nil && id.Name == "store")
	}
	return false
}

func TestModulesUseTheirOwnQueries(t *testing.T) {
	owner := map[string]string{}
	files, err := filepath.Glob("../../db/queries/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("no query files", err)
	}
	name := regexp.MustCompile(`(?m)^-- name: (\w+)`)
	for _, f := range files {
		area := strings.TrimSuffix(filepath.Base(f), ".sql")
		if owners[area] == "" {
			t.Errorf("db/queries/%s.sql has no owner: add it to owners", area)
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range name.FindAllStringSubmatch(string(raw), -1) {
			owner[m[1]] = owners[area]
		}
	}
	var uses []use
	sources(t, func(pkg string, fset *token.FileSet, f *ast.File) {
		if pkg == "store" {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && owner[s.Sel.Name] != "" && isQueries(s.X) {
				uses = append(uses, use{pkg, s.Sel.Name, fset.Position(s.Pos()).String()})
			}
			return true
		})
	})
	if len(uses) < 200 {
		t.Fatalf("only %d query uses found; the check no longer recognises them", len(uses))
	}
	seen := map[string]bool{}
	for _, u := range uses {
		if owner[u.query] == u.pkg || slices.Contains(shared, u.query) {
			continue
		}
		seen[u.pkg+"."+u.query] = true
		if !slices.Contains(allowed[u.pkg], u.query) {
			t.Errorf("%s: %s uses %s, which belongs to %s; call that module instead", u.at, u.pkg, u.query, owner[u.query])
		}
	}
	for pkg, qs := range allowed {
		for _, q := range qs {
			if !seen[pkg+"."+q] {
				t.Errorf("%s no longer uses %s: remove it from allowed", pkg, q)
			}
		}
	}
}

func TestSharedCodeDoesNotDependOnModules(t *testing.T) {
	sources(t, func(pkg string, fset *token.FileSet, f *ast.File) {
		for _, imp := range f.Imports {
			to, ok := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), module)
			if !ok {
				continue
			}
			area, _, _ := strings.Cut(to, "/")
			from, _, _ := strings.Cut(pkg, "/")
			bad := ""
			switch {
			case from == "platform" && !slices.Contains([]string{"platform", "store"}, area):
				bad = "platform code serves every module and may not import one"
			case from == "provider" && !slices.Contains([]string{"platform", "provider"}, area):
				bad = "providers know nothing of the business modules"
			case from == "store" && area != "store":
				bad = "the store imports nothing"
			case area == "server" && from != "cmd":
				bad = "only the programs in cmd build the server"
			case area == "sim" && from != "cmd" && from != "sim":
				bad = "simulators are separate programs; talk to them through a provider"
			}
			if bad != "" {
				t.Errorf("%s imports %s: %s", fset.Position(imp.Pos()), to, bad)
			}
		}
	})
}
