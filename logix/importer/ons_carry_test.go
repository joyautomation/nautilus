package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// generatedTag is a tag the Logix writer names itself: an edge's storage
// (rt_…, ft_…) or a pulse (os_…).
var generatedTag = regexp.MustCompile(`Name="(rt|ft|os)_`)

// Every ONS the import lowers to an edge (+x, -x) or an edge coil ( P y )
// names its storage bit in the rung's header, @logix ONS x=st, and the
// writer gives the rung back exactly as it came, on that bit: no tag is
// added, so the routine can be edited online. The shapes include an Add-On
// Instruction's from a real controller's upload (an ONS on a bit of a
// DINT, two on two bits of one DINT in parallel legs, each ahead of data
// boxes), on invented names.
func TestONSCarriesItsStorageBit(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "x:BOOL", "y:BOOL", "st:BOOL", "s2:BOOL", "flags:DINT", "n:DINT", "m:DINT", "t:TIMER=1000", "k:COUNTER=5"}
	for _, c := range []struct{ rung, want string }{
		{"XIC(a)ONS(st)OTE(y);", "RUNG r0 (* @logix ONS a=st *)\n    +a ( y )"},
		{"XIO(a)ONS(st)OTE(y);", "RUNG r0 (* @logix ONS a=st *)\n    -a ( y )"},
		{"XIC(a)XIC(b)ONS(st)OTE(y);", "RUNG r0 (* @logix ONS y=st *)\n    a b ( P y )"},
		{"XIO(a)XIC(b)ONS(flags.4)OTE(y);", "RUNG r0 (* @logix ONS y=flags.4 *)\n    /a b ( P y )"},
		{"XIC(a)ONS(st)OTL(y);", "RUNG r0 (* @logix ONS a=st *)\n    +a ( S y )"},
		{"XIO(a)ONS(st)MOVE(1,n);", "RUNG r0 (* @logix ONS a=st *)\n    -a { n := 1 }"},
		{"[XIC(a) ONS(st) ,XIC(b) ]OTE(y);", "RUNG r0 (* @logix ONS a=st *)\n    [ +a | b ] ( y )"},
		{"[XIO(a) ONS(st) ,XIC(b) ]OTE(y);", "RUNG r0 (* @logix ONS a=st *)\n    [ -a | b ] ( y )"},
		{"[XIC(a) ONS(st) ,XIC(a) ONS(s2) ]OTE(y);", "RUNG r0 (* @logix ONS a=st @logix ONS a=s2 *)\n    [ +a | +a ] ( y )"},
		{"XIC(a)ONS(flags.0)MOVE(10,n)[MOVE(1,m) ,OTU(x) OTU(y) ];", "RUNG r0 (* @logix ONS a=flags.0 *)\n    +a { n := 10 } [ { m := 1 } | ( R x ) ( R y ) ]"},
		{"[XIC(a) ONS(flags.1) MOVE(20,n) ,XIC(b) ONS(flags.2) MOVE(50,n) ][MOVE(1,m) ,OTU(x) OTU(y) ];",
			"RUNG r0 (* @logix ONS a=flags.1 @logix ONS b=flags.2 *)\n    [ +a { n := 20 } | +b { n := 50 } ] [ { m := 1 } | ( R x ) ( R y ) ]"},
		// ahead of a timer or a counter at the rung's end
		{"[XIC(a) ONS(st) ,XIC(b) ]TON(t,?,?);", "RUNG r0 (* @logix ONS a=st *)\n    [ +a | b ] t:TON(PT := T#1S)"},
		{"XIC(a)ONS(st)CTU(k,?,?);", "RUNG r0 (* @logix ONS a=st *)\n    +a k:CTU(PV := 5)"},
	} {
		t.Run(c.rung, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rung))
			src := string(p.Files["Main.ld"])
			if got := strings.TrimSpace(ldBody(src)); got != c.want {
				t.Errorf("got\n%s\nwant\n  %s", got, c.want)
			}
			for _, nt := range p.Notes {
				if nt.Rung >= 0 {
					t.Errorf("note: %s", nt)
				}
			}
			out, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v\n%s", err, diags, src)
			}
			if got := writtenRungs(string(out)); got != "<![CDATA["+c.rung+"]]>" {
				t.Errorf("written back as\n  %s\nwant\n  %s", got, c.rung)
			}
			if generatedTag.MatchString(string(out)) || strings.Contains(string(out), "@logix") {
				t.Errorf("a generated tag or a marker reached the controller:\n%s", out)
			}
			if _, problems, err := writer.RoundTrip(src, writer.Options{Controller: "Mini", Libs: libsOf(p)}); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v", err, problems)
			}
		})
	}
}

