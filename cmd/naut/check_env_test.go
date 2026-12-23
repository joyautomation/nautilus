package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// readsEnv is the ways to read the environment, by import path.
var readsEnv = map[string]string{
	"os":                       "Environ ExpandEnv Getenv LookupEnv",
	"syscall":                  "Environ Getenv",
	"golang.org/x/sys/unix":    "Environ Getenv",
	"golang.org/x/sys/windows": "Environ Getenv",
}

// usesEnv names the environment variables a Go file reads, "" for none: "?"
// is one whose name is not written there (the function handed on, a name from
// elsewhere), and "*" all of them.
func usesEnv(path string, src any) (string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		return "", err
	}
	names := map[string]string{} // local name → the functions that read it
	for _, im := range f.Imports {
		ip, _ := strconv.Unquote(im.Path.Value)
		switch reads := readsEnv[ip]; {
		case reads == "":
		case im.Name == nil:
			names[path2base(ip)] = reads
		case im.Name.Name == ".":
			return "a dot import of " + ip, nil
		default:
			names[im.Name.Name] = reads
		}
	}
	reads := func(n ast.Node) string {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && slices.Contains(strings.Fields(names[x.Name]), sel.Sel.Name) {
				return sel.Sel.Name
			}
		}
		return ""
	}
	found, said := map[string]bool{}, map[ast.Node]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && len(call.Args) == 1 && slices.Contains([]string{"Getenv", "LookupEnv"}, reads(call.Fun)) {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok {
				name, _ := strconv.Unquote(lit.Value)
				found[name], said[call.Fun] = true, true
			}
		}
		switch reads(n) {
		case "":
		case "Environ", "ExpandEnv":
			found["*"] = true
		default:
			if !said[n] {
				found["?"] = true
			}
		}
		return true
	})
	return strings.Join(slices.Sorted(maps.Keys(found)), " "), nil
}

// TestEveryFileThatReadsTheEnvironmentIsListed holds the env lines of
// testdata/check-reach.txt. In sim-only naut run listens to the variables of
// simEnv only, through runEnv; a read that goes past it needs a reason.
func TestEveryFileThatReadsTheEnvironmentIsListed(t *testing.T) {
	listed := reachList(t, "env")
	found := map[string]bool{}
	for _, p := range goFiles(t) {
		what, err := usesEnv("../../"+p, nil)
		if err != nil {
			t.Fatal(err)
		}
		if what == "" {
			continue
		}
		found[p] = true
		why, names, _ := strings.Cut(listed[p], " ")
		if (why == "kept" || why == "off") && names != what {
			t.Errorf("%s is linked into naut run and reads\n\t%s\nand its line in check-reach.txt lists\n\t%s\nread what is new: may it count in sim-only? In cmd/naut take it from runEnv", p, what, names)
		}
		if listed[p] == "" {
			t.Errorf("%s reads the environment (%s) and is not in cmd/naut/testdata/check-reach.txt: read it, then add \"env %s <one word: what naut run --sim-only does about it>\"", p, what, p)
		}
	}
	for p, line := range listed {
		why, names, _ := strings.Cut(line, " ")
		if why != "kept" && why != "off" && names != "" {
			t.Errorf("check-reach.txt: %s: only a kept or off file lists names", p)
		}
		if !found[p] {
			t.Errorf("check-reach.txt lists %s, which no longer reads the environment (or is gone): delete the line", p)
		}
		if !slices.Contains([]string{"kept", "off", "render", "command", "tool", "test"}, why) {
			t.Errorf("check-reach.txt: %s has the reason %q", p, why)
		}
	}
}

func TestUsesEnv(t *testing.T) {
	for _, c := range []struct{ imports, body, want string }{
		{`"os"`, `os.Exit(1)`, ""},
		{`"os"`, `os.Getenv("B"); os.LookupEnv("A")`, "A B"},
		{`"os"`, `os.Getenv(name)`, "?"},
		{`"os"`, `f(os.Getenv)`, "?"},
		{`"os"`, `f(os.LookupEnv); os.Getenv("A")`, "? A"},
		{`"os"`, `os.Environ()`, "*"},
		{`"os"`, `os.ExpandEnv("$A")`, "*"},
		{`"os"`, `f(os.ExpandEnv)`, "*"},
		{`x "os"`, `x.Getenv("A")`, "A"},
		{`. "os"`, `Getenv("A")`, "a dot import of os"},
		{`"syscall"`, `syscall.Getenv("A")`, "A"},
		{`"golang.org/x/sys/unix"`, `unix.Environ()`, "*"},
	} {
		got, err := usesEnv("x.go", "package x\nimport "+c.imports+"\nfunc f() { "+c.body+" }\n")
		if err != nil || got != c.want {
			t.Errorf("%s, %s: %q, %v; want %q", c.imports, c.body, got, err, c.want)
		}
	}
}
