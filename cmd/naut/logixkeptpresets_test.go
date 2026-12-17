package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The presets in a kept tag's data (logixkeptpresets.go). keptUpload's
// Scaler gets a local timer Dly, its definition's PRE def, the rungs given
// in its body, and the instances Spare and Line.s1 hold the presets spare
// and s1 for it in their packed data, after Gain: [1,Raw,Out,Gain,[0,PRE,0]].
func timerUpload(t *testing.T, def, rungs string, spare, s1 string) string {
	t.Helper()
	s := readText(t, keptUpload)
	local := `<LocalTag Name="Dly" DataType="TIMER" ExternalAccess="None">
<DefaultData Format="L5K">
<![CDATA[[0,` + def + `,0]]]>
</DefaultData>
<DefaultData Format="Decorated">
<Structure DataType="TIMER">
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="` + def + `"/>
<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="EN" DataType="BOOL" Value="0"/>
<DataValueMember Name="TT" DataType="BOOL" Value="0"/>
<DataValueMember Name="DN" DataType="BOOL" Value="0"/>
</Structure>
</DefaultData>
</LocalTag>
</LocalTags>`
	for _, r := range [][2]string{
		{"<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"2.0\"/>\n</DefaultData>\n</LocalTag>\n</LocalTags>", "<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"2.0\"/>\n</DefaultData>\n</LocalTag>\n" + local},
		{"<![CDATA[MUL(Raw,Gain,Out);]]>\n</Text>\n</Rung>", "<![CDATA[MUL(Raw,Gain,Out);]]>\n</Text>\n</Rung>\n<Rung Number=\"1\" Type=\"N\">\n<Text>\n<![CDATA[" + rungs + "]]>\n</Text>\n</Rung>"},
		{"4.00000000e+000]]]>", "4.00000000e+000,[0," + spare + ",0]]]]>"},
		{"3.50000000e+000]]]>", "3.50000000e+000,[536870912," + s1 + ",1200]]]]>"},
	} {
		if strings.Count(s, r[0]) != 1 {
			t.Fatalf("the fixture does not have %q once", r[0])
		}
		s = strings.Replace(s, r[0], r[1], 1)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return up
}

// importSays imports up, and returns the project and what the import said.
func importSays(t *testing.T, up string) (string, string) {
	t.Helper()
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	return proj, out
}

// A literal preset (TON(Dly,?,?) on the definition's PRE 5000: the import
// writes PT := T#5S) is code. An instance whose packed data holds it is
// kept; one that holds another preset is not, by name and why, and the
// diff reads it REFUSED as before. The kept one goes back as uploaded,
// its timer's state with it.
func TestLogixKeptPackedPresetsLiteral(t *testing.T) {
	up := timerUpload(t, "5000", "TON(Dly,?,?);", "5000", "2000")
	proj, said := importSays(t, up)
	if src := readText(t, filepath.Join(proj, "lib", "Scaler.ld")); !strings.Contains(src, "Dly:TON(PT := T#5S)") {
		t.Fatalf("the import does not write the literal preset:\n%s", src)
	}
	if d := keptManifest(t, proj); len(d.Tags) != 1 || d.Tags["Spare"] == "" {
		t.Fatalf("tags %v, want Spare alone", d.Tags)
	}
	if want := "does not keep the data of tag Line.s1: its timer Dly's preset is 2000 in the kept data and 5000 in Scaler: a literal preset is code"; !strings.Contains(said, want) {
		t.Errorf("the import does not say %q:\n%s", want, said)
	}
	out, _ := diffAll(t, proj, up)
	if !regexp.MustCompile(`SAME\s+tag Spare\n`).MatchString(out) || !regexp.MustCompile(`REFUSED\s+tag Line.s1\n`).MatchString(out) {
		t.Errorf("diff:\n%s", out)
	}
	doc, msg, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: exit %d\n%s", code, msg)
	}
	if got, want := tagData(t, doc)["Spare"], tagData(t, readText(t, up))["Spare"]; got != want {
		t.Errorf("Spare is written with\n%s\nwant\n%s", got, want)
	}
}

