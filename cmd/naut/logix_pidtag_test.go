package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// pidTagL5X is the writer's own export of a PID, with the instance moved to
// controller scope (KP 2.5, SP 40, CV 7.5) and, when show is not "", a second program
// beside it: main and show are their routines' one ST line.
func pidTagL5X(t *testing.T, main, show string) string {
	t.Helper()
	doc, diags, err := writer.WriteProgram("main.st",
		"PROGRAM Main\nVAR c : PID; PV : REAL; END_VAR\nc(PV := PV, SP := 50.0);\nEND_PROGRAM\n",
		writer.Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	x := string(doc)
	tag := regexp.MustCompile(`(?s)<Tag Name="c" .*?</Tag>\n`).FindString(x)
	call := regexp.MustCompile(`NT_PID\(c,.*?\);`).FindString(x)
	if tag == "" || call == "" || !strings.Contains(x, "<Tags/>") {
		t.Fatalf("the writer's export has another shape:\n%s", x)
	}
	x = strings.Replace(x, tag, "", 1)
	tag = strings.Replace(tag, `Name="KP" DataType="REAL" Radix="Float" Value="0.0"`, `Name="KP" DataType="REAL" Radix="Float" Value="2.5"`, 1)
	tag = strings.Replace(tag, `Name="SP" DataType="REAL" Radix="Float" Value="0.0"`, `Name="SP" DataType="REAL" Radix="Float" Value="40.0"`, 1)
	tag = strings.Replace(tag, `Name="CV" DataType="REAL" Radix="Float" Value="0.0"`, `Name="CV" DataType="REAL" Radix="Float" Value="7.5"`, 1)
	x = strings.Replace(x, "<Tags/>", "<Tags>\n"+tag+`<Tag Name="Out" TagType="Base" DataType="REAL" Radix="Float" Constant="false" ExternalAccess="Read/Write"/>`+"\n</Tags>", 1)
	x = strings.Replace(x, call, strings.ReplaceAll(main, "CALL", call), 1)
	if show == "" {
		return x
	}
	x = strings.Replace(x, "</Programs>", `<Program Name="Show" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="MainRoutine" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[`+show+`]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
</Programs>`, 1)
	return strings.Replace(x, `<ScheduledProgram Name="Main"/>`, `<ScheduledProgram Name="Main"/>`+"\n"+`<ScheduledProgram Name="Show"/>`, 1)
}

// A controller-scoped NT_PID no program declares is typed PID in the tag
// file: NT_PID is no type of the project's, so it did not load.
func TestLogixImportTypesAControllerScopedPID(t *testing.T) {
	imported := func(t *testing.T, main, show string) (dir, proj, out string) {
		dir = t.TempDir()
		src := filepath.Join(dir, "C.L5X")
		if err := os.WriteFile(src, []byte(pidTagL5X(t, main, show)), 0o644); err != nil {
			t.Fatal(err)
		}
		proj = filepath.Join(dir, "c")
		out, code := capture(t, func() int { return runLogix([]string{"import", "--verbose", "--project", proj, src}) })
		if code != 0 {
			t.Fatalf("import: exit %d\n%s", code, out)
		}
		tags, err := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`name: c, role: state, type: PID, init: \{[^}]*KP: 2\.5`).Match(tags) {
			t.Errorf("tag file:\n%s", tags)
		}
		return dir, proj, out
	}

	// Two programs share it: refused as any shared Add-On Instruction
	// instance is, and for no other reason.
	t.Run("shared", func(t *testing.T) {
		_, proj, out := imported(t, "CALL", "Out := c.CV;")
		for _, want := range []string{"Main/MainRoutine: shared-instance: c is", "Show/MainRoutine: shared-instance: c is"} {
			if !strings.Contains(out, want) {
				t.Errorf("the import does not say %q:\n%s", want, out)
			}
		}
		out, code := capture(t, func() int { return runCheck([]string{proj}) })
		if code == 0 || strings.Contains(out, "unknown type") || strings.Contains(out, "NT_PID") {
			t.Errorf("check: exit %d\n%s", code, out)
		}
	})

	// One no program names loads, and is written back with its data.
	t.Run("unnamed", func(t *testing.T) {
		dir, proj, _ := imported(t, "PV := PV;", "")
		if out, code := capture(t, func() int { return runCheck([]string{proj}) }); code != 0 {
			t.Fatalf("check: exit %d\n%s", code, out)
		}
		back := filepath.Join(dir, "back.L5X")
		if out, code := capture(t, func() int {
			return runLogix([]string{"write", "-o", back, filepath.Join(proj, "Main.st")})
		}); code != 0 {
			t.Fatalf("write: exit %d\n%s", code, out)
		}
		doc, err := os.ReadFile(back)
		if err != nil {
			t.Fatal(err)
		}
		tag := regexp.MustCompile(`(?s)<Tag Name="c" .*?</Tag>`)
		was, now := tag.FindString(pidTagL5X(t, "PV := PV;", "")), tag.FindString(string(doc))
		if was != now {
			t.Errorf("c was:\n%s\nwritten back as:\n%s", was, now)
		}
		// CV is an output the logic writes: its stored value goes back too.
		if out, code := capture(t, func() int {
			return runLogix([]string{"diff", "--project", proj, filepath.Join(dir, "C.L5X")})
		}); code != 0 {
			t.Errorf("diff: exit %d\n%s", code, out)
		}
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		if a := f.Controller.AOIs; len(a) != 1 || !writer.IsPIDTwin(a[0]) {
			t.Errorf("the write back does not define NT_PID: %d definitions", len(a))
		}
	})
}

// An instance called every scan starts at the export's outputs too, though
// its body rewrites them: import and write change nothing (CV 7.5).
func TestLogixRoundTripKeepsACalledInstancesOutputs(t *testing.T) {
	doc, diags, err := writer.WriteProgram("main.st",
		"PROGRAM Main\nVAR c : PID; PV : REAL; END_VAR\nc(PV := PV, SP := 50.0);\nEND_PROGRAM\n",
		writer.Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	const zero, stored = `Name="CV" DataType="REAL" Radix="Float" Value="0.0"`, `Name="CV" DataType="REAL" Radix="Float" Value="7.5"`
	x := strings.Replace(string(doc), zero, stored, 1)
	if x == string(doc) {
		t.Fatalf("no stored CV to set:\n%s", x)
	}
	dir := t.TempDir()
	src, proj := filepath.Join(dir, "C.L5X"), filepath.Join(dir, "c")
	if err := os.WriteFile(src, []byte(x), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return runLogix([]string{"import", "--project", proj, src}) }); code != 0 {
		t.Fatalf("import: exit %d\n%s", code, out)
	}
	if out, code := capture(t, func() int { return runLogix([]string{"diff", "--project", proj, src}) }); code != 0 {
		t.Errorf("diff: exit %d\n%s", code, out)
	}
}
