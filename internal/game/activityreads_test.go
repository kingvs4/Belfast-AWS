package game

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoDirectReadsOfThePublishedActivityTables keeps the hot reload whole:
// the activity tables are swapped by a reload, so nothing may read the
// variables themselves, only a snapshot (activitySnapshot) taken once per
// operation. A new reader of activityConfigs, taskActivities,
// newServerTaskOwners, rerunConfigs, rerunTimers or reruns would see a table
// being replaced, or a new table with old reruns.
func TestNoDirectReadsOfThePublishedActivityTables(t *testing.T) {
	watched := map[string]bool{"activityConfigs": true, "taskActivities": true, "newServerTaskOwners": true, "rerunConfigs": true, "rerunTimers": true, "reruns": true}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	for _, name := range files {
		// the swap itself, and the tests (they set the tables up alone)
		if strings.HasSuffix(name, "_test.go") || name == "activitydata.go" {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		packageVars := map[*ast.ValueSpec]bool{}
		for _, decl := range file.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.VAR {
				for _, spec := range gen.Specs {
					packageVars[spec.(*ast.ValueSpec)] = true
				}
			}
		}
		// names that aren't a use of the variable: the declaration, a field,
		// a selector's member, a literal's key
		skip := map[*ast.Ident]bool{}
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.ValueSpec:
				for _, id := range node.Names {
					skip[id] = true
				}
			case *ast.Field:
				for _, id := range node.Names {
					skip[id] = true
				}
			case *ast.SelectorExpr:
				skip[node.Sel] = true
			case *ast.KeyValueExpr:
				if id, ok := node.Key.(*ast.Ident); ok {
					skip[id] = true
				}
			}
			return true
		})
		ast.Inspect(file, func(node ast.Node) bool {
			id, ok := node.(*ast.Ident)
			if !ok || !watched[id.Name] || skip[id] {
				return true
			}
			// a local of the same name (permanent.go's reruns) is no table
			if id.Obj != nil {
				if spec, ok := id.Obj.Decl.(*ast.ValueSpec); !ok || !packageVars[spec] {
					return true
				}
			}
			t.Errorf("%s: %s reads %s directly: use activitySnapshot()", fset.Position(id.Pos()), name, id.Name)
			return true
		})
	}
}
