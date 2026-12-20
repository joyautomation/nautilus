package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

var midrungTags = []string{"a:BOOL", "b:BOOL", "x:BOOL", "y:BOOL", "z:BOOL", "q:BOOL", "f:BOOL", "n:DINT", "m:DINT", "w:DINT", "t:TIMER=1500", "keep1:BOOL", "keeps:DINT"}

// ldBody is the LD body of src: its rungs, header to END_LD.
func ldBody(src string) string {
	_, body, _ := strings.Cut(src, "\nLD\n")
	body, _, _ = strings.Cut(body, "END_LD")
	return body
}

// A coil mid-rung, or in a branch leg, writes the power that reached it
// and passes that power on, in Logix and in nautilus (lang/ld), so the
// import keeps it where it is: one Logix rung, one nautilus rung. Written
// back, the rung text is what it was (identity: modulo generated one-shot
// names, and with no writer diagnostic), and writer.RoundTrip finds no
// mismatch.
//
// The sources are spelled as the writer spells them (EQ, MOVE(0,n), and
// a carried one-shot at a leg's head with a space, as the export spells
// it); how the import reads the export's other spellings (EQU, CLR) is
// pinned elsewhere.
func TestMidRungCoilImportsInPlace(t *testing.T) {
	for _, c := range []struct{ rung, want string }{
		{"XIC(a)OTE(x)XIC(b)OTE(y);", "a ( x ) b ( y )"},
		{"XIC(a)OTL(x)OTU(y)XIC(b)OTE(z);", "a ( S x ) ( R y ) b ( z )"},
		// a coil's own tag read later on the rung reads what it wrote
		{"XIC(a)OTE(x)XIC(x)OTE(y);", "a ( x ) x ( y )"},
		// split, these were refused: the rungs they became read the
		// condition again after the coil wrote it (#1881)
		{"XIO(x)OTE(y)OTL(x)MOVE(1,m);", "/x ( y ) ( S x ) { m := 1 }"},
		{"XIO(f)OTE(f)MOVE(1,m);", "/f ( f ) { m := 1 }"},
		{"[XIC(a) ,XIO(x) ]OTE(x)MOVE(1,m);", "[ a | /x ] ( x ) { m := 1 }"},
		{"ADD(n,1,n)OTL(f)MOVE(66,m);", "{ n := n + 1 } ( S f ) { m := 66 }"},
		{"XIC(a)ONS(keep1)OTE(x)MOVE(1,m);", "(* @logix ONS a=keep1 *)\n    +a ( x ) { m := 1 }"},
		{"XIC(a)TON(t,?,?)XIC(t.DN)OTE(x)MOVE(1,m);", "a t:TON(PT := T#1500MS) ( x ) { m := 1 }"},
		{"XIC(a)OTE(x)TON(t,?,?);", "a ( x ) t:TON(PT := T#1500MS)"},
		// coils in a branch mid-rung: the branch passes on what its legs do
		{"XIC(a)[OTE(x) ,OTE(y) ]XIC(b)OTE(z);", "a [ ( x ) | ( y ) ] b ( z )"},
		{"XIC(a)[XIC(b) OTE(x) ,XIC(q) OTE(y) ]XIC(x)OTE(z)OTU(x)MOVE(1,m);", "a [ b ( x ) | q ( y ) ] x ( z ) ( R x ) { m := 1 }"},
		{"XIC(a)[XIO(x) ,XIC(b) OTE(x) ]OTE(f);", "a [ /x | b ( x ) ] ( f )"},
		{"XIC(a)[ADD(n,1,n) OTE(b) ,OTE(x) ]OTE(f);", "a [ { n := n + 1 } ( b ) | ( x ) ] ( f )"},
		{"XIC(a)[MOVE(1,n) ,EQ(n,1) OTE(b) ]OTE(f);", "a [ { n := 1 } | EQ(n, 1) ( b ) ] ( f )"},
		// a branch of output legs ends the rung: one rung, the legs whole
		// (a nested branch of coils stays a branch, coils in series stay
		// in series)
		{"EQ(n,20)EQ(m,0)[XIC(a) OTL(x) ,XIC(b) OTL(y) ,MOVE(0,n) ];", "EQ(n, 20) EQ(m, 0) [ a ( S x ) | b ( S y ) | { n := 0 } ]"},
		{"EQ(n,60)[XIC(a) [OTL(x) ,OTU(y) ] ,XIC(b) OTL(z) ,MOVE(0,n) ];", "EQ(n, 60) [ a [ ( S x ) | ( R y ) ] | b ( S z ) | { n := 0 } ]"},
		{"XIC(a)ONS(keep1)MOVE(10,n)[MOVE(1,m) ,OTU(x) OTU(y) ];", "(* @logix ONS a=keep1 *)\n    +a { n := 10 } [ { m := 1 } | ( R x ) ( R y ) ]"},
		{"[XIC(a) ONS(keeps.0) MOVE(10,n) ,XIC(b) ONS(keeps.1) MOVE(50,n) ][MOVE(1,m) ,OTU(x) OTU(y) ];", "(* @logix ONS a=keeps.0 @logix ONS b=keeps.1 *)\n    [ +a { n := 10 } | +b { n := 50 } ] [ { m := 1 } | ( R x ) ( R y ) ]"},
	} {
		t.Run(c.rung, func(t *testing.T) {
			p := identity(t, miniL5X(midrungTags, c.rung), "Main", "Main.ld")
			src := string(p.Files["Main.ld"])
			want := "RUNG r0\n    " + c.want
			if strings.HasPrefix(c.want, "(*") {
				want = "RUNG r0 " + c.want // an ONS's storage bit, named in the header
			}
			if got := strings.TrimSpace(ldBody(src)); got != want {
				t.Errorf("got\n%s\nwant\n  %s", got, want)
			}
			// and the writer's own comparator reads back what it wrote
			if _, problems, err := writer.RoundTrip(src, writer.Options{Controller: "Mini", Libs: libsOf(p)}); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v", err, problems)
			}
		})
	}
}

