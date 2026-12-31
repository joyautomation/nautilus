package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The tags whose data goes back as the import's upload had it
// (target.logix.definitions.tags). The upload is unused-definitions.L5X
// with two instances of Scaler whose local Gain only the packed L5K form
// holds: Spare, a controller tag no program names, and Line.s1, the
// program's own. Their Decorated form lists the parameters alone, so the
// project cannot state Gain, and the diff of the import alone reads them
// REFUSED.

const keptUpload = "testdata/logix/kept-tag-data.L5X"

// tagData is each tag's <Data> elements in doc, by label.
func tagData(t *testing.T, doc string) map[string]string {
	t.Helper()
	els, err := writer.TagElements([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, el := range els {
		out[el.Label] = strings.TrimSpace(el.Data)
	}
	return out
}

func keptManifest(t *testing.T, proj string) *project.LogixDefinitions {
	t.Helper()
	m, err := project.ReadManifest(os.DirFS(proj), "")
	if err != nil {
		t.Fatal(err)
	}
	if m.Target == nil || m.Target.Logix == nil || m.Target.Logix.Definitions == nil {
		t.Fatalf("no target.logix.definitions")
	}
	return m.Target.Logix.Definitions
}

func TestLogixKeptTagDataGoesBackAsUploaded(t *testing.T) {
	up := readText(t, keptUpload)
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, keptUpload}) })
	if want := "2 tags hold values the program files cannot state; definitions.L5X keeps their data as the export has it"; !strings.Contains(out, want) {
		t.Errorf("the import does not say %q:\n%s", want, out)
	}
	d := keptManifest(t, proj)
	if len(d.Tags) != 2 || d.Tags["Spare"] == "" || d.Tags["Line.s1"] == "" {
		t.Fatalf("target.logix.definitions.tags = %v, want Spare and Line.s1 alone", d.Tags)
	}
	// The file holds them as the upload has them, byte for byte, with the
	// upload's date.
	file := readText(t, filepath.Join(proj, "definitions.L5X"))
	for _, name := range []string{"Spare", "s1"} {
		el := regexp.MustCompile(`(?s)<Tag Name="` + name + `" .*?</Tag>`).FindString(up)
		if el == "" || !strings.Contains(file, el) {
			t.Errorf("definitions.L5X lacks %s as uploaded:\n%s", name, file)
		}
	}
	if !strings.Contains(file, `ExportDate="Tue Dec 01 08:30:00 2026"`) {
		t.Errorf("definitions.L5X does not carry the upload's date")
	}
	m, err := project.ReadManifest(os.DirFS(proj), "")
	if err != nil {
		t.Fatal(err)
	}
	defs, err := projectDefinitions(proj, m)
	if err != nil || defs.send().TagsFrom != "Tue Dec 01 08:30:00 2026" || len(defs.send().Tags) != 2 {
		t.Errorf("what a write sends: %v %+v", err, defs.send())
	}

	// The diff of the untouched import is clean, values included.
	diffOut, code := diffAll(t, proj, keptUpload)
	if code != 0 || !regexp.MustCompile(`SAME\s+tag Spare\n`).MatchString(diffOut) || !regexp.MustCompile(`SAME\s+tag Line.s1\n`).MatchString(diffOut) {
		t.Errorf("diff exit %d:\n%s", code, diffOut)
	}
	// A write of the whole project sends their data as uploaded, and the
	// other tags' as the project states it.
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: exit %d\n%s", code, said)
	}
	got, want := tagData(t, doc), tagData(t, up)
	for _, label := range []string{"Spare", "Line.s1"} {
		if got[label] != want[label] {
			t.Errorf("%s is written with\n%s\nwant\n%s", label, got[label], want[label])
		}
	}
	if strings.Contains(got["Line.Lamp"], "L5K") == false {
		t.Errorf("Line.Lamp lost its own data:\n%s", got["Line.Lamp"])
	}
	// naut check has nothing to say about them.
	if msg, code := checkLogix(t, proj); code != 0 || strings.Contains(msg, writer.TagDataUnkeptRule) {
		t.Errorf("check exit %d:\n%s", code, msg)
	}
}

