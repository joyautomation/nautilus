package runtime

import (
	"reflect"
	"testing"
)

// #1458 slice 9c: Instances reports each instance's member entries as the
// server's /api/meta serves them: keyed by the path as the TYPE spells it and
// with the read-back spelled so too, however the definition spelled them
// (the join a client makes from readback to a member key and a stream path);
// only the listed entries; and maps the caller owns.
func TestInstancesReportsEntriesInTheTypesSpelling(t *testing.T) {
	def := InstanceDef{Members: map[string]MemberDef{
		"speed":        {Kind: MemberFrom},
		"cmd":          {Kind: MemberTo},
		"CMD.speedref": {Kind: MemberTo, Readback: "SPEED"},
		"reset":        {Kind: MemberTo, Event: true},
	}}
	rt, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL p101 : Pump; END_VAR\nEND_PROGRAM",
		Libraries: []string{`TYPE PumpCmd : STRUCT Start : BOOL; SpeedRef : REAL; END_STRUCT; END_TYPE
TYPE Pump : STRUCT Speed : REAL; Reset : BOOL; Cmd : PumpCmd; Note : STRING; END_STRUCT; END_TYPE`},
		Tags: []TagDef{InstanceTag("P101", "Pump", def), Setpoint("Level", 0.0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := rt.Instances()
	if len(got) != 1 {
		t.Fatalf("Instances() = %v, want the one instance P101", got)
	}
	in, ok := got["P101"]
	if !ok {
		t.Fatalf("Instances() keys = %v, want P101 as the tag is spelled", reflect.ValueOf(got).MapKeys())
	}
	want := map[string]MemberDef{
		"Speed":        {Kind: MemberFrom},
		"Cmd":          {Kind: MemberTo},
		"Cmd.SpeedRef": {Kind: MemberTo, Readback: "Speed"},
		"Reset":        {Kind: MemberTo, Event: true},
	}
	if !reflect.DeepEqual(in.Members, want) {
		t.Errorf("members = %v\nwant      %v (the TYPE's spelling; Cmd.Start and Note are not listed)", in.Members, want)
	}

	// The caller's own: changing what came back changes nothing in the runtime.
	in.Members["Speed"] = MemberDef{Kind: MemberMemory}
	delete(in.Members, "Cmd")
	if again := rt.Instances()["P101"].Members; !reflect.DeepEqual(again, want) {
		t.Errorf("after the caller changed its copy, Instances() = %v", again)
	}
}

func TestInstancesNoneWithoutInstances(t *testing.T) {
	rt, err := New(Options{Program: "PROGRAM P\nEND_PROGRAM", Tags: []TagDef{Setpoint("Level", 0.0)}})
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.Instances(); got != nil {
		t.Errorf("Instances() = %v on a runtime with no instance", got)
	}
}
