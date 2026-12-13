package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// droppedEvents is the import log Studio gives for data it drops (lines
// as logixd relays them; the text is Echo's, 2026-12-02, the tag renamed).
func droppedEvents(tag string) []any {
	var out []any
	for _, line := range []string{
		`ImportLog <Exception Severity='Warning' Line='67' Column='3' Mnemonic='XMLSrv_W_DD_SET_GENERAL_WARNING' HexCode='00044110' SecondaryMnemonic='XMLSrv_E_INCORRECT_NAME_OF_MEM_FOUND' PropertyName='Value'>`,
		`ImportLog     <Text>`,
		`ImportLog         <![CDATA[The data for '` + tag + `' will not be imported (Data doesn't match the name of the member as defined in the containing data type. Data for each member in a structure must be specified in exact order and by name as defined in data type.).]]>`,
		`ImportLog     </Text>`,
		`ImportLog <Summary Warnings="1" Errors="0"/>`,
		`Partial Import From Xml File succeeded`,
	} {
		out = append(out, map[string]any{"kind": "status", "source": "Import", "message": line})
	}
	return out
}

// logEvents is an import log, one event per line as logixd relays it.
func logEvents(lines ...string) []any {
	var out []any
	for _, line := range lines {
		out = append(out, map[string]any{"kind": "status", "source": "Import", "message": "ImportLog " + line})
	}
	return out
}

func events(raw []any) []logixd.Event {
	var evs []logixd.Event
	for _, e := range raw {
		m := e.(map[string]any)
		evs = append(evs, logixd.Event{Kind: m["kind"].(string), Message: m["message"].(string)})
	}
	return evs
}

func TestImportLog(t *testing.T) {
	var raw []any
	for _, tag := range []string{"s2", "Mix1", "s2"} {
		raw = append(raw, droppedEvents(tag)...)
	}
	dropped, problems := importLog(events(raw))
	if strings.Join(dropped, ",") != "s2,Mix1" || len(problems) != 0 {
		t.Errorf("dropped %v problems %v, want s2, Mix1 and none", dropped, problems)
	}
	for _, c := range []struct {
		name  string
		log   []any
		wants string // "" a clean log
	}{
		{"collision warning", logEvents(`<Exception Severity='Warning' Mnemonic='XMLSrv_E_REF_UDX_NOT_DEFINED_IN_IMPORT_FILE' HexCode='800441dc'>`,
			`<![CDATA[Name collision: Add-On Instruction 'Scaler' not defined in import file. Imported references may be affected.]]>`, `</Exception>`, `<Summary Warnings="1" Errors="0"/>`), ""},
		{"an error", logEvents(`<Exception Severity='Error' Mnemonic='XMLSrv_E_SOMETHING'>`, `<Text>`, `<![CDATA[Tag 'x' could not be created.]]>`, `</Text>`, `</Exception>`, `<Summary Warnings="0" Errors="1"/>`),
			"Tag 'x' could not be created."},
		{"a data warning in other words", logEvents(`<Exception Severity="Warning" Mnemonic='XMLSrv_W_DD_VALUE_OUT_OF_RANGE'>`, `<![CDATA[Value of 'k' truncated.]]>`, `</Exception>`),
			"Value of 'k' truncated."},
		{"a data warning with no text", logEvents(`<Exception Severity='Warning' Mnemonic='XMLSrv_W_DD_OTHER'>`, `</Exception>`), "XMLSrv_W_DD_OTHER"},
		{"an error count alone", logEvents(`<Summary Warnings="0" Errors="2"/>`), "the summary counts 2 error(s)"},
	} {
		err := checkImport("SDK import", events(c.log))
		var le *ImportLogError
		switch {
		case c.wants == "" && err != nil:
			t.Errorf("%s: %v, want a clean import", c.name, err)
		case c.wants != "" && (!errors.As(err, &le) || !strings.Contains(err.Error(), "the import log reports: "+c.wants)):
			t.Errorf("%s: %v, want %q", c.name, err, c.wants)
		}
	}
	var le *ImportLogError
	if err := checkImport("SDK import (program)", events(raw)); !errors.As(err, &le) || !strings.Contains(err.Error(), "SDK import (program): Studio did not take the data of s2, Mix1") {
		t.Errorf("checkImport = %v", err)
	}
}

