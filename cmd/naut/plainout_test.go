//go:build unix

package main

import (
	"bytes"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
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
		for i := range 5000 {
			fmt.Printf("out %d\x1b\n", i)
		}
		fmt.Fprintln(os.Stderr, "err \x1bone")
		log.Print("log \x1btwo")
		slog.Warn("slog \x1bthree")
		flushPlain()
		fmt.Print("last\x07")
		end()
		fmt.Fprintln(os.Stderr, "after the end")
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPlainOutput$")
	cmd.Env = append(os.Environ(), env+"=1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatal(err, errOut.String())
	}
	if s := out.String(); strings.Count(s, "\n") != 5000 || !strings.HasSuffix(s, "out 4999\nlast") {
		t.Errorf("standard output: %d lines, ends in %q", strings.Count(s, "\n"), s[max(0, len(s)-40):])
	}
	said := errOut.String()
	for _, w := range []string{"err one\n", "log two\n", "slog three\n"} {
		if !strings.Contains(said, w) {
			t.Errorf("no %q in %q", w, said)
		}
	}
	if strings.Contains(said, "after the end") {
		t.Error("written past the filter")
	}
	noControls(t, out.String()+said)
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

// What a project calls things cannot steer the terminal of whoever runs it.
func TestSimOnlyNamesCannotSteerTheTerminal(t *testing.T) {
	const esc = `\e[2K\r\a\e]52;c;eA==\a\x7f\x9b8m`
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
	noControls(t, out.String()+errOut.String())
	if s := out.String(); !strings.Contains(s, "nautilus · nm[2K") || !strings.Contains(s, "end — ") || !strings.Contains(s, "sim-only: simulated I/O") {
		t.Errorf("the banner: %q", s)
	}
	if s := errOut.String(); !strings.Contains(s, "sim-only: driver dr[2K") {
		t.Errorf("the list: %q", s)
	}

	for _, dir := range []string{proj, bad} {
		for _, args := range [][]string{{"check", "--sim-only", dir}, {"check", "--json", "--sim-only", dir}} {
			r := nautIn(t, box, nil, args...)
			noControls(t, r.out+r.errOut)
			if want := map[string]string{proj: "dr", bad: "tg"}[dir]; !strings.Contains(r.out+r.errOut, want+"[2K") && !strings.Contains(r.out+r.errOut, want+`\u001b[2K`) && !strings.Contains(r.out+r.errOut, want+`\x1b[2K`) {
				t.Errorf("%v does not name %s: the case shows nothing\n%s%s", args, want, r.out, r.errOut)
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