// A preset the logic sets (MUL into Dly.PRE: the import gives it a pre-of
// variable, seeded with the definition's PRE) has no literal: the data's
// PRE is the logic's last value, and goes with the rest (ruling,
// 2026-12-17). The write says which presets start there. Once the user
// types another seed, the seed is the project's literal and wins: the
// kept data ends, by name.
func TestLogixKeptPackedPresetsTheLogicSets(t *testing.T) {
	up := timerUpload(t, "5000", "MUL(Raw,1000,Dly.PRE)TON(Dly,?,?);", "2000", "3000")
	proj, said := importSays(t, up)
	src := readText(t, filepath.Join(proj, "lib", "Scaler.ld"))
	if !strings.Contains(src, "Dly_PRE : DINT := 5000") || !strings.Contains(src, "@logix pre-of: Dly") {
		t.Fatalf("the import gives the preset no pre-of variable:\n%s", src)
	}
	if d := keptManifest(t, proj); len(d.Tags) != 2 {
		t.Fatalf("tags %v, want Spare and Line.s1:\n%s", d.Tags, said)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
	}
	m, err := project.ReadManifest(os.DirFS(proj), "")
	if err != nil {
		t.Fatal(err)
	}
	defs, err := projectDefinitions(proj, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, kt := range defs.send().Tags {
		if want := "starts at the value of the import's upload (x), the presets of Dly included: its logic sets them, and no literal states them"; kt.StartsLine(" (x)") != want {
			t.Errorf("%s: %q, want %q", kt.Label, kt.StartsLine(" (x)"), want)
		}
	}
	doc, msg, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: exit %d\n%s", code, msg)
	}
	for _, label := range []string{"Spare", "Line.s1"} {
		if got, want := tagData(t, doc)[label], tagData(t, readText(t, up))[label]; got != want {
			t.Errorf("%s is written with\n%s\nwant\n%s", label, got, want)
		}
	}

	editOnce(t, filepath.Join(proj, "lib", "Scaler.ld"), "Dly_PRE : DINT := 5000", "Dly_PRE : DINT := 7000")
	// LevelWatch, kept as uploaded, is built on Scaler: it goes off the
	// controller, so the edited Scaler can go (logix/definitions).
	editFile(t, filepath.Join(proj, project.ManifestName), func(s string) string {
		return regexp.MustCompile(`(?m)^\s*LevelWatch: "[0-9a-f]+"\n`).ReplaceAllString(s, "")
	})
	doc, msg, code = writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: exit %d\n%s", code, msg)
	}
	for _, label := range []string{"Spare", "Line.s1"} {
		if got := tagData(t, doc)[label]; got == tagData(t, readText(t, up))[label] {
			t.Errorf("%s still goes as uploaded after the seed was typed", label)
		}
	}
	if !strings.Contains(doc, "[0,7000,0]") {
		t.Errorf("the typed seed does not go:\n%s", doc)
	}
	if said, _ := checkLogix(t, proj); !strings.Contains(said, writer.TagDataUnkeptRule) || !strings.Contains(said, "tag Spare starts at the project's value") {
		t.Errorf("naut check does not name Spare:\n%s", said)
	}
}

// A literal typed into the source after the import is code too, and the
// comparison runs at every write: the kept data ends by name.
func TestLogixKeptPackedPresetsLiteralEditedAfterTheImport(t *testing.T) {
	up := timerUpload(t, "5000", "TON(Dly,?,?);", "5000", "5000")
	proj := importOf(t, up)
	if d := keptManifest(t, proj); len(d.Tags) != 2 {
		t.Fatalf("tags %v, want Spare and Line.s1", d.Tags)
	}
	editOnce(t, filepath.Join(proj, "lib", "Scaler.ld"), "Dly:TON(PT := T#5S)", "Dly:TON(PT := T#6S)")
	out, _ := diffAll(t, proj, up)
	for _, tag := range []string{"Spare", "Line.s1"} {
		if !regexp.MustCompile(`tag `+regexp.QuoteMeta(tag)+`\n`).MatchString(out) || strings.Contains(out, "SAME     tag "+tag+"\n") {
			t.Errorf("%s still reads as kept:\n%s", tag, out)
		}
	}
	if said, _ := checkLogix(t, proj); !strings.Contains(said, "tag Spare starts at the project's value") {
		t.Errorf("naut check does not name Spare:\n%s", said)
	}
}

