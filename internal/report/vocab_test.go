package report

// vocab.txt, the words a scrubbed report line may keep (#1600), is made
// and checked here, so making and checking share one harvest:
//
//	go generate ./internal/report    (runs: go test -run TestVocabulary -update-vocab)
//
// A word is in it only if text nautilus or a library it uses could have
// written it: the words of every string literal in the repository's
// non-test Go, in the standard library packages whose errors reach a user,
// and in the modules whose errors do, plus vocab_extra.txt, minus
// vocab_deny.txt (person, place and company names example strings use).
// The public repository bans client names, so the list is generic by
// construction.
//
// The check is the SAFE direction only: every committed word must still be
// backed by those sources, and no denied word may be in it. A word missing
// from the list is only scrubbed too much, so a PR that adds a message
// does not have to regenerate it (run go generate now and then).

import (
	"bufio"
	"flag"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var updateVocab = flag.Bool("update-vocab", false, "rewrite vocab.txt from the sources")

var vocabStdlib = []string{"net", "os", "syscall", "io", "errors", "context", "crypto/tls", "crypto/x509", "encoding/json", "strconv", "time", "internal/poll"}

var vocabModules = []string{"gopkg.in/yaml.v3", "github.com/gopcua/opcua"}

var literalWord = regexp.MustCompile(`[A-Za-z]{2,}`)

func harvest(t *testing.T, root string, into map[string]bool) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			n := d.Name()
			if p != root && (n == "testdata" || n == "node_modules" || n == "examples" || strings.HasPrefix(n, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var s scanner.Scanner
		s.Init(token.NewFileSet().AddFile(p, -1, len(src)), src, nil, 0)
		for {
			_, tok, lit := s.Scan()
			if tok == token.EOF {
				break
			}
			if tok != token.STRING {
				continue
			}
			v, err := strconv.Unquote(lit)
			if err != nil {
				continue
			}
			for _, w := range literalWord.FindAllString(v, -1) {
				into[strings.ToLower(w)] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("harvest %s: %v", root, err)
	}
}

func listFile(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if w := strings.TrimSpace(sc.Text()); w != "" && !strings.HasPrefix(w, "#") {
			out = append(out, strings.ToLower(w))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func goCmd(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		t.Fatalf("go %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// sources is every word the sources back, and the denied ones.
func sources(t *testing.T) (backed, denied map[string]bool) {
	backed = map[string]bool{}
	root := filepath.Dir(goCmd(t, "env", "GOMOD"))
	harvest(t, root, backed)
	goroot := goCmd(t, "env", "GOROOT")
	for _, p := range vocabStdlib {
		harvest(t, filepath.Join(goroot, "src", p), backed)
	}
	for _, m := range vocabModules {
		dir := goCmd(t, "list", "-m", "-f", "{{.Dir}}", m)
		if dir == "" {
			t.Fatalf("%s is not in the module cache: go mod download", m)
		}
		harvest(t, dir, backed)
	}
	for _, w := range listFile(t, "vocab_extra.txt") {
		backed[w] = true
	}
	denied = map[string]bool{}
	for _, w := range listFile(t, "vocab_deny.txt") {
		denied[w] = true
	}
	return backed, denied
}

func TestVocabulary(t *testing.T) {
	backed, denied := sources(t)
	if *updateVocab {
		var out []string
		for w := range backed {
			if !denied[w] {
				out = append(out, w)
			}
		}
		sort.Strings(out)
		body := "# Generated: go generate ./internal/report (vocab_test.go). Do not edit; add to vocab_extra.txt or vocab_deny.txt.\n" + strings.Join(out, "\n") + "\n"
		if err := os.WriteFile("vocab.txt", []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("vocab.txt: %d words", len(out))
		return
	}
	var stale, deniedIn []string
	for w := range vocab {
		if denied[w] {
			deniedIn = append(deniedIn, w)
		} else if !backed[w] {
			stale = append(stale, w)
		}
	}
	sort.Strings(stale)
	sort.Strings(deniedIn)
	if len(deniedIn) > 0 {
		t.Errorf("vocab.txt keeps %d denied word(s) %v: run go generate ./internal/report", len(deniedIn), deniedIn)
	}
	if len(stale) > 0 {
		t.Errorf("vocab.txt keeps %d word(s) no source backs any more %v: run go generate ./internal/report", len(stale), stale[:min(len(stale), 20)])
	}
	for w := range vocab {
		if len(w) < 2 || strings.ToLower(w) != w {
			t.Errorf("vocab.txt: %q is not a lowercase word of two or more letters", w)
		}
	}
}
