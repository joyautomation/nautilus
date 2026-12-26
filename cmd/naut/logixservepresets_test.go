package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
)

// The presets serve watches are the source's, each with what logix-base.json
// says the controller held, and a pull of the controller's tune makes the
// project's value the controller's: the watch then has nothing to tell.
func TestServePresetsOfAProject(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	was := builtTimerFill(t, timerFillSrc)
	dir := filepath.Join(t.TempDir(), "line")
	if p, code := pullFrom(t, dir, was); code != 0 {
		t.Fatalf("fresh pull: exit %d %+v", code, p)
	}
	presets := servePresets(dir)
	one := func(t *testing.T) facade.Preset {
		t.Helper()
		ps, err := presets()
		if err != nil || len(ps) != 1 {
			t.Fatalf("presets %+v, %v; want Fill.d.PRE alone", ps, err)
		}
		return ps[0]
	}
	if p := one(t); p.Name != "Fill.d.PRE" || p.Scope != "Fill" || p.Tag != "d" || p.Element != "" || p.Project != "2000" || len(p.Held) != 0 {
		t.Fatalf("got %+v", p)
	}
	b := deploy.NewBase()
	b.Controller = "Line"
	b.Settings["Fill.d.PRE"] = "2000"
	b.SentSettings["Fill.d.PRE"] = "1500"
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(dir, deploy.BaseName))
	if p := one(t); strings.Join(p.Held, ",") != "1500,2000" {
		t.Fatalf("held %v, want what the last write sent and what was recorded", p.Held)
	}
	// An edit of the source not deployed: its value, the record as it was.
	src := filepath.Join(dir, "Fill.ld")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte(strings.Replace(string(raw), "T#2S", "T#9S", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	touch(t, src)
	if p := one(t); p.Project != "9000" || strings.Join(p.Held, ",") != "1500,2000" {
		t.Fatalf("after the edit: %+v", p)
	}
	// The pull of an operator's tune, as the notice's Update runs it.
	if err := os.WriteFile(src, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if p, code := pullFrom(t, dir, tuned(t, was)); code != 0 || p.verdict("Fill.ld") != "TAKEN" {
		t.Fatalf("pull of the tune: exit %d %+v", code, p)
	}
	touch(t, src)
	if p := one(t); p.Project != "7000" {
		t.Fatalf("after the pull the project says %s, want the controller's 7000", p.Project)
	}
}

// Presets that do not read are an error: serve keeps its last word.
func TestServePresetsOfASourceThatDoesNotBuild(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	dir := filepath.Join(t.TempDir(), "line")
	if p, code := pullFrom(t, dir, builtTimerFill(t, timerFillSrc)); code != 0 {
		t.Fatalf("fresh pull: exit %d %+v", code, p)
	}
	if err := os.WriteFile(filepath.Join(dir, "Fill.ld"), []byte("PROGRAM Fill\n  RUNG r Start d:TON(PT := ) ( Done )\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ps, err := statedPresets(dir); err == nil {
		t.Fatalf("a source that does not build gave %+v", ps)
	}
}

// touch moves a file's time on, as a later save would.
func touch(t *testing.T, path string) {
	t.Helper()
	at := time.Now().Add(time.Duration(time.Now().UnixNano()%1000+1) * time.Second)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// A pull that takes a routine names the presets it takes, and, when the
// controller changed more than its presets, the rungs besides: the preset
// question says its pull takes logic too, and the report lists both.
func TestLogixPullSaysThePresetsItTakes(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	was := builtTimerFill(t, timerFillSrc)
	for _, c := range []struct {
		name, doc string
		logic     bool
	}{
		{"presets only", tuned(t, was), false},
		{"presets and a rung", tuned(t, builtTimerFill(t, timerFillEdited)), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "line")
			if p, code := pullFrom(t, dir, was); code != 0 {
				t.Fatalf("fresh pull: exit %d %+v", code, p)
			}
			p, code := pullFrom(t, dir, c.doc)
			if code != 0 || p.verdict("Fill.ld") != "TAKEN" {
				t.Fatalf("exit %d %+v", code, p)
			}
			var details []string
			for _, it := range p.Items {
				if it.Name == "Fill.ld" {
					details = it.Details
				}
			}
			says := strings.Join(details, "\n")
			if !strings.Contains(says, "preset Fill.d.PRE: 7000 on the controller, 2000 in the project") {
				t.Errorf("the preset is not named:\n%s", says)
			}
			if logic := strings.Contains(says, "and its logic, besides the presets:\nrung r2 takes"); logic != c.logic {
				t.Errorf("logic named %v, want %v:\n%s", logic, c.logic, says)
			}
		})
	}
}

// A project of one routine that was imported and never deployed has no
// logix-base.json. The pull of an operator's tune writes one: the
// controller's value is then recorded, so a later edit of that preset in the
// source is the project's, not shown as the controller's (review of #2182).
func TestLogixPullOfATuneRecordsThePreset(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	was := builtTimerFill(t, timerFillSrc)
	dir := filepath.Join(t.TempDir(), "line")
	if p, code := pullFrom(t, dir, was); code != 0 {
		t.Fatalf("fresh pull: exit %d %+v", code, p)
	}
	if b, err := deploy.ReadBase(dir); err != nil || b != nil {
		t.Fatalf("a fresh import of one routine has a base: %+v %v", b, err)
	}
	p, code := pullFrom(t, dir, tuned(t, was))
	if code != 0 || p.verdict("Fill.ld") != "TAKEN" {
		t.Fatalf("pull of the tune: exit %d %+v", code, p)
	}
	if !slices.Contains(p.Written, deploy.BaseName) {
		t.Errorf("the pull does not say it wrote %s: %v", deploy.BaseName, p.Written)
	}
	b, err := deploy.ReadBase(dir)
	if err != nil || b == nil {
		t.Fatalf("no base after the pull: %v", err)
	}
	if b.Controller == "" {
		t.Errorf("the base names no controller: %+v", b)
	}
	ps, err := statedPresets(dir)
	if err != nil || len(ps) != 1 || ps[0].Project != "7000" || !slices.Contains(ps[0].Held, "7000") {
		t.Fatalf("presets %+v, %v; want Fill.d.PRE at 7000, held at 7000", ps, err)
	}
}

// withMixTask is a built Fill upload with a second program, Mix, in its
// own periodic task: an import of it records no programs and has more than
// one task.
func withMixTask(t *testing.T, doc string) string {
	t.Helper()
	mix := `<Program Name="Mix" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="MainRoutine" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[NOP();]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</Program>
</Programs>`
	task := `</Task>
<Task Name="MixTask" Type="PERIODIC" Rate="100" Priority="9" Watchdog="500" DisableUpdateOutputs="false" InhibitTask="false">
<ScheduledPrograms>
<ScheduledProgram Name="Mix"/>
</ScheduledPrograms>
</Task>
</Tasks>`
	out := strings.Replace(strings.Replace(doc, "</Programs>", mix, 1), "</Task>\n</Tasks>", task, 1)
	if strings.Count(out, "<Task ") != 2 || strings.Count(out, "<Program ") != 2 {
		t.Fatal("the build has no place for a second program and task")
	}
	return out
}

// A project whose programs run in two tasks records no programs, and a
// pull cannot make it a base: a pull that takes a file says nothing about
// logix-base.json and writes none (re-check of #2182).
func TestLogixPullOfTwoTasksWritesNoBase(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	was := withMixTask(t, builtTimerFill(t, timerFillSrc))
	dir := filepath.Join(t.TempDir(), "line")
	if p, code := pullFrom(t, dir, was); code != 0 {
		t.Fatalf("fresh pull: exit %d %+v", code, p)
	}
	if recordsPrograms(dir) {
		t.Fatal("the import records its programs: not the shape this is about")
	}
	p, code := pullFrom(t, dir, tuned(t, was))
	taken := false
	for _, it := range p.Items {
		taken = taken || it.Verdict == "TAKEN"
	}
	if code != 0 || !taken {
		t.Fatalf("pull of the tune: exit %d, nothing taken: %+v", code, p)
	}
	if len(p.Warnings) != 0 {
		t.Errorf("warnings: %q", p.Warnings)
	}
	if slices.Contains(p.Written, deploy.BaseName) {
		t.Errorf("says it wrote %s: %v", deploy.BaseName, p.Written)
	}
	if _, err := os.Stat(filepath.Join(dir, deploy.BaseName)); !os.IsNotExist(err) {
		t.Errorf("%s: %v, want none", deploy.BaseName, err)
	}
}

// A project that records its Logix programs, with ladder, ST and more
// routines in one program: its ladder timer's preset is watched.
func TestServePresetsOfARecordedProject(t *testing.T) {
	proj := lineProject(t, splitUpload(t))
	if !recordsPrograms(proj) {
		t.Fatal("not a recorded project")
	}
	ps, err := statedPresets(proj)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range ps {
		names = append(names, p.Name+"="+p.Project)
	}
	if !slices.Contains(names, "Line.T1.PRE=5000") {
		t.Errorf("presets %v, want Line.T1.PRE=5000 among them", names)
	}
}
