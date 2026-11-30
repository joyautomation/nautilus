package main

import (
	"strings"
	"testing"

	swriter "github.com/joyautomation/nautilus/siemens/writer"
)

const siemensInstTypes = `TYPE Limits : STRUCT
  Hi : REAL := 90.0;
  Lo : REAL := 10.0;
END_STRUCT; END_TYPE
TYPE Pump : STRUCT
  Running : BOOL;
  SpeedSP : REAL := 50.0;
  Start   : BOOL;
  Count   : DINT;
  Lim     : Limits;
  Hist    : ARRAY [1..3] OF INT;
END_STRUCT; END_TYPE
`

const siemensInstMain = "PROGRAM main\nVAR_EXTERNAL P101 : Pump; END_VAR\nVAR x : REAL; END_VAR\nx := Level;\nIF P101.Start THEN P101.Count := P101.Count + 1; END_IF;\nP101.Running := P101.Start;\nEND_PROGRAM\n"

// siemensInstManifest is the good Siemens manifest with a retain: section
// (or not) and extra top-level keys.
func siemensInstManifest(retain bool, extra string) string {
	m := goodSiemensManifest
	if retain {
		m += "retain: {}\n"
	}
	return m + extra
}

const siemensInstWiring = `wirings:
  - type: Pump
    members:
      MEMBERS
instances:
  - name: P101
    type: Pump
    set: { SpeedSP: 42.5, Count: 7, Lim.Hi: 80.0, "Hist[2]": 5 }
`

func siemensWiring(members string) string {
	return strings.Replace(siemensInstWiring, "MEMBERS", members, 1)
}

