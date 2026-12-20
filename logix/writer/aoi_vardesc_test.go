package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// An Add-On Instruction's parameters and local tags have their declarations'
// trailing comments, every line of them, as their descriptions, in a ladder
// block and in an ST block; what the import says there by itself is none.
const aoiDescST = `FUNCTION_BLOCK Fill
VAR_INPUT Raw : REAL; (* the raw
    value *) END_VAR
VAR_INPUT Plain : REAL; END_VAR
VAR_OUTPUT Out : REAL; /* the out */ END_VAR
VAR_IN_OUT Tbl : ARRAY [0..3] OF REAL; (* a table *) END_VAR
VAR
    Gain : REAL := 2.0; (* the gain
        second line *)
    Moved : BOOL; (* ` + l5x.NoteMoved + `kept *)
    Pre : BOOL; (* ` + l5x.NoteOneShot + `S *)
    X : BOOL; Y : BOOL; (* one comment, two names *)
    Mid : DINT := 3 (* inside *);
END_VAR
Out := Raw * Gain;
END_FUNCTION_BLOCK
`

const aoiDescLD = `FUNCTION_BLOCK Fill
VAR_INPUT
    Raw : REAL; (* the raw
        value *)
    Plain : REAL;
END_VAR
VAR_OUTPUT
    Out : REAL; /* the out */
END_VAR
VAR_IN_OUT
    Tbl : ARRAY [0..3] OF REAL; (* a table *)
END_VAR
VAR
    Gain : REAL := 2.0; (* the gain
        second line *)
    Moved : BOOL; (* ` + l5x.NoteMoved + `kept *)
    Pre : BOOL; (* ` + l5x.NoteOneShot + `S *)
    X : BOOL; Y : BOOL; (* one comment, two names *)
    Mid : DINT := 3 (* inside *);
END_VAR
LD
  RUNG r0
    { Out := Raw * Gain }
END_LD
END_FUNCTION_BLOCK
`

func aoiDescOut(t *testing.T, lib string, descs map[string]string) *l5x.AddOnInstruction {
	t.Helper()
	doc, diags, err := WriteST(`PROGRAM Main
VAR f : Fill; v : REAL; tbl : ARRAY [0..3] OF REAL; END_VAR
f(Raw := 1.0, Plain := 2.0, Tbl := tbl);
v := f.Out;
END_PROGRAM
`, Options{Controller: "C", Libs: []string{lib}, Descs: descs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	for _, a := range f.Controller.AOIs {
		if a.Name == "Fill" {
			return a
		}
	}
	t.Fatalf("no Fill:\n%s", doc)
	return nil
}

func TestAOIParameterAndLocalDescriptionsAreTheirTrailingComments(t *testing.T) {
	for name, lib := range map[string]string{"ST": aoiDescST, "ladder": aoiDescLD} {
		t.Run(name, func(t *testing.T) {
			// The manifest's own description of a controller tag of the same
			// name is not the block local's.
			a := aoiDescOut(t, lib, map[string]string{"Gain": "a controller tag's", "Plain": "another"})
			params := map[string]string{}
			for _, p := range a.Parameters {
				params[p.Name] = p.Description
			}
			for n, want := range map[string]string{"Raw": "the raw\nvalue", "Plain": "", "Out": "the out", "Tbl": "a table"} {
				if params[n] != want {
					t.Errorf("parameter %s: description %q, want %q", n, params[n], want)
				}
			}
			locals := map[string]string{}
			for _, l := range a.LocalTags {
				locals[l.Name] = l.Description
			}
			for n, want := range map[string]string{"Gain": "the gain\nsecond line", "Moved": "kept", "Pre": "", "X": "", "Y": "", "Mid": ""} {
				got, ok := locals[n]
				if !ok {
					t.Errorf("no local %s in %v", n, locals)
				}
				if got != want {
					t.Errorf("local %s: description %q, want %q", n, got, want)
				}
			}
		})
	}
}

// The system parameters keep their own descriptions.
func TestAOISystemParametersKeepTheirDescriptions(t *testing.T) {
	a := aoiDescOut(t, aoiDescST, nil)
	n := 0
	for _, p := range a.Parameters {
		if strings.HasSuffix(p.Description, "System Defined Parameter") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d system parameters with their description, want 2", n)
	}
}