// The layout is proved before a preset is read: an instance whose
// Decorated parameters disagree with their packed places, or whose packed
// data has another element count, is not kept, by name.
func TestLogixKeptPackedPresetsLayoutProved(t *testing.T) {
	up := timerUpload(t, "5000", "TON(Dly,?,?);", "5000", "5000")
	editFile(t, up, func(s string) string {
		// Spare's Raw is 0.0 in its Decorated data, 9.0 packed.
		return strings.Replace(s, "[1,0.00000000e+000,0.00000000e+000,4.00000000e+000,", "[1,9.00000000e+000,0.00000000e+000,4.00000000e+000,", 1)
	})
	_, said := importSays(t, up)
	if want := "does not keep the data of tag Spare: its timers' presets in the kept data do not read: parameter Raw is 0.0 in its Decorated data and 9.00000000e+000"; !strings.Contains(said, want) {
		t.Errorf("the import does not say %q:\n%s", want, said)
	}
	if strings.Contains(said, "does not keep the data of tag Line.s1") {
		t.Errorf("Line.s1 is not kept:\n%s", said)
	}
}

// fbdTimerUpload is splitFBDAOIUpload with a controller FBD timer Dwell
// on a TONR block of the FBD routine, the IRef operand pin wired to its
// PRE, and its data holding PRE pre (hidden words as a running timer
// leaves them).
func fbdTimerUpload(t *testing.T, pin, pre string) string {
	t.Helper()
	up := splitFBDAOIUpload(t)
	tag := `<Tag Name="Dwell" TagType="Base" DataType="FBD_TIMER" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[[1,1,` + pre + `,0,0,1,1234567,5632,7654321,0,0,1]]]>
</Data>
<Data Format="Decorated">
<Structure DataType="FBD_TIMER">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="TimerEnable" DataType="BOOL" Value="0"/>
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="` + pre + `"/>
<DataValueMember Name="Reset" DataType="BOOL" Value="0"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="1"/>
<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="EN" DataType="BOOL" Value="0"/>
<DataValueMember Name="TT" DataType="BOOL" Value="0"/>
<DataValueMember Name="DN" DataType="BOOL" Value="0"/>
<DataValueMember Name="Status" DataType="DINT" Radix="Hex" Value="16#0000_0000"/>
<DataValueMember Name="InstructFault" DataType="BOOL" Value="0"/>
<DataValueMember Name="PresetInv" DataType="BOOL" Value="0"/>
</Structure>
</Data>
</Tag>
`
	editFile(t, up, func(s string) string {
		for _, r := range [][2]string{
			{"<Tags>\n", "<Tags>\n" + tag},
			{`<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="false"/>` + "\n", `<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="false"/>` + "\n" +
				`<IRef ID="3" X="100" Y="260" Operand="` + pin + `" HideDesc="false"/>` + "\n" +
				`<IRef ID="4" X="100" Y="240" Operand="Run" HideDesc="false"/>` + "\n"},
			{`<AddOnInstruction Name="Pulse" ID="2"`, `<Block Type="TONR" ID="5" X="240" Y="240" Operand="Dwell" VisiblePins="TimerEnable PRE Reset ACC DN" HideDesc="false"/>` + "\n" + `<AddOnInstruction Name="Pulse" ID="2"`},
			{`<Wire FromID="0" ToID="2" ToParam="Go"/>` + "\n", `<Wire FromID="0" ToID="2" ToParam="Go"/>` + "\n" + `<Wire FromID="3" ToID="5" ToParam="PRE"/>` + "\n" + `<Wire FromID="4" ToID="5" ToParam="TimerEnable"/>` + "\n"},
		} {
			if strings.Count(s, r[0]) < 1 {
				t.Fatalf("the upload does not have %q", r[0])
			}
			s = strings.Replace(s, r[0], r[1], 1)
		}
		return s
	})
	return up
}

