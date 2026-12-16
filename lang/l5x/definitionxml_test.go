package l5x

import "testing"

// A type and an Add-On Instruction keep their element as the export has it.
func TestDefinitionXMLIsTheExportsOwn(t *testing.T) {
	a := "<DataType Name=\"One\" Family=\"NoFamily\" Class=\"User\">\r\n<Members>\r\n<Member Name=\"a\" DataType=\"DINT\"/>\r\n</Members>\r\n</DataType>"
	b := `<DataType Name="Two" Class="User"/>`
	c := "<AddOnInstructionDefinition Name=\"Pump\" Custom=\"kept\">\n<Other><![CDATA[a < b]]></Other>\n</AddOnInstructionDefinition>"
	f, err := Parse([]byte("\xef\xbb\xbf<RSLogix5000Content><Controller><DataTypes>\n" + a + "\n" + b + "\n</DataTypes><AddOnInstructionDefinitions>" + c + "</AddOnInstructionDefinitions></Controller></RSLogix5000Content>"))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Controller.DataTypes; len(got) != 2 || got[0].XML != a || got[1].XML != b {
		t.Errorf("types: %+v", got)
	}
	if got := f.Controller.AOIs; len(got) != 1 || got[0].XML != c {
		t.Errorf("Add-On Instructions: %+v", got)
	}
}
