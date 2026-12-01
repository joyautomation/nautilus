package report

// vocab.txt, the words a scrubbed report line may keep (#1600), is made
// and checked here, so making and checking share one harvest:
//
//	go generate ./internal/report     (go test -run TestVocabulary -update-vocab)
//	go test ./internal/report -run TestVocabulary -update-vocab-lib -update-vocab
//	                                  (also re-reads the standard library and
//	                                  modules into vocab_lib.txt: after a Go or
//	                                  module bump)
//
// A word is in it only if text nautilus or a library it uses could have
// written it: the words of every string literal in the repository's
// tracked, non-test Go (git ls-files), plus vocab_lib.txt (the same, from
// the standard library packages and modules whose errors reach a user,
// committed so the check does not depend on the Go on the machine), plus
// vocab_extra.txt, minus vocab_deny.txt. A literal that is not printable
// text (a compressed blob, such as time/tzdata's) gives no words. The
// public repository bans client names, so the list is generic by
// construction; testdata/never.txt keeps people and places out besides.
//
// The check is the SAFE direction only: every committed word must still be
// backed by those sources, and no denied word may be in it. A word missing
// from the list is only scrubbed too much, so a PR that adds a message
// does not have to regenerate it.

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
	"unicode"
	"unicode/utf8"
)

var (
	updateVocab    = flag.Bool("update-vocab", false, "rewrite vocab.txt from the sources")
	updateVocabLib = flag.Bool("update-vocab-lib", false, "rewrite vocab_lib.txt from the standard library and modules (then -update-vocab)")
)

var vocabStdlib = []string{"net", "os", "syscall", "io", "errors", "context", "crypto/tls", "crypto/x509", "encoding/json", "strconv", "time", "internal/poll"}

var vocabModules = []string{"gopkg.in/yaml.v3", "github.com/gopcua/opcua"}

var literalWord = regexp.MustCompile(`[A-Za-z]{2,}`)

// printable: text a person could read, not a blob in a string literal.
func printable(v string) bool {
	if !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return false
		}
	}
	return true
}

// words adds the words of the string literals of one Go file.
func words(t *testing.T, path string, into map[string]bool) {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s scanner.Scanner
	s.Init(token.NewFileSet().AddFile(path, -1, len(src)), src, nil, 0)
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			return
		}
		if tok != token.STRING {
			continue
		}
		v, err := strconv.Unquote(lit)
		if err != nil || !printable(v) {
			continue
		}
		for _, w := range literalWord.FindAllString(v, -1) {
			into[strings.ToLower(w)] = true
		}
	}
}

func skipDir(n string) bool {
	return n == "testdata" || n == "node_modules" || n == "examples" || n == "tzdata" || strings.HasPrefix(n, ".")
}

// harvestDir: every non-test Go file under root (a library's source).
func harvestDir(t *testing.T, root string, into map[string]bool) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			words(t, p, into)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("harvest %s: %v", root, err)
	}
}

// harvestRepo: the repository's tracked, non-test Go only, so a local
// scratch file never feeds the list.
func harvestRepo(t *testing.T, into map[string]bool) {
	t.Helper()
	root := filepath.Dir(goCmd(t, "env", "GOMOD"))
	cmd := exec.Command("git", "ls-files", "-z", "--", "*.go")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		// Outside a git checkout (an exported tree) there is no list of
		// tracked files to read; CI always runs in one.
		t.Skipf("not a git checkout (git ls-files: %v): the vocabulary is checked in CI", err)
	}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" || strings.HasSuffix(rel, "_test.go") {
			continue
		}
		skip := false
		for _, part := range strings.Split(filepath.Dir(rel), "/") {
			skip = skip || skipDir(part)
		}
		if !skip {
			words(t, filepath.Join(root, rel), into)
		}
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

func writeList(t *testing.T, path, header string, set map[string]bool) {
	t.Helper()
	out := make([]string, 0, len(set))
	for w := range set {
		out = append(out, w)
	}
	sort.Strings(out)
	if err := os.WriteFile(path, []byte(header+strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d words", path, len(out))
}

func updateLib(t *testing.T) {
	lib := map[string]bool{}
	goroot := goCmd(t, "env", "GOROOT")
	for _, p := range vocabStdlib {
		harvestDir(t, filepath.Join(goroot, "src", p), lib)
	}
	for _, m := range vocabModules {
		dir := goCmd(t, "list", "-m", "-f", "{{.Dir}}", m)
		if dir == "" {
			t.Fatalf("%s is not in the module cache: go mod download", m)
		}
		harvestDir(t, dir, lib)
	}
	writeList(t, "vocab_lib.txt", "# Generated from "+goCmd(t, "env", "GOVERSION")+" and "+strings.Join(vocabModules, ", ")+": go test ./internal/report -run TestVocabulary -update-vocab-lib -update-vocab. Do not edit.\n", lib)
}

// sources is every word the sources back, and the denied ones.
func sources(t *testing.T) (backed, denied map[string]bool) {
	backed = map[string]bool{}
	harvestRepo(t, backed)
	for _, w := range listFile(t, "vocab_lib.txt") {
		backed[w] = true
	}
	// Two letters are too often someone's initials (GE, BP): only the
	// curated ones in vocab_extra.txt are kept.
	for w := range backed {
		if len(w) == 2 {
			delete(backed, w)
		}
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
	if *updateVocabLib {
		updateLib(t)
	}
	backed, denied := sources(t)
	if *updateVocab {
		keep := map[string]bool{}
		for w := range backed {
			if !denied[w] {
				keep[w] = true
			}
		}
		writeList(t, "vocab.txt", "# Generated: go generate ./internal/report (vocab_test.go). Do not edit; add to vocab_extra.txt or vocab_deny.txt.\n", keep)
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

// Two-letter words are someone's initials as often as not: the vocabulary
// keeps only the curated ones.
func TestTwoLetterWordsAreCurated(t *testing.T) {
	curated := map[string]bool{}
	for _, w := range listFile(t, "vocab_extra.txt") {
		curated[w] = true
	}
	backed, _ := sources(t)
	for name, set := range map[string]map[string]bool{"vocab.txt": vocab, "a regenerated list": backed} {
		for w := range set {
			if len(w) == 2 && !curated[w] {
				t.Errorf("%s keeps the two-letter %q, which vocab_extra.txt does not list", name, w)
			}
		}
	}
}

// A compressed blob in a string literal (time/tzdata's zip) is not text:
// it gives no words, and tzdata is not walked at all.
func TestHarvestSkipsBlobs(t *testing.T) {
	dir := t.TempDir()
	src := "package x\n\nconst text = \"timeout waiting\"\nconst blob = \"PK\\x03\\x04aaiunpk\\x00abidjantzif\"\n"
	path := filepath.Join(dir, "x.go")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	words(t, path, got)
	if !got["timeout"] || got["aaiunpk"] || got["abidjantzif"] {
		t.Errorf("words: %v", got)
	}
	if !skipDir("tzdata") || !skipDir("testdata") || skipDir("net") {
		t.Error("skipDir")
	}
}
