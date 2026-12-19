package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// The types and Add-On Instructions no program uses (Target.Definitions):
// what a download sends of them, and what an online edit makes of them.

const (
	keptType = `<DataType Name="Spare" Family="NoFamily" Class="User">
<Members>
<Member Name="a" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>`
	// keptAOI has a local tag of a name a controller tag has too, with a
	// default of its own.
	keptAOI = `<AddOnInstructionDefinition Name="Idle" Revision="1.0" ExecutePrescan="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags>
<LocalTag Name="HiLevelSP" DataType="REAL" Radix="Float" ExternalAccess="None">
<DefaultData Format="Decorated">
<DataValue DataType="REAL" Radix="Float" Value="12.5"/>
</DefaultData>
</LocalTag>
</LocalTags>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[CPT(HiLevelSP,HiLevelSP + 1.0);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>`
)

func kept() *writer.Carried {
	return &writer.Carried{File: "definitions.L5X", Definitions: []writer.Definition{{Name: "Spare", XML: keptType}, {Name: "Idle", AOI: true, XML: keptAOI}}}
}

// staged is the one file the deploy staged whose name ends in suffix.
func (f *fakeAgent) staged(suffix string) string {
	f.t.Helper()
	for name, raw := range f.files {
		if strings.HasSuffix(name, suffix) {
			return string(raw)
		}
	}
	f.t.Fatalf("no %s was staged", suffix)
	return ""
}

// A download sends them byte for byte, once, whichever way the project is
// built, also when the controller's tag values are put into the document.
func TestDownloadSendsTheKeptDefinitions(t *testing.T) {
	o := Options{Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"}
	once := func(t *testing.T, doc string, want int) {
		t.Helper()
		for _, d := range []string{keptType, keptAOI} {
			if n := strings.Count(doc, d); n != want {
				t.Errorf("%.60s is in the document %d times, want %d", d, n, want)
			}
		}
	}
	t.Run("in one step, keeping values", func(t *testing.T) {
		src, tgt := demoSource(t), target()
		tgt.Definitions = kept()
		running, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine", Definitions: kept()})
		f, c := newFakeAgent(t, []byte(strings.Replace(string(running), `Value="85.0"`, `Value="61.5"`, 1)))
		o.Client, o.Target = c, tgt
		rep, err := Run(context.Background(), src, o)
		if err != nil || !rep.Verified {
			t.Fatalf("err=%v report=%+v", err, rep)
		}
		doc := string(f.generated())
		if !strings.Contains(doc, `Value="61.5"`) {
			t.Fatal("the controller's value was not kept, so this shows nothing")
		}
		once(t, doc, 1)
	})
	t.Run("in two steps", func(t *testing.T) {
		motor, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "lib", "motor.ld"))
		src, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "Main.ld"))
		tgt := target()
		tgt.Libs, tgt.Definitions = []string{string(motor)}, kept()
		f, c := newFakeAgent(t, nil)
		o.Client, o.Target = c, tgt
		if rep, err := Run(context.Background(), string(src), o); err != nil || rep.Applied != Download {
			t.Fatalf("err=%v report=%+v", err, rep)
		}
		skeleton := f.staged(".skeleton.L5X")
		once(t, skeleton, 1)
		// Again, now that the controller has values to keep.
		f.files, f.mode = map[string][]byte{}, "Program"
		rep, err := Run(context.Background(), string(src), o)
		if err != nil || rep.Values == nil || len(rep.Values.Kept) == 0 {
			t.Fatalf("err=%v report=%+v", err, rep)
		}
		once(t, f.staged(".skeleton.L5X"), 1)
		if m, i := strings.Index(skeleton, `Name="MotorStarter"`), strings.Index(skeleton, `Name="Idle"`); m < 0 || i < m {
			t.Error("the project's own Add-On Instructions are not ahead of the kept ones")
		}
		once(t, f.staged(".program.L5X"), 0)
	})
}

