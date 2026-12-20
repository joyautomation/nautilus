package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// defsVariant is the import of the fixture with edits: pairs of old and new
// text, each of which must be there.
func defsVariant(t *testing.T, pairs ...string) (proj, up string) {
	t.Helper()
	raw := readText(t, defsUpload)
	for i := 0; i < len(pairs); i += 2 {
		if !strings.Contains(raw, pairs[i]) {
			t.Fatalf("%s has no %q", defsUpload, pairs[i])
		}
		raw = strings.Replace(raw, pairs[i], pairs[i+1], 1)
	}
	up = filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return importOf(t, up), up
}

const (
	planTag    = `<Tag Name="%" TagType="Base" DataType="BatchPlan" Constant="false" ExternalAccess="Read/Write"/>` + "\n"
	sfcProgram = `<Program Name="Seq" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="p2" TagType="Base" DataType="BatchPlan" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Main" Type="SFC">
<SFCContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
</SFCContent>
</Routine>
</Routines>
</Program>
`
	stProgram = `<Program Name="Calc" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="n" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[n := 1;]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
`
	hiddenAOI = `<EncodedData EncodedType="AddOnInstructionDefinition" Name="Hidden1" Revision="1.0" EncryptionConfig="2">
QUJDREVGR0g=
</EncodedData>`
)

// memberMod is an edit of the upload for defsVariant: StepData's member
// constant is called true, which the writer refuses (Logix's literal; a
// member called mod, and, or, not or xor is written, and is no longer one the
// writer cannot carry).
var memberMod = []string{`Name="constant"`, `Name="true"`, "Steps[0].constant", "Steps[0].true"}

// What an import keeps is what the write of that import leaves out, so an
// untouched import never refuses its own write: not for a type only a tag
// the writer drops is of, and not for one a program the import cannot carry
// uses.
func TestLogixFreshImportNeverRefusesItsOwnDefinitions(t *testing.T) {
	for name, pairs := range map[string][]string{
		"a tag the writer leaves out":        append([]string{"<Tags/>\n<Programs>", "<Tags>\n" + strings.Replace(planTag, "%", "plan1", 1) + "</Tags>\n<Programs>"}, memberMod...),
		"a program the import does not have": {"</Programs>", sfcProgram + "</Programs>"},
	} {
		t.Run(name, func(t *testing.T) {
			proj, up := defsVariant(t, pairs...)
			doc, said, code := writeLine(t, proj)
			if code != 0 {
				t.Fatalf("write: exit %d:\n%s", code, said)
			}
			out, _ := diffAll(t, proj, up)
			for _, n := range []string{"BatchPlan", "StepData", "ShortText", "BatchTotal", "LevelWatch"} {
				if element(t, doc, n) != element(t, readText(t, up), n) {
					t.Errorf("%s is not the controller's", n)
				}
				if !regexp.MustCompile(`(?m)^SAME\s+(udt|aoi) ` + n + `$`).MatchString(out) {
					t.Errorf("%s is not SAME:\n%s", n, out)
				}
			}
		})
	}
}