// The same shapes in an Add-On Instruction, on its locals: the block's
// Logic is written back as it came, with no local added.
func TestONSCarriesItsStorageBitInAnAOI(t *testing.T) {
	for _, c := range []struct{ rung, want string }{
		{"XIC(Go)ONS(st)OTE(Q);", "@logix ONS Go=st *)\n    +Go ( Q )"},
		{"XIO(Go)ONS(st)OTE(Q);", "@logix ONS Go=st *)\n    -Go ( Q )"},
		{"XIC(Go)XIO(StP)ONS(st)OTE(Q);", "@logix ONS Q=st *)\n    Go /StP ( P Q )"},
		{"[XIC(Go) ONS(st) ,XIC(StP) ONS(stA) ]OTE(Q);", "@logix ONS Go=st @logix ONS StP=stA *)\n    [ +Go | +StP ] ( Q )"},
	} {
		t.Run(c.rung, func(t *testing.T) {
			doc := strings.Replace(strings.Replace(pulserAOI, "@OSR@", c.rung, 1), "@PRESCAN@", "", 1)
			// no Prescan, and no Alias parameter showing stA
			doc = strings.Replace(doc, `ExecutePrescan="true"`, `ExecutePrescan="false"`, 1)
			doc = regexp.MustCompile(`<Parameter Name="StOut"[^>]*/>\n`).ReplaceAllString(doc, "")
			rung := c.rung
			p := mustImport(t, []byte(doc))
			lib := string(p.Files["lib/Pulser.ld"])
			if !strings.Contains(lib, c.want) {
				t.Errorf("want %q in\n%s", c.want, lib)
			}
			out, diags, err := writer.Write(string(p.Files["Main.ld"]), writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v\n%s", err, diags, lib)
			}
			if !strings.Contains(string(out), "<![CDATA["+rung+"]]>") {
				t.Errorf("written back without %s:\n%s", rung, writtenRungs(string(out)))
			}
			if generatedTag.MatchString(string(out)) || strings.Contains(string(out), "@logix") {
				t.Errorf("a generated local or a marker reached the controller:\n%s", out)
			}
		})
	}
}

// A one-shot mid-rung that drives anything but a lone OTE would need a pulse
// tag and a second rung the controller does not have: it keeps its Logix
// text, written back unchanged, until the writer can fold the two rungs
// back into one.
func TestONSPulseKeepsItsText(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "y:BOOL", "st:BOOL", "s2:BOOL", "n:DINT"}
	for _, rung := range []string{
		// a rising and a falling edge of one tag: matched by order alone
		"[XIC(a) ONS(st) ,XIO(a) ONS(s2) ]OTE(y);",
		"XIC(a)XIC(b)ONS(st)MOVE(1,n);",
		"XIC(a)XIC(b)ONS(st)OTE(y)MOVE(1,n);",
		"XIC(a)[XIC(b) ONS(st) ,XIC(y) ]MOVE(1,n);",
	} {
		t.Run(rung, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, rung))
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, "RUNG r0 (* @logix verbatim text: '"+rung+"'") || !strings.Contains(src, "a pulse tag and a second rung") && !strings.Contains(src, "a reorder of the legs would swap them") {
				t.Errorf("want it kept as Logix text:\n%s", src)
			}
			out, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v\n%s", err, diags, src)
			}
			if !strings.Contains(string(out), "<![CDATA["+rung+"]]>") || generatedTag.MatchString(string(out)) {
				t.Errorf("want %s back and no tag added:\n%s", rung, out)
			}
		})
	}
}