// Where the Logix writer would not write a coil where it sits, or the
// rung still splits around something else, the rung splits as it did
// before coils passed their power on, every output leg a rung of its
// own; what it becomes writes back with no diagnostic.
func TestMidRungCoilSplitsWhereItMust(t *testing.T) {
	for _, c := range []struct {
		name  string
		rungs []string
		want  string
	}{
		// a timer whose rung-in passes on: the rung splits there, and a
		// coil ahead of it would run again on the rungs after
		{"timer passes on", []string{"XIC(a)OTE(x)TON(t,?,?)XIC(b)OTE(y);"},
			"RUNG r0\n    a ( x )\n\n  RUNG r0b\n    a t:TON(PT := T#1500MS)\n\n  RUNG r0c\n    a b ( y )"},
		// an edge coil among the rung's trailing coils (logix/coil-edge):
		// the writer splits past the one-shot, and the self-check keeps
		// the rung as its Logix text
		{"edge then coil", []string{"XIC(a)OSR(s,x)OTE(y);"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)OSR(s,x)OTE(y);', operands: 'a, s, x, y', reason: 'self-check: rung 0 comes back as XIC(a)OSR(s,x)' *)"},
		{"coil then edge", []string{"XIC(a)OTE(x)OSR(s,y);"}, "RUNG r0\n    a ( x )\n\n  RUNG r0b (* @logix OSR s *)\n    a ( P y ) ( s )"},
		// an edge contact on the coil's tag: folded, the writer's one-shot
		// helper rung would read x after the coil, a scan apart from the
		// export's helper rung. The self-check keeps the helper rung as
		// its Logix text, and the rung reads its output bit.
		{"edge contact on its tag", []string{"XIC(x)OSR(rt_r1_x,rt_r1_x_Q);", "XIC(a)OTE(x)XIC(rt_r1_x_Q)OTE(y);"}, "RUNG r0 (* @logix verbatim text: 'XIC(x)OSR(rt_r1_x,rt_r1_x_Q);', operands: 'x, rt_r1_x, rt_r1_x_Q', reason: 'self-check: rung 0 does not come back where it stood: the Logix writer writes rung 1 there, as XIC(a)OTE(x)' *)\n\n  RUNG r1\n    a ( x ) rt_r1_x_Q ( y )"},
		// so on a branch of output legs that ends the rung, where the
		// first check, with the helper folded, keeps the rung too
		{"edge contact, then legs on its tag", []string{"XIC(x)OSR(rt_r1_x,rt_r1_x_Q);", "XIC(a)XIC(rt_r1_x_Q)[XIC(b) OTE(x) ,XIC(f) OTE(y) ];"}, "RUNG r0 (* @logix verbatim text: 'XIC(x)OSR(rt_r1_x,rt_r1_x_Q);', operands: 'x, rt_r1_x, rt_r1_x_Q', reason: 'self-check: rung 0 does not come back where it stood: the Logix writer writes rung 1 there, as XIC(a)XIC(rt_r1_x_Q)[XIC(b) OTE(x) ,XIC(f) OTE(y) ]' *)\n\n  RUNG r1 (* @logix verbatim text: 'XIC(a)XIC(rt_r1_x_Q)[XIC(b) OTE(x) ,XIC(f) OTE(y) ];', operands: 'a, rt_r1_x_Q, b, x, f, y', reason: 'self-check: rung 1 comes back as XIC(a)XIC(rt_r1_x_Q)XIC(b)OTE(x)' *)"},
		// a condition after the last coil drives nothing (Logix will not
		// build it): dropped, as before
		{"condition after the last coil", []string{"XIC(a)OTE(x)XIC(b);"}, "RUNG r0\n    a ( x )"},
		// so a leg that ends in a condition, in a branch that ends the
		// rung (logix/rail), at any depth
		{"leg ends in a condition", []string{"XIC(a)[XIC(b) OTE(x) ,XIC(z) ];"}, "RUNG r0\n    a b ( x )"},
		{"nested leg ends in a condition", []string{"XIC(a)[XIC(b) [OTE(x) ,XIC(z) ] ,OTE(y) ];"}, "RUNG r0\n    a b ( x )\n\n  RUNG r0b\n    a ( y )"},
		// a timer in a leg: the branch cannot stay whole, and what the
		// try at it lowered (the LIMIT the rung's header names) is undone
		// before the split lowers it again
		{"timer in a leg", []string{"XIC(a)[LIMIT(1,m,10) OTE(x) ,XIC(b) TON(t,?,?) ]OTE(y);"},
			"RUNG r0 (* @logix LIMIT 7cffcdea 7cffcdea *)\n    a GE(m, 1) LE(m, 10) ( x )\n\n  RUNG r0b (* @logix LIMIT 7cffcdea 7cffcdea *)\n    a b t:TON(PT := T#1500MS)\n\n  RUNG r0c (* @logix LIMIT 7cffcdea 7cffcdea *)\n    a [ GE(m, 1) LE(m, 10) | b ] ( y )"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(append([]string{"s:BOOL", "rt_r1_x:BOOL", "rt_r1_x_Q:BOOL"}, midrungTags...), c.rungs...))
			src := string(p.Files["Main.ld"])
			if got := strings.TrimSpace(ldBody(src)); got != c.want {
				t.Errorf("got\n%s\nwant\n  %s", got, c.want)
			}
			if _, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)}); err != nil || len(diags) > 0 {
				t.Errorf("write-back: %v %v\n%s", err, diags, src)
			}
		})
	}
}