func TestCheckOnlineData(t *testing.T) {
	clean := `<DataTypes Use="Context">
<DataType Name="LineStatus" Family="NoFamily" Class="User"/>
</DataTypes>
<Tags Use="Context">
<Tag Name="a" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Description>
<![CDATA[not <Data Format="L5K"> in a description]]>
</Description>
</Tag>
<Tag Name="ls" TagType="Base" DataType="LineStatus" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Rung Use="Target" Number="0" Type="N"><Text><![CDATA[XIC(a)OTE(b); <Data >]]></Text></Rung>`
	if err := checkOnlineData([]byte(clean)); err != nil {
		t.Errorf("clean partial: %v", err)
	}
	withData := strings.NewReplacer(
		`<Tag Name="ls" TagType="Base" DataType="LineStatus" Constant="false" ExternalAccess="Read/Write"/>`,
		`<Tag Name="ls" TagType="Base" DataType="LineStatus" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="LineStatus"><DataValueMember Name="Mode" DataType="DINT" Value="1"/></Structure>
</Data>
</Tag>
<Tag Name="rd" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write">
<Data Format="Message"><MessageParameters MessageType="CIP Data Table Read"/></Data>
</Tag>`,
		"</Description>\n</Tag>", "</Description>\n<Data Format=\"L5K\">\n<![CDATA[0]]>\n</Data>\n<Data Format=\"Decorated\"/>\n</Tag>",
	).Replace(clean)
	err := checkOnlineData([]byte(withData))
	var de *OnlineDataError
	if !errors.As(err, &de) || strings.Join(de.Tags, ",") != "a,ls,rd" ||
		!strings.HasPrefix(err.Error(), "online edit would send tag data for a, ls, rd; refused") {
		t.Errorf("err = %v, want an OnlineDataError naming a, ls, rd", err)
	}
	// Fail closed: data that is in no tag is refused too.
	err = checkOnlineData([]byte(clean + "\n<Data Format=\"L5K\"/>"))
	if !errors.As(err, &de) || strings.Join(de.Tags, ",") != "(data outside a tag)" {
		t.Errorf("stray data: err = %v", err)
	}
	// Every data element counts, a bare one too, and so does an empty
	// partial.
	for name, doc := range map[string]string{
		"bare <Data>":   clean + "\n<Data>0</Data>",
		"<DefaultData>": clean + "\n<DefaultData Format=\"L5K\"/>",
		"<ForceData>":   clean + "\n<ForceData Format=\"L5K\"/>",
	} {
		if err := checkOnlineData([]byte(doc)); !errors.As(err, &de) {
			t.Errorf("%s: err = %v, want an OnlineDataError", name, err)
		}
	}
	for _, doc := range []string{"", " \n"} {
		if err := checkOnlineData([]byte(doc)); err == nil || !strings.Contains(err.Error(), "empty partial") {
			t.Errorf("empty partial %q: err = %v", doc, err)
		}
	}
}

// carryData is onlinePartial with one tag's data added back: what a
// writer that forgot onlineTags would send.
func carryData(t *testing.T) {
	t.Helper()
	orig := onlinePartial
	t.Cleanup(func() { onlinePartial = orig })
	onlinePartial = func(language, src string, o writer.Options) ([]byte, error) {
		p, err := orig(language, src, o)
		return []byte(strings.Replace(string(p), `<Tag Name="StopPB" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">`,
			`<Tag Name="StopPB" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">`+"\n"+`<Data Format="L5K">`+"\n<![CDATA[1]]>\n</Data>", 1)), err
	}
}

