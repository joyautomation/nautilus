package writer

import (
	"regexp"
	"strings"
	"testing"
)

// onsProg is a program with the rungs given, and the tags they name.
func onsProg(rungs string) string {
	return "PROGRAM P\nVAR\n  Cnt : CTU;\nEND_VAR\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; C : BOOL; Y : BOOL; Z : BOOL; Os1 : BOOL; Os2 : BOOL; Shots : DINT; Arr : ARRAY [0..31] OF BOOL; Tab : ARRAY [0..31] OF DINT; I : DINT; N : DINT;\nEND_VAR\nLD\n" + rungs + "\nEND_LD\nEND_PROGRAM\n"
}

// An ONS an import carried, or one a person names by hand on a BOOL the
// controller has: the header's @logix ONS x=st gives the edge its storage
// bit, so the writer writes the ONS on st and declares no tag of its own.
// Repeats of one edge take the markers in the order the writer reaches
// them; another bit of st's word elsewhere is other data.
func TestONSMarkerNamesTheStorageBit(t *testing.T) {
	for _, c := range []struct{ name, rungs, want string }{
		{"a rising edge", "RUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )", "XIC(A)ONS(Os1)OTE(Y);"},
		{"a falling edge", "RUNG r (* @logix ONS A=Os1 *)\n  -A ( Y )", "XIO(A)ONS(Os1)OTE(Y);"},
		{"an edge coil", "RUNG r (* @logix ONS Y=Os1 *)\n  A B ( P Y )", "XIC(A)XIC(B)ONS(Os1)OTE(Y);"},
		{"a bit of a word", "RUNG r (* @logix ONS A=Shots.3 *)\n  +A ( Y )", "XIC(A)ONS(Shots.3)OTE(Y);"},
		{"an element", "RUNG r (* @logix ONS A=Arr[2] *)\n  +A ( Y )", "XIC(A)ONS(Arr[2])OTE(Y);"},
		{"edges at the heads of legs", "RUNG r (* @logix ONS A=Os1 @logix ONS B=Os2 *)\n  [ +A | -B | C ] ( Y )", "[XIC(A) ONS(Os1) ,XIO(B) ONS(Os2) ,XIC(C) ]OTE(Y);"},
		{"one edge twice, in order", "RUNG r (* @logix ONS A=Shots.0 @logix ONS A=Shots.1 *)\n  [ +A { N := 1 } | +A { N := 2 } ]", "[XIC(A) ONS(Shots.0) MOVE(1,N) ,XIC(A) ONS(Shots.1) MOVE(2,N) ];"},
		{"the word's other bits elsewhere", "RUNG r (* @logix ONS A=Shots.0 *)\n  +A ( Y )\n  RUNG s\n  Shots.1 ( Z )\n  RUNG u (* @logix ONS B=Shots.2 *)\n  +B ( C )", "XIC(A)ONS(Shots.0)OTE(Y);"},
		{"words beside the marker stay the comment", "RUNG r (* start @logix ONS A=Os1 pulse *)\n  +A ( Y )", "XIC(A)ONS(Os1)OTE(Y);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := onsProg(c.rungs)
			out, diags, err := Write(src, Options{Controller: "C"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			doc := string(out)
			if !strings.Contains(doc, "<![CDATA["+c.want+"]]>") {
				t.Errorf("want %s in\n%s", c.want, doc)
			}
			if strings.Contains(doc, "@logix") || regexp.MustCompile(`Name="(rt|ft)_`).MatchString(doc) {
				t.Errorf("a marker or a generated one-shot tag reached the controller:\n%s", doc)
			}
			if strings.Contains(c.rungs, "start") && !strings.Contains(doc, "<![CDATA[start pulse]]>") {
				t.Errorf("want the person's words as the rung comment:\n%s", doc)
			}
			if _, problems, err := RoundTrip(src, Options{Controller: "C"}); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v", err, problems)
			}
		})
	}
	// Edges of two kinds on a tag no marker names, or a second edge of the
	// marked one's kind: each edge left without a marker gets a storage tag
	// of its own, as before.
	for _, rungs := range []string{"RUNG r\n  [ +A | -A ] ( Y )", "RUNG r (* @logix ONS A=Os1 *)\n  [ +A | +A ] ( Y )"} {
		if out, diags, err := Write(onsProg(rungs), Options{Controller: "C"}); err != nil || len(diags) > 0 || !strings.Contains(string(out), "ONS(rt_r_A") {
			t.Errorf("%q: %v %v\n%s", rungs, err, diags, out)
		}
	}
	// No marker: the edge gets its generated storage tag, as before.
	out, diags, err := Write(onsProg("RUNG r\n  +A ( Y )"), Options{Controller: "C"})
	if err != nil || len(diags) > 0 || !strings.Contains(string(out), "<![CDATA[XIC(A)ONS(rt_r_A)OTE(Y);]]>") {
		t.Errorf("no marker: %v %v\n%s", err, diags, out)
	}
}

