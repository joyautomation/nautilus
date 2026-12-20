package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A controller tag of the export named as a rack point's alias would be
// (Local_1_I_Data_0 beside XIC(Local:1:I.Data.0)) used to fail the whole
// import. The alias takes the first free name and the tag keeps its own. The
// names are chosen once for the whole export, so they do not depend on the
// order of the rungs; an alias tag of the export for the point (naut's own
// write adds one) is the alias, so the import of what it wrote names it the
// same. What the untouched import reads (the rung's rack point comes back as
// the alias's name, CHANGED in the diff) is the same as with no clash.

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
		return // a project of one routine has no plan onto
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
		{"_2 is taken too", rackTagOf("Local_1_I_Data_0") + rackTagOf("Local_1_I_Data_0_2"), "", "Local_1_I_Data_0_3"},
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
			// the diff's rows for the routines read as they do with no clash
			if g, w := diffRoutineRows(diffText), diffRoutineRows(plainDiff); g != w {
				t.Errorf("the diff:\n%s\nwith no clash:\n%s", g, w)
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

// rackAliasNames reads the tag file: each rack point's alias tag name, by
// the operand it binds.
func rackAliasNames(tf string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(tf, "\n") {
		i := strings.Index(l, "name: ")
		j := strings.Index(l, `alias: "Local:1:I.Data`)
		if i < 0 || j < 0 {
			continue
		}
		name := l[i+len("name: "):]
		name = name[:strings.IndexAny(name, ", ")]
		if !strings.HasPrefix(name, "Local_1_I_Data") {
			continue // the fixture's own StartPB and StopPB
		}
		op := l[j+len(`alias: "`):]
		m[op[:strings.Index(op, `"`)]] = name
	}
	return m
}

func rackDint(name string) string { return strings.Replace(rackTagDint, "%s", name, 1) }

const rackTagDint = `<Tag Name="%s" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>` + "\n"

// B1: every name is chosen before any is given out: the same names in either
// order of the rungs, and no rung lost.
func TestLogixRackAliasNamesDoNotDependOnTheRungOrder(t *testing.T) {
	for _, c := range []struct {
		name, tags string
		a, b       string // the two rungs' instructions
		want       map[string]string
	}{
		{"a word and its bit, a tag of the word's name (Data[4])", rackTagOf("Local_1_I_Data_4"),
			"GRT(Local:1:I.Data[4],0)", "XIC(Local:1:I.Data[4].2)",
			map[string]string{"Local:1:I.Data[4]": "Local_1_I_Data_4_3", "Local:1:I.Data[4].2": "Local_1_I_Data_4_2"}},
		{"a word and its bit, a tag of the word's name (Data)", rackDint("Local_1_I_Data"),
			"GRT(Local:1:I.Data,0)", "XIC(Local:1:I.Data.2)",
			map[string]string{"Local:1:I.Data": "Local_1_I_Data_3", "Local:1:I.Data.2": "Local_1_I_Data_2"}},
		{"the word and the element beside the tag", rackTagOf("Local_1_I_Data_4"),
			"XIC(Local:1:I.Data.4)", "GRT(Local:1:I.Data[4],0)",
			map[string]string{"Local:1:I.Data.4": "Local_1_I_Data_4_2", "Local:1:I.Data[4]": "Local_1_I_Data_4_3"}},
		{"two points of one plain name, no tag", "",
			"XIC(Local:1:I.Data.4)", "GRT(Local:1:I.Data[4],0)",
			map[string]string{"Local:1:I.Data.4": "Local_1_I_Data_4", "Local:1:I.Data[4]": "Local_1_I_Data_4_2"}},
		{"no clash", "",
			"GRT(Local:1:I.Data,0)", "XIC(Local:1:I.Data.2)",
			map[string]string{"Local:1:I.Data": "Local_1_I_Data", "Local:1:I.Data.2": "Local_1_I_Data_2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ra := c.a + "XIO(StopPB)OTE(RunCmd);"
			rb := c.b + "XIO(FlowSw)OTE(FlowAlm);"
			for _, rungs := range [][]string{{ra, rb}, {rb, ra}} {
				tf, out, _, _ := rackAliasImport(t, rackAliasDoc(t, c.tags, "", rungs...), "")
				got := rackAliasNames(tf)
				for op, name := range c.want {
					if got[op] != name {
						t.Errorf("rungs %q: %s is %q, want %q\n%s", rungs, op, got[op], name, tf)
					}
				}
				if strings.Contains(out, "not imported") || strings.Contains(out, "two rack points") {
					t.Errorf("rungs %q: a rung was lost:\n%s", rungs, out)
				}
			}
		})
	}
}

// B2: naut's own write adds the alias tag to the controller; the import of
// what it wrote names the alias that tag, no note and no second tag, round
// after round, from an export with no clash and from one with.
func TestLogixRackAliasRecognisesItsOwnAliasTag(t *testing.T) {
	rungs := []string{"[XIC(Local:1:I.Data.0) ,XIC(RunCmd) ]XIO(StopPB)OTE(RunCmd);", "XIC(Local:1:I.Data.0)XIO(FlowSw)OTE(FlowAlm);"}
	for _, c := range []struct{ name, ctrl, alias string }{
		{"no clash", "", "Local_1_I_Data_0"},
		{"a clash", rackTagOf("Local_1_I_Data_0"), "Local_1_I_Data_0_2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := rackAliasDoc(t, c.ctrl, "", rungs...)
			proj := filepath.Join(t.TempDir(), "proj")
			for round := 0; round < 3; round++ {
				var out string
				out = captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, saveUpload(t, doc)}) })
				tf := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
				if got := rackAliasNames(tf)["Local:1:I.Data.0"]; got != c.alias {
					t.Fatalf("round %d: the alias is %q, want %q\n%s", round, got, c.alias, tf)
				}
				if n := strings.Count(tf, `alias: "Local:1:I.Data.0"`); n != 1+strings.Count(tf, `name: StartPB`) {
					t.Errorf("round %d: %d tags bind the point:\n%s", round, n, tf)
				}
				if strings.Contains(tf, c.alias+"_2") || strings.Contains(tf, "Local_1_I_Data_0_3") {
					t.Errorf("round %d: a further alias:\n%s", round, tf)
				}
				if round > 0 && strings.Contains(out, "would be the tag") {
					t.Errorf("round %d: a note:\n%s", round, out)
				}
				// write onto the same export, untouched, and import what it wrote
				raw := []byte(doc)
				uf, err := l5x.Parse(raw)
				if err != nil {
					t.Fatal(err)
				}
				p, err := planLogixOnto("naut logix write", proj, raw, uf, nil, false, "")
				if err != nil || len(p.Refusals) > 0 {
					t.Fatalf("round %d: plan %v %v", round, err, p)
				}
				b, err := p.Document()
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(b), `AliasFor="Local:1:I.Data.0"`) || !strings.Contains(string(b), `Name="`+c.alias+`"`) {
					t.Fatalf("round %d: the written document has no alias tag %s", round, c.alias)
				}
				doc = string(b)
			}
		})
	}
}