// A timer behind a one-shot at the head of a branch leg would go to a rung
// of its own, run on the leg's condition and not on the pulse: the rung is
// refused (a timer cannot be kept as Logix text), not carried changed.
func TestONSLegHeadAheadOfAHoistedTimer(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "y:BOOL", "st:BOOL", "t:TIMER=1000", "k:COUNTER=5", "n:DINT"}
	for _, rung := range []string{
		"[XIC(a) ONS(st) TON(t,?,?) ,XIC(b) ]OTE(y);",
		"[XIC(a) ONS(st) [CTU(k,?,?) ,MOVE(1,n) ] ,XIC(b) ]OTE(y);",
	} {
		t.Run(rung, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, rung))
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, "not imported (ONS: a timer, counter or message behind a one-shot at the head of a branch leg") || strings.Contains(src, "RUNG r0") {
				t.Errorf("want the rung refused for its one-shot:\n%s", src)
			}
		})
	}
	// ahead of the one-shot, a block runs on the condition before it, as it is
	p := mustImport(t, miniL5X(tags, "[TON(t,?,?) XIC(a) ONS(st) ,XIC(b) ]OTE(y);"))
	if src := string(p.Files["Main.ld"]); strings.Contains(src, "not imported") {
		t.Errorf("a block ahead of the leg's one-shot:\n%s", src)
	}
}

// A one-shot whose storage bit has the name the writer would give it is
// dropped and named again by the writer, but its kind still counts: with a
// carried one-shot of the other kind on the same tag, the writer would give
// the marker to whichever edge comes first, so the rung keeps its Logix
// text whichever order the two come in (recheck S1 of #1975).
func TestONSKindsCountAWriterNamedBit(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "y:BOOL", "st:BOOL", "s2:BOOL", "rt_r0_a:BOOL"}
	for _, rung := range []string{
		"[XIC(a) ONS(rt_r0_a) ,XIO(a) ONS(s2) ]OTE(y);",
		"[XIC(a) ONS(st) ,XIO(a) ONS(rt_r0_a) ]OTE(y);",
		"XIC(a)ONS(rt_r0_a)XIC(b)ONS(st)OTE(a);",
	} {
		t.Run(rung, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, rung))
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, "RUNG r0 (* @logix verbatim text: '"+rung+"'") || !strings.Contains(src, "a reorder of the legs would swap them") {
				t.Errorf("want it kept as Logix text:\n%s", src)
			}
			out, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v\n%s", err, diags, src)
			}
			if !strings.Contains(string(out), "<![CDATA["+rung+"]]>") {
				t.Errorf("want %s back:\n%s", rung, out)
			}
		})
	}
	// The kinds are a rung's own: a rising one-shot of a on one rung and a
	// falling one on the next are each carried.
	p := mustImport(t, miniL5X(tags, "XIC(a)ONS(st)OTE(y);", "XIO(a)ONS(s2)OTE(b);"))
	if src := string(p.Files["Main.ld"]); strings.Contains(src, "verbatim") || !strings.Contains(src, "@logix ONS a=st") || !strings.Contains(src, "@logix ONS a=s2") {
		t.Errorf("want both rungs carried:\n%s", src)
	}
	// Both bits the writer's own, no marker: the edges are written again
	// with storage tags of their own, as on main.
	p = mustImport(t, miniL5X([]string{"a:BOOL", "y:BOOL", "rt_r0_a:BOOL"}, "[XIC(a) ONS(rt_r0_a) ,XIO(a) ONS(rt_r0_a_1) ]OTE(y);"))
	if src := string(p.Files["Main.ld"]); strings.Contains(src, "verbatim") || strings.Contains(src, "@logix ONS") {
		t.Errorf("want [ +a | -a ] with no marker:\n%s", src)
	}
}
