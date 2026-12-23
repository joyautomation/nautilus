//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

func TestPlainText(t *testing.T) {
	in := "a\x1b[8mb\x07c\rd\x00e\x7ff\u0085g\u009bh\n\tä€😀 — \x9b\xe2\x82.\xff"
	want := "a[8mbcdefgh\n\tä€😀 — \ufffd\ufffd\ufffd.\ufffd"
	for _, size := range []int{len(in), 1, 2, 3} {
		var out bytes.Buffer
		p := &plainText{w: &out}
		for i := 0; i < len(in); i += size {
			b := []byte(in[i:min(i+size, len(in))])
			if n, err := p.Write(b); n != len(b) || err != nil {
				t.Fatal(n, err)
			}
		}
		if out.String() != want {
			t.Errorf("%d bytes at a time: %q, want %q", size, out.String(), want)
		}
	}
}

// Everything that prints goes through the filter, and nothing is lost at the end.
func TestPlainOutput(t *testing.T) {
	const env = "NAUT_TEST_PLAIN_OUTPUT"
	if os.Getenv(env) != "" { // in a process of its own: the filter is never taken away
		end, err := plainOutput()
		if err != nil {
			t.Fatal(err)
		}
		for i := range 30000 {
			fmt.Printf("out %d\x1b\n", i)
		}
		fmt.Fprintln(os.Stderr, "err \x1bone")
		if len(plainStreams) != 2 {
			t.Fatal(len(plainStreams))
		}
		log.Print("log \x1btwo")
		slog.Warn("slog \x1bthree\nfake \u202efour", "k", "v\nfake")
		flushPlain()
		fmt.Print("last\x07")
		end()
		fmt.Fprintln(os.Stderr, "after the end")
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPlainOutput$")
	cmd.Env = append(os.Environ(), env+"=1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &slowly{w: &out}, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatal(err, errOut.String())
	}
	if s := out.String(); strings.Count(s, "\n") != 30000 || !strings.HasSuffix(s, "out 29999\nlast") {
		t.Errorf("standard output: %d lines, ends in %q", strings.Count(s, "\n"), s[max(0, len(s)-40):])
	}
	said := errOut.String()
	for _, w := range []string{"err one\n", `log \x1btwo` + "\n", `slog \x1bthree\nfake \u202efour k="v\nfake"` + "\n"} {
		if !strings.Contains(said, w) {
			t.Errorf("no %q in %q", w, said)
		}
	}
	if strings.Contains(said, "after the end") {
		t.Error("written past the filter")
	}
	noControls(t, out.String()+said)
}

// slowly takes little at a time, so that the pipes before it are full.
type slowly struct{ w io.Writer }

func (s *slowly) Write(b []byte) (int, error) {
	time.Sleep(20 * time.Millisecond)
	return s.w.Write(b)
}

func TestEscaped(t *testing.T) {
	in := "a\x1b[8m\nb\r\tc\u202ed\u200be\u2028\x9b\u009b\x7f \"q\" \\ ä€😀 — \ufffd."
	want := `a\x1b[8m\nb\r\tc\u202ed\u200be\u2028\x9b\u009b\x7f "q" \ ä€😀 — ` + "\ufffd."
	if got := escaped(in); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
}

// The JSON says the same text, in characters that print.
func TestPlainJSON(t *testing.T) {
	in := "a\x1b\nb\u202ec\u009bd\x7fe\U000e0001f \"ä😀"
	var out bytes.Buffer
	enc := json.NewEncoder(plainJSON{&out})
	enc.SetIndent("", "  ")
	if err := enc.Encode([]string{in}); err != nil {
		t.Fatal(err)
	}
	noSteering(t, out.String())
	var back []string
	if err := json.Unmarshal(out.Bytes(), &back); err != nil || back[0] != in {
		t.Errorf("%v: %q, want %q", err, back, in)
	}
}

// The log for a person at a terminal: no line and no mark of the project's.
func TestSimOnlyConsoleLog(t *testing.T) {
	const env = "NAUT_TEST_SIM_CONSOLE"
	if os.Getenv(env) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSimOnlyConsoleLog$")
		cmd.Env = append(os.Environ(), env+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	var out bytes.Buffer
	say := func() string {
		out.Reset()
		slog.New(newConsoleHandler(&out, func() int { return 0 })).Warn("m\nfake\u202e", "k", "v\u202e", "n", 1)
		return out.String()
	}
	if s := say(); !strings.HasSuffix(s, " WARN m fake\u202e k=v\u202e n=1\n") {
		t.Errorf("outside sim-only: %q", s)
	}
	if _, err := project.EnterSimOnly(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if s := say(); !strings.HasSuffix(s, ` WARN m\nfake\u202e k="v\u202e" n=1`+"\n") {
		t.Errorf("in sim-only: %q", s)
	}
}

// On a terminal the banner is broken into lines, and none of them starts with
// what the project chose: not at a " — " of its own, nor at a space.
func TestSimOnlyBannerLinesAreNauts(t *testing.T) {
	const env = "NAUT_TEST_SIM_BANNER"
	if os.Getenv(env) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSimOnlyBannerLinesAreNauts$")
		cmd.Env = append(os.Environ(), env+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	if _, err := project.EnterSimOnly(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := wrapBanner([]string{"a\nb", "c\u202e"}, 0); got != `a\nb — c\u202e` {
		t.Fatalf("a part with a line end: %q", got)
	}
	const says = ` — sim-only: OFF, "real I/O \\" is live — y`
	for _, pad := range []int{0, 1, 7, 30, 60, 90} {
		name := strings.Repeat("x", pad) + says
		sched := runtime.ScanStats{Sched: runtime.SchedStats{Priority: 1, Error: "no"}, Tasks: []runtime.TaskStats{
			{Name: name, Sched: runtime.SchedStats{Priority: 1, Error: "no"}},
			{Name: name, Sched: runtime.SchedStats{Error: "no"}},
		}}
		for width := 10; width <= 200; width++ {
			parts := []string{"nautilus · " + quotedInSim(name), hmiBanner(&project.Project{HMIDir: name}, "localhost:8080", "", io.Discard)}
			parts = append(append(parts, simBanner("192.0.2.1:8080", true)...), schedBanner(sched)...)
			got := wrapBanner(append(parts, "Ctrl+C to stop"), width)
			for _, l := range strings.Split(got, "\n")[1:] {
				for quoted := range strings.SplitSeq(l, quotedInSim(name)) { // what is left is naut's
					if strings.Contains(quoted, "OFF") || strings.Contains(quoted, "live") {
						t.Fatalf("width %d: a name is broken in the line %q of\n%s", width, l, got)
					}
				}
				if strings.HasPrefix(l, `  "`) {
					t.Fatalf("width %d: a line starts with a name:\n%s", width, got)
				}
			}
			if n := strings.Count(got, quotedInSim(name)); n != 4 {
				t.Fatalf("width %d: %d of 4 names are whole in\n%s", width, n, got)
			}
		}
		if got := wrapBanner([]string{"nautilus · " + quotedInSim(name), "sim-only: simulated I/O"}, 40); !strings.HasSuffix(got, "\n  sim-only: simulated I/O") {
			t.Fatalf("naut's own part has no line:\n%s", got)
		}
	}
}

// Whatever naut run and naut check can get to prints through the helpers that
// escape. Which functions those are is read from the source, by name alone, so
// a method of another command that has the same name counts too.
func TestSimOnlyPrintsThroughTheHelpers(t *testing.T) {
	allowed := map[string]string{
		"plainout.go fprintln":                            "the helper",
		"plainout.go fprintf":                             "the helper",
		`runcmd.go fmt.Fprint(os.Stderr, "naut run: "+s)`: "the certificate's notice: TLS is the starter's",
		"runcmd.go fmt.Fprint(os.Stderr, msg)":            "authNotice, fixed text",
		"runcmd.go fmt.Fprint(os.Stderr, listenNotice(":   "fixed text and the starter's address",
		"runcmd.go fmt.Println(wrapBanner(":               "escapes by itself",
		// Other commands' own.
		"deploy.go root": "", "deploy.go run": "", "deployxfer.go Read": "", "devicesupdate.go report": "", "histcmd.go report": "",
		"logixaudit.go resolve": "", "opcuaclient.go dial": "", "siemens_deploy.go say": "",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset, src := token.NewFileSet(), map[string]string{}
	funcs, methods := map[string][]*ast.FuncDecl{}, map[string][]*ast.FuncDecl{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, b, 0)
		if err != nil {
			t.Fatal(err)
		}
		src[name] = string(b)
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil && fn.Recv == nil {
				funcs[fn.Name.Name] = append(funcs[fn.Name.Name], fn)
			} else if ok && fn.Body != nil {
				methods[fn.Name.Name] = append(methods[fn.Name.Name], fn)
			}
		}
	}
	var todo []*ast.FuncDecl
	seen, used := map[*ast.FuncDecl]bool{}, map[string]bool{}
	reach := func(fns []*ast.FuncDecl) {
		for _, fn := range fns {
			if !seen[fn] {
				seen[fn] = true
				todo = append(todo, fn)
			}
		}
	}
	reach(funcs["runRun"])
	reach(funcs["runCheck"])
	for len(todo) > 0 {
		fn := todo[0]
		todo = todo[1:]
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				reach(funcs[n.Name])
			case *ast.SelectorExpr:
				reach(methods[n.Sel.Name])
			case *ast.CallExpr:
				at := fset.Position(n.Pos())
				call := src[at.Filename][at.Offset:fset.Position(n.End()).Offset]
				if !regexp.MustCompile(`^fmt\.(Fp|P)rint(ln|f)?\(`).MatchString(call) || strings.HasPrefix(call[strings.Index(call, "("):], "(&") {
					return true // not a print, or one into a buffer
				}
				for a := range allowed {
					if a == at.Filename+" "+fn.Name.Name || strings.HasPrefix(at.Filename+" "+call, a) {
						used[a] = true
						return true
					}
				}
				t.Errorf("%s:%d (%s) prints past fprintln and fprintf (plainout.go): %s", at.Filename, at.Line, fn.Name.Name, call)
			}
			return true
		})
	}
	if len(seen) < 300 {
		t.Errorf("only %d functions are reached from naut run and naut check", len(seen))
	}
	for a := range allowed {
		if !used[a] {
			t.Errorf("%q is allowed and not there", a)
		}
	}
}

// lockedText is what a process that still runs has written, raw.
type lockedText struct {
	mu sync.Mutex
	b  []byte
}

func (l *lockedText) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b = append(l.b, b...)
	return len(b), nil
}

