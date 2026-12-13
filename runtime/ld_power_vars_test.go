package runtime

import (
	"strings"
	"testing"
)

// The BOOLs a ladder rung stores its power in (<rung>__power, <rung>__pN;
// lang/ld) are program locals the compiler made, not tags: they never
// reach the tag store, which is what the tag file, Sparkplug and OPC UA
// publish from, and they are never retained (they are plain VAR, worked
// out from the rung each time it runs). A VAR RETAIN beside them is, so the retained set
// is not empty for some other reason.
func TestLadderPowerVarsAreNotTagsAndNotRetained(t *testing.T) {
	const src = `PROGRAM Main
VAR_EXTERNAL n : DINT; Y : BOOL; Lamp : BOOL; Horn : BOOL; END_VAR
VAR RETAIN Hours : DINT; END_VAR
LD
  RUNG once  EQ(n, 0) { n := 1 } ( Y )
  RUNG fan   /Lamp ( Lamp ) ( Horn )
END_LD
END_PROGRAM`
	p, err := Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	tags := NewTags()
	tags.SetBool("Lamp", false)
	tags.Set("n", int64(0))
	tags.SetBool("Y", false)
	tags.SetBool("Horn", false)
	if err := p.Run(tags); err != nil {
		t.Fatal(err)
	}
	if !readTag(t, tags, "Y").B {
		t.Fatal("fixture: Y should be TRUE (power read before n := 1)")
	}
	generated := func(name string) bool {
		return strings.HasSuffix(name, "__power") || strings.Contains(name, "__p1")
	}
	// The fixture really makes both kinds.
	var made []string
	for name := range p.Locals() {
		if generated(name) {
			made = append(made, name)
		}
	}
	if len(made) != 2 {
		t.Fatalf("fixture: want once__p1 and fan__power among the locals, got %v", made)
	}
	for name := range tags.Snapshot() {
		if generated(name) {
			t.Errorf("tag store holds %s, a rung power BOOL", name)
		}
	}
	ret := p.RetainedLocals()
	if _, ok := ret["Hours"]; !ok {
		t.Fatalf("fixture: the VAR RETAIN should be retained, got %v", ret)
	}
	for name := range ret {
		if generated(name) {
			t.Errorf("retained: %s, a rung power BOOL", name)
		}
	}
}