// A marker the writer cannot follow is refused (logix/ons-storage), never
// dropped: the edge would get a storage tag the controller does not have,
// or the controller and nautilus would part on a bit nautilus never
// writes.
func TestONSMarkerRefused(t *testing.T) {
	for _, c := range []struct{ name, rungs, want string }{
		{"an edge away from the head", "RUNG r (* @logix ONS B=Os1 *)\n  A +B ( Y )", "fits no edge on this rung"},
		{"an edge coil beside another coil", "RUNG r (* @logix ONS Y=Os1 *)\n  A ( P Y ) ( Z )", "fits no edge on this rung"},
		{"a falling edge coil", "RUNG r (* @logix ONS Y=Os1 *)\n  A ( N Y )", "fits no edge on this rung"},
		{"no such edge", "RUNG r (* @logix ONS C=Os1 *)\n  +A ( Y )", "fits no edge on this rung"},
		{"one marker, two edges, one left over", "RUNG r (* @logix ONS A=Os1 @logix ONS A=Os2 *)\n  +A ( Y )", "@logix ONS A=Os2 fits no edge"},
		{"not edge=storage", "RUNG r (* @logix ONS A Os1 *)\n  +A ( Y )", "does not read as @logix ONS x=st"},
		{"a contact reads the bit", "RUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\n  RUNG s\n  Os1 ( Z )", "rung s also names Os1"},
		{"a coil writes the bit", "RUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\n  RUNG s\n  B ( Os1 )", "rung s also names Os1"},
		{"on its own rung", "RUNG r (* @logix ONS A=Os1 *)\n  +A Os1 ( Y )", "rung r also names Os1"},
		{"an assignment to its word", "RUNG r (* @logix ONS A=Shots.0 *)\n  +A ( Y )\n  RUNG s\n  B { Shots := 0 }", "rung s also names Shots.0"},
		{"an element a variable index picks", "RUNG r (* @logix ONS A=Arr[1] *)\n  +A ( Y )\n  RUNG s\n  Arr[I] ( Z )", "rung s also names Arr[1]"},
		{"two one-shots on one bit", "RUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\n  RUNG s (* @logix ONS B=Os1 *)\n  +B ( Z )", "marker @logix ONS on rung s"},
		{"an OSR's storage bit", "RUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\n  RUNG s (* @logix OSR Os1 *)\n  B ( P Z ) ( Os1 )", "rung s also names Os1"},
		{"a rung kept as Logix text", "RUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\n  RUNG s (* @logix verbatim text: 'XIC(Os1)JSR(Sub,0);', operands: 'Os1', reason: 'JSR: no nautilus form' *)", "rung s (kept as Logix text) also names Os1"},
		{"not a BOOL", "RUNG r (* @logix ONS A=N *)\n  +A ( Y )", "N is not a BOOL"},
		{"a compare's argument", "RUNG r (* @logix ONS A=Shots.1 *)\n  +A ( Y )\n  RUNG s\n  B GT(Shots, 3) ( Z )", "rung s also names Shots.1"},
		{"a block call's argument", "RUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\n  RUNG s\n  B Cnt:CTU(R := Os1, PV := 5)", "rung s also names Os1"},
		{"an index that reads the word", "RUNG r (* @logix ONS A=Shots.0 *)\n  +A ( Y )\n  RUNG s\n  B { N := Tab[Shots] }", "rung s also names Shots.0"},
		{"an index on its own rung", "RUNG r (* @logix ONS A=Shots.0 *)\n  +A { N := Tab[Shots] }", "rung r also names Shots.0"},
		{"a rising and a falling edge on one tag", "RUNG r (* @logix ONS A=Os1 @logix ONS A=Os2 *)\n  [ +A | -A ] ( Y )", "are of more than one kind"},
		{"an edge and an edge coil on one tag", "RUNG r (* @logix ONS Y=Os1 @logix ONS Y=Os2 *)\n  +Y B ( P Y )", "are of more than one kind"},
		{"one marker, a rising and a falling edge on its tag", "RUNG r (* @logix ONS A=Os1 *)\n  [ +A | -A ] ( Y )", "are of more than one kind"},
		{"one marker, the legs reordered", "RUNG r (* @logix ONS A=Os1 *)\n  [ -A | +A ] ( Y )", "are of more than one kind"},
		{"one marker, an edge and an edge coil on its tag", "RUNG r (* @logix ONS Y=Os1 *)\n  +Y B ( P Y )", "are of more than one kind"},
		{"a variable index", "RUNG r (* @logix ONS A=Arr[I] *)\n  +A ( Y )", "a variable index picks the storage bit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags, err := Write(onsProg(c.rungs), Options{Controller: "C"})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range diags {
				if d.Rule == ruleONSStorage && strings.Contains(d.Message, c.want) {
					return
				}
				got = append(got, d.String())
			}
			t.Errorf("want a %s refusal saying %q, got %v", ruleONSStorage, c.want, got)
		})
	}
}

