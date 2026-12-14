package main

import (
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

// A data type the render lacks is NOT-CARRIED only when nothing rendered
// names it; one a rendered tag, AOI parameter or type member names stays
// out of the rule (the diff then judges it, CHANGED when missing).
func TestLogixNotCarriedUDTsOnlyWhenNothingNamesThem(t *testing.T) {
	doc := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.11" TargetType="Controller" ContainsContext="false">
<Controller Name="C" ProcessorType="1769-L16ER-BB1B" MajorRev="38" MinorRev="11">
<DataTypes><DataType Name="Outer" Family="NoFamily" Class="User"><Members><Member Name="m" DataType="ViaMember" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType></DataTypes>
<AddOnInstructionDefinitions><AddOnInstructionDefinition Name="B" Revision="1.0"><Parameters><Parameter Name="p" TagType="Base" DataType="ViaParam" Usage="InOut" Required="true" Visible="true"/></Parameters><LocalTags/><Routines/></AddOnInstructionDefinition></AddOnInstructionDefinitions>
<Tags><Tag Name="t" TagType="Base" DataType="ViaTag"><Data Format="Decorated"/></Tag></Tags>
<Programs/><Tasks/></Controller></RSLogix5000Content>`)
	nc := logixNotCarriedUDTs(nil, []diff.Piece{{XML: doc}})
	for name, carried := range map[string]bool{"ViaTag": false, "ViaParam": false, "ViaMember": false, "Outer": true, "viatag": false, "Nothing": true} {
		got := nc("udt", name) != ""
		if got != carried {
			t.Errorf("udt %s: NOT-CARRIED = %v, want %v", name, got, carried)
		}
	}
	if nc("tag", "x") != "" {
		t.Errorf("only udt items take the rule")
	}
}
