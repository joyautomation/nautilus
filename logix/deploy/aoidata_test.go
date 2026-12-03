package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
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

const orderAOI = `<RSLogix5000Content><Controller Name="C"><AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Scaler"><Parameters>
<Parameter Name="EnableIn" DataType="BOOL" Usage="Input"/>
<Parameter Name="EnableOut" DataType="BOOL" Usage="Output"/>
<Parameter Name="Raw" DataType="REAL" Usage="Input"/>
<Parameter Name="Value" DataType="REAL" Usage="Output"/>
<Parameter Name="Buf" DataType="REAL" Dimensions="4" Usage="InOut"/>
<Parameter Name="RawMax" DataType="REAL" Usage="Input"/>
</Parameters></AddOnInstructionDefinition>
</AddOnInstructionDefinitions></Controller></RSLogix5000Content>`

func orderTag(name string, members ...string) string {
	s := `<Tag Name="` + name + `" TagType="Base" DataType="Scaler" Constant="false" ExternalAccess="Read/Write">` + "\n<Data Format=\"Decorated\">\n<Structure DataType=\"Scaler\">\n"
	for _, m := range members {
		s += `<DataValueMember Name="` + m + `" DataType="REAL" Radix="Float" Value="0.0"/>` + "\n"
	}
	return s + "</Structure>\n</Data>\n</Tag>\n"
}

func TestCheckAOIOrder(t *testing.T) {
	f, err := l5x.Parse([]byte(orderAOI))
	if err != nil {
		t.Fatal(err)
	}
	orders := aoiOrders(f)
	if got := strings.Join(orders["scaler"], ","); got != "EnableIn,EnableOut,Raw,Value,RawMax" {
		t.Fatalf("aoiOrders = %s", got)
	}
	good := orderTag("a", "EnableIn", "EnableOut", "Raw", "Value", "RawMax")
	if err := checkAOIOrder([]byte("<Tags>\n"+good+`<Tag Name="n" TagType="Base" DataType="Scaler"/>`+"\n"+
		`<Tag Name="d" TagType="Base" DataType="Scaler">`+"\n</Tag>\n"+`<Tag Name="u" DataType="Other">`+"\n<Data Format=\"Decorated\">\n<Structure DataType=\"Other\">\n<DataValueMember Name=\"Z\"/>\n</Structure>\n</Data>\n</Tag>\n</Tags>"), orders); err != nil {
		t.Errorf("in order, no data, another type: %v", err)
	}
	for name, members := range map[string][]string{
		"grouped": {"EnableIn", "EnableOut", "Raw", "RawMax", "Value"}, // the importer's order today
		"short":   {"EnableIn", "EnableOut", "Raw", "Value"},
		"renamed": {"EnableIn", "EnableOut", "Raw", "Value", "Max"},
	} {
		err := checkAOIOrder([]byte(good+orderTag("x", members...)), orders)
		var oe *AOIOrderError
		if !errors.As(err, &oe) || oe.Tag != "x" || !strings.Contains(err.Error(), "the controller's Add-On Instruction Scaler has EnableIn, EnableOut, Raw, Value, RawMax") {
			t.Errorf("%s: err = %v", name, err)
		}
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
		rep, err := Run(context.Background(), c.src, Options{Client: cl, Target: tgt, Mode: Download})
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
	s, err := Connect(context.Background(), Options{Client: c, Target: target()})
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