// A carried ONS's storage bit, a project tag, is named by no other program
// file either: an import gives each routine of a Logix program a file of
// its own, and a contact in the routine beside the one-shot's would read a
// bit nautilus never sets. A program's own variable of that name is
// another tag, and another bit of the word is other data.
func TestONSStorageSharedAcrossFiles(t *testing.T) {
	edges := "PROGRAM Edges\nVAR_EXTERNAL\n  A : BOOL; Y : BOOL; Os1 : BOOL; Shots : DINT;\nEND_VAR\nLD\nRUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\nRUNG s (* @logix ONS A=Shots.0 *)\n  +A ( Y )\nEND_LD\nEND_PROGRAM\n"
	for _, c := range []struct{ name, file, src, want string }{
		{"a contact in a sibling routine", "Aux.ld", "PROGRAM Aux\nVAR_EXTERNAL\n  Os1 : BOOL; Z : BOOL;\nEND_VAR\nLD\nRUNG k\n  Os1 ( Z )\nEND_LD\nEND_PROGRAM\n", "in Aux.ld, rung k also names Os1"},
		{"a tag used without a declaration", "Aux.ld", "PROGRAM Aux\nLD\nRUNG k\n  Os1 ( Z )\nEND_LD\nEND_PROGRAM\n", "in Aux.ld, rung k also names Os1"},
		{"another one-shot's marker", "Aux.ld", "PROGRAM Aux\nVAR_EXTERNAL\n  B : BOOL; Z : BOOL; Os1 : BOOL;\nEND_VAR\nLD\nRUNG k (* @logix ONS B=Os1 *)\n  +B ( Z )\nEND_LD\nEND_PROGRAM\n", "in Aux.ld, the one-shot marker @logix ONS on rung k"},
		{"an ST assignment", "Aux.st", "PROGRAM Aux\nVAR_EXTERNAL\n  Os1 : BOOL;\nEND_VAR\n(* Os1 in a comment is no use *)\nOs1 := FALSE;\nEND_PROGRAM\n", "Aux.st also names Os1"},
		{"the word in ST", "Aux.st", "PROGRAM Aux\nVAR_EXTERNAL\n  Shots : DINT;\nEND_VAR\nShots := 0;\nEND_PROGRAM\n", "Aux.st also names Shots.0"},
		{"an FBD network", "Aux.fbd", "PROGRAM Aux\nFBD\n  NETWORK 'n'\n  Z := AND(Os1, A)\nEND_FBD\nEND_PROGRAM\n", "Aux.fbd also names Os1"},
		{"a variable of its own", "Aux.ld", "PROGRAM Aux\nVAR\n  Os1 : BOOL;\nEND_VAR\nVAR_EXTERNAL\n  Z : BOOL;\nEND_VAR\nLD\nRUNG k\n  Os1 ( Z )\nEND_LD\nEND_PROGRAM\n", ""},
		{"an ST variable of its own", "Aux.st", "PROGRAM Aux\nVAR\n  Os1 : BOOL;\nEND_VAR\nOs1 := TRUE;\nEND_PROGRAM\n", ""},
		{"another bit of the word", "Aux.ld", "PROGRAM Aux\nVAR_EXTERNAL\n  Shots : DINT; Z : BOOL;\nEND_VAR\nLD\nRUNG k\n  Shots.1 ( Z )\nEND_LD\nEND_PROGRAM\n", ""},
		{"only a comment and a string", "Aux.st", "PROGRAM Aux\nVAR_EXTERNAL\n  Z : STRING;\nEND_VAR\n// Os1\nZ := 'Os1';\nEND_PROGRAM\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ONSStorageShared(map[string]string{"Edges.ld": edges, c.file: c.src}, nil, nil)
			// two markers on one bit: each file is told of the other
			if got["Aux.ld"] != nil && !strings.Contains(c.name, "marker") || len(got) == 1 && got["Edges.ld"] == nil {
				t.Fatalf("refusals on the wrong file: %v", got)
			}
			var msgs []string
			for _, d := range got["Edges.ld"] {
				if d.Rule != ruleONSStorage || !strings.Contains(d.Message, "nautilus never writes") {
					t.Errorf("%v", d)
				}
				msgs = append(msgs, d.Message)
			}
			if c.want == "" && len(msgs) > 0 || c.want != "" && (len(msgs) != 1 || !strings.Contains(msgs[0], c.want)) {
				t.Errorf("want %q, got %q", c.want, msgs)
			}
		})
	}
}

