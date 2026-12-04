package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

// #1693: ack-on-start holds nothing unless a program reads
// __SubstitutesUnacked, and the shipped bin-fill example must read it.
func TestCheckWarnsWhenAckOnStartHasNoReader(t *testing.T) {
	const gate = " AND NOT __SubstitutesUnacked"
	const rule = "{ match: Plugged, substitute: false, max: 30m, ack-on-start: true }"
	edit := func(t *testing.T, dir, file, from, to string) {
		t.Helper()
		p := filepath.Join(dir, file)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), from) {
			t.Fatalf("%s lacks %q", file, from)
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(raw), from, to, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name string
		edit func(t *testing.T, dir string)
		warn bool
	}{
		{"shipped: the start is gated", func(t *testing.T, dir string) {}, false},
		{"no program reads it", func(t *testing.T, dir string) { edit(t, dir, "fill.st", gate, "") }, true},
		{"ack-on-start through defaults", func(t *testing.T, dir string) {
			edit(t, dir, "fill.st", gate, "")
			edit(t, dir, "nautilus.yaml", rule, "{ match: Plugged, substitute: false, max: 30m }")
			edit(t, dir, "nautilus.yaml", "substitutes:\n", "substitutes:\n  defaults: { ack-on-start: true }\n")
		}, true},
		{"no ack-on-start, no reader", func(t *testing.T) func(*testing.T, string) {
			return func(t *testing.T, dir string) {
				edit(t, dir, "fill.st", gate, "")
				edit(t, dir, "nautilus.yaml", "ack-on-start: true", "ack-on-start: false")
			}
		}(t), false},
		{"@allow without a reason does not silence it", func(t *testing.T, dir string) {
			edit(t, dir, "fill.st", gate, "")
			edit(t, dir, "fill.st", "PROGRAM Fill\n", "PROGRAM Fill\n(* @allow substitutes/ack-unread *)\n")
		}, true},
		{"a reason without a colon silences it too", func(t *testing.T, dir string) {
			edit(t, dir, "fill.st", gate, "")
			edit(t, dir, "fill.st", "PROGRAM Fill\n", "PROGRAM Fill\n(* @allow substitutes/ack-unread an operator waits at the panel *)\n")
		}, false},
		{"silenced with @allow and a reason", func(t *testing.T, dir string) {
			edit(t, dir, "fill.st", gate, "")
			edit(t, dir, "fill.st", "PROGRAM Fill\n", "PROGRAM Fill\n(* @allow substitutes/ack-unread: an operator waits at the panel *)\n")
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.CopyFS(dir, os.DirFS("../../examples/bin-fill")); err != nil {
				t.Fatal(err)
			}
			c.edit(t, dir)
			out, code := capture(t, func() int { return runCheck([]string{dir}) })
			if code != 0 {
				t.Fatalf("check failed (%d):\n%s", code, out)
			}
			if got := strings.Contains(out, "substitutes/ack-unread"); got != c.warn {
				t.Errorf("warned = %v, want %v:\n%s", got, c.warn, out)
			}
		})
	}
}

// The runtime's substitute tags are for the checker and the editor
// (WithSubstituteCompanions); the vendor exports build controller tags from
// TagDefs, and Logix refuses a name with consecutive underscores.
func TestSubstituteCompanionsStayOutOfControllerTags(t *testing.T) {
	m, err := project.ReadManifest(os.DirFS("../../examples/bin-fill"), "")
	if err != nil {
		t.Fatal(err)
	}
	defs, err := project.TagDefs(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if strings.HasPrefix(d.Name, "__") || strings.HasSuffix(d.Name, "__Substituted") {
			t.Errorf("TagDefs carries the runtime's %s", d.Name)
		}
	}
	if types, err := logixTagTypes(m); err == nil {
		for n := range types {
			if strings.Contains(n, "__") {
				t.Errorf("logixTagTypes carries %s", n)
			}
		}
	}
	with := project.WithSubstituteCompanions(m, defs)
	for _, want := range []string{"__SubstitutesUnacked", "__Substitute_Expired", "__Substitute_Fault", "Plugged__Substituted"} {
		found := false
		for _, d := range with {
			found = found || d.Name == want
		}
		if !found {
			t.Errorf("WithSubstituteCompanions lacks %s", want)
		}
	}
}
