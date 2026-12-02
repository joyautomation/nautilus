package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodesysInfo(t *testing.T) {
	out, code := capture(t, func() int {
		return runCodesys([]string{"info", "../../lang/plcopen/testdata/plain_st.xml"})
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	for _, want := range []string{
		"PlainST: written by hand-built 1",
		"2 data types, 3 POUs",
		"POUs by kind: 1 function, 1 functionBlock, 1 program",
		"POUs by language: 3 ST",
		"task Res/Fast: interval T#20ms, priority 1, runs MainInst",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestCodesysInfoCountsVendorContent(t *testing.T) {
	out, code := capture(t, func() int {
		return runCodesys([]string{"info", "../../lang/plcopen/testdata/unknown_adddata.xml"})
	})
	if code != 0 || !strings.Contains(out, "3 vendor addData blocks, kept verbatim") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestCodesysInfoRefusesAnotherFormat(t *testing.T) {
	out, code := capture(t, func() int {
		return runCodesys([]string{"info", "../../lang/l5x/testdata/DemoProgram.L5X"})
	})
	if code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestCodesysUsage(t *testing.T) {
	if _, code := capture(t, func() int { return runCodesys(nil) }); code != 2 {
		t.Errorf("no args exit %d, want 2", code)
	}
	if _, code := capture(t, func() int { return runCodesys([]string{"nope"}) }); code != 2 {
		t.Errorf("unknown subcommand exit %d, want 2", code)
	}
}

func TestCodesysImportReportOnly(t *testing.T) {
	dir := t.TempDir()
	out, code := capture(t, func() int {
		return runCodesys([]string{"import", "../../lang/plcopen/testdata/plain_graphical.xml"})
	})
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{"3 of 3 POUs", "no tasks found in the export; all programs scheduled at 100 ms: check before running", "nothing written"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("the report-only run wrote files")
	}
}

// The point of the importer: what it writes is a project that naut check
// accepts.
func TestCodesysImportWritesACheckableProject(t *testing.T) {
	dir := t.TempDir()
	out, code := capture(t, func() int {
		return runCodesys([]string{"import", "--project", dir, "../../lang/plcopen/testdata/plain_st.xml"})
	})
	if code != 0 {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	for _, f := range []string{"nautilus.yaml", "Main.st", "lib/Pulse.st", "lib/Scale.st", "lib/codesys_types.st", "lib/codesys_constants.st", "tags/codesys.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("not written: %s", f)
		}
	}
	if !strings.Contains(out, "3 of 3 POUs") {
		t.Errorf("report:\n%s", out)
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check on the imported project exit %d:\n%s", code, chk)
	}
}

// Shapes a first version wrote that naut check then refused, though the
// import said it succeeded.
func TestCodesysImportOfTrickyShapesStillChecks(t *testing.T) {
	const doc = `<project xmlns="http://www.plcopen.org/xml/tc6_0201" xmlns:xhtml="http://www.w3.org/1999/xhtml"><contentHeader name="Tricky"/><types>
<dataTypes><dataType name="Mode"><baseType><enum><values><value name="Off"/><value name="On"/></values></enum></baseType></dataType></dataTypes>
<pous>
<pou name="Ld" pouType="functionBlock"><interface/><body><LD/></body></pou>
<pou name="UsesLd" pouType="program"><interface><localVars><variable name="l"><type><derived name="Ld"/></type></variable></localVars></interface><body><ST><xhtml:p>;</xhtml:p></ST></body></pou>
<pou name="Main" pouType="program"><interface><localVars><variable name="m"><type><derived name="Mode"/></type><initialValue><simpleValue value="Mode.On"/></initialValue></variable></localVars></interface><body><ST><xhtml:p>m := Mode.Off;</xhtml:p></ST></body></pou>
<pou name="main" pouType="program"><interface/><body><ST><xhtml:p>;</xhtml:p></ST></body></pou>
</pous></types><instances><configurations><configuration name="C"><resource name="R"><task name="T" interval="T#10ms"><pouInstance name="a" typeName="Main"/></task></resource></configuration></configurations></instances></project>`
	src := filepath.Join(t.TempDir(), "tricky.xml")
	if err := os.WriteFile(src, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out, code := capture(t, func() int { return runCodesys([]string{"import", "--project", dir, "--name", "x\nevil: 1", src}) })
	if code != 0 {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "2 of 4 POUs") {
		t.Errorf("report:\n%s", out)
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check on the imported project exit %d:\n%s", code, chk)
	}
}

func TestCodesysImportOfLadderAndFBDChecks(t *testing.T) {
	dir := t.TempDir()
	out, code := capture(t, func() int {
		return runCodesys([]string{"import", "--project", dir, "../../lang/plcopen/testdata/plain_graphical.xml"})
	})
	if code != 0 {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	for _, f := range []string{"Latch.ld", "Delay.fbd"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("not written: %s", f)
		}
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check on the imported ladder and FBD exit %d:\n%s", code, chk)
	}
}

// Ladder and FBD shapes beyond the fixture: what the converter writes has to
// pass the real compiler, not only the transpilers.
func TestCodesysImportOfRichLadderAndFBDChecks(t *testing.T) {
	const doc = `<project xmlns="http://www.plcopen.org/xml/tc6_0201"><contentHeader name="Rich"/><types><dataTypes/><pous>
<pou name="L" pouType="program"><interface><localVars>
<variable name="A"><type><BOOL/></type></variable><variable name="B"><type><BOOL/></type></variable><variable name="C"><type><BOOL/></type></variable>
<variable name="Y1"><type><BOOL/></type></variable><variable name="Y2"><type><BOOL/></type></variable><variable name="Y3"><type><BOOL/></type></variable><variable name="Y4"><type><BOOL/></type></variable>
</localVars></interface><body><LD>
<leftPowerRail localId="1"><position x="0" y="0"/><connectionPointOut/></leftPowerRail>
<contact localId="2" edge="none"><position x="1" y="0"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><variable>A</variable></contact>
<contact localId="3" negated="true" edge="none"><position x="1" y="10"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><variable>B</variable></contact>
<contact localId="4" edge="rising"><position x="2" y="0"/><connectionPointIn><connection refLocalId="2"/></connectionPointIn><variable>C</variable></contact>
<coil localId="5" storage="none"><position x="9" y="0"/><connectionPointIn><connection refLocalId="2"/><connection refLocalId="3"/></connectionPointIn><variable>Y1</variable></coil>
<coil localId="6" storage="set"><position x="9" y="20"/><connectionPointIn><connection refLocalId="4"/></connectionPointIn><variable>Y2</variable></coil>
<coil localId="7" storage="reset"><position x="9" y="30"/><connectionPointIn><connection refLocalId="3"/></connectionPointIn><variable>Y2</variable></coil>
<coil localId="8" edge="rising"><position x="9" y="40"/><connectionPointIn><connection refLocalId="4"/></connectionPointIn><variable>Y3</variable></coil>
</LD></body></pou>
<pou name="F" pouType="program"><interface><localVars>
<variable name="X"><type><REAL/></type></variable><variable name="Z"><type><REAL/></type></variable><variable name="S"><type><BOOL/></type></variable><variable name="K"><type><BOOL/></type></variable>
<variable name="T1"><type><derived name="TON"/></type></variable>
</localVars></interface><body><FBD>
<inVariable localId="1"><position x="0" y="0"/><connectionPointOut><expression>X</expression></connectionPointOut><expression>X</expression></inVariable>
<inVariable localId="2" negated="true"><position x="0" y="1"/><connectionPointOut><expression>S</expression></connectionPointOut><expression>S</expression></inVariable>
<block localId="3" typeName="LIMIT"><position x="1" y="0"/><inputVariables>
<variable formalParameter="MN"><connectionPointIn><expression>0.0</expression></connectionPointIn></variable>
<variable formalParameter="IN"><connectionPointIn><connection refLocalId="1"/></connectionPointIn></variable>
<variable formalParameter="MX"><connectionPointIn><expression>100.0</expression></connectionPointIn></variable>
</inputVariables><inOutVariables/><outputVariables><variable formalParameter="OUT"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>
<outVariable localId="4"><position x="9" y="0"/><connectionPointIn><connection refLocalId="3" formalParameter="OUT"/></connectionPointIn><expression>Z</expression></outVariable>
<block localId="5" typeName="TON" instanceName="T1"><position x="1" y="5"/><inputVariables>
<variable formalParameter="IN"><connectionPointIn><connection refLocalId="2"/></connectionPointIn></variable>
<variable formalParameter="PT"><connectionPointIn><expression>T#1s</expression></connectionPointIn></variable>
</inputVariables><inOutVariables/><outputVariables><variable formalParameter="Q" negated="true"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>
<outVariable localId="6"><position x="9" y="5"/><connectionPointIn><connection refLocalId="5" formalParameter="Q"/></connectionPointIn><expression>K</expression></outVariable>
</FBD></body></pou></pous></types><instances><configurations><configuration name="C"><resource name="R">
<task name="T" interval="T#10ms"><pouInstance name="l" typeName="L"/><pouInstance name="f" typeName="F"/></task></resource></configuration></configurations></instances></project>`
	src := filepath.Join(t.TempDir(), "rich.xml")
	if err := os.WriteFile(src, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out, code := capture(t, func() int { return runCodesys([]string{"import", "--project", dir, src}) })
	if code != 0 || !strings.Contains(out, "2 of 2 POUs") {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check exit %d:\n%s", code, chk)
	}
}

// An SFC with branches, timed qualifiers and actions must pass the real
// compiler, not only the SFC parser.
func TestCodesysImportOfSFCChecks(t *testing.T) {
	const doc = `<project xmlns="http://www.plcopen.org/xml/tc6_0201" xmlns:xhtml="http://www.w3.org/1999/xhtml"><contentHeader name="Seq"/><types><dataTypes/><pous>
<pou name="Q" pouType="program"><interface><localVars>
<variable name="Go"><type><BOOL/></type></variable><variable name="Abort"><type><BOOL/></type></variable>
<variable name="V1"><type><BOOL/></type></variable><variable name="V2"><type><BOOL/></type></variable><variable name="Lamp"><type><BOOL/></type></variable>
</localVars></interface>
<actions><action name="Pump"><body><ST><xhtml:p>V1 := Run.X;</xhtml:p></ST></body></action></actions>
<body><SFC>
<step localId="1" name="Idle" initialStep="true"><position x="0" y="1"/></step>
<selectionDivergence localId="2"><position x="0" y="2"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn></selectionDivergence>
<transition localId="3" priority="2"><position x="0" y="3"/><connectionPointIn><connection refLocalId="2"/></connectionPointIn><condition><inline name=""><ST><xhtml:p>Abort</xhtml:p></ST></inline></condition></transition>
<transition localId="4" priority="1"><position x="1" y="3"/><connectionPointIn><connection refLocalId="2"/></connectionPointIn><condition><inline name=""><ST><xhtml:p>Go</xhtml:p></ST></inline></condition></transition>
<jumpStep localId="5" targetName="Idle"><position x="0" y="5"/><connectionPointIn><connection refLocalId="3"/></connectionPointIn></jumpStep>
<simultaneousDivergence localId="6"><position x="1" y="6"/><connectionPointIn><connection refLocalId="4"/></connectionPointIn></simultaneousDivergence>
<step localId="7" name="Run" initialStep="false"><position x="0" y="7"/><connectionPointIn><connection refLocalId="6"/></connectionPointIn></step>
<step localId="8" name="Mix" initialStep="false"><position x="1" y="7"/><connectionPointIn><connection refLocalId="6"/></connectionPointIn></step>
<actionBlock localId="9"><position x="5" y="7"/><connectionPointIn><connection refLocalId="7"/></connectionPointIn><action qualifier="N"><reference name="Lamp"/></action><action qualifier="D" duration="T#2s"><reference name="Pump"/></action></actionBlock>
<simultaneousConvergence localId="10"><position x="0" y="10"/><connectionPointIn><connection refLocalId="7"/></connectionPointIn><connectionPointIn><connection refLocalId="8"/></connectionPointIn></simultaneousConvergence>
<transition localId="11" name="done"><position x="0" y="11"/><connectionPointIn><connection refLocalId="10"/></connectionPointIn><condition><inline name=""><ST><xhtml:p>Run.T &gt;= T#5s</xhtml:p></ST></inline></condition></transition>
<jumpStep localId="12" targetName="Idle"><position x="0" y="12"/><connectionPointIn><connection refLocalId="11"/></connectionPointIn></jumpStep>
</SFC></body></pou></pous></types><instances><configurations><configuration name="C"><resource name="R"><task name="T" interval="T#10ms"><pouInstance name="q" typeName="Q"/></task></resource></configuration></configurations></instances></project>`
	src := filepath.Join(t.TempDir(), "seq.xml")
	if err := os.WriteFile(src, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out, code := capture(t, func() int { return runCodesys([]string{"import", "--project", dir, src}) })
	if code != 0 || !strings.Contains(out, "1 of 1 POUs") {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check exit %d:\n%s", code, chk)
	}
}