// What the hash rests on: the tag as the project states it, and the source
// of its type. After an edit of either the project's value goes, and the
// write, check and the diff say which tag and why. Taking its line out
// sends the project's value without a word.
// The kept data goes by the controller's names, so it is found again for a
// tag, a program's tag and a block named like a keyword.
func TestLogixKeptTagDataOfKeywordNames(t *testing.T) {
	raw := readText(t, keptUpload)
	for _, r := range [][2]string{{"Spare", "Type"}, {"s1", "retain"}, {"Scaler", "Constant"}} {
		raw = regexp.MustCompile(`\b`+r[0]+`\b`).ReplaceAllString(raw, r[1])
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	if d := keptManifest(t, proj); len(d.Tags) != 2 || d.Tags["Type"] == "" || d.Tags["Line.retain"] == "" {
		t.Fatalf("target.logix.definitions.tags = %v, want Type and Line.retain", d.Tags)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Errorf("diff exit %d:\n%s", code, out)
	}
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: exit %d\n%s", code, said)
	}
	got, want := tagData(t, doc), tagData(t, raw)
	for _, label := range []string{"Type", "Line.retain"} {
		if want[label] == "" || got[label] != want[label] {
			t.Errorf("%s is written with\n%s\nwant\n%s", label, got[label], want[label])
		}
	}
	if msg, code := checkLogix(t, proj); code != 0 || strings.Contains(msg, writer.TagDataUnkeptRule) {
		t.Errorf("check exit %d:\n%s", code, msg)
	}
}

func TestLogixKeptTagDataGivesWayToAnEdit(t *testing.T) {
	notKept := func(t *testing.T, proj string, label string, others ...string) {
		t.Helper()
		doc, said, code := writeLine(t, proj)
		if code != 0 {
			t.Fatalf("write: exit %d\n%s", code, said)
		}
		got, up := tagData(t, doc), tagData(t, readText(t, keptUpload))
		if got[label] == up[label] {
			t.Errorf("%s still goes as uploaded", label)
		}
		for _, o := range others {
			if got[o] != up[o] {
				t.Errorf("%s no longer goes as uploaded", o)
			}
		}
		why := "tag " + label + " starts at the project's value, not at the value of the import's upload kept in definitions.L5X"
		if !strings.Contains(said, why) {
			t.Errorf("the write does not name %s:\n%s", label, said)
		}
		msg, code := checkLogix(t, proj)
		if code != 0 || !strings.Contains(msg, why) || !strings.Contains(msg, "["+writer.TagDataUnkeptRule+"]") {
			t.Errorf("check exit %d does not warn %q:\n%s", code, why, msg)
		}
		out, _ := diffAll(t, proj, keptUpload)
		if !regexp.MustCompile(`(REFUSED|CHANGED)\s+tag ` + regexp.QuoteMeta(label) + `\n[^\n]*\n\s+` + regexp.QuoteMeta(why)).MatchString(out) {
			t.Errorf("the diff does not name %s:\n%s", label, out)
		}
	}

	t.Run("the tag's declaration", func(t *testing.T) {
		proj := importOf(t, keptUpload)
		editOnce(t, filepath.Join(proj, "tags", "logix.yaml"), "- { name: Spare, role: state, type: Scaler }", "- { name: Spare, role: state, type: Scaler, init: { Raw: 1.0 } }")
		notKept(t, proj, "Spare", "Line.s1")
	})
	t.Run("its type's source", func(t *testing.T) {
		proj := importOf(t, keptUpload)
		editOnce(t, filepath.Join(proj, "lib", "Scaler.ld"), "{ Out := Raw * Gain }", "{ Out := Raw * Gain * 2.0 }")
		notKept(t, proj, "Spare")
		notKept(t, proj, "Line.s1")
	})
	t.Run("its line taken out", func(t *testing.T) {
		proj := importOf(t, keptUpload)
		editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
			return regexp.MustCompile(`(?m)^\s+Spare: "[0-9a-f]+"\n`).ReplaceAllString(s, "")
		})
		doc, said, code := writeLine(t, proj)
		if code != 0 || tagData(t, doc)["Spare"] == tagData(t, readText(t, keptUpload))["Spare"] {
			t.Fatalf("exit %d, Spare still as uploaded:\n%s", code, said)
		}
		if msg, _ := checkLogix(t, proj); strings.Contains(msg, writer.TagDataUnkeptRule) {
			t.Errorf("check warns of a tag no longer kept:\n%s", msg)
		}
	})
	t.Run("a description is no part of it", func(t *testing.T) {
		proj := importOf(t, keptUpload)
		editOnce(t, filepath.Join(proj, "tags", "logix.yaml"), "- { name: Spare, role: state, type: Scaler }", "- { name: Spare, role: state, type: Scaler, desc: a spare scaler }")
		doc, said, code := writeLine(t, proj)
		if code != 0 || tagData(t, doc)["Spare"] != tagData(t, readText(t, keptUpload))["Spare"] {
			t.Fatalf("exit %d, Spare not as uploaded after a description:\n%s", code, said)
		}
	})
}