// A one-shot on a variable of the program's own: another program's tag of
// that name is another tag.
func TestONSStorageOfItsOwnIsNotShared(t *testing.T) {
	own := "PROGRAM Edges\nVAR\n  Mine : BOOL;\nEND_VAR\nVAR_EXTERNAL\n  A : BOOL; Y : BOOL;\nEND_VAR\nLD\nRUNG r (* @logix ONS A=Mine *)\n  +A ( Y )\nEND_LD\nEND_PROGRAM\n"
	aux := "PROGRAM Aux\nVAR_EXTERNAL\n  Mine : BOOL; Z : BOOL;\nEND_VAR\nLD\nRUNG k\n  Mine ( Z )\nEND_LD\nEND_PROGRAM\n"
	if got := ONSStorageShared(map[string]string{"Edges.ld": own, "Aux.ld": aux}, nil, nil); len(got) > 0 {
		t.Errorf("%v", got)
	}
}

// In a block, an ONS keeps its storage bit in a VAR of the block: a caller
// writes an input (and may wire an output), and the controller's one-shot
// would then fire on other scans than nautilus's edge.
func TestONSStorageInABlockIsItsOwn(t *testing.T) {
	block := func(marker string) string {
		return "FUNCTION_BLOCK Edger\nVAR_INPUT\n  Arm : BOOL; St : BOOL;\nEND_VAR\nVAR_OUTPUT\n  Done : BOOL; Out : BOOL;\nEND_VAR\nVAR\n  held : BOOL; pulses : DINT;\nEND_VAR\nLD\nRUNG r (* @logix ONS Arm=" + marker + " *)\n  -Arm ( Done )\nEND_LD\nEND_FUNCTION_BLOCK\n\nPROGRAM P\nVAR\n  E1 : Edger;\nEND_VAR\nVAR_EXTERNAL\n  A : BOOL;\nEND_VAR\nLD\nRUNG c\n  A E1:Edger(Arm := A)\nEND_LD\nEND_PROGRAM\n"
	}
	for _, c := range []struct{ name, st, want string }{
		{"its VAR", "held", ""},
		{"a bit of its VAR", "pulses.2", ""},
		{"an input", "St", "St is a VAR_INPUT of Edger"},
		{"an output", "Out", "Out is a VAR_OUTPUT of Edger"},
		{"a tag of the program it does not declare", "A", "A is not a BOOL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, diags, err := Write(block(c.st), Options{Controller: "C"})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range diags {
				got = append(got, d.String())
			}
			if c.want == "" {
				if len(diags) > 0 || !strings.Contains(string(out), "XIO(Arm)ONS("+c.st+")OTE(Done);") {
					t.Errorf("want XIO(Arm)ONS(%s)OTE(Done), got %v\n%s", c.st, got, out)
				}
				return
			}
			if len(diags) != 1 || diags[0].Rule != ruleONSStorage || !strings.Contains(diags[0].Message, c.want) {
				t.Errorf("want one %s refusal saying %q, got %v", ruleONSStorage, c.want, got)
			}
		})
	}
}

// A storage bit that is an alias writes the tag the alias names; one an
// alias names is read under the alias's name. Either is refused, and an
// alias of another bit of the word is other data.
func TestONSStorageAndAliases(t *testing.T) {
	edges := "PROGRAM Edges\nVAR_EXTERNAL\n  A : BOOL; Y : BOOL; Os1 : BOOL; Shots : DINT;\nEND_VAR\nLD\nRUNG r (* @logix ONS A=Os1 *)\n  +A ( Y )\nRUNG s (* @logix ONS A=Shots.0 *)\n  +A ( Y )\nEND_LD\nEND_PROGRAM\n"
	for _, c := range []struct {
		name    string
		aliases map[string]string
		want    string
	}{
		{"the bit is an alias", map[string]string{"Os1": "Lamp"}, "Os1 is an alias of Lamp"},
		{"an alias names the bit", map[string]string{"SeeOs": "Os1"}, "the alias SeeOs names Os1"},
		{"an alias names the word", map[string]string{"SeeShots": "Shots"}, "the alias SeeShots names Shots.0"},
		{"an alias of another bit", map[string]string{"Bit1": "Shots.1"}, ""},
		{"an alias of a rack point", map[string]string{"In1": "Local:1:I.Data.0"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var msgs []string
			for _, d := range ONSStorageShared(map[string]string{"Edges.ld": edges}, c.aliases, nil)["Edges.ld"] {
				msgs = append(msgs, d.Message)
			}
			if c.want == "" && len(msgs) > 0 || c.want != "" && (len(msgs) != 1 || !strings.Contains(msgs[0], c.want)) {
				t.Errorf("want %q, got %q", c.want, msgs)
			}
		})
	}
}
