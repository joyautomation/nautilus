package diff

import "testing"

// The definitions no routine uses come as a piece of their own
// (PartDefinitions). It speaks for them alone: a difference in one is
// CHANGED, though an FBD routine's declarations are all that is there of the
// controller, and what only those declare stays REFUSED as without it.
func TestDefinitionsPieceSpeaksForItsOwn(t *testing.T) {
	prog := pieceDoc(tagVal("A", "0"), prog2(routineIn("R", "NOP();")))
	up := func(rung string) []byte {
		return sections{aois: aoiBody("Idle", "DINT", "n", rung), tags: tagVal("A", "5"), programs: prog2(routineIn("R", "NOP();"))}.xml()
	}
	pieces := []Piece{
		{XML: prog, Part: PartProgram}, {XML: prog, Part: PartDecls, FBDDecls: true},
		// Its tag, program and controller are nobody's to read.
		{XML: sections{aois: aoiBody("Idle", "DINT", "n", "NOP();"), tags: tagVal("A", "5"), programs: prog2(routineIn("R", "TND();"))}.xml(), Part: PartDefinitions},
	}
	r, err := CompareRenders(up("NOP();"), pieces, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range [][2]string{{"aoi", "Idle"}, {"aoi-param", "Idle.P"}, {"tag", "AOI:Idle.n"}, {"routine", "AOI:Idle/Logic"}} {
		want(t, verdictOf(t, r, it[0], it[1]), Same)
	}
	want(t, verdictOf(t, r, "tag", "A"), Refused)
	want(t, verdictOf(t, r, "routine", "P/R"), Same)

	if r, err = CompareRenders(up("TND();"), pieces, Options{}); err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "routine", "AOI:Idle/Logic"), Changed)
}

func TestWithoutValuesCountsTags(t *testing.T) {
	with := &Report{Items: []Item{{Kind: "tag", Name: "moved", Verdict: Changed}, {Kind: "tag", Name: "raw", Verdict: Refused},
		{Kind: "tag", Name: "retyped", Verdict: Changed}, {Kind: "tag", Name: "still", Verdict: Same}, {Kind: "routine", Name: "moved", Verdict: Changed}}}
	r := &Report{Items: []Item{{Kind: "tag", Name: "moved", Verdict: Same}, {Kind: "tag", Name: "raw", Verdict: EquivalentText},
		{Kind: "tag", Name: "retyped", Verdict: Changed}, {Kind: "tag", Name: "still", Verdict: Same}, {Kind: "routine", Name: "moved", Verdict: Same}}}
	r.WithoutValues(with)
	if !r.ValuesIgnored || r.ValuesOnly != 2 {
		t.Errorf("%+v, want the 2 tags moved and raw", r)
	}
}
