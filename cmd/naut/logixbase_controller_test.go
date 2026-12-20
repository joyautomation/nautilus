package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// logix-base.json names the controller it was made from, so a base copied
// from another controller's project is refused, not believed.

const baseDoc = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="@NAME@" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="@NAME@" ProcessorType="@CPU@" MajorRev="38" MinorRev="11">
<DataTypes/>
<Modules>
<Module Name="Local" CatalogNumber="@CPU@" Vendor="1" ProductType="14" ProductCode="168" Major="38" Minor="11" ParentModule="Local" ParentModPortId="1" Inhibited="false" MajorFault="true">
<EKey State="Disabled"/>
<Ports>
<Port Id="1" Address="0" Type="ICP" Upstream="false">
<Bus Size="17"/>
</Port>
<Port Id="2" Type="Ethernet" Upstream="false">
<Bus/>
</Port>
</Ports>
</Module>
</Modules>
<Tags>
<Tag Name="A" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Y" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
@CNT@
</Tags>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="Main" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(A)OTE(Y);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[XIC(A)MOVE(3,Cnt);]]></Text></Rung>
</RLLContent></Routine>
<Routine Name="Side" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(A)OTE(Y);]]></Text></Rung>
</RLLContent></Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Fill"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`

const baseCnt = `<Tag Name="Cnt" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write"/>`

// baseUpload is the export of controller name, with Cnt or without it.
func baseUpload(t *testing.T, name, cpu string, cnt bool) (path string, raw []byte, uf *l5x.File) {
	t.Helper()
	d := strings.NewReplacer("@NAME@", name, "@CPU@", cpu, "@CNT@", map[bool]string{true: baseCnt, false: ""}[cnt]).Replace(baseDoc)
	path = saveUpload(t, d)
	raw = []byte(d)
	uf, err := l5x.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return path, raw, uf
}

func TestLogixBaseNamesItsControllerAndRefusesAnother(t *testing.T) {
	up, raw, uf := baseUpload(t, "Tank", "1756-L85E", true)
	proj := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	file := readText(t, filepath.Join(proj, deploy.BaseName))
	if !strings.Contains(file, `"controller": "Tank"`) || !strings.Contains(file, `"processorType": "1756-L85E"`) {
		t.Fatalf("the base does not name its controller:\n%s", file)
	}
	if strings.Contains(file, proj) || strings.Contains(file, os.TempDir()) {
		t.Errorf("the base names a path:\n%s", file)
	}
	if p, err := planLogixOnto("naut logix write", proj, raw, uf, nil, false, ""); err != nil || len(p.Refusals) != 0 {
		t.Fatalf("its own controller: %v %v", err, p.Refusals)
	}

	// Another controller's export, one the project's controller tag Cnt is
	// not on. The same project on an emulator (another processor type, the
	// same name) is the same controller.
	_, otherRaw, other := baseUpload(t, "Press", "1756-L83E", false)
	_, emuRaw, emu := baseUpload(t, "Tank", "1789-L10", true)
	if _, err := planLogixOnto("naut logix write", proj, emuRaw, emu, nil, false, ""); err != nil {
		t.Errorf("the same controller on another processor: %v", err)
	}

	// What a base of another controller does when nothing checks it: the tag
	// the project has and this controller never had reads "gone from the
	// controller since the import", and the write leaves it out.
	baseText := readText(t, filepath.Join(proj, deploy.BaseName))
	unnamed := regexpDrop(baseText, `  "controller": "Tank",\n`, `  "processorType": "1756-L85E",\n`)
	if err := os.WriteFile(filepath.Join(proj, deploy.BaseName), []byte(unnamed), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := planLogixOnto("naut logix write", proj, otherRaw, other, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	believed := false
	for _, it := range p.NotSent {
		believed = believed || strings.Contains(it.String(), "tag Cnt") && strings.Contains(it.String(), "gone from the controller since the import")
	}
	if !believed || len(p.Tags) != 0 {
		t.Errorf("an unnamed base of another controller: want Cnt believed deleted there and not added; tags %v notsent %v", p.Tags, p.NotSent)
	}

	// Named, it is refused, with both names and the way out.
	if err := os.WriteFile(filepath.Join(proj, deploy.BaseName), []byte(baseText), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = planLogixOnto("naut logix write", proj, otherRaw, other, nil, false, "")
	if err == nil {
		t.Fatal("the base of another controller is believed")
	}
	for _, want := range []string{`"Tank" (1756-L85E)`, `"Press" (1756-L83E)`, "--controller", "naut logix import", "writes the project's source files again", "only if it is the same controller"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "delete logix-base.json") {
		t.Errorf("deleting the base is no way out: %v", err)
	}
	// A plain accept refuses too; --controller restamps and keeps the rest.
	otherUp, _, _ := baseUpload(t, "Press", "1756-L83E", false)
	var code int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			code = runLogixBase([]string{"--project", proj, "--accept", "Fill/Side", "--from", otherUp})
			return code
		})
		return code
	})
	if code == 0 || !strings.Contains(e, `"Tank"`) || !strings.Contains(e, "--controller") {
		t.Errorf("plain accept: exit %d %s", code, e)
	}
	if got := readText(t, filepath.Join(proj, deploy.BaseName)); got != baseText {
		t.Errorf("a refused accept wrote the base")
	}
	captureStderr(t, func() int {
		captureStdout(t, func() int {
			code = runLogixBase([]string{"--project", proj, "--accept", "Fill/Side", "--from", otherUp, "--controller", "Press"})
			return code
		})
		return code
	})
	got := readText(t, filepath.Join(proj, deploy.BaseName))
	if code != 0 || !strings.Contains(got, `"controller": "Press"`) || !strings.Contains(got, `"processorType": "1756-L83E"`) || !strings.Contains(got, `"Fill/Main"`) {
		t.Errorf("--controller: exit %d\n%s", code, got)
	}
	// A name that is not the upload's is no restamp.
	captureStderr(t, func() int {
		captureStdout(t, func() int {
			code = runLogixBase([]string{"--project", proj, "--accept", "Fill/Side", "--from", otherUp, "--controller", "Tank"})
			return code
		})
		return code
	})
	if code == 0 {
		t.Errorf("--controller Tank with an upload of Press was taken")
	}
}