// An FBD timer's PRE in the kept data (its Decorated member, and the
// packed form's third word, measured on Echo 2026-12-06) must be the
// literal the routine wires to its pin. A reference wired there states no
// literal: not kept, by name.
func TestLogixKeptPackedPresetsFBDTimer(t *testing.T) {
	for _, c := range []struct {
		pin, pre string
		why      string // "" kept
	}{
		{"2000", "2000", ""},
		{"2000", "2500", "its timer's preset is 2500 in the kept data and 2000 in the project: a literal preset is code"},
		{"Shared", "2000", "a reference drives its timer's PT, so no literal states its preset"},
	} {
		t.Run(c.pin+"/"+c.pre, func(t *testing.T) {
			up := fbdTimerUpload(t, c.pin, c.pre)
			proj, said := importSays(t, up)
			m, err := project.ReadManifest(os.DirFS(proj), "")
			if err != nil {
				t.Fatal(err)
			}
			kept := ""
			if d := m.Target.Logix.Definitions; d != nil {
				kept = d.Tags["Dwell"]
			}
			if c.why == "" {
				if kept == "" {
					t.Fatalf("Dwell is not kept:\n%s", said)
				}
				if out, code := diffAll(t, proj, up); code != 0 {
					t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
				}
				// The literal lives in the routine, outside the tag's hash:
				// the comparison at the write ends the kept data, by name.
				editOnce(t, filepath.Join(proj, "Line_Logic.fbd"), "PT := T#2S", "PT := T#3S")
				if said, _ := checkLogix(t, proj); !strings.Contains(said, "tag Dwell starts at the project's value, not at the value of the import's upload kept in definitions.L5X: its timer's preset is 2000 in the kept data and 3000 in the project") {
					t.Errorf("naut check does not name Dwell:\n%s", said)
				}
				return
			}
			if kept != "" {
				t.Fatalf("Dwell is kept:\n%s", said)
			}
			if want := "does not keep the data of tag Dwell: " + c.why; !strings.Contains(said, want) {
				t.Errorf("the import does not say %q:\n%s", want, said)
			}
			if out, _ := diffAll(t, proj, up); !regexp.MustCompile(`REFUSED\s+tag Dwell\n`).MatchString(out) {
				t.Errorf("Dwell is not REFUSED:\n%s", out)
			}
		})
	}
}

