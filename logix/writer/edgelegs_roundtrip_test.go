package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ld"
)

// The comparator reads an edge coil beside other coils back as an output
// branch of one lone instruction per leg, in coil order, with the storage
// bit named as the writer names it. Every way the written rung can differ
// from that is a problem it reports.
func TestRoundTripEdgeLegsReportsWhatDiffers(t *testing.T) {
	src := "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; Y : BOOL; Z : BOOL; END_VAR\nLD\n  RUNG r A ( Y ) ( P X ) ( S Z )\nEND_LD\nEND_PROGRAM\n"
	opts := Options{Controller: "C"}
	doc, problems, err := RoundTrip(src, opts)
	if err != nil || len(problems) > 0 {
		t.Fatalf("the writer's own rung: %v %v", err, problems)
	}
	const good = "XIC(A)[OTE(Y) ,OSR(rt_r_X,X) ,OTL(Z) ]"
	if !strings.Contains(string(doc), good) {
		t.Fatalf("written rung is not %s:\n%s", good, doc)
	}
	m, err := ld.Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, bad string }{
		{"edge coil as OSF", "XIC(A)[OTE(Y) ,OSF(rt_r_X,X) ,OTL(Z) ]"},
		{"operands swapped", "XIC(A)[OTE(Y) ,OSR(X,rt_r_X) ,OTL(Z) ]"},
		{"another storage bit", "XIC(A)[OTE(Y) ,OSR(rt_r_Q,X) ,OTL(Z) ]"},
		{"a repeat's name", "XIC(A)[OTE(Y) ,OSR(rt_r_X_2,X) ,OTL(Z) ]"},
		{"legs swapped", "XIC(A)[OSR(rt_r_X,X) ,OTE(Y) ,OTL(Z) ]"},
		{"a leg dropped", "XIC(A)[OTE(Y) ,OSR(rt_r_X,X) ]"},
		{"a leg added", "XIC(A)[OTE(Y) ,OSR(rt_r_X,X) ,OTL(Z) ,OTE(B) ]"},
		{"a contact ahead of the one-shot", "XIC(A)[OTE(Y) ,XIC(B) OSR(rt_r_X,X) ,OTL(Z) ]"},
		{"a second instruction in a leg", "XIC(A)[OTE(Y) ,OSR(rt_r_X,X) OTE(B) ,OTL(Z) ]"},
		{"ONS in the leg", "XIC(A)[OTE(Y) ,ONS(rt_r_X) OTE(X) ,OTL(Z) ]"},
		{"unlatch for latch", "XIC(A)[OTE(Y) ,OSR(rt_r_X,X) ,OTU(Z) ]"},
		{"the branch flattened", "XIC(A)OTE(Y)OSR(rt_r_X,X)OTL(Z)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, problems, err := roundTripDoc(m, []byte(strings.Replace(string(doc), good, c.bad, 1)), opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(problems) == 0 {
				t.Errorf("%s: no problem reported", c.bad)
			}
		})
	}
	// the same edge tag twice on one rung: the second storage bit repeats
	// the name with _2
	twice := "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; Y : BOOL; END_VAR\nLD\n  RUNG r A ( P X ) B ( P X ) ( Y )\nEND_LD\nEND_PROGRAM\n"
	if _, problems, err := RoundTrip(twice, opts); err != nil || len(problems) > 0 {
		t.Errorf("a repeated edge tag: %v %v", err, problems)
	}
	out, _, err := Write(twice, opts)
	if err != nil || !strings.Contains(string(out), "[OSR(rt_r_X_2,X) ,OTE(Y) ]") {
		t.Errorf("the repeat is not named _2: %v\n%s", err, out)
	}
}