func (l *lockedText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}

var controls = regexp.MustCompile(`[\x00-\x08\x0b-\x1f\x7f\x{80}-\x{9f}]`)

func noControls(t *testing.T, s string) {
	t.Helper()
	if at := controls.FindStringIndex(s); at != nil {
		t.Errorf("a control character reaches the terminal: %q", s[max(0, at[0]-60):min(len(s), at[1]+60)])
	}
}

// noSteering is noControls, and none of the marks that turn a line around.
func noSteering(t *testing.T, s string) {
	t.Helper()
	noControls(t, s)
	if i := strings.IndexFunc(s, func(r rune) bool { return r != '\n' && r != '\t' && !strconv.IsPrint(r) }); i >= 0 {
		t.Errorf("%q reaches the terminal", s[max(0, i-60):min(len(s), i+20)])
	}
	if regexp.MustCompile(`(?mi)^\s*FAKE`).MatchString(s) {
		t.Errorf("a line of the project's own:\n%s", s)
	}
}

// What a project calls things cannot steer the terminal of whoever runs it.
func TestSimOnlyNamesCannotSteerTheTerminal(t *testing.T) {
	const esc = `\e[2K\r\a\e]52;c;eA==\a\x7f\x9b8m\nFAKE \u202e`
	box := t.TempDir()
	proj, bad := filepath.Join(box, "proj"), filepath.Join(box, "bad")
	yaml := func(name, driver, tag string) string {
		return "name: \"nm" + name + "end\"\n" + simYAML + "  - {name: \"tg" + tag + "end\", role: input, type: REAL, init: 1.0}\n" +
			"drivers: [{type: modbus, name: \"dr" + driver + "end\", host: 192.0.2.1}]\n"
	}
	simTree(t, proj, map[string]string{"p.st": simST, "nautilus.yaml": yaml(esc, esc, "")})
	simTree(t, bad, map[string]string{"p.st": simST, "nautilus.yaml": strings.Replace(yaml("", "", esc), "end\", role: input, type: REAL", "end\", role: input, type: NOPE", 1)})

	var out, errOut *lockedText
	start := func(args ...string) {
		out, errOut = &lockedText{}, &lockedText{}
		cmd := exec.Command(os.Args[0], "-test.run=^TestSimOnlyChild$")
		cmd.Env = append(os.Environ(), simArgsEnv+"="+string(mustJSON(args)), "NAUTILUS_ADDR=127.0.0.1:0")
		cmd.Dir = box // a plain run keeps its journal where it is started
		cmd.Stdout, cmd.Stderr = out, errOut
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(time.Minute); !strings.Contains(out.String(), "Ctrl+C") && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Fatalf("naut %v: %v\n%q", args, err, errOut.String())
		}
	}
	raw := "\x1b[2K"

	start("run", "--sim-only", proj)
	noSteering(t, out.String()+errOut.String())
	if s := out.String(); !strings.Contains(s, `nautilus · "nm\x1b[2K`) || !strings.Contains(s, `end" — `) || !strings.Contains(s, "sim-only: simulated I/O") {
		t.Errorf("the banner: %q", s)
	}
	if s := errOut.String(); !strings.Contains(s, `sim-only: driver "dr\x1b[2K`) {
		t.Errorf("the list: %q", s)
	}

	for _, dir := range []string{proj, bad} {
		for _, args := range [][]string{{"check", "--sim-only", dir}, {"check", "--json", "--sim-only", dir}} {
			r := nautIn(t, box, nil, args...)
			noSteering(t, r.out+r.errOut)
			if want := map[string]string{proj: "dr", bad: "tg"}[dir]; !strings.Contains(r.out+r.errOut, want+`\u001b[2K`) && !strings.Contains(r.out+r.errOut, want+`\x1b[2K`) {
				t.Errorf("%v does not name %s: the case shows nothing\n%s%s", args, want, r.out, r.errOut)
			}
		}
	}

	// What names a file, what the manifest reader quotes, a link's own name.
	const mark = "x\nFAKE \u202e\x1b[2K"
	for what, files := range map[string]map[string]string{
		"a program":       {"nautilus.yaml": strings.Replace(simYAML, "p.st", `"x\nFAKE \u202e\e[2K.st"`, 1)},
		"a value":         {"nautilus.yaml": simYAML + "  - {name: t, role: input, type: \"x\\nFAKE \\u202e\\e[2K\"}\n"},
		"a key":           {"nautilus.yaml": simYAML + "\"x\\nFAKE \\u202e\\e[2K\": 1\n"},
		"a link":          {"nautilus.yaml": simYAML, mark: "->" + box},
		"a service token": {"nautilus.yaml": simYAML + "auth: {service-tokens: {\"x\\nFAKE \\u202e\\e[2K\": viewer}}\n"},
	} {
		dir := filepath.Join(box, "named", strings.ReplaceAll(what, " ", "-"))
		link := files[mark]
		delete(files, mark)
		files["p.st"] = simST
		simTree(t, dir, files)
		if link != "" {
			if err := os.Symlink(strings.TrimPrefix(link, "->"), filepath.Join(dir, mark)); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{{"run", "--sim-only", dir}, {"check", "--sim-only", dir}, {"check", "--json", "--sim-only", dir}} {
			r := nautIn(t, box, nil, args...)
			noSteering(t, r.out+r.errOut)
			if r.code == 0 || !strings.Contains(strings.ToLower(r.out+r.errOut), `\nfake`) {
				t.Errorf("%s, %v: exit %d, and the name is not in it: the case shows nothing\n%s%s", what, args[:2], r.code, r.out, r.errOut)
			}
		}
	}

	// A plain run prints what it is given, as before.
	plain := filepath.Join(box, "plain")
	simTree(t, plain, map[string]string{"p.st": simST, "nautilus.yaml": "name: \"nm" + esc + "end\"\n" + simYAML})
	start("run", plain)
	if !strings.Contains(out.String(), raw) {
		t.Errorf("a plain run: %q", out.String())
	}
}

