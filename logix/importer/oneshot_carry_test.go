package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A one-shot on the program's own tags keeps both of them: OSR(st,q)
// imports as ( P q ) ( st ), the header names st, and the writer gives
// the rung back exactly as it came, one rung for one rung. Only the helper
// rung the writer names itself (rt_…, its output …_Q) folds into an edge
// contact.
func TestOneShotCarriesItsBits(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "go:BOOL", "pulse:BOOL", "st:BOOL", "y:BOOL", "z:BOOL", "flags:DINT", "p0:BOOL", "p1:BOOL"}
	for _, c := range []struct {
		name  string
		rungs []string
		want  string // the LD body
	}{
		{"alone on its rung, its output read after",
			[]string{"XIC(go)OSR(st,pulse);", "XIC(pulse)OTE(y);"},
			"RUNG r0 (* @logix OSR st *)\n    go ( P pulse ) ( st )\n\n  RUNG r1\n    pulse ( y )"},
		{"falling",
			[]string{"XIC(go)OSF(st,pulse);", "XIC(pulse)OTE(y);"},
			"RUNG r0 (* @logix OSF st *)\n    go ( N pulse ) ( st )\n\n  RUNG r1\n    pulse ( y )"},
		{"after conditions",
			[]string{"XIC(a)XIO(b)OSR(st,pulse);"},
			"RUNG r0 (* @logix OSR st *)\n    a /b ( P pulse ) ( st )"},
		{"after a branch",
			[]string{"[XIC(a) XIC(b) ,XIC(c) ]OSR(st,pulse);"},
			"RUNG r0 (* @logix OSR st *)\n    [ a b | c ] ( P pulse ) ( st )"},
		{"its storage bit read elsewhere",
			[]string{"XIC(go)OSR(st,pulse);", "XIC(st)XIO(pulse)OTE(z);"},
			"RUNG r0 (* @logix OSR st *)\n    go ( P pulse ) ( st )\n\n  RUNG r1\n    st /pulse ( z )"},
		{"two bits of one tag",
			[]string{"XIC(a)OSR(flags.0,p0);", "XIC(b)OSR(flags.1,p1);"},
			"RUNG r0 (* @logix OSR flags.0 *)\n    a ( P p0 ) ( flags.0 )\n\n  RUNG r1 (* @logix OSR flags.1 *)\n    b ( P p1 ) ( flags.1 )"},
		{"a rung comment stays the rung's",
			[]string{"//start pulse\nXIC(go)OSR(st,pulse);"},
			""},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := miniL5X(tags, c.rungs...)
			if strings.HasPrefix(c.rungs[0], "//") {
				comment, rung, _ := strings.Cut(c.rungs[0], "\n")
				doc = []byte(strings.Replace(string(miniL5X(tags, rung)), `<Rung Number="0" Type="N">`, `<Rung Number="0" Type="N"><Comment><![CDATA[`+comment[2:]+`]]></Comment>`, 1))
				c.rungs = []string{rung}
			}
			p := mustImport(t, doc)
			src := string(p.Files["Main.ld"])
			if c.want != "" {
				if got := strings.TrimSpace(ldBody(src)); got != c.want {
					t.Errorf("got\n%s\nwant\n  %s", got, c.want)
				}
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
			l5x := string(out)
			for _, r := range c.rungs {
				if !strings.Contains(l5x, "<![CDATA["+r+"]]>") {
					t.Errorf("written back without %s:\n%s", r, writtenRungs(l5x))
				}
			}
			if n := strings.Count(l5x, "<Rung "); n != len(c.rungs) {
				t.Errorf("%d rungs written back, want %d:\n%s", n, len(c.rungs), writtenRungs(l5x))
			}
			if strings.Contains(l5x, "@logix") || strings.Contains(l5x, "rt_") {
				t.Errorf("a marker or a generated one-shot tag reached the controller:\n%s", l5x)
			}
			if strings.HasPrefix(c.name, "a rung comment") && !strings.Contains(l5x, "<![CDATA[start pulse]]>") {
				t.Errorf("the rung comment is not the rung's own:\n%s", l5x)
			}
			if _, problems, err := writer.RoundTrip(src, writer.Options{Controller: "Mini", Libs: libsOf(p)}); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v", err, problems)
			}
		})
	}
}