// A project whose upload has no definition that no program uses keeps the
// tags' data all the same: the file then holds tags alone, and the manifest
// lists no sources.
func TestLogixKeptTagDataWithoutUnusedDefinitions(t *testing.T) {
	up := readText(t, keptUpload)
	for _, name := range []string{"BatchTotal", "LevelWatch"} {
		up = regexp.MustCompile(`(?s)<AddOnInstructionDefinition Name="`+name+`".*?</AddOnInstructionDefinition>\n`).ReplaceAllString(up, "")
	}
	for _, name := range []string{"BatchPlan", "ShortText", "StepData"} {
		up = regexp.MustCompile(`(?s)<DataType Name="`+name+`".*?</DataType>\n`).ReplaceAllString(up, "")
	}
	path := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(path, []byte(up), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, path)
	d := keptManifest(t, proj)
	if len(d.Sources) != 0 || len(d.Tags) != 2 {
		t.Fatalf("sources %v, tags %v", d.Sources, d.Tags)
	}
	if out, code := diffAll(t, proj, path); code != 0 {
		t.Errorf("diff exit %d:\n%s", code, out)
	}
	doc, said, code := writeLine(t, proj)
	if code != 0 || tagData(t, doc)["Spare"] != tagData(t, up)["Spare"] {
		t.Errorf("exit %d:\n%s", code, said)
	}
}

// A TIMER's data is one the diff reads, the preset the program's among it:
// even one whose upload holds it in the packed L5K form alone reads
// CHANGED, never REFUSED, so the import never keeps a timer's or a
// counter's data, and a preset recorded for an online edit (logix-base.json)
// and a kept value never speak for the same tag.
func TestLogixKeptTagDataNeverATimersPreset(t *testing.T) {
	up := strings.Replace(readText(t, keptUpload), `<Tag Name="Spare" `, `<Tag Name="Dwell" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[[0,5000,1200]]]>
</Data>
</Tag>
<Tag Name="Spare" `, 1)
	path := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(path, []byte(up), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, path)
	if d := keptManifest(t, proj); d.Tags["Dwell"] != "" || d.Tags["Spare"] == "" {
		t.Fatalf("tags %v", d.Tags)
	}
	if out, _ := diffAll(t, proj, path); !regexp.MustCompile(`CHANGED\s+tag Dwell\n`).MatchString(out) {
		t.Errorf("Dwell is not CHANGED:\n%s", out)
	}
}