// S1: only a name something can see is taken. Each of these imported on main
// with the plain alias and still does; the one-routine program that names the
// point is the real shadow and is renamed.
func TestLogixRackAliasKeepsItsNameWhereNothingSeesTheTag(t *testing.T) {
	r0 := "[XIC(Local:1:I.Data.0) ,XIC(RunCmd) ]XIO(StopPB)OTE(RunCmd);"
	r1 := "XIC(Local:1:I.Data.0)XIO(FlowSw)OTE(FlowAlm);"
	one := func(doc string) string {
		i := strings.Index(doc, `<Routine Name="Side"`)
		j := strings.Index(doc[i:], "</Routine>")
		return doc[:i] + doc[i+j+len("</Routine>\n"):]
	}
	other := func(doc, prog, tag, rung string) string {
		return strings.Replace(doc, "</Program>\n", `</Program>
<Program Name="`+prog+`" TestEdits="false" MainRoutineName="R" Disabled="false" UseAsFolder="false">
<Tags>`+rackTagOf(tag)+`</Tags>
<Routines>
<Routine Name="R" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[`+rung+`]]></Text></Rung></RLLContent></Routine>
</Routines>
</Program>
`, 1)
	}
	for _, c := range []struct{ name, doc, alias string }{
		{"a promoted program tag (two routines)", rackAliasDoc(t, "", rackTagOf("Local_1_I_Data_0"), r0, r1), "Local_1_I_Data_0"},
		{"the tag in another program that does not name the point", other(rackAliasDoc(t, "", "", r0, r1), "Other", "Local_1_I_Data_0", "XIC(Local_1_I_Data_0)OTE(FlowAlm);"), "Local_1_I_Data_0"},
		{"program Local_1_I with tag Data_0", other(rackAliasDoc(t, "", "", r0, r1), "Local_1_I", "Data_0", "XIC(Data_0)OTE(FlowAlm);"), "Local_1_I_Data_0"},
		{"a one-routine program's tag, its routine does not name the point", other(one(rackAliasDoc(t, "", "", r0, r1)), "Other", "Local_1_I_Data_0", "XIC(Local_1_I_Data_0)OTE(FlowAlm);"), "Local_1_I_Data_0"},
		{"a one-routine program's tag its routine shadows (the real shadow)", one(rackAliasDoc(t, "", rackTagOf("Local_1_I_Data_0"), r0, "XIC(Local_1_I_Data_0)XIO(FlowSw)OTE(FlowAlm);")), "Local_1_I_Data_0_2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tf, out, _, _ := rackAliasImport(t, c.doc, "")
			if got := rackAliasNames(tf)["Local:1:I.Data.0"]; got != c.alias {
				t.Errorf("the alias is %q, want %q\n%s\n%s", got, c.alias, tf, out)
			}
			if (c.alias != "Local_1_I_Data_0") != strings.Contains(out, "would be the tag") {
				t.Errorf("the note:\n%s", out)
			}
		})
	}
}