// The writer's own edge helper still folds into the edge contact it came
// from, and declares nothing.
func TestWriterEdgeHelperStillFolds(t *testing.T) {
	tags := []string{"a:BOOL", "x:BOOL", "y:BOOL", "rt_r1_x:BOOL", "rt_r1_x_Q:BOOL", "ft_r1_x:BOOL", "ft_r1_x_Q:BOOL", "rt_r0_y:BOOL", "ft_r0_y:BOOL"}
	for _, c := range []struct{ helper, read, want string }{
		{"XIC(x)OSR(rt_r1_x,rt_r1_x_Q);", "XIC(a)XIC(rt_r1_x_Q)OTE(y);", "a +x ( y )"},
		{"XIC(x)OSF(ft_r1_x,ft_r1_x_Q);", "XIC(a)XIC(ft_r1_x_Q)OTE(y);", "a -x ( y )"},
	} {
		p := mustImport(t, miniL5X(tags, c.helper, c.read))
		src := string(p.Files["Main.ld"])
		if got := strings.TrimSpace(ldBody(src)); got != "RUNG r1\n    "+c.want {
			t.Errorf("%s: got\n%s\nwant RUNG r1 %s", c.helper, got, c.want)
		}
		if strings.Contains(src, "rt_r1_x") || strings.Contains(src, "ft_r1_x") {
			t.Errorf("%s: a helper bit is declared:\n%s", c.helper, src)
		}
	}
	// A helper's shape on names the writer does not give is no helper: it
	// stays a rung of its own. Its storage bit carried where the program
	// named it, or where the name is not the one the writer gives that
	// edge (rt_ for OSR, ft_ for OSF, ending in the output's name); where
	// it is and nothing else names it, the edge coil the writer wrote, as
	// before.
	for _, c := range []struct{ helper, want string }{
		{"XIC(x)OSR(a,rt_r1_x_Q);", "RUNG r0 (* @logix OSR a *)\n    x ( P rt_r1_x_Q ) ( a )"},
		{"XIC(x)OSR(rt_r1_x,y);", "RUNG r0 (* @logix OSR rt_r1_x *)\n    x ( P y ) ( rt_r1_x )"},
		{"XIC(x)OSF(rt_r1_x,rt_r1_x_Q);", "RUNG r0 (* @logix OSF rt_r1_x *)\n    x ( N rt_r1_x_Q ) ( rt_r1_x )"},
		// the writer gives a rising edge coil at the end back as
		// ONS(st)OTE(y): the self-check keeps the OSR as its Logix text
		{"XIC(x)OSR(rt_r0_y,y);", "RUNG r0 (* @logix verbatim text: 'XIC(x)OSR(rt_r0_y,y);', operands: 'x, rt_r0_y, y', reason: 'self-check: rung 0 comes back as XIC(x)ONS(rt_r0_y)OTE(y)' *)"},
		{"XIC(x)OSF(ft_r0_y,y);", "RUNG r0\n    x ( N y )"},
	} {
		p := mustImport(t, miniL5X(tags, c.helper))
		if got := strings.TrimSpace(ldBody(string(p.Files["Main.ld"]))); got != c.want {
			t.Errorf("%s: got\n%s\nwant\n  %s", c.helper, got, c.want)
		}
	}
	// a writer-looking storage bit another rung reads is the program's own
	p := mustImport(t, miniL5X(tags, "XIC(x)OSF(ft_r1_x,y);", "XIC(ft_r1_x)OTE(a);"))
	if got := ldBody(string(p.Files["Main.ld"])); !strings.Contains(got, "x ( N y ) ( ft_r1_x )") {
		t.Errorf("want the storage bit carried, got\n%s", got)
	}
}

// A nautilus edge coil the writer wrote as a one-shot on its own storage
// bit (rt_…, ft_…) comes back as the edge coil it was: the writer names the
// bit again, so nothing is declared and no storage coil is added. Where
// the writer would give the bit another name (a rising edge coil at the
// end comes back as +A ( X ), whose bit is named after A), or write the
// rung otherwise (past the one-shot), the import's self-check keeps the
// rung as its Logix text: the bit holds state.
func TestWrittenEdgeCoilComesBackAsItself(t *testing.T) {
	for _, c := range []struct{ name, rungs, kept string }{
		{"falling at the end", "RUNG r0\n    A ( N X )", ""},
		{"rising at the end", "RUNG r0\n    A ( P X )", "XIC(A)ONS(rt_r0_A)OTE(X)"},
		{"rising mid-rung", "RUNG r0\n    A ( P X ) B ( Y )", "XIC(A)ONS(rt_r0_X)OTE(X)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "PROGRAM Main\nVAR_EXTERNAL\n    A : BOOL;\n    B : BOOL;\n    X : BOOL;\n    Y : BOOL;\nEND_VAR\nLD\n  " + c.rungs + "\nEND_LD\nEND_PROGRAM\n"
			out, diags, err := writer.Write(src, writer.Options{Controller: "Mini"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write: %v %v", err, diags)
			}
			p := mustImport(t, out)
			back := string(p.Files["Main.ld"])
			if c.kept != "" {
				doc, _ := l5x.Parse(out)
				exported := rungTexts(doc, "Main", "MainRoutine")
				if !strings.Contains(back, "reason: 'self-check: rung 0 comes back as "+c.kept+"'") {
					t.Errorf("want the rung kept by the self-check, got\n%s", back)
				}
				if got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine"); strings.Join(got, "\n") != strings.Join(exported, "\n") {
					t.Errorf("written back as %q, exported %q", got, exported)
				}
				return
			}
			if strings.Contains(back, "@logix OS") || strings.Contains(back, "rt_") || strings.Contains(back, "ft_") {
				t.Errorf("want the edge coil back with no storage bit, got\n%s", back)
			}
			if !strings.Contains(back, "A ( N X )\n") {
				t.Errorf("want %q back, got\n%s", c.rungs, back)
			}
		})
	}
}