// A write that is not the whole project's would leave the kept definitions
// out: refused, with the way that sends them.
func TestLogixWriteOfOneProgramDoesNotDropTheKeptDefinitions(t *testing.T) {
	refused := func(t *testing.T, file string, want ...string) {
		t.Helper()
		out := filepath.Join(t.TempDir(), "o.L5X")
		said, code := captureStderr(t, func() int {
			c := 0
			captureStdout(t, func() int { c = runLogixWrite([]string{file, "-o", out}); return c })
			return c
		})
		if _, err := os.Stat(out); code != 2 || err == nil {
			t.Errorf("exit %d, want 2 and nothing written", code)
		}
		for _, w := range want {
			if !strings.Contains(said, w) {
				t.Errorf("the write does not say %q:\n%s", w, said)
			}
		}
		if strings.Contains(said, "take target.logix.definitions out") {
			t.Errorf("the write advises dropping the definitions:\n%s", said)
		}
	}
	t.Run("several tasks", func(t *testing.T) {
		proj, _ := defsVariant(t, "</Programs>", stProgram+"</Programs>", `<ScheduledProgram Name="Line"/>`, `<ScheduledProgram Name="Line"/><ScheduledProgram Name="Calc"/>`)
		line := filepath.Join(proj, "Line.ld")
		refused(t, line, "definitions.L5X is kept for the controller (5 definitions no program here uses)", "a write of Line.ld alone leaves them out", "several tasks",
			"naut logix write --project DIR --onto UPLOAD.L5X", "naut logix deploy --online", "leave the controller's own in place", "target.logix.programs, which nautilus.yaml does not have")
		// The file is read on this way too.
		editOnce(t, filepath.Join(proj, "definitions.L5X"), "Total + 1.0", "Total + 2.0")
		refused(t, line, "is not the file naut logix import wrote")
		// A project that keeps none writes the program alone.
		dropDefinitions(t, proj)
		if doc, said, code := writeLine(t, proj); code != 0 || element(t, doc, "Scaler") == "" {
			t.Errorf("exit %d:\n%s", code, said)
		}
	})
	t.Run("a file the task does not name", func(t *testing.T) {
		proj, _ := defsProject(t)
		other := filepath.Join(proj, "Other.ld")
		if err := os.WriteFile(other, []byte(readText(t, filepath.Join(proj, "Line.ld"))), 0o644); err != nil {
			t.Fatal(err)
		}
		refused(t, other, "a write of Other.ld alone leaves them out; the project's program is Line.ld, whose write sends them")
	})
	t.Run("a recorded program", func(t *testing.T) {
		up := splitAOIUpload(t)
		editFile(t, up, func(s string) string {
			return strings.Replace(s, "</AddOnInstructionDefinitions>", strings.ReplaceAll(element(t, readText(t, defsUpload), "Scaler"), "Scaler", "Spare")+"\n</AddOnInstructionDefinitions>", 1)
		})
		proj := importOf(t, up)
		refused(t, filepath.Join(proj, "Line_Manual.ld"), "naut logix write --project DIR --onto UPLOAD.L5X")
	})
}

// A module's own type is in the export but is nobody's to keep, so the diff
// does not say a fresh import would.
func TestLogixDiffOfAModulesOwnTypeSaysNothingOfAnImport(t *testing.T) {
	proj, up := defsVariant(t, "</DataTypes>", `<DataType Name="AB:Thing:I:0" Family="NoFamily" Class="IO">
<Members>
<Member Name="Data" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>`)
	if out, _ := diffAll(t, proj, up); !strings.Contains(out, "udt AB:Thing:I:0\n") || strings.Contains(out, "leave it off the controller") {
		t.Errorf("want the type named, and no word of the write:\n%s", out)
	}
}

// A source-protected Add-On Instruction has no source nautilus could write:
// it goes back as the export has it, and ahead of one built on it.
func TestLogixSourceProtectedInstructionGoesBack(t *testing.T) {
	proj, up := defsVariant(t,
		`<AddOnInstructionDefinition Name="LevelWatch"`, hiddenAOI+"\n"+`<AddOnInstructionDefinition Name="LevelWatch"`,
		`<LocalTag Name="Inner" DataType="Scaler" ExternalAccess="None">`, `<LocalTag Name="H" DataType="Hidden1" ExternalAccess="None"/>`+"\n"+`<LocalTag Name="Inner" DataType="Scaler" ExternalAccess="None">`)
	doc, said, code := writeLine(t, proj)
	h, w := strings.Index(doc, hiddenAOI), strings.Index(doc, `<AddOnInstructionDefinition Name="LevelWatch"`)
	if code != 0 || h < 0 || w < h {
		t.Fatalf("exit %d, Hidden1 at %d, LevelWatch at %d:\n%s", code, h, w, said)
	}
	// Nobody can say what is in it, so the diff does not say SAME.
	if out, code := diffAll(t, proj, up); code != 3 || !regexp.MustCompile(`(?m)^REFUSED\s+aoi Hidden1$`).MatchString(out) {
		t.Errorf("exit %d:\n%s", code, out)
	}
	// Left off, it takes the one built on it along.
	dropSource(t, proj, "Hidden1")
	if doc, said, code := writeLine(t, proj); code == 0 || doc != "" || !strings.Contains(said, "LevelWatch goes back as the controller had it, and is built on Hidden1, which is no longer sent") {
		t.Errorf("exit %d:\n%s", code, said)
	}
}