// A continuation rung (XIC(t.DN) after a block's rung) folds onto a block
// rung that keeps a coil in place; when the continuation itself must
// split, it stays a rung of its own rather than run the coil again.
func TestMidRungCoilContinuationFold(t *testing.T) {
	tags := append([]string{"c:COUNTER=5", "rt_r2_x:BOOL", "rt_r2_x_Q:BOOL"}, midrungTags...)
	p := mustImport(t, miniL5X(tags, "XIC(a)OTE(x)TOF(t,?,?);", "XIC(t.DN)OTE(y)MOVE(1,m);"))
	if got := strings.TrimSpace(ldBody(string(p.Files["Main.ld"]))); got != "RUNG r0\n    a ( x ) t:TOF(PT := T#1500MS) ( y ) { m := 1 }" {
		t.Errorf("want the continuation folded in place, got\n%s", got)
	}
	p = mustImport(t, miniL5X(tags, "XIC(a)OTE(x)TOF(t,?,?);", "XIC(t.DN)OTE(y)CTU(c,?,?)MOVE(1,m);"))
	src := string(p.Files["Main.ld"])
	if strings.Contains(src, "not imported") || !strings.Contains(src, "RUNG r0\n    a ( x ) t:TOF(PT := T#1500MS)\n") || !strings.Contains(src, "RUNG r1\n    t.Q ( y )") {
		t.Errorf("want the block's rung whole and the continuation a rung of its own:\n%s", ldBody(src))
	}
	// Folded into an edge contact on x, the export's one-shot helper rung
	// would be written after the coil on x, a scan apart: the self-check
	// keeps the helper rung as its Logix text, and the continuation, which
	// reads its output bit, folds.
	p = mustImport(t, miniL5X(tags, "XIC(x)OSR(rt_r2_x,rt_r2_x_Q);", "XIC(a)OTE(x)TOF(t,?,?);", "XIC(t.DN)XIC(rt_r2_x_Q)OTE(y);"))
	src = string(p.Files["Main.ld"])
	if got := strings.TrimSpace(ldBody(src)); got != "RUNG r0 (* @logix verbatim text: 'XIC(x)OSR(rt_r2_x,rt_r2_x_Q);', operands: 'x, rt_r2_x, rt_r2_x_Q', reason: 'self-check: rung 0 does not come back where it stood: the Logix writer writes rung 1 there, as XIC(a)OTE(x)TOF(t,?,?)' *)\n\n  RUNG r1\n    a ( x ) t:TOF(PT := T#1500MS) rt_r2_x_Q ( y )" {
		t.Errorf("want the continuation a rung of its own, got\n%s", got)
	}
	if _, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)}); err != nil || len(diags) > 0 {
		t.Errorf("write-back: %v %v\n%s", err, diags, src)
	}
}

