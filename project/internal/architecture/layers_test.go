package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestTransportDependenciesStayAtTheEdge records the dependency direction of
// this repository. HTTP framework types belong in the transport package; domain,
// service and storage packages must remain usable without Gin or HTTP handlers.
func TestTransportDependenciesStayAtTheEdge(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	internal := filepath.Join(root, "internal")
	entries, err := os.ReadDir(internal)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "httpapi" || entry.Name() == "architecture" {
			continue
		}
		dir := filepath.Join(internal, entry.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".go") || strings.HasSuffix(file.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(dir, file.Name())
			parsed, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse imports %s: %v", path, err)
			}
			for _, spec := range parsed.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatalf("decode import in %s: %v", path, err)
				}
				if imp == "github.com/gin-gonic/gin" || imp == "ai-drama-studio-server/internal/httpapi" {
					t.Errorf("transport dependency leaked into internal/%s/%s: %s", entry.Name(), file.Name(), imp)
				}
				if imp == "net/http" && entry.Name() != "aicost" && entry.Name() != "aicosttest" && entry.Name() != "media" && entry.Name() != "textstream" && entry.Name() != "xiaoxiao" {
					t.Errorf("unexpected HTTP transport dependency in internal/%s/%s", entry.Name(), file.Name())
				}
			}
		}
	}
}

// TestSQLCallsStayInRepositoryFiles prevents new persistence calls from
// accumulating in controllers and business services. Transaction boundaries
// such as Begin/Commit remain application-service responsibilities; this guard
// targets only query and mutation entry points.
func TestSQLCallsStayInRepositoryFiles(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	internal := filepath.Join(root, "internal")
	entries, err := os.ReadDir(internal)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(internal, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			name := file.Name()
			if file.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || entry.Name() == "architecture" || entry.Name() == "httpapi" || entry.Name() == "testdb" {
				continue
			}
			path := filepath.Join(internal, entry.Name(), name)
			parsed, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			ast.Inspect(parsed, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch selector.Sel.Name {
				case "Query", "QueryRow", "Exec":
					if !strings.Contains(name, "repository.go") {
						pos := fset.Position(call.Pos())
						t.Errorf("database call %s outside repository: %s:%d", selector.Sel.Name, path, pos.Line)
					}
				}
				return true
			})
		}
	}
}
