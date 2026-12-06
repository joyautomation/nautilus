package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An FBD routine goes to the controller as an online edit only, never
// carries a value, never creates a tag, and is verified sheet by sheet.

// fbdSrc names program Line's tags as the import does (Line_Run is
// program tag Run); Stop is declared and not drawn, so an edit can wire
// it without a new tag.
const fbdSrc = `PROGRAM Line_Main
VAR_EXTERNAL
    Start : BOOL;
    Stop : BOOL;
    Line_Run : BOOL;
END_VAR
VAR
    Dly : TON := (PT := T#2S);
END_VAR
FBD
  NETWORK
  Dly(IN := Start)
  Line_Run := Dly.Q
END_FBD
END_PROGRAM
`

// fbdUploadTags is the controller's tag list the running project is
// written against.
func fbdUploadTags() *writer.UploadTags {
	return writer.UploadTagsOf(&l5x.File{Controller: &l5x.Controller{
		Tags:     []*l5x.Tag{{Name: "Start"}, {Name: "Stop"}},
		Programs: []*l5x.Program{{Name: "Line", Tags: []*l5x.Tag{{Name: "Run"}, {Name: "Dly"}}}},
	}})
}

func fbdTarget() Target {
	return Target{Controller: "Plant", Revision: "38.11", Program: "Line", Routine: "Main", Language: "fbd", CommPath: `AB_ETH-1\1.2.3.4\Backplane\0`}
}

// fbdRunning is what the controller runs: src written with its data, as
// an upload of it reads (its tags, values and the FBD routine).
func fbdRunning(t *testing.T, src string) []byte {
	t.Helper()
	doc, diags, err := writer.WriteRoutine("main.fbd", src, writer.Options{Controller: "Plant", Program: "Line", Routine: "Main", Upload: fbdUploadTags()})
	if err != nil || len(diags) > 0 {
		t.Fatalf("running: %v %v", err, diags)
	}
	return doc
}

