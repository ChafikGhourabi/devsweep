package clean

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// destructive lists, per import path, the functions that delete or move files.
var destructive = map[string]map[string]bool{
	"os": set("Remove", "RemoveAll", "Rename", "OpenRoot"),
	"syscall": set("Unlink", "Unlinkat", "Rmdir", "Rename", "Renameat", "Renameat2",
		"RenamexNp", "Renamex_np", "Renameatx_np"),
	"golang.org/x/sys/unix": set("Unlink", "Unlinkat", "Rmdir", "Rename", "Renameat", "Renameat2",
		"RenamexNp", "Renamex_np", "Renameatx_np"),
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// confinedDirs are the only package directories (relative to the repo root,
// slash-separated) whose non-test code may use them.
var confinedDirs = map[string]bool{
	"internal/clean": true,
	"internal/trash": true,
}

// destructiveUses returns one message per reference in f to a function in
// destructive (a call or a function value), following import aliases, and per
// dot import of such a package. Aliases are kept when a package is imported
// more than once.
func destructiveUses(fset *token.FileSet, f *ast.File) []string {
	var uses []string
	byName := map[string][]string{} // local name -> import paths
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || destructive[p] == nil {
			continue
		}
		name := path.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		switch name {
		case "_":
			continue
		case ".":
			uses = append(uses, "dot import of "+p+" at "+fset.Position(imp.Pos()).String())
			continue
		}
		byName[name] = append(byName[name], p)
	}
	if len(byName) == 0 {
		return uses
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Obj != nil {
			return true
		}
		for _, p := range byName[id.Name] {
			if destructive[p][sel.Sel.Name] {
				uses = append(uses, p+"."+sel.Sel.Name+" at "+fset.Position(sel.Pos()).String())
			}
		}
		return true
	})
	return uses
}

func TestDestructiveUsesFindsAliasAndValues(t *testing.T) {
	src := `package x
import (
	stdos "os"
	"syscall"
	"golang.org/x/sys/unix"
	sc "syscall"
	. "golang.org/x/sys/unix"
)
func f() {
	_ = stdos.RemoveAll("/x"); g := stdos.Rename; _ = g; _ = stdos.Getwd
	_ = unix.Unlinkat; _ = syscall.Rename; _ = sc.Rmdir; _ = syscall.Getpid
	_, _ = stdos.OpenRoot("/x")
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(destructiveUses(fset, f), "\n")
	for _, want := range []string{"os.RemoveAll", "os.Rename", "os.OpenRoot", "x/sys/unix.Unlinkat", "syscall.Rename", "syscall.Rmdir", "dot import of golang.org/x/sys/unix"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Getwd") || strings.Contains(got, "Getpid") {
		t.Errorf("flagged a harmless function:\n%s", got)
	}
}

// TestDestructiveCallsConfined fails when non-test code outside internal/clean
// and internal/trash uses a delete or move primitive (os, syscall, x/sys/unix). config.Load's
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
			if p == root {
				return nil
			}
			switch n := d.Name(); {
			case strings.HasPrefix(n, "."), n == "vendor", n == "node_modules", n == "testdata":
				return fs.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return fs.SkipDir // a separate module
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