// Logix refuses an Add-On Instruction that stands before one it uses. A
// written one brings what it is built on, so the written ones go first.
func TestLogixWrittenAndKeptInstructionsAreInAnOrderLogixTakes(t *testing.T) {
	order := func(doc string) string {
		var out []string
		for _, m := range regexp.MustCompile(`<AddOnInstructionDefinition Name="([^"]+)"`).FindAllStringSubmatch(doc, -1) {
			out = append(out, m[1])
		}
		return strings.Join(out, " ")
	}
	// No program uses Scaler: all three are kept, in the export's order.
	unused := []string{
		"Scaler(s1,Level)GT(s1.Out,10.0)", "GT(Level,10.0)",
	}
	raw := readText(t, defsUpload)
	s1 := regexp.MustCompile(`(?s)<Tag Name="s1".*?</Tag>\n`).FindString(raw)
	proj, _ := defsVariant(t, append(unused, s1, "")...)
	doc, said, code := writeLine(t, proj)
	if got := order(doc); code != 0 || got != "BatchTotal Scaler LevelWatch" {
		t.Fatalf("exit %d, order %q:\n%s", code, got, said)
	}
	// A program uses LevelWatch now: it is written, and Scaler with it.
	line := filepath.Join(proj, "Line.ld")
	editOnce(t, line, "    Level : REAL;", "    w1    : LevelWatch;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    w1:LevelWatch(Value := Level)\n")
	dropSource(t, proj, "LevelWatch")
	doc, said, code = writeLine(t, proj)
	if got := order(doc); code != 0 || got != "Scaler LevelWatch BatchTotal" {
		t.Errorf("exit %d, order %q:\n%s", code, got, said)
	}
	// A chain of three, used at its end and not used at all.
	watch := element(t, raw, "LevelWatch")
	top := strings.NewReplacer(`Name="LevelWatch"`, `Name="TopWatch"`, `DataType="Scaler"`, `DataType="LevelWatch"`, `Name="Scaler"`, `Name="LevelWatch"`,
		"Scaler(Inner,Value)GT(Inner.Out,50.0)", "LevelWatch(Inner,Value)XIC(Inner.High)").Replace(watch)
	proj, _ = defsVariant(t, watch, watch+"\n"+top)
	doc, said, code = writeLine(t, proj)
	if got := order(doc); code != 0 || got != "Scaler BatchTotal LevelWatch TopWatch" {
		t.Errorf("exit %d, order %q:\n%s", code, got, said)
	}
	line = filepath.Join(proj, "Line.ld")
	editOnce(t, line, "    Level : REAL;", "    w1    : TopWatch;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    w1:TopWatch(Value := Level)\n")
	dropSource(t, proj, "LevelWatch")
	dropSource(t, proj, "TopWatch")
	doc, said, code = writeLine(t, proj)
	if got := order(doc); code != 0 || got != "Scaler LevelWatch TopWatch BatchTotal" {
		t.Errorf("exit %d, order %q:\n%s", code, got, said)
	}
	// The other way round: a kept one on a written one.
	proj, _ = defsProject(t)
	doc, said, code = writeLine(t, proj)
	if got := order(doc); code != 0 || got != "Scaler BatchTotal LevelWatch" {
		t.Errorf("exit %d, order %q:\n%s", code, got, said)
	}
}

