package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// A download's plan names each tag the import kept the data of that the
// download does not leave at the controller's value.
func TestKeptLines(t *testing.T) {
	kept := `<Data Format="L5K">
<![CDATA[[1,0.0,0.0,4.0]]]>
</Data>`
	doc := func(spare, slow string) []byte {
		return []byte(`<RSLogix5000Content><Controller Name="C"><Tags>
<Tag Name="Spare" TagType="Base" DataType="Scaler">` + spare + `</Tag>
<Tag Name="Slow" TagType="Base" DataType="Delay">` + slow + `</Tag>
<Tag Name="Other" TagType="Base" DataType="Scaler"></Tag>
</Tags></Controller></RSLogix5000Content>`)
	}
	c := &writer.Carried{
		Tags: []writer.KeptTag{
			{Label: "Spare", Data: kept},
			{Label: "Slow", Data: kept, LogicPresets: []string{"t", "u"}},
		},
		TagsFrom: "Tue Dec 01 08:30:00 2026",
		Unsent:   []writer.UnsentTag{{Label: "Other", Why: "tag Other starts at the project's value: why"}},
	}
	one := func(d []byte) [][]byte { return [][]byte{d} }
	upload := "Spare starts at the value of the import's upload (Tue Dec 01 08:30:00 2026)"
	// Slow's presets of t and u are the logic's (logix-kept-packed-presets):
	// no literal states them, and the line says they start there too.
	timers := "Slow starts at the value of the import's upload (Tue Dec 01 08:30:00 2026), the presets of t, u included: its logic sets them, and no literal states them"
	own := "Slow starts at the project's value, not at the value of the import's upload"
	for _, tc := range []struct {
		name   string
		sent   [][]byte
		values *ValuePlan
		reset  bool
		want   []string
	}{
		{"an empty controller or --reset-values", one(doc(kept, kept)), nil, true, []string{upload, timers, "tag Other starts at the project's value: why"}},
		{"kept from the controller", one(doc(kept, kept)), &ValuePlan{Kept: []string{"Spare", "Slow", "Other"}}, false, nil},
		{"new on the controller", one(doc(kept, kept)), &ValuePlan{Kept: []string{"Other"}, New: []string{"Spare", "Slow"}}, false, []string{upload, timers}},
		{"reset to the project's value", one(doc(kept, kept)), &ValuePlan{Kept: []string{"Spare"}, Reset: []string{"Slow: DINT → Delay"}, New: []string{"Other"}}, false, []string{timers, "tag Other starts at the project's value: why"}},
		// A Fresh tag is left to the controller (its parameters kept, its
		// locals at the new definition's).
		{"fresh on the controller", one(doc(kept, kept)), &ValuePlan{Kept: []string{"Other"}, Fresh: []string{"Spare: its locals start at the new definition", "Slow: its locals start at the new definition"}}, false, nil},
		{"the writer did not take it", one(doc(kept, `<Data Format="Decorated"></Data>`)), nil, true, []string{upload, own, "tag Other starts at the project's value: why"}},
		// A download in two steps: the skeleton and the program must agree,
		// whichever of them lacks it.
		{"a first document without it", [][]byte{doc(kept, `<Data Format="Decorated"></Data>`), doc(kept, kept)}, nil, true, []string{upload, own, "tag Other starts at the project's value: why"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := keptLines(c, tc.sent, tc.values, tc.reset)
			if len(got) != len(tc.want) {
				t.Fatalf("got %q\nwant %q", got, tc.want)
			}
			for i := range got {
				if !strings.HasPrefix(got[i], tc.want[i]) {
					t.Errorf("line %d: %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
	// The plan says it in words.
	p := &DownloadPlan{FromUpload: keptLines(c, one(doc(kept, kept)), nil, true), ResetValues: true}
	if s := strings.Join(p.Lines(), "\n"); !strings.Contains(s, "    "+upload) {
		t.Errorf("the plan does not name Spare:\n%s", s)
	}
}

// A download sends a kept tag's data where it starts the tag at the
// project's value, and names it in the plan; where the controller has the
// tag as it is, the controller's value goes, and the plan says nothing.
func TestDownloadSendsKeptTagData(t *testing.T) {
	src := demoSource(t)
	prints := map[string]string{}
	if _, _, err := writer.Write(src, writer.Options{Controller: "DemoLine", TagPrints: prints}); err != nil {
		t.Fatal(err)
	}
	label := "HiLevelSP"
	if prints[label] == "" {
		for l := range prints {
			if strings.HasSuffix(l, ".HiLevelSP") {
				label = l
			}
		}
	}
	data := "<Data Format=\"L5K\">\n<![CDATA[4.20000000e+001]]>\n</Data>\n<Data Format=\"Decorated\">\n<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"42.0\"/>\n</Data>"
	carried := func() *writer.Carried {
		return &writer.Carried{File: "definitions.L5X", TagsFrom: "Tue Dec 01 08:30:00 2026",
			Tags: []writer.KeptTag{{Label: label, Data: data, Print: prints[label]}}}
	}
	line := label + " starts at the value of the import's upload (Tue Dec 01 08:30:00 2026)"
	own, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	els, err := writer.TagElements(own)
	if err != nil {
		t.Fatal(err)
	}
	var el string
	for _, e := range els {
		if e.Label == label {
			el = e.XML
		}
	}
	if el == "" || strings.Count(string(own), el) != 1 {
		t.Fatalf("no element of %s once in the controller's project", label)
	}
	tuned := func(s string) string { return strings.Replace(s, `Value="85.0"`, `Value="61.5"`, 1) }
	for _, tc := range []struct {
		name    string
		running func(string) string // the controller's project from ours; nil for none
		reset   bool
		want    string // a value in the document sent
		named   bool
	}{
		{"a controller with no project", nil, false, `Value="42.0"`, true},
		{"--reset-values", tuned, true, `Value="42.0"`, true},
		{"the tag as it is on the controller", tuned, false, `Value="61.5"`, false},
		{"the tag missing there", func(s string) string { return strings.Replace(s, el, "", 1) }, false, `Value="42.0"`, true},
		{"the tag of another type there", func(s string) string {
			return strings.Replace(s, el, strings.NewReplacer(`DataType="REAL"`, `DataType="DINT"`, `Radix="Float"`, `Radix="Decimal"`, `Value="85.0"`, `Value="85"`, "8.50000000e+001", "85").Replace(el), 1)
		}, false, `Value="42.0"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var running []byte
			if tc.running != nil {
				running = []byte(tc.running(string(own)))
			}
			f, c := newFakeAgent(t, running)
			tgt := target()
			tgt.Definitions = carried()
			o := Options{Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine", ResetValues: tc.reset, Client: c, Target: tgt}
			rep, err := Run(context.Background(), src, o)
			if err != nil {
				t.Fatalf("err=%v report=%+v", err, rep)
			}
			doc := string(f.generated())
			if !strings.Contains(doc, tc.want) {
				t.Errorf("the document sent lacks %s", tc.want)
			}
			if rep.Plan == nil {
				t.Fatal("no plan")
			}
			lines := strings.Join(rep.Plan.Lines(), "\n")
			if strings.Contains(lines, line) != tc.named {
				t.Errorf("the plan names %s: %v, want %v:\n%s", label, !tc.named, tc.named, lines)
			}
		})
	}
}

// A download of one FBD routine has no place for kept data: a new tag the
// import kept starts at the project's value, and the plan says so.
func TestFBDDownloadNamesAKeptTagItDoesNotSend(t *testing.T) {
	src := strings.NewReplacer("Dly : TON := (PT := T#2S);", "Dly : TON := (PT := T#2S);\n    Hold : BOOL := TRUE;", "Line_Run := Dly.Q", "Line_Run := AND(Dly.Q, Hold)").Replace(fbdSrc)
	// The kept data as the import would have it: the tag's own element,
	// printed, and a value the project does not state.
	own, _, err := writer.WriteRoutine("main.fbd", src, writer.Options{Controller: "Plant", Program: "Line", Routine: "Main", Upload: fbdUploadTags()})
	if err != nil {
		t.Fatal(err)
	}
	els, _ := writer.TagElements(own)
	var print string
	for _, e := range els {
		if e.Label == "Line.Hold" {
			print = writer.TagPrint(e.XML)
		}
	}
	if print == "" {
		t.Fatalf("no element of Line.Hold in %v", els)
	}
	tgt := fbdTarget()
	tgt.Definitions = &writer.Carried{File: "definitions.L5X", Tags: []writer.KeptTag{{Label: "Line.Hold", Print: print,
		Data: "<Data Format=\"Decorated\">\n<DataValue DataType=\"BOOL\" Value=\"0\"/>\n</Data>"}}}
	want := "tag Line.Hold (BOOL): new; starts at the project's value, not at the value of the import's upload kept in definitions.L5X (a download of one FBD routine does not send it)"
	for _, mode := range []Mode{BuildOnly, Download} {
		f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
		f.fbdOverwrite = true
		rep, err := Run(context.Background(), src, Options{Client: c, Target: tgt, Mode: mode, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
		if err != nil || rep.Plan == nil || rep.Plan.Refused != "" {
			t.Fatalf("%v: %v %+v", mode, err, rep.Plan)
		}
		if lines := strings.Join(rep.Plan.Lines(), "\n"); !strings.Contains(lines, want) {
			t.Errorf("the plan lacks %q:\n%s", want, lines)
		}
		if mode == Download {
			// Fails unless the Hold sent holds the project's TRUE.
			setTagValue(t, f.staged(".routine.L5X"), "Hold", `Value="1"`, `Value="1"`)
		}
	}
}

// An online edit sends no tag data (and cannot add a tag, which the kept
// data would start), so a kept tag's data never goes, and the edit has
// nothing to say about it.
func TestOnlineEditLeavesKeptTagDataAlone(t *testing.T) {
	src := demoSource(t)
	prints := map[string]string{}
	running, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine", TagPrints: prints})
	if prints["MainProgram.HiLevelSP"] == "" {
		t.Fatalf("no print of HiLevelSP: %v", prints)
	}
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	tgt := target()
	tgt.Definitions = &writer.Carried{File: "definitions.L5X", TagsFrom: "Tue Dec 01 08:30:00 2026",
		Tags: []writer.KeptTag{{Label: "MainProgram.HiLevelSP", Data: "<Data Format=\"Decorated\">\n<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"42.0\"/>\n</Data>", Print: prints["MainProgram.HiLevelSP"]}}}
	f, c := newFakeAgent(t, running)
	rep, err := Run(context.Background(), edited, Options{Client: c, Target: tgt, Mode: Online, Writes: WritesAllowed})
	if err != nil || rep.Applied != Online || !rep.Verified {
		t.Fatalf("err=%v report=%+v", err, rep)
	}
	if strings.Contains(f.staged(".rungs.L5X"), "42.0") {
		t.Error("the edit carries the kept data")
	}
	for _, w := range rep.Warnings {
		if strings.Contains(w, "HiLevelSP") {
			t.Errorf("the edit warns about the kept tag: %s", w)
		}
	}
}

// A program that calls Add-On Instructions goes in two steps, the skeleton
// and then the program over it: both documents carry the kept data, a
// controller tag's in the program's context too, so they never disagree,
// and the plan reads what they send.
func TestDownloadInTwoStepsSendsKeptTagData(t *testing.T) {
	motor, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "lib", "motor.ld"))
	src, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "Main.ld"))
	prints := map[string]string{}
	if _, _, err := writer.Write(string(src), writer.Options{Controller: "DemoLine", Libs: []string{string(motor)}, TagPrints: prints}); err != nil {
		t.Fatal(err)
	}
	mode := "<Data Format=\"L5K\">\n<![CDATA[7]]>\n</Data>\n<Data Format=\"Decorated\">\n<DataValue DataType=\"INT\" Radix=\"Decimal\" Value=\"7\"/>\n</Data>"
	inst := "<Data Format=\"L5K\">\n<![CDATA[[7,0,0]]]>\n</Data>"
	tgt := target()
	tgt.Libs = []string{string(motor)}
	tgt.Definitions = &writer.Carried{File: "definitions.L5X", TagsFrom: "Tue Dec 01 08:30:00 2026", Tags: []writer.KeptTag{
		{Label: "P101_Mode", Data: mode, Print: prints["P101_Mode"]},
		{Label: "Starters.m101", Data: inst, Print: prints["Starters.m101"]},
	}}
	if docs := sentDocs(string(src), tgt, writer.Options{Controller: "DemoLine", Libs: tgt.Libs}, nil); len(docs) != 2 {
		t.Fatalf("the plan reads %d document(s), want the skeleton and the program", len(docs))
	}
	f, c := newFakeAgent(t, nil)
	rep, err := Run(context.Background(), string(src), Options{Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine", Client: c, Target: tgt})
	if err != nil || rep.Applied != Download || rep.Plan == nil {
		t.Fatalf("err=%v report=%+v", err, rep)
	}
	data := func(doc, label string) string {
		els, err := writer.TagElements([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range els {
			if e.Label == label {
				return strings.TrimSpace(e.Data)
			}
		}
		return "(none)"
	}
	skeleton, program := f.staged(".skeleton.L5X"), f.staged(".program.L5X")
	for _, tc := range []struct{ doc, name, label, want string }{
		{skeleton, "skeleton", "P101_Mode", mode},
		{program, "program", "P101_Mode", mode},
		{program, "program", "Starters.m101", inst},
	} {
		if got := data(tc.doc, tc.label); got != tc.want {
			t.Errorf("the %s sends %s as\n%s\nwant the kept data", tc.name, tc.label, got)
		}
	}
	lines := strings.Join(rep.Plan.Lines(), "\n")
	for _, l := range []string{"P101_Mode starts at the value of the import's upload", "Starters.m101 starts at the value of the import's upload"} {
		if !strings.Contains(lines, l) {
			t.Errorf("the plan lacks %q:\n%s", l, lines)
		}
	}
}
