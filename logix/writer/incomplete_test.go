package writer

import (
	"errors"
	"strings"
	"testing"
)

const incompleteHeader = "(* Imported from Main/Main by `naut logix import`: 1 of 2 rungs carried.\n   The rest are kept below as comments; this program is NOT deployable\n   until they are rewritten in nautilus. *)\n"

func incompleteLD(header string) string {
	return "PROGRAM Main\n" + header + "VAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0\n    A ( B )\n\n  // not imported (TND: no nautilus form): EQ(0,SEQ)TND();\nEND_LD\nEND_PROGRAM\n"
}

// #1844: no write that sends a routine to a controller takes one that
// still holds logic the import could not carry; nothing overrides it.
func TestIncompleteImportIsRefusedByEveryWrite(t *testing.T) {
	src := incompleteLD(incompleteHeader)
	var inc *IncompleteImportError
	opts := Options{Controller: "C"}
	writes := map[string]func(string, Options) error{
		"Write":               func(s string, o Options) error { _, _, err := Write(s, o); return err },
		"WriteProgram":        func(s string, o Options) error { _, _, err := WriteProgram("p.ld", s, o); return err },
		"WriteRungs":          func(s string, o Options) error { _, _, err := WriteRungs(s, o); return err },
		"WriteRoutine":        func(s string, o Options) error { _, _, err := WriteRoutine("p.ld", s, o); return err },
		"WriteSkeleton":       func(s string, o Options) error { _, _, err := WriteSkeleton("p.ld", s, o); return err },
		"WriteProgramPartial": func(s string, o Options) error { _, _, err := WriteProgramPartial("p.ld", s, o); return err },
	}
	for name, w := range writes {
		err := w(src, opts)
		if !errors.As(err, &inc) || strings.Join(inc.Omitted, ",") != "rung 1 TND" || inc.Routine != "Main" {
			t.Errorf("%s: %v", name, err)
		}
		// The header gone, the not-imported rung still there: refused.
		if err := w(incompleteLD(""), opts); !errors.As(err, &inc) {
			t.Errorf("%s without the header: %v", name, err)
		}
		// The rung deleted, the header still there: refused until it goes too.
		whole := strings.Replace(src, "  // not imported (TND: no nautilus form): EQ(0,SEQ)TND();\n", "", 1)
		if err := w(whole, opts); !errors.As(err, &inc) || !inc.Header {
			t.Errorf("%s with only the header: %v", name, err)
		}
		// Both gone: it writes.
		clean := strings.Replace(whole, incompleteHeader, "", 1)
		if err := w(clean, opts); err != nil {
			t.Errorf("%s of a whole routine: %v", name, err)
		}
	}
	// An ST routine the import left incomplete has only the header.
	st := "PROGRAM Main\n(* Imported from the Logix ST routine by `naut logix import`: as written.\n(* It names a tag the import could not carry (the import's report says\n   which and why): this program is NOT deployable until that is resolved. *)\nVAR_EXTERNAL A : BOOL; END_VAR\nA := TRUE;\nEND_PROGRAM\n"
	if _, _, err := WriteST(st, opts); !errors.As(err, &inc) {
		t.Errorf("WriteST: %v", err)
	}
	// An FBD routine: its networks are counted, not its rungs.
	fbd := "PROGRAM Main\n(* NOT deployable until they are rewritten *)\nFBD\n  NETWORK\n  // not imported (SSV: no nautilus form)\nEND_FBD\nEND_PROGRAM\n"
	if _, _, _, err := WriteFBDOnline(fbd, opts); !errors.As(err, &inc) || strings.Join(inc.Omitted, ",") != "network 0 SSV" {
		t.Errorf("WriteFBDOnline: %v %v", err, inc)
	}
	// A download carries its libraries: an incomplete Add-On Instruction
	// refuses it; an online edit of a whole routine does not need them.
	whole := strings.Replace(strings.Replace(src, incompleteHeader, "", 1), "  // not imported (TND: no nautilus form): EQ(0,SEQ)TND();\n", "", 1)
	lib := "FUNCTION_BLOCK Fb\n" + incompleteHeader + "VAR_INPUT X : BOOL; END_VAR\nLD\n  // not imported (COP: x): COP(a,b,1);\nEND_LD\nEND_FUNCTION_BLOCK\n"
	if _, _, err := Write(whole, Options{Controller: "C", Libs: []string{lib}}); !errors.As(err, &inc) || inc.Routine != "Fb" {
		t.Errorf("Write with an incomplete library: %v", err)
	}
	if _, _, err := WriteRungs(whole, Options{Controller: "C", Libs: []string{lib}}); err != nil {
		t.Errorf("an online edit of a whole routine: %v", err)
	}
}