// A storage bit something else writes (another coil, a MOV of the tag it
// is a bit of, a second one-shot) would part from the edge coil's own
// memory: the rung keeps its Logix text and goes back as it came.
func TestOneShotStorageWrittenElsewhereKeepsText(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "pulse:BOOL", "p1:BOOL", "st:BOOL", "flags:DINT", "words:DINT[4]", "src:DINT[2]", "i:DINT"}
	for _, c := range []struct{ name, osr, other string }{
		{"a coil", "XIC(a)OSR(st,pulse);", "XIC(b)OTU(st);"},
		{"a move of its tag", "XIC(a)OSR(flags.0,pulse);", "XIC(b)MOV(0,flags);"},
		{"a clear of its element", "XIC(a)OSR(words[1].0,pulse);", "XIC(b)CLR(words[1]);"},
		{"a copy over its array", "XIC(a)OSR(words[1].0,pulse);", "XIC(b)COP(src[0],words[0],2);"},
		{"a bit of an element an index picks", "XIC(a)OSR(words[1].0,pulse);", "XIC(b)OTE(words[i].1);"},
		{"its element picked by an index", "XIC(a)OSR(words[i].0,pulse);", "XIC(b)OTE(words[i].1);"},
		{"a second one-shot", "XIC(a)OSR(st,pulse);", "XIC(b)OSR(st,p1);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.osr, c.other))
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, "RUNG r0 (* @logix verbatim text: '"+c.osr+"'") || !strings.Contains(src, "storage bit") {
				t.Fatalf("want the one-shot kept as its Logix text, naming its storage bit:\n%s", src)
			}
			out, _, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), "<![CDATA["+c.osr+"]]>") {
				t.Errorf("written back without %s:\n%s", c.osr, writtenRungs(string(out)))
			}
		})
	}
}

// So in another routine that can see the tag: a ladder rung writing it,
// or a routine that is not ladder naming it at all.
func TestOneShotStorageWrittenInAnotherRoutine(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "pulse:BOOL", "st:BOOL"}
	osr := "XIC(a)OSR(st,pulse);"
	for _, c := range []struct{ name, routine string }{
		{"ladder", `<Routine Name="Other" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(b)OTL(st);]]></Text></Rung></RLLContent></Routine>`},
		{"structured text", `<Routine Name="Other" Type="ST"><STContent><Line Number="0"><![CDATA[st := b;]]></Line></STContent></Routine>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.Replace(string(miniL5X(tags, osr)), "</Routines>", c.routine+"\n</Routines>", 1)
			p := mustImport(t, []byte(doc))
			var b strings.Builder
			for _, f := range p.Files {
				b.Write(f)
			}
			src := b.String()
			if !strings.Contains(src, "@logix verbatim text: '"+osr+"'") || !strings.Contains(src, "routine Other") {
				t.Fatalf("want the one-shot kept as its Logix text, naming routine Other:\n%s", src)
			}
		})
	}
	// a contact there only reads it: carried
	doc := strings.Replace(string(miniL5X(tags, osr)), "</Routines>", `<Routine Name="Other" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(st)OTE(b);]]></Text></Rung></RLLContent></Routine>`+"\n</Routines>", 1)
	p := mustImport(t, []byte(doc))
	var all strings.Builder
	for _, f := range p.Files {
		all.Write(f)
	}
	if !strings.Contains(all.String(), "a ( P pulse ) ( st )") {
		t.Errorf("want the one-shot carried:\n%s", all.String())
	}
}

// writtenRungs is the rung texts of an L5X, for a failure message.
func writtenRungs(doc string) string {
	var out []string
	for _, part := range strings.Split(doc, "<Text>")[1:] {
		if i := strings.Index(part, "</Text>"); i >= 0 {
			out = append(out, strings.TrimSpace(part[:i]))
		}
	}
	return strings.Join(out, "\n")
}
