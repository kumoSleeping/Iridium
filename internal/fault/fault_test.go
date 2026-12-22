package fault_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/fault"
)

func TestOf(t *testing.T) {
	wide := fault.New(fault.Offline, "not connected")
	old := fault.Under(wide, fault.PeerOld, "too old")
	for name, c := range map[string]struct {
		err  error
		want *fault.Kind
	}{
		"none":                        {errors.New("x"), nil},
		"nil":                         {nil, nil},
		"wrapped":                     {fmt.Errorf("a: %w", old), fault.PeerOld},
		"a finer one after a broad":   {fmt.Errorf("%w (%w)", wide, fault.New(fault.HereOld, "old")), fault.HereOld},
		"broad alone":                 {fmt.Errorf("%w: box", wide), fault.Offline},
		"a deadline":                  {fmt.Errorf("a: %w", context.DeadlineExceeded), fault.Timeout},
		"a cause before its deadline": {fmt.Errorf("%w: %w", fault.New(fault.NodeUnanswered, "sent"), context.DeadlineExceeded), fault.NodeUnanswered},
	} {
		if got := fault.Of(c.err); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if !errors.Is(old, wide) {
		t.Error("Under is not its parent")
	}
	if k := fault.NotFound.At(400); k.Status != 400 || !k.Is(fault.NotFound) || fault.NotFound.Status != 404 {
		t.Errorf("At: %+v", k)
	}
}

func TestGenerated(t *testing.T) {
	b, err := os.ReadFile("../../web/src/api/faults.gen.ts")
	if err != nil || string(b) != fault.TypeScript() {
		t.Fatalf("faults.gen.ts is stale (%v): go generate ./internal/fault", err)
	}
}

// unregistered are the packages whose sentinels no route answers with: another program's own
// words, a flow inside the package, or a daemon apart from the server.
var unregistered = []string{"cli", "cron", "computer/join", "desktop", "dshhome", "handoff", "hold", "netproxy", "public", "pty", "remote/executor", "voice", "um", "testagent", "launchd", "hub"}

var sentinel = regexp.MustCompile(`^[eE]rr[A-Z]`)

// Every cause a route may answer is registered where it is made: a package's sentinel is a
// fault.New or fault.Under (or an access.Denied), or says on its line why it is told to no one,
// "// internal: …". And a code is never written as a string outside kinds.go.
func TestRegistered(t *testing.T) {
	codes := map[string]bool{}
	for _, k := range fault.All() {
		codes[k.Code] = true
	}
	fset := token.NewFileSet()
	_ = filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		rel := strings.TrimPrefix(filepath.ToSlash(path), "../")
		if err != nil || d.IsDir() && (d.Name() == "testdata" || slices.Contains(unregistered, rel)) {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasPrefix(rel, "fault/") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		said := map[int]bool{}
		for _, g := range f.Comments {
			for _, c := range g.List {
				if strings.HasPrefix(c.Text, "// internal: ") {
					said[fset.Position(c.Pos()).Line] = true
				}
			}
		}
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, sp := range g.Specs {
				v := sp.(*ast.ValueSpec)
				for i, n := range v.Names {
					if !sentinel.MatchString(n.Name) || i >= len(v.Values) {
						continue
					}
					c, ok := v.Values[i].(*ast.CallExpr)
					if !ok {
						continue
					}
					if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "New" && fmt.Sprint(sel.X) == "errors" && !said[fset.Position(n.Pos()).Line] {
						t.Errorf("%s: %s has no registered cause: fault.New(fault.…), or \"// internal: why\" on its line", fset.Position(n.Pos()), n.Name)
					}
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr: // webapp's w.failed(rw, key, what, status, code, err)
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "failed" && len(n.Args) == 6 {
					if l, ok := n.Args[4].(*ast.BasicLit); ok {
						if c, _ := strconv.Unquote(l.Value); !codes[c] {
							t.Errorf("%s: %s is no registered cause", fset.Position(l.Pos()), l.Value)
						}
					}
				}
			case *ast.CompositeLit:
				typ := fmt.Sprint(n.Type)
				if sel, ok := n.Type.(*ast.SelectorExpr); ok {
					typ = fmt.Sprint(sel.X) + "." + sel.Sel.Name
				}
				for _, e := range n.Elts {
					switch {
					case typ == "apiError": // webapp, gate: {"error": code}
						if l, ok := e.(*ast.BasicLit); ok {
							if c, _ := strconv.Unquote(l.Value); !codes[c] {
								t.Errorf("%s: %s is no registered cause", fset.Position(l.Pos()), l.Value)
							}
						}
					case typ == "api.Error" || typ == "satori.Error":
						kv, ok := e.(*ast.KeyValueExpr)
						if !ok || fmt.Sprint(kv.Key) != "Code" {
							continue
						}
						if l, ok := kv.Value.(*ast.BasicLit); ok {
							t.Errorf("%s: a code written as a string: fault.….Code", fset.Position(l.Pos()))
						}
					}
				}
			}
			return true
		})
		return nil
	})
}
