package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A tag of the export named as a rack point's alias would be (Local_1_I_Data_0
// beside XIC(Local:1:I.Data.0)) used to fail the whole import. The alias takes
// the first free name, the tag keeps its own, and the untouched import goes
// back: nothing refused, the diff SAME.

func rackAliasDoc(t *testing.T, ctrlTags, progTags string, rungs ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "lang", "l5x", "testdata", "ioline.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")
	doc = strings.Replace(doc, `<Tags>
<Tag Name="FlowAlm"`, "<Tags>\n"+ctrlTags+`<Tag Name="FlowAlm"`, 1)
	doc = strings.Replace(doc, "<Tags/>\n<Routines>\n<Routine Name=\"MainRoutine\"", "<Tags>"+progTags+"</Tags>\n<Routines>\n<Routine Name=\"MainRoutine\"", 1)
	old := "[XIC(StartPB) ,XIC(RunCmd) ]XIO(StopPB)OTE(RunCmd);"
	if !strings.Contains(doc, old) {
		t.Fatal("no rung to replace")
	}
	doc = strings.Replace(doc, old, rungs[0], 1)
	if len(rungs) > 1 {
		doc = strings.Replace(doc, "XIC(RunCmd)XIO(FlowSw)OTE(FlowAlm);", rungs[1], 1)
	}
	// a second routine, so that the project records its programs and a plan
	// can be made against it
	doc = strings.Replace(doc, "</Routine>\n</Routines>\n</Program>", `</Routine>
<Routine Name="Side" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(StopPB)OTE(FlowAlm);]]></Text></Rung></RLLContent></Routine>
</Routines>
</Program>`, 1)
	return doc
}

const rackTag = `<Tag Name="%s" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>` + "\n"

func rackTagOf(name string) string { return strings.Replace(rackTag, "%s", name, 1) }

// rackAliasImport imports doc and returns the tag file, the import's output,
// the diff of the untouched import with the alias name made "ALIAS", and what
// write --onto of the same export refuses (the same way).
func rackAliasImport(t *testing.T, doc, alias string) (tagFile, out, diffText string, refusals []string) {
	t.Helper()
	up := saveUpload(t, doc)
	proj := filepath.Join(t.TempDir(), "proj")
	out = captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	tagFile = readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	text, _ := diffAll(t, proj, up)
	diffText = strings.ReplaceAll(text, alias, "ALIAS")
	raw := []byte(readText(t, up))
	uf, err := l5x.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	p, err := planLogixOnto("naut logix write", proj, raw, uf, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range p.Refusals {
		refusals = append(refusals, strings.ReplaceAll(r, alias, "ALIAS"))
	}
	return
}

// diffRoutineRows is the diff's rows for the routines and their detail lines.
func diffRoutineRows(text string) string {
	var out []string
	in := false
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") && l != "" {
			in = strings.Contains(l, " routine ")
		}
		if in {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func TestLogixRackAliasTakesAFreeNameBesideATagOfItsName(t *testing.T) {
	rungs := []string{"[XIC(Local:1:I.Data.0) ,XIC(RunCmd) ]XIO(StopPB)OTE(RunCmd);", "XIC(Local:1:I.Data.0)XIO(FlowSw)OTE(FlowAlm);"}
	// what the import does with no clash: the baseline of the untouched
	// import's diff and plan
	_, _, plainDiff, plainRefusals := rackAliasImport(t, rackAliasDoc(t, "", "", rungs...), "Local_1_I_Data_0")
	for _, c := range []struct {
		name, ctrl, prog, alias string
	}{
		{"a controller tag", rackTagOf("Local_1_I_Data_0"), "", "Local_1_I_Data_0_2"},
		{"a controller tag, another case", rackTagOf("LOCAL_1_i_data_0"), "", "Local_1_I_Data_0_2"},
		{"a program tag shadows it", "", rackTagOf("Local_1_I_Data_0"), "Local_1_I_Data_0_2"},
		{"_2 is taken too", rackTagOf("Local_1_I_Data_0") + rackTagOf("Local_1_I_Data_0_2"), "", "Local_1_I_Data_0_3"},
		{"_2 is a program tag, the name a controller tag", rackTagOf("Local_1_I_Data_0"), rackTagOf("Local_1_I_Data_0_2"), "Local_1_I_Data_0_3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tf, out, diffText, refusals := rackAliasImport(t, rackAliasDoc(t, c.ctrl, c.prog, rungs...), c.alias)
			if !strings.Contains(tf, "name: "+c.alias+", role: input, alias: \"Local:1:I.Data.0\"") {
				t.Errorf("no alias tag %s in\n%s\n%s", c.alias, tf, out)
			}
			if strings.Contains(tf, "name: Local_1_I_Data_0, role: input, alias:") {
				t.Errorf("the alias took the tag's name:\n%s", tf)
			}
			// the point is read in two rungs: said once
			if n := strings.Count(out, "would be the tag"); n != 1 {
				t.Errorf("the import says so %d times, want once:\n%s", n, out)
			}
			// the untouched import: what it did with no clash, no worse
			if strings.Join(refusals, "|") != strings.Join(plainRefusals, "|") {
				t.Errorf("write --onto refuses %q, with no clash %q", refusals, plainRefusals)
			}
			norm := func(s string) string {
				return strings.ReplaceAll(strings.ReplaceAll(s, "Local_1_I_Data_0", "ALIAS"), "ALIAS_2", "ALIAS")
			}
			_ = norm
			if !strings.Contains(diffText, "SAME            program MainProgram") || strings.Contains(diffText, "ONLY") && !strings.Contains(plainDiff, "ONLY") {
				t.Errorf("the diff:\n%s\nwith no clash:\n%s", diffText, plainDiff)
			}
		})
	}
}

// The name is the export's alone: the same at every import, whichever rung
// names the rack point first.
func TestLogixRackAliasNameDoesNotDependOnTheOrder(t *testing.T) {
	a := "XIC(Local:1:I.Data.0)XIO(StopPB)OTE(RunCmd);"
	b := "XIC(Local:1:I.Data.1)XIO(FlowSw)OTE(FlowAlm);"
	tags := rackTagOf("Local_1_I_Data_0") + rackTagOf("Local_1_I_Data_1")
	var got []string
	for _, rungs := range [][]string{{a, b}, {b, a}} {
		tf, _, _, _ := rackAliasImport(t, rackAliasDoc(t, tags, "", rungs...), "")
		var names []string
		for _, l := range strings.Split(tf, "\n") {
			if strings.Contains(l, "aliased by the import") {
				names = append(names, strings.TrimSpace(l))
			}
		}
		got = append(got, strings.Join(names, "\n"))
	}
	if got[0] != got[1] || !strings.Contains(got[0], "Local_1_I_Data_0_2") || !strings.Contains(got[0], "Local_1_I_Data_1_2") {
		t.Errorf("by rung order:\n%s\n--\n%s", got[0], got[1])
	}
}

// Without the clash nothing changes: the plain name, and no note.
func TestLogixRackAliasKeepsItsNameWhenNothingClashes(t *testing.T) {
	tf, out, _, _ := rackAliasImport(t, rackAliasDoc(t, "", "", "[XIC(Local:1:I.Data.0) ,XIC(RunCmd) ]XIO(StopPB)OTE(RunCmd);"), "")
	if !strings.Contains(tf, "name: Local_1_I_Data_0, role: input") {
		t.Errorf("the plain alias is gone:\n%s", tf)
	}
	if strings.Contains(out, "would be the tag") {
		t.Errorf("a note without a clash:\n%s", out)
	}
}
