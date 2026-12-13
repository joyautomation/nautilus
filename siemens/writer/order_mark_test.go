package writer

import "testing"

// A library block written in ladder is read through the FBD hop's ladder
// entry; were it read as plain FBD, the hop's order mark would be refused
// and the block silently left out of the library.
func TestLadderLibraryBlockIsALibraryPart(t *testing.T) {
	const lib = `FUNCTION_BLOCK Latch
VAR_INPUT s : BOOL; r : BOOL; END_VAR
VAR_OUTPUT q : BOOL; END_VAR
LD
  RUNG set
    [ s | q ] /r ( q )
END_LD
END_FUNCTION_BLOCK`
	parts := libraryParts([]string{lib})
	if len(parts) != 1 || parts[0].st {
		t.Fatalf("got %+v, want the ladder block as one part transpiled to ST", parts)
	}
}