// A download to a controller that has the tag as it is keeps the
// controller's value: the kept data goes only where a download writes the
// project's value (logix/deploy's PlanValues decides).
func TestLogixKeptTagDataDownloadKeepsTheControllersValue(t *testing.T) {
	proj := importOf(t, keptUpload)
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: exit %d\n%s", code, said)
	}
	gen, err := l5x.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	// The controller runs on, and Spare's Gain is 9.0 now.
	ctl := strings.Replace(readText(t, keptUpload), "[[1,0.00000000e+000,0.00000000e+000,4.00000000e+000]]", "[[1,0.00000000e+000,0.00000000e+000,9.00000000e+000]]", 1)
	plan, err := deploy.PlanValues(gen, []byte(ctl))
	if err != nil {
		t.Fatal(err)
	}
	sent, err := plan.Apply([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if got := tagData(t, string(sent))["Spare"]; got != tagData(t, ctl)["Spare"] {
		t.Errorf("Spare goes as\n%s\nnot as the controller has it", got)
	}
}

// Only a definition whose sides differ in packed L5K default data alone may
// go as the controller had it in place of the writer's own.
func TestLogixOnlyL5KDefaults(t *testing.T) {
	up := readText(t, defsUpload)
	kept := writer.Definition{Name: "LevelWatch", AOI: true, XML: element(t, up, "LevelWatch")}
	without := kept
	without.XML = l5kDefaultRe.ReplaceAllString(kept.XML, "")
	if !onlyL5KDefaults(kept, without) {
		t.Errorf("an L5K default alone is a difference")
	}
	decorated := without
	decorated.XML = strings.Replace(without.XML, `<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>`, `<DataValueMember Name="EnableIn" DataType="BOOL" Value="0"/>`, 1)
	if decorated.XML == without.XML || onlyL5KDefaults(kept, decorated) {
		t.Errorf("a Decorated default that differs is let through")
	}
	logic := without
	logic.XML = strings.Replace(without.XML, "GT(Inner.Out,50.0)", "GT(Inner.Out,60.0)", 1)
	if logic.XML == without.XML || onlyL5KDefaults(kept, logic) {
		t.Errorf("a difference in logic is let through")
	}
}

// A recorded project's download plan names a new tag that starts at the
// value of the import's upload, and one that does not, with why.
func TestLogixKeptNewTagsInTheRecordedPlan(t *testing.T) {
	kept := `<Data Format="L5K">
<![CDATA[[1,0.0,0.0,4.0]]]>
</Data>`
	piece := func(data string) diff.Piece {
		return diff.Piece{XML: []byte(`<RSLogix5000Content><Controller Name="C"><Tags>
<Tag Name="Spare" TagType="Base" DataType="Scaler">` + data + `</Tag>
<Tag Name="Other" TagType="Base" DataType="Scaler"></Tag>
</Tags></Controller></RSLogix5000Content>`)}
	}
	defs := &logixDefs{carried: &writer.Carried{
		Tags:     []writer.KeptTag{{Label: "Spare", Data: kept}},
		TagsFrom: "Tue Dec 01 08:30:00 2026",
		Unsent:   []writer.UnsentTag{{Label: "Other", Why: "tag Other starts at the project's value: why"}},
	}, tagNotes: map[string]string{"other": "tag Other starts at the project's value: why"}}
	p := &deploy.OntoPlan{Tags: []deploy.OntoItem{{Name: "Spare"}, {Name: "Other"}}}
	keptNewTags(p, defs, []diff.Piece{piece(kept)})
	if got := p.Tags[0].String(); got != "Spare: starts at the value of the import's upload (Tue Dec 01 08:30:00 2026)" {
		t.Errorf("Spare: %s", got)
	}
	if got := p.Tags[1].String(); got != "Other: tag Other starts at the project's value: why" {
		t.Errorf("Other: %s", got)
	}
	p = &deploy.OntoPlan{Tags: []deploy.OntoItem{{Name: "Spare"}}}
	keptNewTags(p, defs, []diff.Piece{piece(`<Data Format="Decorated"></Data>`)})
	if got := p.Tags[0].String(); !strings.Contains(got, "starts at the project's value, not at the value of the import's upload") {
		t.Errorf("Spare, rendered with the project's data: %s", got)
	}
}

// keptRecorded is the kept-tag upload with a second routine, so the import
// records the program (target.logix.programs).
func keptRecorded(t *testing.T) string {
	t.Helper()
	s := readText(t, keptUpload)
	aux := "</Routine>\n<Routine Name=\"Aux\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[XIC(Lamp)OTU(Lamp);]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>\n</Routines>\n</Program>"
	if strings.Count(s, "</Routine>\n</Routines>\n</Program>") != 1 {
		t.Fatal("the upload has another shape")
	}
	s = strings.Replace(s, "</Routine>\n</Routines>\n</Program>", aux, 1)
	s = strings.Replace(s, "<![CDATA[Scaler(s1,Level)GT(s1.Out,10.0)OTE(Lamp);]]>", "<![CDATA[Scaler(s1,Level)GT(s1.Out,10.0)OTE(Lamp);]]>\n</Text>\n</Rung>\n<Rung Number=\"1\" Type=\"N\">\n<Text>\n<![CDATA[JSR(Aux,0);]]>", 1)
	return saveUpload(t, s)
}

// write --onto adds a tag gone from the controller at the project's value,
// never at the kept one: the kept data goes only with a download.
func TestLogixKeptTagDataNotOnto(t *testing.T) {
	up := keptRecorded(t)
	proj := importOf(t, up)
	if d := keptManifest(t, proj); d.Tags["Line.s1"] == "" {
		t.Fatalf("tags %v", d.Tags)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Fatalf("the recorded project's diff, exit %d:\n%s", code, out)
	}
	gone, el := tagEl(t, readText(t, up), "s1")
	goneUp := saveUpload(t, gone)
	if _, e, code := baseRun(t, "--accept", "Line.s1", "--from", goneUp, "--project", proj); code != 0 {
		t.Fatalf("exit %d:\n%s", code, e)
	}
	doc, stderr, code := ontoRun(t, proj, goneUp)
	if code != 0 || !strings.Contains(stderr, "tags to add:\n  Line.s1\n") {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	got := tagData(t, string(doc))["Line.s1"]
	if !strings.Contains(el, "3.50000000e+000") || got == "" || strings.Contains(got, "3.50000000e+000") {
		t.Errorf("write --onto adds s1 with the kept data:\n%s", got)
	}
}

// A recorded project's download plan, from the planner itself: s1 is gone
// from the controller, and the download that adds it starts it at the
// value of the import's upload, which the plan says on the new tag.
func TestLogixKeptTagDataRecordedDownloadPlan(t *testing.T) {
	up := keptRecorded(t)
	proj := importOf(t, up)
	gone, _ := tagEl(t, readText(t, up), "s1")
	if _, e, code := baseRun(t, "--accept", "Line.s1", "--from", saveUpload(t, gone), "--project", proj); code != 0 {
		t.Fatalf("exit %d:\n%s", code, e)
	}
	uf, err := l5x.Parse([]byte(gone))
	if err != nil {
		t.Fatal(err)
	}
	p, err := planLogixProject("naut logix deploy", proj, []byte(gone), uf, nil, true, "", true)
	if err != nil {
		t.Fatal(err)
	}
	var said string
	for _, it := range p.Tags {
		if it.Name == "Line.s1" {
			said = it.String()
		}
	}
	if want := "Line.s1: Scaler; starts at the value of the import's upload (Tue Dec 01 08:30:00 2026)"; !strings.Contains(said, want) {
		t.Errorf("the plan's new tag says %q, want %q; tags %v", said, want, p.Tags)
	}
	// write --onto plans the same tag at the project's value, unnamed.
	p, err = planLogixOnto("naut logix write", proj, []byte(gone), uf, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	said = ""
	for _, it := range p.Tags {
		if it.Name == "Line.s1" {
			said = it.String()
		}
	}
	if said == "" || strings.Contains(said, "import's upload") {
		t.Errorf("write --onto: %q; tags %v", said, p.Tags)
	}
}

// A program's own block instance in an FBD routine is written by the FBD
// writer, which has no place for kept data: the import does not keep it,
// and the diff stays REFUSED for it rather than claim it. A controller
// instance of the same block is kept.
func TestLogixKeptTagDataNotForAnFBDProgramsOwnInstance(t *testing.T) {
	up := splitFBDAOIUpload(t)
	editFile(t, up, func(s string) string {
		const body = "<LocalTags/>\n<Routines>\n<Routine Name=\"Logic\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[XIC(Go)OTE(Q);]]>"
		if strings.Count(s, body) != 1 {
			t.Fatalf("the upload has another shape")
		}
		s = strings.Replace(s, body, "<LocalTags>\n<LocalTag Name=\"Hold\" DataType=\"DINT\" Radix=\"Decimal\" ExternalAccess=\"None\">\n<DefaultData Format=\"L5K\">\n<![CDATA[0]]>\n</DefaultData>\n<DefaultData Format=\"Decorated\">\n<DataValue DataType=\"DINT\" Radix=\"Decimal\" Value=\"0\"/>\n</DefaultData>\n</LocalTag>\n</LocalTags>"+strings.TrimPrefix(body, "<LocalTags/>"), 1)
		for _, n := range []string{"Beat", "Beat2"} {
			head := `<Tag Name="` + n + `" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write">` + "\n"
			if strings.Count(s, head) != 1 {
				t.Fatalf("no %s", n)
			}
			s = strings.Replace(s, head, head+"<Data Format=\"L5K\">\n<![CDATA[[1,7]]]>\n</Data>\n", 1)
		}
		return s
	})
	proj := importOf(t, up)
	if d := keptManifest(t, proj); len(d.Tags) != 1 || d.Tags["Beat2"] == "" {
		t.Fatalf("tags %v, want Beat2 alone", d.Tags)
	}
	out, _ := diffAll(t, proj, up)
	if !regexp.MustCompile(`SAME\s+tag Beat2\n`).MatchString(out) || !regexp.MustCompile(`REFUSED\s+tag Line.Beat\n`).MatchString(out) {
		t.Errorf("want Beat2 SAME and Line.Beat REFUSED:\n%s", out)
	}
}

// A controller instance an FBD routine calls, with a pin no wire drives: its
// value is a stored setting the source states in the instance's initializer,
// which no declaration's element carries. The kept data holds it as the
// upload had it, so an edit to the setting ends the kept data, by name.
// fbdSettingUpload is the split upload whose FBD routine calls the
// controller instance Beat2 with its pin Go unwired, a stored setting
// (Go = 1), and an L5K form of Beat2's data the project cannot state.
func fbdSettingUpload(t *testing.T) string {
	t.Helper()
	up := splitFBDAOIUpload(t)
	editFile(t, up, func(s string) string {
		for _, r := range [][2]string{
			{`Operand="Beat" VisiblePins="Go Q"`, `Operand="Beat2" VisiblePins="Go Q"`},
			{`<Wire FromID="0" ToID="2" ToParam="Go"/>` + "\n", ""},
			{`<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="false"/>` + "\n", ""},
		} {
			if strings.Count(s, r[0]) != 1 {
				t.Fatalf("the upload does not have %q once", r[0])
			}
			s = strings.Replace(s, r[0], r[1], 1)
		}
		head := `<Tag Name="Beat2" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write">` + "\n"
		at := strings.Index(s, head)
		el := s[at : at+strings.Index(s[at:], "</Tag>")]
		set := strings.Replace(el, `<DataValueMember Name="Go" DataType="BOOL" Value="0"/>`, `<DataValueMember Name="Go" DataType="BOOL" Value="1"/>`, 1)
		set = strings.Replace(set, head, head+"<Data Format=\"L5K\">\n<![CDATA[[3,7]]]>\n</Data>\n", 1)
		if set == el {
			t.Fatal("Beat2 has another shape")
		}
		return strings.Replace(s, el, set, 1)
	})
	return up
}

func TestLogixKeptTagDataGivesWayToAnFBDSetting(t *testing.T) {
	up := fbdSettingUpload(t)
	proj := importOf(t, up)
	if d := keptManifest(t, proj); len(d.Tags) != 1 || d.Tags["Beat2"] == "" {
		t.Fatalf("tags %v, want Beat2 alone", d.Tags)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Fatalf("the import differs from its upload (exit %d):\n%s", code, out)
	}
	editOnce(t, filepath.Join(proj, "Line_Logic.fbd"), "Go := TRUE", "Go := FALSE")
	out, _ := diffAll(t, proj, up)
	if !regexp.MustCompile(`REFUSED\s+tag Beat2\n`).MatchString(out) {
		t.Errorf("the edited setting does not end the kept data:\n%s", out)
	}
	if said, _ := checkLogix(t, proj); !strings.Contains(said, writer.TagDataUnkeptRule) || !strings.Contains(said, "tag Beat2 starts at the project's value") {
		t.Errorf("naut check does not name Beat2:\n%s", said)
	}
}

// A tag holds a timer, counter or control when its type is one, or a type
// it is built on, at any depth, uses one: such a tag's data is kept only
// when its presets are the project's (logixkeptpresets.go).
func TestLogixKeptTagTiming(t *testing.T) {
	byName := map[string]writer.Definition{
		"pump":   {Name: "Pump", Uses: []string{"REAL", "Delay"}},
		"delay":  {Name: "Delay", Uses: []string{"TIMER"}},
		"sorter": {Name: "Sorter", Uses: []string{"CONTROL"}},
		"spare":  {Name: "Spare", Uses: []string{"DINT"}},
	}
	for typ, want := range map[string]bool{"TIMER": true, "fbd_counter": true, "Delay": true, "Pump": true, "Sorter": true, "Spare": false, "REAL": false} {
		if got := timing(typ, byName); got != want {
			t.Errorf("timing(%s) = %v, want %v", typ, got, want)
		}
	}
}

// A tag whose type holds a timer: the kept data would carry its preset,
// and a literal preset is code (logixkeptpresets.go). Scaler's local Dly
// is a TIMER no rung runs: the project states no literal preset for it,
// and no logic sets one, so neither instance is kept, and both stay
// REFUSED by name, as without the kept data; the import says why.
func TestLogixKeptTagDataNotForATypeWithATimer(t *testing.T) {
	up := filepath.Join(t.TempDir(), "up.L5X")
	s := readText(t, keptUpload)
	for _, r := range [][2]string{
		{"<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"2.0\"/>\n</DefaultData>\n</LocalTag>\n</LocalTags>", "<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"2.0\"/>\n</DefaultData>\n</LocalTag>\n" + `<LocalTag Name="Dly" DataType="TIMER" ExternalAccess="None">
<DefaultData Format="L5K">
<![CDATA[[0,5000,0]]]>
</DefaultData>
<DefaultData Format="Decorated">
<Structure DataType="TIMER">
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"/>
<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="EN" DataType="BOOL" Value="0"/>
<DataValueMember Name="TT" DataType="BOOL" Value="0"/>
<DataValueMember Name="DN" DataType="BOOL" Value="0"/>
</Structure>
</DefaultData>
</LocalTag>
</LocalTags>`},
		{"4.00000000e+000]]]>", "4.00000000e+000,[0,2000,0]]]]>"},
		{"3.50000000e+000]]]>", "3.50000000e+000,[0,2000,0]]]]>"},
	} {
		if strings.Count(s, r[0]) != 1 {
			t.Fatalf("the fixture does not have %q once", r[0])
		}
		s = strings.Replace(s, r[0], r[1], 1)
	}
	if err := os.WriteFile(up, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, said := importSays(t, up)
	if m, err := project.ReadManifest(os.DirFS(proj), ""); err != nil || m.Target.Logix.Definitions != nil && len(m.Target.Logix.Definitions.Tags) > 0 {
		t.Errorf("tags kept, want none (%v)", err)
	}
	if want := "does not keep the data of tag Spare: Scaler's timer Dly has no literal preset in the project, and its logic does not set one"; !strings.Contains(said, want) {
		t.Errorf("the import does not say %q:\n%s", want, said)
	}
	out, _ := diffAll(t, proj, up)
	for _, tag := range []string{"Spare", "Line.s1"} {
		if !regexp.MustCompile(`REFUSED\s+tag ` + regexp.QuoteMeta(tag) + `\n`).MatchString(out) {
			t.Errorf("%s is not REFUSED by name:\n%s", tag, out)
		}
	}
}

// A project whose only Logix write is one FBD routine keeps no tag's
// data: no command of it would send it (its download keeps the
// controller's values and refuses an empty controller and
// --reset-values), so the diff stays REFUSED for the tag, as without it,
// and the import claims no download.
func TestLogixKeptTagDataNotInAOneFBDRoutineProject(t *testing.T) {
	up := fbdSettingUpload(t)
	editFile(t, up, func(s string) string {
		for _, r := range []string{"Ladder", "Calc", "MainRoutine", "Manual"} {
			re := regexp.MustCompile(`(?s)<Routine Name="` + r + `" .*?</Routine>\n`)
			if !re.MatchString(s) {
				t.Fatalf("no routine %s", r)
			}
			s = re.ReplaceAllString(s, "")
		}
		return strings.Replace(s, `MainRoutineName="MainRoutine"`, `MainRoutineName="Logic"`, 1)
	})
	proj := filepath.Join(t.TempDir(), "proj")
	said := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	m := readText(t, filepath.Join(proj, project.ManifestName))
	if !strings.Contains(m, "program: Line.fbd") || strings.Contains(m, "programs:") {
		t.Fatalf("not a project of one FBD routine:\n%s", m)
	}
	if regexp.MustCompile(`\n\s+tags:\n`).MatchString(m) {
		t.Errorf("tags kept:\n%s", m)
	}
	if strings.Contains(said, "hold values the program files cannot state") || strings.Contains(said, "holds values the program files cannot state") {
		t.Errorf("the import claims kept data:\n%s", said)
	}
	if out, _ := diffAll(t, proj, up); !regexp.MustCompile(`REFUSED\s+tag Beat2\n`).MatchString(out) {
		t.Errorf("Beat2 is not REFUSED:\n%s", out)
	}
}

// An FBD routine's tag whose data the project states otherwise (an output
// the block rewrites each scan, here Q = 1 at the upload): kept, so a
// download that adds it starts it as the upload had it, and the diff
// reads SAME, but says the project's own value is another.
func TestLogixKeptTagDataSaysTheProjectsOwnValue(t *testing.T) {
	// Beat2's Go is wired, so the import states no initializer for it, and
	// the upload's stored 1 is not the project's own value.
	up := splitFBDAOIUpload(t)
	editFile(t, up, func(s string) string {
		if strings.Count(s, `Operand="Beat" VisiblePins="Go Q"`) != 1 {
			t.Fatal("the upload has no single Beat block")
		}
		s = strings.Replace(s, `Operand="Beat" VisiblePins="Go Q"`, `Operand="Beat2" VisiblePins="Go Q"`, 1)
		head := `<Tag Name="Beat2" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write">` + "\n"
		at := strings.Index(s, head)
		el := s[at : at+strings.Index(s[at:], "</Tag>")]
		set := strings.Replace(el, `<DataValueMember Name="Go" DataType="BOOL" Value="0"/>`, `<DataValueMember Name="Go" DataType="BOOL" Value="1"/>`, 1)
		if set == el {
			t.Fatalf("Beat2 has another shape:\n%s", el)
		}
		return strings.Replace(s, el, set, 1)
	})
	proj := importOf(t, up)
	if d := keptManifest(t, proj); d == nil || d.Tags["Beat2"] == "" {
		t.Fatalf("Beat2 is not kept: %+v", d)
	}
	// Without -v too: a SAME with a word to say is shown.
	out, _, code := diffRun(t, proj, up)
	if code != 0 || !regexp.MustCompile(`SAME\s+tag Beat2\n\s+kept as the import's upload had it \(definitions.L5X\); the project's own value is another: initial value differs: upload map\[[^\n]*Go:true`).MatchString(out) {
		t.Errorf("exit %d; Beat2 does not say the project's own value:\n%s", code, out)
	}
}