// A rung with an OSR or OSF lowers as it did before coils passed their
// power on, the one-shot's output leg a rung of its own: its storage bit
// is the coil after the edge coil, ( P x ) ( s ), which the header names
// so the writer gives the pair back as OSR(s,x). The writer gives that
// back split past the one-shot, which the import's self-check takes from
// no instruction but those that pass the rung condition on as a coil does
// (passOn): it keeps the rung as its Logix text. Where the rung was kept
// as its Logix text, it still is, and goes back as it came.
func TestMidRungEdgeCoilLowersAsBefore(t *testing.T) {
	tags := append([]string{"s:BOOL", "s1:BOOL", "s2:BOOL"}, midrungTags...)
	for _, c := range []struct {
		name  string
		rungs []string
		want  string
	}{
		{"one-shot in a leg, its storage bit read", []string{"XIC(a)[OSR(s,x) ,XIC(b) ]OTE(y);", "XIC(s)OTE(z);"},
			"RUNG r0 (* @logix verbatim text: 'XIC(a)[OSR(s,x) ,XIC(b) ]OTE(y);'"},
		{"two one-shots in series", []string{"XIC(a)OSR(s1,x)XIC(b)OSR(s2,x)XIC(q)OTE(y);"},
			"RUNG r0 (* @logix verbatim text: 'XIC(a)OSR(s1,x)XIC(b)OSR(s2,x)XIC(q)OTE(y);'"},
		{"one-shot mid-rung", []string{"XIC(a)OSR(s,x)XIC(b)OTE(y);"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)OSR(s,x)XIC(b)OTE(y);', operands: 'a, s, x, b, y', reason: 'self-check: rung 0 comes back as XIC(a)OSR(s,x)' *)"},
		{"falling one-shot mid-rung", []string{"XIC(a)OSF(s,x)XIC(b)OTE(y);"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)OSF(s,x)XIC(b)OTE(y);', operands: 'a, s, x, b, y', reason: 'self-check: rung 0 comes back as XIC(a)OSF(s,x)' *)"},
		{"one-shot, then coils", []string{"XIC(a)OSR(s,x)XIC(b)OTE(y)XIC(q)OTE(z);"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)OSR(s,x)XIC(b)OTE(y)XIC(q)OTE(z);', operands: 'a, s, x, b, y, q, z', reason: 'self-check: rung 0 comes back as XIC(a)OSR(s,x)' *)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rungs...))
			src := string(p.Files["Main.ld"])
			if got := strings.TrimSpace(ldBody(src)); !strings.HasPrefix(got, c.want) {
				t.Errorf("got\n%s\nwant\n  %s", got, c.want)
			}
			doc, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v\n%s", err, diags, src)
			}
			if strings.Contains(c.want, "verbatim") {
				for _, r := range c.rungs {
					if !strings.Contains(string(doc), "<![CDATA["+r+"]]>") {
						t.Errorf("written back without %s:\n%s", r, doc)
					}
				}
			}
		})
	}
}