// Both online paths refuse a partial that carries a tag's data before
// anything is imported: the one-shot Run in Online mode and the session.
func TestOnlineEditRefusesTagData(t *testing.T) {
	src := demoSource(t)
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	if p, _ := onlinePartial("ld", edited, writer.Options{Controller: "DemoLine"}); !strings.Contains(string(p), `<Tag Name="StopPB"`) {
		t.Fatalf("the partial names no StopPB, so this test shows nothing:\n%s", p)
	}
	carryData(t)
	imported := func(f *fakeAgent) bool {
		f.callsMu.Lock()
		defer f.callsMu.Unlock()
		for _, c := range f.calls {
			if strings.Contains(c, "import") || strings.HasSuffix(c, "/download") {
				return true
			}
		}
		return false
	}

	f, c := newFakeAgent(t, same)
	_, err := Run(context.Background(), edited, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
	var de *OnlineDataError
	if !errors.As(err, &de) || strings.Join(de.Tags, ",") != "StopPB" {
		t.Errorf("Run online: err = %v, want an OnlineDataError naming StopPB", err)
	}
	if imported(f) {
		t.Errorf("Run online: imported despite the data: %v", f.calls)
	}

	f, c = newFakeAgent(t, same)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	_, err = s.Edit(context.Background(), edited)
	if !errors.As(err, &de) || strings.Join(de.Tags, ",") != "StopPB" {
		t.Errorf("session: err = %v, want an OnlineDataError naming StopPB", err)
	}
	if imported(f) {
		t.Errorf("session: imported despite the data: %v", f.calls)
	}
}

// A new Add-On Instruction instance with an initializer cannot go online
// on either path: it is a new tag, so it needs a download (where its
// data goes). No path sends its data online.
func TestOnlineEditRefusesANewAOIInstance(t *testing.T) {
	motor, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "lib", "motor.ld"))
	main, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "Main.ld"))
	src := string(main)
	tgt := target()
	tgt.Libs = []string{string(motor)}
	same, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Libs: tgt.Libs})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	edited := strings.Replace(src, "    m102 : MotorStarter;", "    m102 : MotorStarter;\n    m103 : MotorStarter := (Mode := 2);", 1)
	edited = strings.Replace(edited, "END_LD", `  RUNG p103
    m103:MotorStarter(Mode := P102_Mode, AutoReq := P102_Req, Permissive := P102_Permissive,
                      RunFb := P102_Running, Reset := ResetFaults,
                      Run => P102_RunCmd, InHand => P102_InHand, FailToRun => P102_FailToRun,
                      LockedOut => P102_LockedOut)
END_LD`, 1)
	if _, diags, err := writer.Write(edited, writer.Options{Controller: "DemoLine", Libs: tgt.Libs}); err != nil || len(diags) > 0 {
		t.Fatalf("edited source: %v %v", err, diags)
	}

	f, c := newFakeAgent(t, same)
	rep, err := Run(context.Background(), edited, Options{Client: c, Target: tgt, Mode: Online, Writes: WritesAllowed})
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !rep.TagsChanged || !strings.Contains(strings.Join(rep.Diffs, "\n"), "m103") {
		t.Errorf("Run online: err = %v, diffs %v, want NeedsDownloadError naming m103", err, rep.Diffs)
	}
	if len(f.imports) != 0 || len(f.routineImports) != 0 {
		t.Error("Run online: the new instance was imported")
	}

	f, c = newFakeAgent(t, same)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: tgt}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	_, err = s.Edit(context.Background(), edited)
	if !errors.As(err, &nd) || !strings.Contains(strings.Join(nd.Diffs, "\n"), "m103") {
		t.Errorf("session: err = %v, want NeedsDownloadError naming m103", err)
	}
	if len(f.imports) != 0 || len(f.routineImports) != 0 {
		t.Error("session: the new instance was imported")
	}
}

// A download whose import log says Studio dropped a tag's data, or
// logged an error, fails before the download: nothing reaches the
// controller. Each import is read: the two-step build's skeleton and
// program, and a whole project's.
func TestDownloadFailsOnAnImportLogProblem(t *testing.T) {
	motor, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "lib", "motor.ld"))
	aoiSrc, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "Main.ld"))
	for _, c := range []struct{ kind, src, step string }{
		{"skeleton", string(aoiSrc), "SDK import (skeleton)"},
		{"import", string(aoiSrc), "SDK import (program)"},
		{"full", demoSource(t), "SDK import"},
	} {
		tgt := target()
		if c.src == string(aoiSrc) {
			tgt.Libs = []string{string(motor)}
		}
		f, cl := newFakeAgent(t, nil)
		f.importLog = map[string][]any{c.kind: droppedEvents("m101")}
		rep, err := Run(context.Background(), c.src, Options{Client: cl, Target: tgt, Mode: Download, ByFlags: Typed})
		var le *ImportLogError
		if !errors.As(err, &le) || le.Step != c.step || strings.Join(le.Dropped, ",") != "m101" {
			t.Errorf("%s: err = %v, want an ImportLogError from %s naming m101", c.kind, err, c.step)
			continue
		}
		if rep.Applied == Download {
			t.Errorf("%s: report says downloaded", c.kind)
		}
		for _, call := range f.calls {
			if strings.HasSuffix(call, "/download") {
				t.Errorf("%s: the project was downloaded", c.kind)
			}
		}
	}
}

// An online edit whose import log says a tag's data was dropped is in
// doubt: the routine went in, the data did not; the session re-reads the
// controller before the next edit.
func TestSessionEditDataDroppedIsInDoubt(t *testing.T) {
	src := demoSource(t)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, same)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.importLog = map[string][]any{"import": droppedEvents("Spare")}
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	_, err = s.Edit(context.Background(), edited)
	var ou *OutcomeUnknownError
	var le *ImportLogError
	if !errors.As(err, &ou) || !errors.As(err, &le) {
		t.Fatalf("err = %v, want OUTCOME UNKNOWN wrapping an ImportLogError", err)
	}
	if s.s != nil {
		t.Error("the session was kept; the next edit must re-read the controller")
	}
}
