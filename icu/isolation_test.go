package icu_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestModuleIsolation ensures the public icu module tree never imports any
// Iridium internal package so external Go projects can depend on it cleanly.
func TestModuleIsolation(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("parse %s: %v", path, perr)
			return nil
		}
		for _, imp := range f.Imports {
			pkg, _ := strconv.Unquote(imp.Path.Value)
			if strings.Contains(pkg, "/internal/") || strings.HasSuffix(pkg, "/internal") {
				t.Errorf("%s imports internal package %q; icu must remain self-contained", path, pkg)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk icu tree: %v", err)
	}
}