// A type nautilus has to respell (Var) goes back under the controller's name,
// once: from source when a program uses it, as the controller had it when
// none does.
func TestLogixUsedDefinitionWithAKeywordName(t *testing.T) {
	const odd = `<DataType Name="Var" Family="NoFamily" Class="User">
<Members>
<Member Name="Level" DataType="REAL" Dimension="0" Radix="Float" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
`
	// Used at the import, it goes from source as it always did, and is not
	// kept beside that.
	proj, _ := defsVariant(t, "</DataTypes>", odd+"</DataTypes>",
		`<Tag Name="Lamp"`, `<Tag Name="vv" TagType="Base" DataType="Var" Constant="false" ExternalAccess="Read/Write"/>`+"\n"+`<Tag Name="Lamp"`,
		"GT(s1.Out,10.0)", "GT(vv.Level,10.0)")
	if doc, said, code := writeLine(t, proj); code != 0 || strings.Count(doc, `Name="Var"`) != 1 || strings.Contains(doc, "Var_") {
		t.Errorf("used at the import (exit %d):\n%s", code, said)
	}

	proj, up := defsVariant(t, "</DataTypes>", odd+"</DataTypes>")
	if doc, said, code := writeLine(t, proj); code != 0 || !strings.Contains(doc, strings.TrimSpace(odd)) {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	line := filepath.Join(proj, "Line.ld")
	editOnce(t, line, "    Level : REAL;", "    vv    : Var_;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    GT(vv.Level, 3.0) ( Lamp )\n")
	if doc, said, code := writeLine(t, proj); code != 0 || strings.Count(doc, `<DataType Name="Var"`) != 1 || strings.Contains(doc, "Var_") {
		t.Errorf("used by a program now (exit %d):\n%s\n%s", code, said, doc)
	}
	if out, _ := diffAll(t, proj, up); !regexp.MustCompile(`SAME\s+udt Var\n`).MatchString(out) {
		t.Errorf("udt Var is not SAME against the upload it came from:\n%s", out)
	}
}

// A preset the source states is a value the project may send, so
// --ignore-values lists it at both values; the exit code stays, since a
// preset tuned on the controller looks the same.
func TestLogixDiffIgnoreValuesListsTheSettings(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	run := func(args ...string) (string, int) {
		code := 0
		out := captureStdout(t, func() int {
			code = runLogixDiff(append(args, "--ignore-values", "--project", proj, up))
			return code
		})
		return out, code
	}
	type report struct {
		OK       bool `json:"ok"`
		Settings *[]struct {
			Name, Routine, Upload, Project string
		} `json:"settings"`
		Unread []string `json:"settings_unread"`
	}
	asJSON := func() report {
		t.Helper()
		out, _ := run("--json")
		var r report
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if out, code := run(); code != 0 || strings.Contains(out, "block setting") {
		t.Fatalf("an untouched project (exit %d):\n%s", code, out)
	}
	if r := asJSON(); !r.OK || r.Settings == nil || len(*r.Settings) != 0 || len(r.Unread) != 0 {
		t.Fatalf("an untouched project: %+v", r)
	}
	editOnce(t, filepath.Join(proj, "Line_Ladder.ld"), "T#5S", "T#7S")
	out, code := run()
	if code != 0 || !strings.Contains(out, "  Line.T1.PRE: upload 5000, project 7000 (routine Line/Ladder)\n") ||
		!strings.Contains(out, "1 block setting the source states") || !strings.Contains(out, "naut logix write --onto may send such a value") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	r := asJSON()
	if !r.OK || r.Settings == nil || len(*r.Settings) != 1 || (*r.Settings)[0].Name != "Line.T1.PRE" || (*r.Settings)[0].Upload != "5000" || (*r.Settings)[0].Project != "7000" || (*r.Settings)[0].Routine != "Line/Ladder" {
		t.Errorf("%+v", r)
	}
	// Compared in full, the difference is the tag's, and no list is there.
	if full, _, _ := diffJSON(t, proj, up); full.OK {
		t.Error("a full comparison calls the preset the same")
	}
	if out, code := diffAll(t, proj, up); code != 1 || strings.Contains(out, "block setting") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	// A routine that does not read is named, never passed over.
	editOnce(t, filepath.Join(proj, "Line_Ladder.ld"), "T#7S", "T#7S, NOPE := 1")
	if out, _ := run(); !strings.Contains(out, "block settings not compared: Line/Ladder: ") {
		t.Errorf("no word of the routine that does not read:\n%s", out)
	}
}

// naut logix deploy sends what naut logix write sends, and is refused with
// the same words before the agent is asked anything.
func TestLogixDeploySendsTheKeptDefinitions(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	proj, up := defsProject(t)
	deploy := func() (string, int) {
		code := 0
		said, _ := captureStderr(t, func() int {
			captureStdout(t, func() int { code = runLogixDeploy([]string{"--agent", url, proj}); return code })
			return code
		})
		return said, code
	}
	if said, code := deploy(); code != 0 {
		t.Fatalf("deploy: exit %d:\n%s", code, said)
	}
	for _, suffix := range []string{"/Mini.L5X", "/Mini.skeleton.L5X"} {
		doc := ""
		for name, raw := range f.files {
			if strings.HasSuffix(name, suffix) {
				doc = string(raw)
			}
		}
		for _, n := range []string{"BatchPlan", "ShortText", "StepData", "BatchTotal", "LevelWatch"} {
			if want := element(t, readText(t, up), n); element(t, doc, n) != want || strings.Count(doc, want) != 1 {
				t.Errorf("%s: %s is not the controller's, once", suffix, n)
			}
		}
	}
	editOnce(t, filepath.Join(proj, "lib", "BatchTotal.ld"), "Total + 1.0", "Total + 2.0")
	f.seen = nil
	const want = "BatchTotal is used by no program and its source was edited since the import"
	if said, code := deploy(); code == 0 || !strings.Contains(said, want) || len(f.seen) != 0 {
		t.Errorf("exit %d, the agent was asked %v:\n%s", code, f.seen, said)
	}
	if _, said, _ := writeLine(t, proj); !strings.Contains(said, want) {
		t.Errorf("the write says something else:\n%s", said)
	}
	// An edited file stops it too.
	editOnce(t, filepath.Join(proj, "definitions.L5X"), "Total + 1.0", "Total + 3.0")
	if said, code := deploy(); code == 0 || !strings.Contains(said, "is not the file naut logix import wrote") || len(f.seen) != 0 {
		t.Errorf("exit %d, the agent was asked %v:\n%s", code, f.seen, said)
	}
}

// A served download writes the text it is sent and decides on the saved
// project: a text that no longer uses a definition the saved one does would
// take it off the controller without a word. Refused by name, the plan and
// the download, before the agent is asked anything.
func TestLogixServeDownloadOfATextThatDroppedADefinition(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("NAUTILUS_TOKEN", "")
	host, port, _ := emulateSpec(t, moduleIOController())
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	// LevelWatch without its local tag of Scaler, so its source is the
	// controller's and a program can use it as it is.
	raw := strings.Replace(readText(t, defsUpload), "Scaler(Inner,Value)GT(Inner.Out,50.0)", "GT(Value,50.0)", 1)
	raw = regexp.MustCompile(`(?s)<LocalTag Name="Inner".*?</LocalTag>\n`).ReplaceAllString(raw, "")
	raw = strings.Replace(raw, "<Dependencies>\n<Dependency Type=\"AddOnInstructionDefinition\" Name=\"Scaler\"/>\n</Dependencies>\n", "", 1)
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	f.controllerL5X = raw
	editOnce(t, filepath.Join(proj, "nautilus.yaml"), "    controller: Mini\n", "    controller: Mini\n    agent: "+agent+"\n    comm-path: AB_ETH-1\\10.0.0.5\\Backplane\\0\n    downloads: allowed\n    writes: allowed\n")
	line := filepath.Join(proj, "Line.ld")
	without := readText(t, line)
	editOnce(t, line, "    Level : REAL;", "    w1    : LevelWatch;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    w1:LevelWatch(Value := Level)\n")
	base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms", "--project", proj)

	token := planToken(t, base, readText(t, line)) // the saved text is taken
	for mode, req := range map[string]map[string]any{
		"plan":     {"mode": "plan", "source": without},
		"download": {"mode": "download", "source": without, "confirm": "Mini", "plan": token, "programMode": true},
	} {
		f.seen = nil
		body, _ := json.Marshal(req)
		res, err := http.Post(base+"/api/logix/deploy", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		said, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(said), "LevelWatch would be left out: the project as saved uses it") {
			t.Errorf("%s: LevelWatch is dropped without a word:\n%s", mode, said)
		}
		for _, call := range f.seen {
			if strings.HasSuffix(call, "/download") || strings.Contains(call, "L5X") {
				t.Errorf("%s: the agent was sent something: %v", mode, f.seen)
				break
			}
		}
	}
}

// The same for a definition sources: does not list, kept in the file as the
// base of one that goes back: LevelWatch would go without its Scaler.
func TestLogixTextThatDroppedTheBaseOfAKeptDefinition(t *testing.T) {
	proj, _ := defsProject(t)
	p, err := loadLogixProject(proj)
	if err != nil {
		t.Fatal(err)
	}
	opts := writer.Options{Libs: p.target.Libs, Definitions: p.target.Definitions}
	if doc, diags, err := writer.Write(p.source, opts); err != nil || len(diags) > 0 || element(t, string(doc), "Scaler") == "" {
		t.Fatalf("the saved text: %v %v", diags, err)
	}
	src := strings.Replace(strings.Replace(p.source, "    s1    : Scaler;\n", "", 1), "s1:Scaler(Raw := Level) GT(s1.Out, 10.0)", "GT(Level, 10.0)", 1)
	doc, diags, err := writer.Write(src, opts)
	if err != nil || doc != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "Scaler would be left out") {
		t.Errorf("%v %v", diags, err)
	}
}

// An online edit goes while a download would be refused: the controller has
// the definition the project edited, and the edit does not touch it.
func TestLogixOnlineEditBesideARefusedDefinition(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	proj, up := defsProject(t)
	f.controllerL5X = readText(t, up)
	editOnce(t, filepath.Join(proj, "nautilus.yaml"), "    controller: Mini\n", "    controller: Mini\n    agent: "+url+"\n    comm-path: "+flagPath+"\n    writes: allowed\n")
	editOnce(t, filepath.Join(proj, "lib", "BatchTotal.ld"), "Total + 1.0", "Total + 2.0")
	editOnce(t, filepath.Join(proj, "Line.ld"), "GT(s1.Out, 10.0)", "GT(s1.Out, 11.0)")
	run := func(args ...string) string {
		said, _ := captureStderr(t, func() int {
			c := 0
			captureStdout(t, func() int { c = runLogixDeploy(append(args, proj)); return c })
			return c
		})
		return said
	}
	// The stand-in does not take the edit, so what it says at the end is
	// the verify's; that the rungs were sent is what counts.
	if said := run("--agent", url, "--online"); f.importRungs == nil {
		t.Errorf("the edit was not sent:\n%s", said)
	}
	if said := run("--agent", url); !strings.Contains(said, "BatchTotal is used by no program and its source was edited") {
		t.Errorf("a build is not refused:\n%s", said)
	}
}

// The same list of settings for a project of one task.
func TestLogixDiffIgnoreValuesListsTheSettingsOfOneTask(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Wait.ld")
	if err := os.WriteFile(src, []byte("PROGRAM Wait\nVAR\n    Go   : BOOL;\n    Lamp : BOOL;\n    T1   : TON;\nEND_VAR\nLD\n  RUNG r1\n    Go T1:TON(PT := T#5S) ( Lamp )\nEND_LD\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if said, code := captureStderr(t, func() int { return runLogixWrite([]string{src, "-o", up, "--controller", "Mini"}) }); code != 0 {
		t.Fatal(said)
	}
	proj := importOf(t, up)
	files, _ := filepath.Glob(filepath.Join(proj, "*.ld"))
	if len(files) != 1 {
		t.Fatalf("programs %v", files)
	}
	editOnce(t, files[0], "T#5S", "T#7S")
	code := 0
	out := captureStdout(t, func() int {
		code = runLogixDiff([]string{"--ignore-values", "--project", proj, up})
		return code
	})
	if code != 0 || !strings.Contains(out, "  Wait.T1.PRE: upload 5000, project 7000 (routine Wait/MainRoutine)\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	// Of several tasks, one whose file the upload has no routine for.
	proj, up = defsVariant(t, "</Programs>", stProgram+"</Programs>", `<ScheduledProgram Name="Line"/>`, `<ScheduledProgram Name="Line"/><ScheduledProgram Name="Calc"/>`)
	if err := os.Rename(filepath.Join(proj, "Line.ld"), filepath.Join(proj, "Other.ld")); err != nil {
		t.Fatal(err)
	}
	editOnce(t, filepath.Join(proj, "nautilus.yaml"), "program: Line.ld", "program: Other.ld")
	out = captureStdout(t, func() int { return runLogixDiff([]string{"--ignore-values", "--project", proj, up}) })
	if !strings.Contains(out, "block settings not compared: Other.ld: the upload has no routine of that name") {
		t.Errorf("the program left out is not named:\n%s", out)
	}
}