// A coil right ahead of a compound one-shot that drives more than a lone
// OTE: the coil stays in place and the one-shot is an R_TRIG behind it, with
// no pulse tag and no second rung.
func TestMidRungCoilAheadOfAOneShot(t *testing.T) {
	const rung = "XIC(a)OTE(x)ONS(keep1)OTE(y)MOVE(1,m);"
	p := mustImport(t, miniL5X(midrungTags, rung))
	src := string(p.Files["Main.ld"])
	if got := strings.TrimSpace(ldBody(src)); got != "RUNG r0 (* @logix ONS keep1_trig=keep1 *)\n    a ( x ) keep1_trig:R_TRIG() ( y ) { m := 1 }" {
		t.Errorf("got\n%s", src)
	}
	doc, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v\n%s", err, diags, src)
	}
	if !strings.Contains(string(doc), "<![CDATA["+rung+"]]>") {
		t.Errorf("written back without %s:\n%s", rung, writtenRungs(string(doc)))
	}
}

// The Logix writer moves the condition ahead of an Add-On Instruction
// call, a coil with it, to the rung that sets the call's EnableIn, so it
// does not write a coil ahead of a call. A coil put ahead of the call it
// made leaves the en_ tag no helper of the writer's (the call no longer
// heads its rung), and the rung comes back as it is.
func TestMidRungCoilAheadOfAnAOICall(t *testing.T) {
	ldLib := "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; L : REAL; Y : BOOL; Z : BOOL;\nEND_VAR\nVAR g : Gate; END_VAR\nLD\n  RUNG r A B g:Gate(Level := L) ( Y )\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := writer.Write(src, writer.Options{Libs: []string{ldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	const call = "Gate(g,en_r_g,L)XIC(g.Pass)OTE(Y);"
	if !strings.Contains(string(doc), call) {
		t.Fatalf("the writer's call rung is not %s:\n%s", call, doc)
	}
	// With a coil ahead of it the call is no longer at the head of its
	// rung, so en_r_g is no helper of the writer's: a tag of the program's,
	// its coil rung kept, the call's operand bound by name, and the coil
	// stays in place.
	edited := "XIC(A)OTE(Z)Gate(g,en_r_g,L)XIC(g.Pass)OTE(Y);"
	p := mustImport(t, []byte(strings.Replace(string(doc), call, edited, 1)))
	got := string(p.Files["P.ld"])
	if strings.Contains(got, "not imported") || !strings.Contains(got, "A ( Z ) g:Gate(Open := en_r_g, Level := L)") {
		t.Errorf("want the coil in place and the call's operand by name:\n%s", got)
	}
	if back, diags, err := writer.Write(got, writer.Options{Libs: libsOf(p)}); err != nil || len(diags) > 0 || !strings.Contains(string(back), "<![CDATA["+edited+"]]>") {
		t.Errorf("write-back: %v %v\n%s", err, diags, writtenRungs(string(back)))
	}
	// Gate's power leaves on its ENO (Logix's EnableOut): a branch of
	// coils after the call stays in place, and the Logix writer gives the
	// call back bare, with the branch behind it.
	p = mustImport(t, []byte(strings.Replace(string(doc), call, "Gate(g,en_r_g,L)[XIC(A) OTE(Y) ,OTE(Z) ];", 1)))
	got = string(p.Files["P.ld"])
	if !strings.Contains(got, "g:Gate(Level := L) [ A ( Y ) | ( Z ) ]") || strings.Contains(got, "split-prefix") {
		t.Errorf("want the branch after the call kept in place:\n%s", got)
	}
	// the helper keeps the export's name, the rung part r of en_r_g on
	// the import's rung r1 (@logix en-rung r)
	if !strings.Contains(got, "RUNG r1 (* @logix en-rung r *)") {
		t.Errorf("want the call's rung to name the helper's rung part:\n%s", got)
	}
	back, diags, err := writer.Write(got, writer.Options{Libs: libsOf(p)})
	if err != nil || len(diags) > 0 || !strings.Contains(string(back), "<![CDATA[Gate(g,en_r_g,L)[XIC(A) OTE(Y) ,OTE(Z) ];]]>") {
		t.Errorf("write-back: %v %v\n%s", err, diags, back)
	}
	// A coil after the call on a tag the condition ahead of the call
	// reads: the writer's en_ helper rung would read A ahead of the coil
	// (logix/coil-position). The rung splits as before, here kept as its
	// Logix text, and goes back as it came; in series or in a leg.
	for _, rung := range []string{
		"Gate(g,en_r_g,L)XIC(g.Pass)OTL(A)XIC(B)OTE(Y);",
		"Gate(g,en_r_g,L)XIC(g.Pass)[XIC(B) OTE(Z) ,OTL(A) ]XIC(B)OTE(Y);",
	} {
		p = mustImport(t, []byte(strings.Replace(string(doc), call, rung, 1)))
		got = string(p.Files["P.ld"])
		if !strings.Contains(got, "@logix verbatim text: '"+rung+"'") {
			t.Errorf("want %s kept as its Logix text:\n%s", rung, got)
			continue
		}
		back, diags, err := writer.Write(got, writer.Options{Libs: libsOf(p)})
		if err != nil || len(diags) > 0 || !strings.Contains(string(back), "<![CDATA[XIC(A)XIC(B)OTE(en_r_g);]]>") || !strings.Contains(string(back), "<![CDATA["+rung+"]]>") {
			t.Errorf("write-back: %v %v\n%s", err, diags, back)
		}
	}
}