// reorderedUpload is keptUpload with BOOL locals A1 then B1 added to
// Scaler, which its rung 1 uses B1 first (so the import declares B1
// first), and Spare's BOOL host set to host.
func reorderedUpload(t *testing.T, host string) string {
	t.Helper()
	boolLocal := func(name string) string {
		return `<LocalTag Name="` + name + `" DataType="BOOL" Radix="Decimal" ExternalAccess="None">
<DefaultData Format="L5K">
<![CDATA[0]]>
</DefaultData>
<DefaultData Format="Decorated">
<DataValue DataType="BOOL" Radix="Decimal" Value="0"/>
</DefaultData>
</LocalTag>
`
	}
	s := readText(t, keptUpload)
	for _, r := range [][2]string{
		{"<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"2.0\"/>\n</DefaultData>\n</LocalTag>\n</LocalTags>", "<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"2.0\"/>\n</DefaultData>\n</LocalTag>\n" + boolLocal("A1") + boolLocal("B1") + "</LocalTags>"},
		{"<![CDATA[MUL(Raw,Gain,Out);]]>\n</Text>\n</Rung>", "<![CDATA[MUL(Raw,Gain,Out);]]>\n</Text>\n</Rung>\n<Rung Number=\"1\" Type=\"N\">\n<Text>\n<![CDATA[XIC(B1)OTE(A1);]]>\n</Text>\n</Rung>"},
		// Spare's host: A1 is bit 2, B1 bit 3. Line.s1: both clear.
		{"[[1,0.00000000e+000,0.00000000e+000,4.00000000e+000]]", "[[" + host + ",0.00000000e+000,0.00000000e+000,4.00000000e+000]]"},
	} {
		if strings.Count(s, r[0]) != 1 {
			t.Fatalf("the fixture does not have %q once", r[0])
		}
		s = strings.Replace(s, r[0], r[1], 1)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return up
}

// The import declares a block's locals in the order its rungs first use
// them, and an instance's packed data is read by the definition the write
// sends. Scaler gets BOOL locals A1 then B1, which its rung uses B1
// first: the project's Scaler holds A1 in B1's bit and B1 in A1's. Data
// whose two bits are equal reads alike under both, and is kept; data
// where they differ would give each the other's value, and is not, by
// name (it holds no timer: this is every kept Add-On Instruction tag).
func TestLogixKeptTagDataNeedsTheUploadsPlaces(t *testing.T) {
	// Spare: A1 set, B1 clear.
	up := reorderedUpload(t, "5")
	proj, said := importSays(t, up)
	if src := readText(t, filepath.Join(proj, "lib", "Scaler.ld")); strings.Index(src, "B1 ") > strings.Index(src, "A1 ") {
		t.Fatalf("the import declares A1 before B1; the test needs the other order:\n%s", src)
	}
	if d := keptManifest(t, proj); len(d.Tags) != 1 || d.Tags["Line.s1"] == "" {
		t.Errorf("tags %v, want Line.s1 alone", d.Tags)
	}
	if want := "does not keep the data of tag Spare: the project's Scaler holds an instance's data in other places than the upload's"; !strings.Contains(said, want) {
		t.Errorf("the import does not say %q:\n%s", want, said)
	}
	if out, _ := diffAll(t, proj, up); !regexp.MustCompile(`REFUSED\s+tag Spare\n`).MatchString(out) {
		t.Errorf("Spare is not REFUSED:\n%s", out)
	}
}

// A project imported on #1974, before the import compared member order:
// it kept Spare though its Scaler declares A1 and B1 the other way round,
// and Spare's two bits differ. Its record's sum has no member order in it,
// so it no longer matches: the write starts Spare at the project's value,
// by name, and never sends the swapped bits. The same project imported
// now, with the bits equal, keeps Spare.
func TestLogixKeptTagDataOfAnImportBeforeTheOrderCheck(t *testing.T) {
	proj, _ := importSays(t, reorderedUpload(t, "13")) // A1 and B1 both set
	if d := keptManifest(t, proj); d.Tags["Spare"] == "" {
		t.Fatalf("Spare is not kept when its moved bits are equal: %v", d.Tags)
	}
	if said, _ := checkLogix(t, proj); strings.Contains(said, "tag Spare") {
		t.Fatalf("naut check names Spare on the fresh import:\n%s", said)
	}

	// What #1974 wrote for the swapped bits: Spare's data with A1 set and B1
	// clear, the file's sum to match, and Spare's sum without member order.
	defsPath := filepath.Join(proj, "definitions.L5X")
	editOnce(t, defsPath, "[[13,0.00000000e+000,0.00000000e+000,4.00000000e+000]]", "[[5,0.00000000e+000,0.00000000e+000,4.00000000e+000]]")
	raw, err := os.ReadFile(defsPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := project.ReadManifest(os.DirFS(proj), "")
	if err != nil {
		t.Fatal(err)
	}
	d := m.Target.Logix.Definitions
	prints := map[string]string{}
	pieces, libs, why := renderForDefinitions(proj, m, prints)
	if why != "" {
		t.Fatal(why)
	}
	_, fileDefs, err := readDefinitions(proj, &project.LogixDefinitions{File: d.File, SHA256: writer.DefinitionsSum(raw), Sources: d.Sources})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	sources := writer.NewDefinitionSources(libs)
	for l, p := range prints {
		if strings.EqualFold(l, "Spare") {
			b.WriteString("tag " + p + "\n")
		}
	}
	for _, def := range reach(renderedTagTypes(pieces)["spare"], definitionsByName(pieces, fileDefs)) {
		fmt.Fprintf(&b, "%s %s\n", strings.ToLower(def.Name), sources.Sum(def))
	}
	h := sha256.Sum256([]byte(b.String()))
	old := hex.EncodeToString(h[:])
	if old == d.Tags["Spare"] {
		t.Fatalf("Spare's sum has no member order in it")
	}
	yaml := filepath.Join(proj, "nautilus.yaml")
	editOnce(t, yaml, d.SHA256, writer.DefinitionsSum(raw))
	editOnce(t, yaml, d.Tags["Spare"], old)

	want := "tag Spare starts at the project's value, not at the value of the import's upload kept in definitions.L5X: what the project states of it or of its type changed since the import"
	if said, _ := checkLogix(t, proj); !strings.Contains(said, want) {
		t.Errorf("naut check does not say %q:\n%s", want, said)
	}
	m, err = project.ReadManifest(os.DirFS(proj), "")
	if err != nil {
		t.Fatal(err)
	}
	defs, err := projectDefinitions(proj, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range defs.carried.Tags {
		if strings.EqualFold(k.Label, "Spare") {
			t.Errorf("the write sends Spare's swapped bits: %s", k.Data)
		}
	}
}

// A block with more than 32 BOOLs, whose packed positions are not
// measured, still keeps its instances' data when the import declares its
// members in the upload's order: the same order reads any data alike.
func TestLogixKeptTagDataOfABlockWithManyBOOLs(t *testing.T) {
	var locals strings.Builder
	for i := 0; i < 33; i++ {
		fmt.Fprintf(&locals, `<LocalTag Name="Flag%02d" DataType="BOOL" Radix="Decimal" ExternalAccess="None">
<DefaultData Format="L5K">
<![CDATA[0]]>
</DefaultData>
<DefaultData Format="Decorated">
<DataValue DataType="BOOL" Radix="Decimal" Value="0"/>
</DefaultData>
</LocalTag>
`, i)
	}
	s := readText(t, keptUpload)
	old := "<DataValue DataType=\"REAL\" Radix=\"Float\" Value=\"2.0\"/>\n</DefaultData>\n</LocalTag>\n</LocalTags>"
	if strings.Count(s, old) != 1 {
		t.Fatalf("the fixture does not have %q once", old)
	}
	s = strings.Replace(s, old, strings.TrimSuffix(old, "</LocalTags>")+locals.String()+"</LocalTags>", 1)
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, said := importSays(t, up)
	if d := keptManifest(t, proj); d.Tags["Spare"] == "" {
		t.Errorf("Spare is not kept: %v\n%s", d.Tags, said)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
	}
}

// An Add-On Instruction a kept tag's type is built on (Inner, a local of
// Outer) must hold each member where the upload's does: one that only
// declares a BOOL beside its DINTs elsewhere holds them in the same
// places, one that swaps two DINTs does not.
func TestSamePositionsOfABlockInside(t *testing.T) {
	aoi := func(name, locals string) string {
		return `<AddOnInstructionDefinition Name="` + name + `"><Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output"/>
</Parameters><LocalTags>` + locals + `</LocalTags></AddOnInstructionDefinition>`
	}
	local := func(name, typ string) string { return `<LocalTag Name="` + name + `" DataType="` + typ + `"/>` }
	piece := func(inner string) diff.Piece {
		return diff.Piece{XML: []byte(`<RSLogix5000Content><Controller Name="C"><AddOnInstructionDefinitions>` +
			aoi("Inner", inner) + aoi("Outer", local("in1", "Inner")+local("n", "DINT")) +
			`</AddOnInstructionDefinitions></Controller></RSLogix5000Content>`)}
	}
	byName := map[string]writer.Definition{
		"outer": {Name: "Outer", AOI: true, Uses: []string{"Inner", "DINT"}},
		"inner": {Name: "Inner", AOI: true, Uses: []string{"BOOL", "DINT"}},
	}
	up := aoiShapesOf([]diff.Piece{piece(local("x", "DINT") + local("y", "DINT") + local("b", "BOOL"))})
	for _, c := range []struct {
		name, inner string
		kept        bool
	}{
		{"the same order", local("x", "DINT") + local("y", "DINT") + local("b", "BOOL"), true},
		{"a BOOL declared first", local("b", "BOOL") + local("x", "DINT") + local("y", "DINT"), true},
		{"two DINTs swapped", local("y", "DINT") + local("x", "DINT") + local("b", "BOOL"), false},
	} {
		why := samePositions("Outer", "", byName, aoiShapesOf([]diff.Piece{piece(c.inner)}), up)
		if (why == "") != c.kept {
			t.Errorf("%s: why %q, want kept %v", c.name, why, c.kept)
		}
		if !c.kept && !strings.Contains(why, "the project's Inner holds an instance's data in other places") {
			t.Errorf("%s: why %q does not name Inner", c.name, why)
		}
	}
}
