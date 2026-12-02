package main

import (
	"strings"
	"testing"
)

// blankSTComments blanks /* … */ as well as (* … *) and // (#1648), so a
// name inside one is never read as a port reference; lengths and line
// breaks stay.
func TestBlankSTCommentsSlashStar(t *testing.T) {
	src := "a := Port1; /* Port2\n */ b := Port3; (* Port4 *) // Port5"
	sp := func(s string) string { return strings.Repeat(" ", len(s)) }
	want := "a := Port1; " + sp("/* Port2") + "\n" + sp(" */") + " b := Port3; " + sp("(* Port4 *)") + " " + sp("// Port5")
	if got := blankSTComments(src); got != want {
		t.Fatalf("blankSTComments =\n%q\nwant\n%q", got, want)
	}
}
