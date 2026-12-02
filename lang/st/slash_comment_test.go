package st

import "testing"

// IEC 61131-3 3rd edition has two block-comment forms, (* … *) and
// /* … */ — Logix ST writes the second — and an imported routine that
// used it failed `naut check` with `unexpected "/"`.

func TestSlashStarCommentIsSkipped(t *testing.T) {
	src := `PROGRAM p
VAR x : INT; y : INT; END_VAR
/* a C-style comment
   over two lines */
x := y /* inline */ + 1; /* trailing */
END_PROGRAM`
	prog, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, err := Lower(prog); err != nil {
		t.Fatalf("Lower: %v", err)
	}
}

func TestSlashStarCommentClosesAtTheFirstCloser(t *testing.T) {
	// /* … */ closes at its first */, as Logix ST and C close it: a /*
	// inside is text, not a deeper level. (* … *) still nests. Each form's
	// delimiters are text inside the other.
	for _, src := range []string{
		"/* a /* b */ CODE",
		"/* path/*.txt */ CODE",
		"(* a (* b *) still a *) CODE",
		"/* a *) b */ CODE",
		"/* a (* b */ CODE",
		"(* a */ b *) CODE",
		"(* a /* b *) CODE",
	} {
		toks, errs := LexErrors(src)
		if len(errs) != 0 {
			t.Errorf("%q: errors %v", src, errs)
		}
		if got := identLits(toks); len(got) != 1 || got[0] != "CODE" {
			t.Errorf("%q: identifiers = %v, want [CODE]", src, got)
		}
	}
}

func TestSlashStarUnterminatedPointsAtTheOpener(t *testing.T) {
	_, errs := LexErrors("PROGRAM p\n  /* open (* not a closer *) still open")
	if len(errs) != 1 {
		t.Fatalf("errs = %v, want exactly 1", errs)
	}
	if want := "unterminated block comment opened at line 2:3"; errs[0].Error() != want {
		t.Fatalf("error = %q, want %q", errs[0].Error(), want)
	}
}

func TestSlashStarInsideAStringIsText(t *testing.T) {
	toks := Lex("s := 'a /* b'; CODE")
	if got := identLits(toks); len(got) != 2 || got[1] != "CODE" {
		t.Fatalf("identifiers = %v, want [s CODE]", got)
	}
}

func TestLineCommentStillWinsOverSlashStar(t *testing.T) {
	// "//*" is a line comment, not a block opener: the next line is code.
	toks := Lex("//* not a block\nCODE")
	if got := identLits(toks); len(got) != 1 || got[0] != "CODE" {
		t.Fatalf("identifiers = %v, want [CODE]", got)
	}
}