func regexpDrop(s string, parts ...string) string {
	for _, p := range parts {
		s = strings.Replace(s, strings.ReplaceAll(p, `\n`, "\n"), "", 1)
	}
	return s
}

// --controller without --accept restamps and changes nothing else; a refused
// accept says nothing about the stamp and writes nothing; write --onto of
// another controller is a refusal (exit 1).
func TestLogixBaseRestampAlone(t *testing.T) {
	up, raw, uf := baseUpload(t, "Tank", "1756-L85E", true)
	proj := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	basePath := filepath.Join(proj, deploy.BaseName)
	before := readText(t, basePath)
	otherUp, otherRaw, other := baseUpload(t, "Press", "1756-L83E", false)

	run := func(args ...string) (int, string, string) {
		var code int
		var out string
		e, _ := captureStderr(t, func() int {
			out = captureStdout(t, func() int {
				code = runLogixBase(append([]string{"--project", proj}, args...))
				return code
			})
			return code
		})
		return code, out, e
	}

	// A refused accept: no claim that the base changed, no write.
	for _, args := range [][]string{
		{"--accept", "Fill/Nope", "--from", otherUp, "--controller", "Press"},
		{"--accept", "Fill/Nope", "--from", otherUp},
	} {
		code, out, _ := run(args...)
		if code == 0 || strings.Contains(out, "it is now for controller") || readText(t, basePath) != before {
			t.Errorf("%v: exit %d, stdout %q, base changed %v", args, code, out, readText(t, basePath) != before)
		}
	}

	// Restamp alone: exit 0, only the two names differ, and it says so.
	code, out, e := run("--from", otherUp, "--controller", "Press")
	after := readText(t, basePath)
	if code != 0 || !strings.Contains(out, `now for controller "Press"`) || !strings.Contains(out, "nothing else changed") {
		t.Fatalf("restamp: exit %d\n%s%s", code, out, e)
	}
	want := strings.NewReplacer(`"controller": "Tank"`, `"controller": "Press"`, `"processorType": "1756-L85E"`, `"processorType": "1756-L83E"`).Replace(before)
	if after != want {
		t.Errorf("a restamp changed more than the two names:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	// Neither flag, or a wrong name, restamps nothing.
	if code, _, _ := run("--from", otherUp); code != 2 {
		t.Errorf("--from alone: exit %d", code)
	}
	if code, _, _ := run("--from", otherUp, "--controller", "Tank"); code == 0 || readText(t, basePath) != after {
		t.Errorf("--controller Tank with an upload of Press: exit %d", code)
	}

	// The mismatch of write --onto is a refusal, exit 1, nothing written.
	if err := os.WriteFile(basePath, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(t.TempDir(), "out.L5X")
	var wc int
	captureStderr(t, func() int {
		wc = runLogixWriteOnto(proj, otherUp, outFile, nil)
		return wc
	})
	if wc != 1 {
		t.Errorf("write --onto of another controller: exit %d, want 1", wc)
	}
	if _, err := os.Stat(outFile); err == nil {
		t.Errorf("a refused write left %s", outFile)
	}
	_, _ = raw, uf
	_, _ = otherRaw, other
}

// An old base (no name) takes the upload's at an accept, and a base a plan
// makes after a send is named.
func TestLogixBaseStampedByAcceptAndByPlan(t *testing.T) {
	up, raw, uf := baseUpload(t, "Tank", "1756-L85E", true)
	proj := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	basePath := filepath.Join(proj, deploy.BaseName)
	unnamed := regexpDrop(readText(t, basePath), `  "controller": "Tank",\n`, `  "processorType": "1756-L85E",\n`)
	if err := os.WriteFile(basePath, []byte(unnamed), 0o644); err != nil {
		t.Fatal(err)
	}
	var code int
	captureStderr(t, func() int {
		captureStdout(t, func() int {
			code = runLogixBase([]string{"--project", proj, "--accept", "Fill/Side", "--from", up})
			return code
		})
		return code
	})
	if got := readText(t, basePath); code != 0 || !strings.Contains(got, `"controller": "Tank"`) || !strings.Contains(got, `"processorType": "1756-L85E"`) {
		t.Errorf("an accept on an unnamed base: exit %d\n%s", code, got)
	}

	// A base made new by a plan (none on disk) carries the upload's name.
	if err := os.Remove(basePath); err != nil {
		t.Fatal(err)
	}
	p, err := planLogixOnto("naut logix write", proj, raw, uf, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if b := p.NewBase(); b.Controller != "Tank" || b.Processor != "1756-L85E" {
		t.Errorf("NewBase = %q %q", b.Controller, b.Processor)
	}
}

// The base a send makes when there is none is named too (recordSent).
func TestLogixRecordSentNamesANewBase(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	dropBase(t, proj)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	_, stderr, code := ontoRun(t, proj, up, "--overwrite", "Line/Calc")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	if b, err := deploy.ReadBase(proj); err != nil || b == nil || b.Controller == "" {
		t.Errorf("a base made after a send is unnamed: %v %+v", err, b)
	}
}