func fbdUpload(t *testing.T, src string) *l5x.File {
	t.Helper()
	f, err := l5x.Parse(fbdRunning(t, src))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func fbdWopts() writer.Options {
	return writer.Options{Controller: "Plant", Program: "Line", Routine: "Main"}
}

func TestFBDDownloadAndBuildAreRefused(t *testing.T) {
	for _, m := range []Mode{Download, BuildOnly} {
		f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
		_, err := Run(context.Background(), fbdSrc, Options{Client: c, Target: fbdTarget(), Mode: m})
		var oe *FBDOnlineOnlyError
		if !errors.As(err, &oe) {
			t.Errorf("%s: %v, want FBDOnlineOnlyError", m, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s: the agent was called: %v", m, f.calls)
		}
	}
}

func TestFBDOnlineEditSendsNoDataAndVerifies(t *testing.T) {
	f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
	f.studioShape = true
	o := Options{Client: c, Target: fbdTarget(), Mode: Online}
	rep, err := Run(context.Background(), fbdSrc, o)
	if err != nil || !rep.Same {
		t.Fatalf("unchanged: err=%v report=%+v", err, rep)
	}
	if len(f.routineImports) != 0 {
		t.Fatalf("an unchanged routine was imported")
	}
	edited := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	rep, err = Run(context.Background(), edited, o)
	if err != nil || rep.Applied != Online || !rep.Verified {
		t.Fatalf("edit: err=%v report=%+v", err, rep)
	}
	if len(f.routineImports) != 1 {
		t.Fatalf("routine imports: %v", f.routineImports)
	}
	imp := f.routineImports[0]
	if imp["onlineOption"] != "FinalizeEdits" || imp["targetName"] != "Main" || !strings.Contains(imp["xpath"].(string), "Line") {
		t.Errorf("import: %v", imp)
	}
	sent := string(f.files[imp["file"].(string)])
	if dataRe.MatchString(sent) {
		t.Errorf("the online partial carries data:\n%s", sent)
	}
	if !strings.Contains(sent, `Operand="Run"`) || strings.Contains(sent, "Line_Run") {
		t.Errorf("Line_Run is not written as program tag Run:\n%s", sent)
	}
	// Named by the routine the edit replaced, as the user knows it.
	if !strings.Contains(strings.Join(rep.Diffs, "\n"), "routine Line/Main sheet 1: [IRef Stop") {
		t.Errorf("diffs do not name the rewire: %v", rep.Diffs)
	}
}

// An edit that does not verify, or whose import log has a problem after
// the routine went in, is in doubt on both paths: deploy --online and
// the editor's session.
func TestFBDOnlineEditThatDoesNotVerifyIsInDoubt(t *testing.T) {
	edited := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	paths := map[string]func(c *logixd.Client) error{
		"deploy --online": func(c *logixd.Client) error {
			_, err := Run(context.Background(), edited, Options{Client: c, Target: fbdTarget(), Mode: Online})
			return err
		},
		"session": func(c *logixd.Client) error {
			s, err := Connect(context.Background(), Options{Client: c, Target: fbdTarget()})
			if err != nil {
				return err
			}
			defer s.Close(context.Background())
			_, err = s.Edit(context.Background(), edited)
			return err
		},
	}
	for name, run := range paths {
		t.Run(name+": verify", func(t *testing.T) {
			f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
			f.routineKeeps = true
			err := run(c)
			var ou *OutcomeUnknownError
			var ve *VerifyError
			if !errors.As(err, &ou) || !errors.As(err, &ve) {
				t.Fatalf("err = %v, want an in-doubt verify failure", err)
			}
		})
		t.Run(name+": import log", func(t *testing.T) {
			f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
			f.importLog = map[string][]any{"import": droppedEvents("Dly")}
			err := run(c)
			var ou *OutcomeUnknownError
			var le *ImportLogError
			if !errors.As(err, &ou) || !errors.As(err, &le) {
				t.Fatalf("err = %v, want OUTCOME UNKNOWN wrapping an ImportLogError", err)
			}
		})
	}
}

func TestSessionEditsAnFBDRoutine(t *testing.T) {
	f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
	f.studioShape = true
	s, err := Connect(context.Background(), Options{Client: c, Target: fbdTarget()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	rep, err := s.Edit(context.Background(), fbdSrc)
	if err != nil || !rep.Same {
		t.Fatalf("same: err=%v report=%+v", err, rep)
	}
	edited := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	rep, err = s.Edit(context.Background(), edited)
	if err != nil || rep.Applied != Online || !rep.Verified {
		t.Fatalf("edit: err=%v report=%+v", err, rep)
	}
	if len(f.routineImports) != 1 || dataRe.Match(f.files[f.routineImports[0]["file"].(string)]) {
		t.Fatalf("imports: %v", f.routineImports)
	}
	if !strings.Contains(strings.Join(rep.Diffs, "\n"), "routine Line/Main sheet 1: [IRef Stop") {
		t.Errorf("diffs do not name the routine and the rewire: %v", rep.Diffs)
	}
	// The session now holds the edit: sending it again is the same.
	rep, err = s.Edit(context.Background(), edited)
	if err != nil || !rep.Same || len(f.routineImports) != 1 {
		t.Fatalf("again: err=%v report=%+v imports=%d", err, rep, len(f.routineImports))
	}
}

func TestSessionRefusesAnFBDTagTheControllerLacks(t *testing.T) {
	f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
	s, err := Connect(context.Background(), Options{Client: c, Target: fbdTarget()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	added := strings.Replace(fbdSrc, "    Stop : BOOL;\n", "    Stop : BOOL;\n    Extra : BOOL;\n", 1)
	added = strings.Replace(added, "Dly(IN := Start)", "Dly(IN := Extra)", 1)
	_, err = s.Edit(context.Background(), added)
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !strings.Contains(err.Error(), "Extra") {
		t.Fatalf("err = %v, want NeedsDownloadError naming Extra", err)
	}
	if len(f.routineImports) != 0 {
		t.Errorf("imported anyway")
	}
}

// Each refusal: nothing is sent (planFBD runs before any import).
func TestFBDPlanRefuses(t *testing.T) {
	base := fbdUpload(t, fbdSrc)
	aliased := fbdUpload(t, fbdSrc)
	for _, tg := range aliased.Controller.Tags {
		if tg.Name == "Start" {
			tg.TagType, tg.AliasFor = "Alias", "Local:1:I.Data.0"
		}
	}
	ladder := fbdUpload(t, fbdSrc)
	ladder.Controller.Programs[0].Routines[0].Type = "RLL"
	other := fbdUpload(t, fbdSrc)
	other.Controller.Programs[0].Routines[0].Name = "Other"
	// Program Line has its own Stop as well as the controller's.
	shadowed := fbdUpload(t, fbdSrc)
	shadowed.Controller.Programs[0].Tags = append(shadowed.Controller.Programs[0].Tags, &l5x.Tag{Name: "Stop", DataType: "BOOL"})
	// Routine Other in program Line draws Dly2; Main does not.
	shared := fbdUpload(t, staleEdit)
	shared.Controller.Programs[0].Routines[0].Name = "Other"
	shared.Controller.Programs[0].Routines = append(shared.Controller.Programs[0].Routines, fbdUpload(t, staleSrc).Controller.Programs[0].Routines[0])
	// The same, but Dly2 is a tag of another program: not Main's to share.
	elsewhere := fbdUpload(t, staleEdit)
	elsewhere.Controller.Programs[0].Name = "Pack"
	elsewhere.Controller.Programs = append(elsewhere.Controller.Programs, fbdUpload(t, staleSrc).Controller.Programs[0])
	cases := []struct {
		name, src string
		upload    *l5x.File
		want      string
		is        func(error) bool
	}{
		{"incomplete import", strings.Replace(fbdSrc, "FBD\n", "(* This program is NOT deployable until they are rewritten in nautilus. *)\nFBD\n", 1), base,
			"NOT deployable", isErr[*IncompleteImportError]},
		{"new controller tag (no prefix, not on the controller)", strings.Replace(strings.Replace(fbdSrc, "    Stop : BOOL;\n", "    Stop : BOOL;\n    Extra : BOOL;\n", 1), "IN := Start", "IN := Extra", 1), base,
			"tag Extra (BOOL): not on the controller", isErr[*NeedsDownloadError]},
		{"added block's backing tag", strings.Replace(strings.Replace(fbdSrc, "END_VAR\nFBD", "    Dly2 : TON;\nEND_VAR\nFBD", 1), "  Line_Run := Dly.Q\n", "  Line_Run := Dly.Q\n  NETWORK\n  Dly2(IN := Stop)\n", 1), base,
			"tag Line.Dly2 (FBD_TIMER): not on the controller", isErr[*NeedsDownloadError]},
		{"retyped tag", strings.Replace(fbdSrc, "Stop : BOOL;", "Stop : DINT;", 1), base,
			"tag Stop: BOOL on the controller, DINT in the program", isErr[*NeedsDownloadError]},
		{"alias on the controller", fbdSrc, aliased,
			"tag Start is an alias", isErr[*NeedsDownloadError]},
		{"changed stored setting", strings.Replace(fbdSrc, "PT := T#2S", "PT := T#3S", 1), base,
			"Dly.PRE: 2000 on the controller, 3000 in the project. To keep the controller's value, put PT := T#2S in the source's initializer", isErr[*NeedsDownloadError]},
		{"no such routine", fbdSrc, other, "", func(err error) bool {
			var nd *NeedsDownloadError
			return errors.As(err, &nd) && nd.RoutineMissing
		}},
		{"routine in another language", fbdSrc, ladder, "is a RLL routine on the controller", func(err error) bool { return err != nil }},
		{"promoted name the controller lacks", strings.Replace(strings.Replace(fbdSrc, "    Stop : BOOL;\n", "    Stop : BOOL;\n    Line_Ghost : BOOL;\n", 1), "IN := Start", "IN := Line_Ghost", 1), base,
			"Line_Ghost is neither", isErr[*writer.PromotedNameError]},
		{"a controller tag the program shadows", strings.Replace(fbdSrc, "IN := Start", "IN := Stop", 1), shadowed,
			"program Line has a tag Stop of its own", isErr[*FBDRefusedError]},
		{"a backing tag another routine's block uses", staleEdit, shared,
			"the TONR block this edit adds would use backing tag Dly2, which the TONR block in routine Line/Other already uses", isErr[*FBDRefusedError]},
		{"nothing drawn", strings.Replace(fbdSrc, "  NETWORK\n  Dly(IN := Start)\n  Line_Run := Dly.Q\n", "", 1), base,
			"draws nothing", isErr[*FBDRefusedError]},
		{"a drawing the writer cannot give back", strings.Replace(fbdSrc, "END_FBD", "END_FBD\n(* @logix-merged 1: IRef Start at 60,100 is read by nothing *)", 1), base,
			"logix-merged", isErr[*DiagError]},
	}
	if e, err := planFBD(staleEdit, fbdWopts(), elsewhere); err != nil {
		t.Errorf("a backing tag of the same name in another program refused: %v (%+v)", err, e)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, err := planFBD(c.src, fbdWopts(), c.upload)
			if err == nil {
				t.Fatalf("planned %+v, want a refusal", e)
			}
			if !c.is(err) {
				t.Errorf("err %T %v", err, err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %q\nwant it to say %q", err, c.want)
			}
			// A download of FBD is refused (FBDOnlineOnlyError): every
			// refusal a download would clear says the program has none.
			var nd *NeedsDownloadError
			if errors.As(err, &nd) && (!nd.FBD || !strings.Contains(err.Error(), fbdNoDownload)) {
				t.Errorf("err %q does not say an FBD program has no download yet", err)
			}
			// No refusal of an FBD edit may send the user to a download.
			if strings.Contains(err.Error(), "restore the project's") || strings.Contains(err.Error(), "; download") {
				t.Errorf("err %q points to a download, which an FBD program does not have yet", err)
			}
		})
	}
}

func isErr[T error](err error) bool {
	var e T
	return errors.As(err, &e)
}

// A setting on a pin a wire drives is the wire's, not a setting: a
// differing value there is no refusal.
func TestFBDPlanLeavesAWiredPinsValueAlone(t *testing.T) {
	src := strings.Replace(fbdSrc, "PT := T#2S", "PT := T#2S, IN := TRUE", 1)
	if _, err := planFBD(src, fbdWopts(), fbdUpload(t, fbdSrc)); err != nil {
		t.Fatalf("a wired pin's initializer refused the edit: %v", err)
	}
	// The same pin unwired is a setting.
	unwired := strings.Replace(src, "Dly(IN := Start)", "Dly()", 1)
	_, err := planFBD(unwired, fbdWopts(), fbdUpload(t, fbdSrc))
	if !isErr[*NeedsDownloadError](err) || !strings.Contains(err.Error(), "Dly.TimerEnable") {
		t.Errorf("an unwired pin's changed setting: %v", err)
	}
}

// The bytes sent are guarded whatever wrote them.
func TestFBDPlanRefusesAPartialWithData(t *testing.T) {
	saved := onlinePartial
	t.Cleanup(func() { onlinePartial = saved })
	onlinePartial = func(language, src string, o writer.Options) ([]byte, error) {
		p, err := saved(language, src, o)
		return []byte(strings.Replace(string(p), `<Tag Name="Start" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>`,
			`<Tag Name="Start" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="1"/></Data></Tag>`, 1)), err
	}
	_, err := planFBD(fbdSrc, fbdWopts(), fbdUpload(t, fbdSrc))
	if !isErr[*OnlineDataError](err) || !strings.Contains(err.Error(), "Start") {
		t.Fatalf("err = %v, want OnlineDataError naming Start", err)
	}
}

// A setting the controller's export does not carry cannot be compared;
// the refusal must not send the user to a download an FBD program lacks.
func TestFBDSettingWithoutAControllerValue(t *testing.T) {
	d := settingDiff("Dly", writer.CodeValue{Member: "PRE", Value: "2000", Pin: "PT"}, &l5x.Tag{Name: "Dly"})
	if !strings.Contains(d, "Dly.PRE: the controller's export carries no value") || strings.Contains(strings.ToLower(d), "download") {
		t.Errorf("%q", d)
	}
}

// staleSrc declares timer Dly2, which the running routine does not draw;
// staleEdit wires it in.
var (
	staleSrc  = strings.Replace(fbdSrc, "END_VAR\nFBD", "    Dly2 : TON;\nEND_VAR\nFBD", 1)
	staleEdit = strings.Replace(staleSrc, "  Line_Run := Dly.Q\n", "  Line_Run := Dly.Q\n  NETWORK\n  Dly2(IN := Stop)\n", 1)
)

// staleRunning is src as the controller runs it, Dly2's TT and ACC as tt
// and acc: what it held when last scanned.
func staleRunning(t *testing.T, src, tt, acc string) []byte {
	t.Helper()
	raw := string(fbdRunning(t, src))
	i := strings.Index(raw, `Name="Dly2"`)
	if i < 0 {
		t.Fatal("no Dly2 in the running project")
	}
	tag := raw[i:]
	tag = strings.Replace(tag, `Name="TT" DataType="BOOL" Value="0"`, `Name="TT" DataType="BOOL" Value="`+tt+`"`, 1)
	tag = strings.Replace(tag, `Name="ACC" DataType="DINT" Value="0"`, `Name="ACC" DataType="DINT" Value="`+acc+`"`, 1)
	return []byte(raw[:i] + tag)
}

// A timer an edit wires back in that was timing when last scanned may be
// done on its first scan (Echo, 2026-12-06): both paths say so before
// the edit is sent.
func TestFBDEditWarnsOfATimerWiredBackInMidTiming(t *testing.T) {
	const want = "WARNING: Dly2 (TONR) had TT=1 and ACC=17400 ms"
	logged := func(lines *[]string) func(string, ...any) {
		return func(f string, a ...any) { *lines = append(*lines, fmt.Sprintf(f, a...)) }
	}
	before := func(lines []string) bool { // the warning, then the write
		for _, l := range lines {
			if strings.Contains(l, "replaced online") || strings.Contains(l, "edit finalized") {
				return false
			}
			if strings.HasPrefix(l, want) {
				return true
			}
		}
		return false
	}
	t.Run("deploy --online", func(t *testing.T) {
		_, c := newFakeAgent(t, staleRunning(t, staleSrc, "1", "17400"))
		var lines []string
		rep, err := Run(context.Background(), staleEdit, Options{Client: c, Target: fbdTarget(), Mode: Online, Log: logged(&lines)})
		if err != nil || rep.Applied != Online {
			t.Fatalf("err=%v report=%+v", err, rep)
		}
		if !before(lines) {
			t.Errorf("no warning before the write:\n%s", strings.Join(lines, "\n"))
		}
	})
	t.Run("session", func(t *testing.T) {
		_, c := newFakeAgent(t, staleRunning(t, staleSrc, "1", "17400"))
		var lines []string
		s, err := Connect(context.Background(), Options{Client: c, Target: fbdTarget(), Log: logged(&lines)})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		if rep, err := s.Edit(context.Background(), staleEdit); err != nil || rep.Applied != Online {
			t.Fatalf("err=%v report=%+v", err, rep)
		}
		if !before(lines) {
			t.Errorf("no warning before the write:\n%s", strings.Join(lines, "\n"))
		}
	})
	// The lab case on the warm path: the session opened with the timer
	// running, one edit removed it, the next wires it back in. The plan
	// must see what the session's own edits left, not the open's upload.
	t.Run("session: removed by one edit, wired back by the next", func(t *testing.T) {
		_, c := newFakeAgent(t, staleRunning(t, staleEdit, "1", "17400"))
		var lines []string
		s, err := Connect(context.Background(), Options{Client: c, Target: fbdTarget(), Log: logged(&lines)})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		if rep, err := s.Edit(context.Background(), staleSrc); err != nil || rep.Applied != Online {
			t.Fatalf("remove: err=%v report=%+v", err, rep)
		}
		if before(lines) {
			t.Fatalf("warned on the edit that removes the timer:\n%s", strings.Join(lines, "\n"))
		}
		lines = nil
		if rep, err := s.Edit(context.Background(), staleEdit); err != nil || rep.Applied != Online {
			t.Fatalf("wire back: err=%v report=%+v", err, rep)
		}
		if !before(lines) {
			t.Errorf("no warning before wiring it back:\n%s", strings.Join(lines, "\n"))
		}
	})
	t.Run("not timing, or already drawn", func(t *testing.T) {
		for name, c := range map[string]struct{ upload, src string }{
			"TT=0": {string(staleRunning(t, staleSrc, "0", "17400")), staleEdit},
			// Timing because it runs: the edit leaves it running.
			"already drawn": {string(staleRunning(t, staleEdit, "1", "17400")), strings.Replace(staleEdit, "Dly(IN := Start)", "Dly(IN := Stop)", 1)},
		} {
			u, err := l5x.Parse([]byte(c.upload))
			if err != nil {
				t.Fatal(err)
			}
			if e, err := planFBD(c.src, fbdWopts(), u); err != nil || len(e.warnings) > 0 {
				t.Errorf("%s: err=%v warnings=%v", name, err, e.warnings)
			}
		}
	})
}

// callSrc keeps two settings on calls, not initializers: a timer's PT and
// a function's literal input. Both live in backing-tag data, which an
// online edit never sends.
const callSrc = `PROGRAM Line_Main
VAR_EXTERNAL
    Start : BOOL;
    Line_Run : BOOL;
END_VAR
VAR
    Dly : TON;
    A : REAL;
    B : REAL;
END_VAR
FBD
  NETWORK
  Dly(IN := Start, PT := T#2S)
  Line_Run := Dly.Q
  NETWORK
  B := ADD(A, 5.0)
END_FBD
END_PROGRAM
`

// A literal on a call is a stored setting like an initializer's: changed,
// the edit is refused naming both values, never read as "already runs"
// (or, with a rewire, applied and verified while the controller keeps
// the old value).
func TestFBDPlanRefusesAChangedCallLiteral(t *testing.T) {
	upload := fbdUpload(t, callSrc)
	if e, err := planFBD(callSrc, fbdWopts(), upload); err != nil || len(e.diffs) > 0 {
		t.Fatalf("unchanged: err=%v diffs=%v", err, e.diffs)
	}
	for _, c := range []struct{ name, from, to, want string }{
		{"timer PT", "PT := T#2S", "PT := T#9S", "Dly.PRE: 2000 on the controller, 9000 in the project. To keep the controller's value, put PT := T#2S on the call in the source"},
		{"function input", "ADD(A, 5.0)", "ADD(A, 7.0)", "SourceB: 5.0 on the controller, 7.0 in the project. To keep the controller's value, put IN2 := 5.0 on the call in the source"},
		{"with a rewire", "ADD(A, 5.0)", "ADD(B, 7.0)", "SourceB: 5.0 on the controller, 7.0 in the project"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := planFBD(strings.Replace(callSrc, c.from, c.to, 1), fbdWopts(), upload)
			var nd *NeedsDownloadError
			if !errors.As(err, &nd) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v\nwant a NeedsDownloadError saying %q", err, c.want)
			}
		})
	}
}
