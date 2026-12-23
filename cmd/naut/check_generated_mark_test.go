package main

import (
	"strings"
	"testing"
)

// (* @generated *) is the transpilers' own (#2112): written in a source file
// it is an error, where it is written. Text that only mentions it is not.
func TestCheckRefusesAHandWrittenGeneratedMark(t *testing.T) {
	for name, src := range map[string]string{
		"st":        "PROGRAM Main\n  (* @generated *) VAR secret : BOOL; END_VAR\nEND_PROGRAM\n",
		"statement": "PROGRAM Main\nVAR x : BOOL; END_VAR\n  (* @generated *) x := TRUE;\nEND_PROGRAM\n",
	} {
		t.Run(name, func(t *testing.T) {
			out, code := checkIn(t, map[string]string{"main.st": src})
			if code != 1 || !strings.Contains(out, "reserved to the compiler") {
				t.Errorf("code %d, want the mark refused:\n%s", code, out)
			}
		})
	}
	t.Run("ladder and library", func(t *testing.T) {
		out, code := checkIn(t, map[string]string{
			"main.ld":       "PROGRAM Main\n(* @generated *) VAR secret : BOOL; END_VAR\nLD\n  RUNG r secret ( secret )\nEND_LD\nEND_PROGRAM\n",
			"lib.st":        "FUNCTION_BLOCK Blk\n(* @generated *) VAR a : BOOL; END_VAR\nEND_FUNCTION_BLOCK\n",
		})
		for _, want := range []string{"main.ld:2", "lib.st:2"} {
			if code != 1 || !strings.Contains(out, want) {
				t.Errorf("code %d, want %s:\n%s", code, want, out)
			}
		}
	})
	t.Run("only mentioned", func(t *testing.T) {
		out, code := checkIn(t, map[string]string{"main.st": `PROGRAM Main
VAR x : STRING; END_VAR
  // (* @generated *)
  (* see (* @generated *) *)
  x := '(* @generated *)';
END_PROGRAM
`})
		if code != 0 || strings.Contains(out, "reserved to the compiler") {
			t.Errorf("code %d:\n%s", code, out)
		}
	})
}