// siemensTagsDB writes the project through the Siemens writer's input, as
// check and deploy do, and returns its tags DB and the writer's output.
func siemensTagsDB(t *testing.T, manifest string) (string, swriter.Output, []swriter.Diag) {
	t.Helper()
	dir := writeProject(t, map[string]string{"nautilus.yaml": manifest, "main.st": siemensInstMain, "types.st": siemensInstTypes})
	in, err := siemensWriterInput(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	out, diags, err := swriter.Write(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Files {
		if strings.HasSuffix(f.Path, "naut_Tags.db") {
			return string(f.Data), out, diags
		}
	}
	return "", out, diags
}

// A memory-only instance reaches an S7-1500 as the tags DB element its
// tags: row would be (#1458 slice 17c, Q15): its set: as the start values
// (an index counted from the array's own lower bound), retained as its
// memory members are. All retained (the members the wiring leaves out
// are): VAR RETAIN, as a retain: true state row. All memory: initial, or
// no retain: section: a plain element, as a state row.
func TestSiemensWritesAMemoryOnlyInstanceAsItsTag(t *testing.T) {
	const init = "init: { SpeedSP: 42.5, Count: 7, Lim: { Hi: 80.0 }, Hist: [null, 5] }"
	const allInitial = "Running: { memory: initial }\n      SpeedSP: { memory: initial }\n      Start: { memory: initial }\n      Count: { memory: initial }\n      Lim: { memory: initial }\n      Hist: { memory: initial }"
	for _, c := range []struct {
		name     string
		retain   bool
		members  string
		row      string
		retained bool
	}{
		{"retained", true, "Start: { memory: retained }", "  - { name: P101, role: state, type: Pump, retain: true, " + init + " }\n", true},
		{"all initial", true, allInitial, "  - { name: P101, role: state, type: Pump, " + init + " }\n", false},
		{"no retain: section", false, "Start: { memory: initial }", "  - { name: P101, role: state, type: Pump, " + init + " }\n", false},
	} {
		inst, _, diags := siemensTagsDB(t, siemensInstManifest(c.retain, siemensWiring(c.members)))
		if len(diags) > 0 {
			t.Fatalf("%s: %v", c.name, diags)
		}
		rowManifest := strings.Replace(siemensInstManifest(c.retain, ""), "tags:\n", "tags:\n"+c.row, 1)
		row, _, diags := siemensTagsDB(t, rowManifest)
		if len(diags) > 0 {
			t.Fatalf("%s: the tags: row: %v", c.name, diags)
		}
		if inst != row {
			t.Errorf("%s: the instance's DB differs from the tags: row's:\n got %s\nwant %s", c.name, inst, row)
		}
		for _, want := range []string{"P101.SpeedSP := 42.5;", "P101.Count := 7;", "P101.Lim.Hi := 80.0;", "P101.Hist[2] := 5;"} {
			if !strings.Contains(inst, want) {
				t.Errorf("%s: no %q in:\n%s", c.name, want, inst)
			}
		}
		_, rest, _ := strings.Cut(inst, "VAR RETAIN")
		if got := strings.Contains(rest, `P101 : "naut_Pump";`); got != c.retained {
			t.Errorf("%s: P101 in VAR RETAIN = %v, want %v:\n%s", c.name, got, c.retained, inst)
		}
	}
}

// An instance whose memory members mix retained and initial ones (here
// Start is memory: initial and the members the wiring leaves out are
// retained) is refused as the writer's gap (#1560), naming both, by check
// and by the writer alike. Not with no retain: section: nothing is
// retained then.
func TestSiemensRefusesMixedRetention(t *testing.T) {
	const want = "instance P101: the Siemens writer doesn't translate a tag whose members mix retained and initial memory yet (#1560): a data block retains a PLC data type tag whole, and Start restarts from its initial value while Running, SpeedSP, Count, Lim, Hist are retained; make P101's memory members all retained or all initial"
	manifest := siemensInstManifest(true, siemensWiring("Start: { memory: initial }"))
	_, _, diags := siemensTagsDB(t, manifest)
	found := false
	for _, d := range diags {
		if d.Rule == "siemens/retain" && strings.Contains(d.Message, want) {
			found = true
		}
	}
	if !found {
		t.Errorf("the writer: want %q, got %v", want, diags)
	}
	files := map[string]string{"nautilus.yaml": manifest, "main.st": siemensInstMain, "types.st": siemensInstTypes}
	if out, code := checkIn(t, files); code != 1 || !strings.Contains(out, want) {
		t.Errorf("naut check: exit %d:\n%s", code, out)
	}
	// A whole struct named memory: initial covers its members.
	partial := siemensWiring("Start: { memory: initial }\n      Lim: { memory: initial }")
	if _, _, diags := siemensTagsDB(t, siemensInstManifest(true, partial)); len(diags) == 0 || !strings.Contains(diags[0].Message, "and Start, Lim restart from their initial values while Running, SpeedSP, Count, Hist are retained") {
		t.Errorf("a struct named whole: %v", diags)
	}
	// A member's own entry wins over its parent's, as the runtime settles
	// retention: a retained member under an initial struct or array is a
	// mix too (it was written unretained, losing it on a restart).
	const allTop = "Running: { memory: initial }\n      SpeedSP: { memory: initial }\n      Start: { memory: initial }\n      Count: { memory: initial }\n      Lim: { memory: initial }\n      Hist: { memory: initial }"
	for _, c := range []struct{ members, want string }{
		{allTop + "\n      Lim.Hi: { memory: retained }", "and Running, SpeedSP, Start, Count, Lim.Lo, Hist restart from their initial values while Lim.Hi is retained"},
		{allTop + "\n      \"Hist[2]\": { memory: retained }", "and Running, SpeedSP, Start, Count, Lim, Hist[1], Hist[3] restart from their initial values while Hist[2] is retained"},
	} {
		_, _, diags := siemensTagsDB(t, siemensInstManifest(true, siemensWiring(c.members)))
		if len(diags) != 1 || !strings.Contains(diags[0].Message, c.want) {
			t.Errorf("%q: want %q, got %v", c.members, c.want, diags)
		}
	}
	// Every leaf initial, an array given element by element: no mix.
	byElement := "Running: { memory: initial }\n      SpeedSP: { memory: initial }\n      Start: { memory: initial }\n      Count: { memory: initial }\n      Lim: { memory: initial }\n      \"Hist[1]\": { memory: initial }\n      \"Hist[2]\": { memory: initial }\n      \"Hist[3]\": { memory: initial }"
	if db, _, diags := siemensTagsDB(t, siemensInstManifest(true, siemensWiring(byElement))); len(diags) > 0 || strings.Contains(db, "VAR RETAIN") {
		t.Errorf("all initial by element: %v\n%s", diags, db)
	}
	files["nautilus.yaml"] = siemensInstManifest(false, siemensWiring("Start: { memory: initial }"))
	if out, code := checkIn(t, files); code != 0 {
		t.Errorf("no retain: section: exit %d:\n%s", code, out)
	}
}

// naut siemens serve reads an instance's member by its Web API symbol in
// the tags DB, as it reads a struct tag's.
func TestSiemensInstanceMemberSymbol(t *testing.T) {
	_, out, diags := siemensTagsDB(t, siemensInstManifest(true, siemensWiring("Start: { memory: retained }")))
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	if sym, ok := out.Symbol("P101.Lim.Hi"); !ok || sym != `"naut_Tags".P101.Lim.Hi` {
		t.Errorf("P101.Lim.Hi: %q %v", sym, ok)
	}
}
