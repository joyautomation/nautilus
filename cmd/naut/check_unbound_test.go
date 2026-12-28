package main

import (
	"strings"
	"testing"
)

// A tag a writable list opens to an outside writer is used (#2188).
func TestCheckCountsWritableListsAsUses(t *testing.T) {
	files := func(lists string) map[string]string {
		return map[string]string{
			"nautilus.yaml": "tasks:\n  - program: program.st\n" + lists + `
tags:
  - { name: Out, role: output, type: REAL }
  - { name: Cmd, role: output, type: REAL }
  - { name: P101, role: setpoint, type: Drive }
  - { name: Counts, role: setpoint, type: "ARRAY[1..3] OF DINT" }
  - { name: Dead, role: output, type: REAL }
`,
			"types.st":   `TYPE Drive : STRUCT Speed : REAL; Amps : REAL; END_STRUCT END_TYPE`,
			"program.st": "PROGRAM Main\nOut := 1.0;\nEND_PROGRAM\n",
		}
	}
	unbound := func(out string) (names []string) {
		for _, n := range []string{"Cmd", "P101", "Counts", "Dead"} {
			if strings.Contains(out, `"`+n+`", which no program binds`) {
				names = append(names, n)
			}
		}
		return names
	}
	for _, c := range []struct{ lists, want string }{
		{"", "Cmd P101 Counts Dead"},
		{`opcua: { writable: [Cmd, P101.Speed, "Counts[2]"] }`, "Dead"},
		// A command never writes an array's element.
		{`sparkplug: { broker: "tcp://192.0.2.1:1883", group-id: g, writable: [Cmd, P101.Speed, "Counts[2]"] }`, "Counts Dead"},
		// A member pattern opens no tag without that member.
		{`opcua: { writable: ["*.Speed"] }`, "Cmd Counts Dead"},
	} {
		out, code := checkIn(t, files(c.lists))
		if got := strings.Join(unbound(out), " "); code != 0 || got != c.want {
			t.Errorf("%s: exit %d, unbound %q, want %q:\n%s", c.lists, code, got, c.want, out)
		}
	}
}

// An @allow pragma on a tag's entry silences that tag alone, with the
// reason rule an @allow has elsewhere (#2188).
func TestCheckAllowOnATagEntry(t *testing.T) {
	out, code := checkIn(t, map[string]string{
		"nautilus.yaml": `tasks:
  - program: program.st
tag-files: [more.yaml]
tags:
  # (* @allow tags/declared-unbound: the SCADA writes it *)
  - { name: Above, role: output, type: REAL }
  - { name: Beside, role: output, type: REAL } # (* @allow tags/declared-unbound: written over the API *)
  # (* @allow tags/declared-unbound:
  #    a reason on two lines *)
  - name: Block
    role: output
    type: REAL
  - name: Inside
    role: output # (* @allow tags/declared-unbound: kept for the old HMI *)
    type: REAL
  - { name: Bare, role: output, type: REAL } # (* @allow tags/declared-unbound *)
  - { name: Wrong, role: output, type: REAL } # (* @allow tags/alias-undelivered: not this one *)
  - { name: Dead, role: output, type: REAL }
  # - { name: Old, role: output, type: REAL } # (* @allow tags/declared-unbound: r *)
  - { name: AfterOld, role: output, type: REAL }
  # # (* @allow tags/declared-unbound: r *)
  # - name: Older
  #   role: output # (* @allow tags/declared-unbound: r *)
  - { name: AfterOlder, role: output, type: REAL }
  # (* @allow tags/declared-unbound: r *)
  # - { name: Gone, role: output, type: REAL }
  - { name: AfterGone, role: output, type: REAL }
  # - { name: Gone2, role: output, type: REAL }
  # (* @allow tags/declared-unbound: its own, below a disabled entry *)
  - { name: Kept, role: output, type: REAL }
`,
		"more.yaml":  "- { name: Filed, role: output, type: REAL } # (* @allow tags/declared-unbound: from the tag file *)\n- { name: Loose, role: output, type: REAL }\n",
		"program.st": "PROGRAM Main\nEND_PROGRAM\n",
	})
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, n := range []string{"Above", "Beside", "Block", "Inside", "Bare", "Filed", "Kept"} {
		if strings.Contains(out, `"`+n+`", which no program binds`) {
			t.Errorf("%s still warns:\n%s", n, out)
		}
	}
	for _, n := range []string{"Wrong", "Dead", "Loose", "AfterOld", "AfterOlder", "AfterGone"} {
		if !strings.Contains(out, `"`+n+`", which no program binds`) {
			t.Errorf("%s does not warn:\n%s", n, out)
		}
	}
	if strings.Count(out, "gives no reason") != 1 || strings.Count(out, "switches nothing off") != 1 {
		t.Errorf("want one no-reason and one switches-nothing-off warning:\n%s", out)
	}
}
