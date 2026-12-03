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

func TestDroppedData(t *testing.T) {
	var evs []logixd.Event
	for _, tag := range []string{"s2", "Mix1", "s2"} {
		for _, e := range droppedEvents(tag) {
			m := e.(map[string]any)
			evs = append(evs, logixd.Event{Kind: m["kind"].(string), Message: m["message"].(string)})
		}
	}
	if got := droppedData(evs); strings.Join(got, ",") != "s2,Mix1" {
		t.Errorf("droppedData = %v, want s2, Mix1", got)
	}
	// A clean import, and Studio's other warnings, name nothing.
	if got := droppedData([]logixd.Event{{Message: "ImportLog <![CDATA[Name collision: Add-On Instruction 'Scaler' not defined in import file. Imported references may be affected.]]>"}}); got != nil {
		t.Errorf("droppedData(collision) = %v", got)
	}
	var de *DataDroppedError
	if err := checkDropped("SDK import (program)", evs); !errors.As(err, &de) || !strings.Contains(err.Error(), "SDK import (program): Studio did not take the data of s2, Mix1") {
		t.Errorf("checkDropped = %v", err)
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

// A download whose program import Studio drops a tag's data from fails
// before the download: nothing reaches the controller.
func TestDownloadFailsWhenStudioDropsData(t *testing.T) {
	motor, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "lib", "motor.ld"))
	src, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "Main.ld"))
	tgt := target()
	tgt.Libs = []string{string(motor)}
	f, c := newFakeAgent(t, nil)
	f.dropData = "m101"
	rep, err := Run(context.Background(), string(src), Options{Client: c, Target: tgt, Mode: Download})
	var de *DataDroppedError
	if !errors.As(err, &de) || de.Step != "SDK import (program)" || strings.Join(de.Tags, ",") != "m101" {
		t.Fatalf("err = %v, want a DataDroppedError for m101", err)
	}
	if rep.Applied == Download {
		t.Error("report says downloaded")
	}
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/download") {
			t.Error("the project was downloaded")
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
	f.dropData = "Spare"
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	_, err = s.Edit(context.Background(), edited)
	var ou *OutcomeUnknownError
	var de *DataDroppedError
	if !errors.As(err, &ou) || !errors.As(err, &de) {
		t.Fatalf("err = %v, want OUTCOME UNKNOWN wrapping a DataDroppedError", err)
	}
	if s.s != nil {
		t.Error("the session was kept; the next edit must re-read the controller")
	}
}
