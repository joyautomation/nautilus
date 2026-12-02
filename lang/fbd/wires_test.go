package fbd

import "testing"

// A writer into another FBD form needs what the diagram draws as no box:
// each named wire's network and source (a connector, a NOT a wire names)
// and every @layout entry, the boxless ones' too.
func TestModelListsWiresAndEveryPlacement(t *testing.T) {
	m, err := Graph(`PROGRAM P
VAR_EXTERNAL A : BOOL; B : BOOL; Q : BOOL; R : BOOL; END_VAR
FBD
  NETWORK
  W1 = AND(A, B)
  Hi = W1
  N1 = NOT A
  Q := N1
  NETWORK
  R := Hi
END_FBD
  (* @layout relative
    b:w.Hi 700,160
    b:w.N1 200,100
    c:Q 300,100
  *)
END_PROGRAM`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Wire{
		"W1": {Name: "W1", Net: 1, From: "b:w.W1", FromPin: "OUT"},
		"Hi": {Name: "Hi", Net: 1, From: "b:w.W1", FromPin: "OUT"},
		"N1": {Name: "N1", Net: 1, FromPin: "", FromLabel: "A", Negated: true},
	}
	if len(m.Wires) != 3 {
		t.Fatalf("wires = %+v, want W1, Hi, N1", m.Wires)
	}
	for _, w := range m.Wires {
		x := want[w.Name]
		if w.Name == "N1" {
			x.From = w.From // a chip id, whatever the split names it
		}
		if w != x {
			t.Errorf("wire %s = %+v, want %+v", w.Name, w, x)
		}
	}
	for id, xy := range map[string][2]int{"b:w.Hi": {700, 160}, "b:w.N1": {200, 100}, "c:Q": {300, 100}} {
		if m.Placed[id] != xy {
			t.Errorf("Placed[%s] = %v, want %v", id, m.Placed[id], xy)
		}
	}
}
