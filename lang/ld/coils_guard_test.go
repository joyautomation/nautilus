package ld

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// coilsReaders are the files outside lang/ld that may read a rung's Coils
// directly, and why. Coils holds only the rung's trailing run: a coil ahead
// of other elements or in a branch leg sits in Elements (it passes its
// power on). Anything that asks "what does this rung write" reads
// Rung.EachCoil instead, so a mid-rung coil is never missed.
var coilsReaders = map[string]string{
	"lang/l5x/ladder.go":           "builds the model from a Logix rung: it fills Coils",
	"logix/writer/rung.go":         "writes the trailing run as Logix output instructions; a coil in Elements is written in place (midCoil)",
	"logix/writer/roundtrip.go":    "compares the written rung's shape with the source's: the trailing run (and a final output branch) against the coil zone; mid-rung coils in Elements",
	"logix/writer/constwrite.go":   "walks Elements recursively (legs and mid-rung coils included), then the trailing run",
	"tools/agents-eval/metrics.go": "counts the trailing run's elements for a rung's size; its coil uses come from EachCoil",
	"logix/writer/system.go":       "walks Elements recursively (legs and mid-rung coils included), then the trailing run",
	"internal/diagram/model.go":    "walks Elements recursively, then the trailing run, for the block types a rung instantiates (not for coils)",
}

// TestCoilsReadThroughEachCoil fails when a file outside lang/ld reads
// .Coils of a ladder rung and is not on the list above.
func TestCoilsReadThroughEachCoil(t *testing.T) {
	root := filepath.Join("..", "..")
	var bad []string
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "testdata", ".git", "website", "dist":
				return filepath.SkipDir
			}
			if rel == "lang/ld" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil // not this test's to judge
		}
		imports := false
		for _, im := range f.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); p == "github.com/joyautomation/nautilus/lang/ld" {
				imports = true
			}
		}
		if !imports {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "Coils" {
				seen[rel] = true
				if _, ok := coilsReaders[rel]; !ok {
					bad = append(bad, rel)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("these files read a ladder rung's .Coils directly: %v\n"+
			"Coils is only the trailing run; read Rung.EachCoil (a coil mid-rung or in a leg sits in Elements), "+
			"or add the file to coilsReaders with the reason it may", dedupe(bad))
	}
	for f := range coilsReaders {
		if !seen[f] {
			t.Errorf("coilsReaders lists %s, which no longer reads .Coils: drop it", f)
		}
	}
}

func dedupe(s []string) []string {
	var out []string
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}