// An edge coil among several trailing coils is the output branch the
// writer gives it, [OSR(st,x) ,OTE(y) ] (measured on a controller,
// lang/ld/testdata/midrung_echo.json e_*): with a storage bit named as the
// writer names it, the branch is ONE rung, ( P x ) ( y ), and writes back
// as it came. A storage bit a person named, or one anything else names,
// carries as its own rung, as before; a tag written twice does not fold.
func TestEdgeCoilBesideCoilsImportsAsOneRung(t *testing.T) {
	tags := append([]string{"rt_r0_x:BOOL", "ft_r0_f:BOOL", "rt_r0_z:BOOL", "rt_r0_words_i:BOOL", "s:BOOL", "i:DINT", "words:BOOL[32]"}, midrungTags...)
	for _, c := range []struct{ rung, want string }{
		{"XIC(a)[OSR(rt_r0_x,x) ,OTE(y) ];", "a ( P x ) ( y )"},
		{"XIC(a)[OTE(y) ,OSR(rt_r0_x,x) ];", "a ( y ) ( P x )"},
		{"XIC(a)[OTE(y) ,OSF(ft_r0_f,f) ,OTL(q) ];", "a ( y ) ( N f ) ( S q )"},
		{"XIC(a)[OSR(rt_r0_x,x) ,OTU(y) ,OSF(ft_r0_f,f) ];", "a ( P x ) ( R y ) ( N f )"},
		{"XIC(a)[OSR(rt_r0_x,x) ,OSR(rt_r0_z,z) ];", "a ( P x ) ( P z )"},
		{"XIC(a)XIC(b)[OTE(y) ,OSR(rt_r0_x,x) ,OTE(q) ];", "a b ( y ) ( P x ) ( q )"},
	} {
		t.Run(c.rung, func(t *testing.T) {
			p := identity(t, miniL5X(tags, c.rung), "Main", "Main.ld")
			if got := strings.TrimSpace(ldBody(string(p.Files["Main.ld"]))); got != "RUNG r0\n    "+c.want {
				t.Errorf("got\n%s\nwant\n  RUNG r0\n    %s", got, c.want)
			}
			// the edge coil's tag is written by the logic: an output
			if yml := string(p.Files["tags/logix.yaml"]); strings.Contains(c.want, "( P x )") && !strings.Contains(yml, "name: x, role: output") {
				t.Errorf("x is not an output:\n%s", yml)
			}
		})
	}
	for _, c := range []struct {
		name  string
		rungs []string
		want  string
	}{
		{"a person's storage bit", []string{"XIC(a)[OSR(s,x) ,OTE(y) ];"}, "RUNG r0 (* @logix OSR s *)\n    a ( P x ) ( s )\n\n  RUNG r0b\n    a ( y )"},
		// split here, the edge coil alone at its rung's end comes back
		// as ONS(st)OTE(x): the self-check keeps the OSR as its Logix text
		{"the output bit written again", []string{"XIC(a)[OSR(rt_r0_x,x) ,OTE(x) ];"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)[OSR(rt_r0_x,x) ,OTE(x) ];'"},
		{"the output bit written ahead of it", []string{"XIC(a)[OTE(x) ,OSR(rt_r0_x,x) ];"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)[OTE(x) ,OSR(rt_r0_x,x) ];'"},
		{"the output bit written again in another case", []string{"XIC(a)[OSR(rt_r0_x,x) ,OTE(X) ];"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)[OSR(rt_r0_x,x) ,OTE(X) ];'"},
		{"an element under a variable index beside its array", []string{"XIC(a)[OSR(rt_r0_words_i,words[i]) ,OTE(words[1]) ];"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)[OSR(rt_r0_words_i,words[i]) ,OTE(words[1]) ];'"},
		{"nothing ahead of the branch", []string{"[OSR(rt_r0_x,x) ,OTE(y) ];"}, "RUNG r0 (* @logix verbatim text: '[OSR(rt_r0_x,x) ,OTE(y) ];'"},
		{"a leg with two coils", []string{"XIC(a)[OSR(rt_r0_x,x) ,OTE(y) OTE(z) ];"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)[OSR(rt_r0_x,x) ,OTE(y) OTE(z) ];'"},
		{"conditions after the branch", []string{"XIC(a)[OSR(rt_r0_x,x) ,OTE(y) ]XIC(b)OTE(z);"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)[OSR(rt_r0_x,x) ,OTE(y) ]XIC(b)OTE(z);'"},
		{"a contact reads the storage bit", []string{"XIC(a)[OSR(rt_r0_x,x) ,OTE(y) ];", "XIC(rt_r0_x)OTE(z);"}, "RUNG r0 (* @logix verbatim text: 'XIC(a)[OSR(rt_r0_x,x) ,OTE(y) ];'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rungs...))
			if got := strings.TrimSpace(ldBody(string(p.Files["Main.ld"]))); !strings.HasPrefix(got, c.want) {
				t.Errorf("got\n%s\nwant prefix\n  %s", got, c.want)
			}
			if got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine"); strings.Contains(c.want, "@logix verbatim") && got[0] != c.rungs[0] {
				t.Errorf("written back as %q", got)
			}
			selfCheck := strings.Contains(c.name, "output bit") || strings.Contains(c.name, "variable index") || strings.Contains(c.name, "two coils")
			if got := strings.Contains(string(p.Files["Main.ld"]), "reason: 'self-check: "); got != selfCheck {
				t.Errorf("kept by the self-check: %v, want %v", got, selfCheck)
			}
		})
	}
}

// After an Add-On Instruction call whose power leaves on its EnableOut the
// edge branch stays the rung's trailing coils, and the writer gives the
// branch back behind the call.
func TestEdgeCoilBesideCoilsAfterAnAOICall(t *testing.T) {
	ldLib := "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; L : REAL; Y : BOOL; Z : BOOL; X : BOOL;\nEND_VAR\nVAR g : Gate; END_VAR\nLD\n  RUNG r A B g:Gate(Level := L) ( Y )\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := writer.Write(src, writer.Options{Libs: []string{ldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	const call = "Gate(g,en_r_g,L)XIC(g.Pass)OTE(Y);"
	p := mustImport(t, []byte(strings.Replace(string(doc), call, "Gate(g,en_r_g,L)[OSR(rt_r_x,X) ,OTE(Z) ];", 1)))
	got := string(p.Files["P.ld"])
	if !strings.Contains(got, "A B g:Gate(Level := L) ( P X ) ( Z )") {
		t.Errorf("want one rung ending in the edge coil and Z:\n%s", got)
	}
	back, diags, err := writer.Write(got, writer.Options{Libs: libsOf(p)})
	if err != nil || len(diags) > 0 || !strings.Contains(string(back), "[OSR(rt_r_X,X) ,OTE(Z) ]") {
		t.Errorf("write-back: %v %v\n%s", err, diags, back)
	}
}