// What refuses a write refuses a build and a download before the agent is
// asked anything, in the write's own words.
func TestDownloadRefusesWhatTheWriteRefuses(t *testing.T) {
	for want, c := range map[string]*writer.Carried{
		"Idle cannot go":  {File: "definitions.L5X", Refused: []string{"Idle cannot go"}},
		"other.ld: a why": {File: "definitions.L5X", Undecided: "other.ld: a why"},
	} {
		for _, mode := range []Mode{BuildOnly, Download} {
			f, client := newFakeAgent(t, nil)
			tgt := target()
			tgt.Definitions = c
			_, err := Run(context.Background(), demoSource(t), Options{Client: client, Target: tgt, Mode: mode, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"})
			var de *DiagError
			if !errors.As(err, &de) || len(de.Diags) != 1 || de.Diags[0].Rule != writer.DefinitionsRule || !strings.Contains(de.Diags[0].Message, want) {
				t.Errorf("%s: %v, want %q", mode, err, want)
			}
			if len(f.calls) != 0 {
				t.Errorf("%s: the agent was asked %v", mode, f.calls)
			}
		}
	}
}

// An online edit sends none of them, so nothing about them holds it up, and
// the ones the controller has are no difference that would need a download.
func TestOnlineEditLeavesTheKeptDefinitionsAlone(t *testing.T) {
	src := demoSource(t)
	running, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine", Definitions: kept()})
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	tgt := target()
	tgt.Definitions = kept()
	// Idle's source was edited, say: a download is refused for it, and the
	// controller has its own all the same.
	tgt.Definitions.Definitions, tgt.Definitions.Withheld = tgt.Definitions.Definitions[:1], tgt.Definitions.Definitions[1:]
	tgt.Definitions.Refused = []string{"Idle cannot go"}
	t.Run("deploy", func(t *testing.T) {
		f, c := newFakeAgent(t, running)
		f.ownDefinitions = keptAOI
		rep, err := Run(context.Background(), edited, Options{Client: c, Target: tgt, Mode: Online, Writes: WritesAllowed})
		if err != nil || rep.Applied != Online || !rep.Verified {
			t.Fatalf("err=%v report=%+v", err, rep)
		}
		if strings.Contains(f.staged(".rungs.L5X"), "Idle") {
			t.Error("the edit carries a kept definition")
		}
	})
	t.Run("editor session", func(t *testing.T) {
		f, c := newFakeAgent(t, running)
		s, err := connect(context.Background(), f.checked(Options{Client: c, Target: tgt}))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close(context.Background())
		if rep, err := s.Edit(context.Background(), edited); err != nil || rep.Applied != Online || !rep.Verified {
			t.Fatalf("err=%v report=%+v", err, rep)
		}
	})
	t.Run("one the controller has in another form", func(t *testing.T) {
		_, c := newFakeAgent(t, []byte(strings.Replace(string(running), "HiLevelSP + 1.0", "HiLevelSP + 2.0", 1)))
		rep, err := Run(context.Background(), edited, Options{Client: c, Target: tgt, Mode: Online, Writes: WritesAllowed})
		var nd *NeedsDownloadError
		if !errors.As(err, &nd) || !rep.TagsChanged {
			t.Errorf("err=%v report=%+v", err, rep)
		}
	})
}

// A kept data type holds no logic, so the comparison after a download does
// not miss it; it is looked for by name.
func TestDownloadVerifyMissesAKeptDefinition(t *testing.T) {
	src, tgt := demoSource(t), target()
	tgt.Definitions = &writer.Carried{File: "definitions.L5X", Definitions: []writer.Definition{{Name: "Spare", XML: keptType}}}
	running, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, running)
	f.downloadKeeps = true
	_, err := Run(context.Background(), src, Options{Client: c, Target: tgt, Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"})
	var ve *VerifyError
	if !errors.As(err, &ve) || len(ve.Diffs) != 1 || !strings.Contains(ve.Diffs[0], "Spare, kept in definitions.L5X: not on the controller") {
		t.Errorf("err = %v", err)
	}
}

// An FBD program is edited and downloaded on the controller's own project,
// so its kept definitions stay whatever this project says of them.
func TestFBDIsNotHeldUpByTheKeptDefinitions(t *testing.T) {
	tgt := fbdTarget()
	tgt.Definitions = kept()
	tgt.Definitions.Refused, tgt.Definitions.Undecided = []string{"Idle cannot go"}, "a why"
	// Nor by a block here without a local tag the controller's has.
	tgt.Libs = []string{"(* @logix not-carried: \"H : Sealed1\" *)\nFUNCTION_BLOCK Wrap\nVAR_INPUT X : BOOL; END_VAR\nVAR_OUTPUT D : BOOL; END_VAR\nLD\n  RUNG a\n    X ( D )\nEND_LD\nEND_FUNCTION_BLOCK\n"}
	f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
	f.studioShape = true
	edited := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	if rep, err := Run(context.Background(), edited, Options{Client: c, Target: tgt, Mode: Online, Writes: WritesAllowed}); err != nil || rep.Applied != Online || !rep.Verified {
		t.Errorf("online: err=%v report=%+v", err, rep)
	}
	f, c = newFakeAgent(t, fbdLive(t, fbdSrc))
	f.fbdOverwrite = true
	rep, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: tgt, Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	if err != nil || rep.Applied != Download || !rep.Verified {
		t.Errorf("download: err=%v report=%+v", err, rep)
	}
}
