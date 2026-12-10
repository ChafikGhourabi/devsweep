package clean

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// destructiveOS are the os functions that delete or move files.
var destructiveOS = map[string]bool{"Remove": true, "RemoveAll": true, "Rename": true}

// confinedDirs are the only package directories (relative to the repo root,
// slash-separated) whose non-test code may call them.
var confinedDirs = map[string]bool{
	"internal/clean": true,
	"internal/trash": true,
}

// destructiveUses returns "os.<Func>" for each reference to os.Remove,
// os.RemoveAll or os.Rename in src, following an import alias of "os". A
// function value (not only a call) counts, so a hook cannot hide one.
func destructiveUses(fset *token.FileSet, f *ast.File) []string {
	local := ""
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != "os" {
			continue
		}
		local = "os"
		if imp.Name != nil {
			local = imp.Name.Name
		}
	}
	if local == "" || local == "_" || local == "." {
		return nil
	}
	var uses []string
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if ok && id.Name == local && id.Obj == nil && destructiveOS[sel.Sel.Name] {
			uses = append(uses, "os."+sel.Sel.Name+" at "+fset.Position(sel.Pos()).String())
		}
		return true
	})
	return uses
}

func TestDestructiveUsesFindsAliasAndValues(t *testing.T) {
	src := `package x
import (
	stdos "os"
)
func f() { _ = stdos.RemoveAll("/x"); g := stdos.Rename; _ = g; _ = stdos.Getwd }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := destructiveUses(fset, f); len(got) != 2 {
		t.Fatalf("got %v, want RemoveAll and Rename", got)
	}
}

// TestDestructiveCallsConfined fails when non-test code outside internal/clean
// and internal/trash uses os.Remove, os.RemoveAll or os.Rename. config.Load's
// default-file write is a write, not a remove, and needs none of them.
func TestDestructiveCallsConfined(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".superpowers", "vendor", "node_modules", "testdata":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		files++
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if confinedDirs[filepath.ToSlash(filepath.Dir(rel))] {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		for _, u := range destructiveUses(fset, f) {
			t.Errorf("%s: %s: delete and move code belongs in internal/clean or internal/trash", filepath.ToSlash(rel), u)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 20 {
		t.Fatalf("scanned only %d files; is the repo root %s right?", files, root)
	}
}
