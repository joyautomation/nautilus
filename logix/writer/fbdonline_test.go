package writer_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// The FBD online edit's partial names every tag without its data, and
// lists the stored settings the source states for deploy to compare.

const onlineLib = "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Value : REAL; END_VAR\nVAR_INPUT RawMax : REAL := 100.0; EUMax : REAL; END_VAR\nValue := Raw / RawMax * EUMax;\nEND_FUNCTION_BLOCK\n"

const onlineSrc = `PROGRAM Main
VAR_EXTERNAL
    Start : BOOL;
    Out : BOOL;
    Raw : REAL;
    Scaled : REAL;
END_VAR
VAR
    Dly : TON := (PT := T#2S);
    Sc : Scaler := (RawMax := 27648.0);
    Gain : REAL := 1.5;
    Hist : ARRAY [0..9] OF REAL;
END_VAR
FBD
  NETWORK
  Dly(IN := Start)
  Out := Dly.Q
  NETWORK
  Sc(Raw := Raw)
  Scaled := Sc.Value
END_FBD
END_PROGRAM
`

var anyData = regexp.MustCompile(`<\w*Data[\s/>]`)

func TestFBDOnlineCarriesNoDataAndListsTheSettings(t *testing.T) {
	opts := writer.Options{Controller: "C", Program: "P", Routine: "R", Libs: []string{onlineLib}}
	doc, vals, diags, err := writer.WriteFBDOnline(onlineSrc, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if m := anyData.Find(doc); m != nil {
		t.Errorf("the online partial carries data (%s):\n%s", m, doc)
	}
	for _, tag := range []string{`Name="Dly" TagType="Base" DataType="FBD_TIMER"`, `Name="Sc" TagType="Base" DataType="Scaler"`, `Name="Gain" TagType="Base" DataType="REAL"`, `Name="Hist" TagType="Base" DataType="REAL" Dimensions="10"`} {
		if !strings.Contains(string(doc), tag) {
			t.Errorf("no context tag %s:\n%s", tag, doc)
		}
	}
	// The with-data form still carries them (a new tag's data).
	full, _, err := writer.WriteRoutine("p.fbd", onlineSrc, opts)
	if err != nil || !anyData.Match(full) {
		t.Fatalf("the routine form lost its data: %v", err)
	}
	var got []string
	for _, v := range vals {
		got = append(got, v.Scope+"/"+v.Tag+"."+v.Member+"="+v.Value+" "+v.Pin+" "+v.Kind)
		if v.Member == "PRE" && !v.Time {
			t.Errorf("PT is a TIME in the source: %+v", v)
		}
	}
	want := "P/Dly.PRE=2000 PT SETTING; P/Sc.RawMax=27648.0 RawMax SETTING"
	if strings.Join(got, "; ") != want {
		t.Errorf("settings\n got %s\nwant %s", strings.Join(got, "; "), want)
	}
}

// A setting on a wired pin is the wire's value, not a setting.
func TestFBDOnlineLeavesAWiredPinOut(t *testing.T) {
	src := strings.Replace(onlineSrc, "(RawMax := 27648.0)", "(RawMax := 27648.0, Raw := 3.0)", 1)
	_, vals, _, err := writer.WriteFBDOnline(src, writer.Options{Controller: "C", Program: "P", Routine: "R", Libs: []string{onlineLib}})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vals {
		if v.Tag == "Sc" && v.Member == "Raw" {
			t.Errorf("the wired Raw is listed as a setting: %+v", v)
		}
	}
	if len(vals) != 2 {
		t.Errorf("settings %+v, want Dly.PRE and Sc.RawMax", vals)
	}
}
