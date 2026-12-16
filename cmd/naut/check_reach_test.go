package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// startsProcess reports whether a Go file imports os/exec or calls one of the
// calls that start a process without it.
func startsProcess(path string) (bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return false, err
	}
	for _, im := range f.Imports {
		if im.Path.Value == `"os/exec"` {
			return true, nil
		}
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); ok {
			switch x.Name + "." + sel.Sel.Name {
			case "os.StartProcess", "syscall.Exec", "syscall.ForkExec", "syscall.StartProcess", "unix.Exec", "unix.ForkExec":
				found = true
			}
		}
		return true
	})
	return found, nil
}

// TestEveryFileThatStartsAProcessIsListed holds testdata/check-reach.txt: every
// non-test Go file in the module that can start a process has a line saying
// why naut check --render=false does not reach it, and no line is stale. It is
// a list a person decided by reading, not a proof of reachability: a new
// file that starts a process fails here until someone reads it and writes the
// line.
func TestEveryFileThatStartsAProcessIsListed(t *testing.T) {
	listed := map[string]string{}
	raw, err := os.ReadFile("testdata/check-reach.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(raw), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) != 3 {
			t.Fatalf("check-reach.txt: want \"kind path reason\", got %q", l)
		}
		if f[0] == "process" {
			listed[f[1]] = f[2]
		}
	}
	root := "../.."
	var found []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", "website", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		ok, perr := startsProcess(path)
		if perr != nil {
			return perr
		}
		if ok {
			rel, _ := filepath.Rel(root, path)
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(found)
	seen := map[string]bool{}
	for _, p := range found {
		seen[p] = true
		if _, ok := listed[p]; !ok {
			t.Errorf("%s can start a process and is not in cmd/naut/testdata/check-reach.txt: read it, then add \"process %s <one word: why naut check --render=false does not reach it>\"", p, p)
		}
	}
	for p := range listed {
		if !seen[p] {
			t.Errorf("check-reach.txt lists %s, which no longer starts a process (or is gone): delete the line", p)
		}
	}
}