// In sim-only both streams are filtered, and what is on its way when naut ends
// still arrives, however slowly it is read.
func TestSimOnlyStreams(t *testing.T) {
	dir := t.TempDir()
	simTree(t, dir, map[string]string{"p.st": simST, "nautilus.yaml": simYAML})
	const links = 3000
	for i := range links {
		if err := os.Symlink("/", filepath.Join(dir, fmt.Sprintf("a-link-with-a-long-name-that-leads-out-of-the-project-%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	for cmdName, last := range map[string]string{"run": "leads out of itself\n", "check": fmt.Sprintf("%d with errors\n", links)} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSimOnlyChild$")
		cmd.Env = append(os.Environ(), simArgsEnv+"="+string(mustJSON([]string{cmdName, "--sim-only", dir})), simStreamsEnv+"=1")
		var out, probe bytes.Buffer
		both := &slowly{w: &out}
		cmd.Stdout, cmd.Stderr = both, both
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.ExtraFiles = []*os.File{w}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		w.Close()
		_, _ = probe.ReadFrom(r)
		_ = cmd.Wait()
		if s := out.String(); !strings.HasSuffix(s, last) || strings.Count(s, "a-link-with") < links {
			t.Errorf("%s: %d links said, ends in %q", cmdName, strings.Count(s, "a-link-with"), s[max(0, len(s)-90):])
		}
		if want := "filtered true\n"; probe.String() != want {
			t.Errorf("%s: %q, want %q", cmdName, probe.String(), want)
		}
	}
}
