package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An export's writer-named edge bits keep their names through an import
// (the rung's @logix edge-rung marker), unless the marker would give a
// rung's bit the name another rung's bit takes: the export can name two
// edges so (rt_r3_x_2 on rung 3, its one edge, which the writer names
// rt_r3_x, and rt_r3_x on rung 6). Then the import's self-check finds the
// bit renamed (a bit with state: class 2b) and keeps that rung as its
// Logix text; the one check finds the other's bit renamed too, its marker
// lost to the first in that lowering, and keeps it as well: every rung is
// written back as the export has it. Either way the routine is complete and its write
// is never refused. An edge whose storage its header carries (a
// person's bit) takes no generated name, so it never costs a marker.
func TestEdgeRungMarkerNeverClashes(t *testing.T) {
	tags := append([]string{"c:BOOL", "d:BOOL", "e:BOOL", "s:BOOL", "rt_r3_x:BOOL", "rt_r3_x_2:BOOL", "rt_nested_x:BOOL", "rt_nested_y:BOOL"}, midrungTags...)
	fill := []string{"XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(a)OTE(z);"}
	rungs := func(more ...string) []string { return append(append([]string{}, fill...), more...) }
	for _, c := range []struct {
		name     string
		rungs    []string
		marked   []string // rungs the import marks, as RUNG <name> (* @logix edge-rung <part> *)
		unmarked []string // rungs with no marker
		written  []string // in the written routine
	}{
		{"the export's name kept",
			rungs("XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(x)ONS(rt_r3_x)OTE(d);"),
			[]string{"RUNG r6 (* @logix edge-rung r3 *)"}, nil,
			[]string{"XIC(x)ONS(rt_r3_x)OTE(d);"}},
		{"the export's repeat suffix on a rung's one edge, and the name it loses to on a later rung",
			rungs("XIC(x)ONS(rt_r3_x_2)OTE(c);", "XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(x)ONS(rt_r3_x)OTE(d);"),
			[]string{"RUNG r3 (* @logix verbatim text: 'XIC(x)ONS(rt_r3_x_2)OTE(c);', operands: 'x, rt_r3_x_2, c', reason: 'self-check: rung 3 comes back as XIC(x)ONS(rt_r3_x)OTE(c)' *)", "RUNG r6 (* @logix verbatim text: 'XIC(x)ONS(rt_r3_x)OTE(d);', operands: 'x, rt_r3_x, d', reason: 'self-check: rung 6 comes back as XIC(x)ONS(rt_r6_x)OTE(d)' *)"}, nil,
			[]string{"XIC(x)ONS(rt_r3_x_2)OTE(c);", "XIC(x)ONS(rt_r3_x)OTE(d);"}},
		{"two later rungs that both name r3: the first keeps it",
			rungs("XIC(a)OTE(z);", "XIC(x)ONS(rt_r3_x)OTE(c);", "XIC(a)OTE(z);", "XIC(x)ONS(rt_r3_x_2)OTE(d);"),
			[]string{"RUNG r4 (* @logix edge-rung r3 *)", "RUNG r6 (* @logix verbatim text: 'XIC(x)ONS(rt_r3_x_2)OTE(d);', operands: 'x, rt_r3_x_2, d', reason: 'self-check: rung 6 comes back as XIC(x)ONS(rt_r6_x)OTE(d)' *)"}, nil,
			[]string{"XIC(x)ONS(rt_r3_x)OTE(c);", "XIC(x)ONS(rt_r3_x_2)OTE(d);"}},
		{"a marker on a rung's edge coil and the rung it names, with an edge on that tag",
			rungs("XIC(x)ONS(rt_r3_x_2)OTE(c);", "XIC(a)[OSR(rt_r3_x,x) ,OTE(e) ];"),
			[]string{"RUNG r3 (* @logix verbatim text: 'XIC(x)ONS(rt_r3_x_2)OTE(c);', operands: 'x, rt_r3_x_2, c', reason: 'self-check: rung 3 comes back as XIC(x)ONS(rt_r3_x)OTE(c)' *)", "RUNG r4 (* @logix verbatim text: 'XIC(a)[OSR(rt_r3_x,x) ,OTE(e) ];', operands: 'a, rt_r3_x, x, e', reason: 'self-check: rung 4 comes back as XIC(a)[OSR(rt_r4_x,x) ,OTE(e) ]' *)"}, nil,
			[]string{"XIC(x)ONS(rt_r3_x_2)OTE(c);", "XIC(a)[OSR(rt_r3_x,x) ,OTE(e) ];"}},
		// the rung the marker names has its own edge on x, its storage
		// a person's bit the header carries: no clash, the marker stays
		{"the named rung's edge on the tag, its storage carried by its header (ONS)",
			rungs("XIC(x)ONS(s)OTE(c);", "XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(x)ONS(rt_r3_x)OTE(d);"),
			[]string{"RUNG r3 (* @logix ONS x=s *)", "RUNG r6 (* @logix edge-rung r3 *)"}, nil,
			[]string{"XIC(x)ONS(s)OTE(c);", "XIC(x)ONS(rt_r3_x)OTE(d);"}},
		{"the named rung's edge coil on the tag, its storage carried by its header (OSR)",
			rungs("XIC(a)[OSR(s,x) ,OTE(y) ];", "XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(x)ONS(rt_r3_x)OTE(d);"),
			[]string{"RUNG r3 (* @logix OSR s *)", "RUNG r6 (* @logix edge-rung r3 *)"}, nil,
			[]string{"XIC(x)ONS(rt_r3_x)OTE(d);"}},
		{"two rungs that name one rung part on other tags both keep it",
			rungs("XIC(x)ONS(rt_nested_x)OTE(c);", "XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(y)ONS(rt_nested_y)OTE(d);"),
			[]string{"RUNG r3 (* @logix edge-rung nested *)", "RUNG r6 (* @logix edge-rung nested *)"}, nil,
			[]string{"XIC(x)ONS(rt_nested_x)OTE(c);", "XIC(y)ONS(rt_nested_y)OTE(d);"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, err := l5x.Parse(miniL5X(tags, c.rungs...))
			if err != nil {
				t.Fatal(err)
			}
			p, err := Import(f, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if p.Routines != 1 || p.Complete != 1 {
				t.Fatalf("want the routine complete, got %d of %d: %v", p.Complete, p.Routines, p.Notes)
			}
			src := string(p.Files["Main.ld"])
			for _, m := range c.marked {
				if !strings.Contains(src, m) {
					t.Errorf("want %q in\n%s", m, src)
				}
			}
			for _, m := range c.unmarked {
				if !strings.Contains(src, m) {
					t.Errorf("want %q with no marker in\n%s", m, src)
				}
			}
			back, diags, err := writer.Write(src, writer.Options{Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write refused: %v %v\n%s", err, diags, src)
			}
			for _, w := range c.written {
				if !strings.Contains(string(back), w) {
					t.Errorf("want %s written:\n%s", w, back)
				}
			}
		})
	}
	// one bit the export itself gives two edges: neither rung is an edge
	// of the writer's, both stay Logix text, and the write is not refused
	p := mustImport(t, miniL5X(tags, rungs("XIC(x)ONS(rt_r3_x)OTE(c);", "XIC(a)OTE(z);", "XIC(a)OTE(z);", "XIC(x)ONS(rt_r3_x)OTE(d);")...))
	src := string(p.Files["Main.ld"])
	if strings.Contains(src, "edge-rung") || strings.Count(src, "@logix verbatim text: 'XIC(x)ONS(rt_r3_x)") != 2 {
		t.Errorf("want both rungs kept as Logix text, no marker:\n%s", src)
	}
	if _, diags, err := writer.Write(src, writer.Options{Libs: libsOf(p)}); err != nil || len(diags) > 0 {
		t.Errorf("write refused: %v %v", err, diags)
	}
}
