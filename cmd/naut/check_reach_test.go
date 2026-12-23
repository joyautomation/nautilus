package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// startsProcess reports whether a Go file imports os/exec or calls one of the
// calls that start a process without it. It decides by the import path of the
// package a name belongs to, so an aliased import counts, and a dot import of
// syscall or x/sys/unix counts for the names it brings in.
func startsProcess(path string) (bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return false, err
	}
	starters := map[string]map[string]bool{
		"os":                    {"StartProcess": true},
		"syscall":               {"Exec": true, "ForkExec": true, "StartProcess": true, "SYS_EXECVE": true, "SYS_EXECVEAT": true, "SYS_FORK": true, "SYS_VFORK": true, "SYS_CLONE": true, "SYS_CLONE3": true},
		"golang.org/x/sys/unix": {"Exec": true, "ForkExec": true, "SYS_EXECVE": true, "SYS_EXECVEAT": true, "SYS_FORK": true, "SYS_VFORK": true, "SYS_CLONE": true, "SYS_CLONE3": true},
	}
	names := map[string]string{} // local name → import path, for the packages above
	dot := map[string]bool{}     // paths imported with a dot
	for _, im := range f.Imports {
		ip, _ := strconv.Unquote(im.Path.Value)
		if ip == "os/exec" {
			return true, nil
		}
		if _, ok := starters[ip]; !ok {
			continue
		}
		switch {
		case im.Name == nil:
			names[path2base(ip)] = ip
		case im.Name.Name == ".":
			dot[ip] = true
		case im.Name.Name != "_":
			names[im.Name.Name] = ip
		}
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := v.X.(*ast.Ident); ok {
				if ip, ok := names[x.Name]; ok && starters[ip][v.Sel.Name] {
					found = true
				}
			}
		case *ast.Ident:
			for ip := range dot {
				if starters[ip][v.Name] {
					found = true
				}
			}
		}
		return true
	})
	return found, nil
}

func path2base(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// TestEveryFileThatStartsAProcessIsListed holds testdata/check-reach.txt: every
// non-test Go file in the module that can start a process has a line saying
// why naut check --render=false does not reach it, and no line is stale. It is
// a list a person decided by reading, not a proof of reachability: a new
// file that starts a process fails here until someone reads it and writes the
// line.
func TestEveryFileThatStartsAProcessIsListed(t *testing.T) {
	listed := reachList(t, "process")
	var found []string
	for _, p := range goFiles(t) {
		ok, err := startsProcess("../../" + p)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			found = append(found, p)
		}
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

// reachList is the lines of one kind in testdata/check-reach.txt: file →
// reason, and after it the names a line lists.
func reachList(t *testing.T, kind string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/check-reach.txt")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, l := range strings.Split(string(raw), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) < 3 || len(f) > 3 && f[0] == "process" || !slices.Contains([]string{"process", "network", "env"}, f[0]) {
			t.Fatalf("check-reach.txt: want \"process|network|env path reason [names]\", got %q", l)
		}
		if f[0] == kind {
			listed[f[1]] = strings.Join(f[2:], " ")
		}
	}
	return listed
}

// goFiles is every non-test Go file in the module, as slash paths from its root.
func goFiles(t *testing.T) []string {
	t.Helper()
	root := "../.."
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			// dependency and build trees at the module root only: a directory
			// of the same name deeper down is code of ours
			if filepath.Dir(rel) == "." {
				switch d.Name() {
				case "vendor", "website", "dist":
					return filepath.SkipDir
				}
			}
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
