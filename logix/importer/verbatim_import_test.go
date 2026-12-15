package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ld"
)

var rungHeaderRe = regexp.MustCompile(`(?m)^\s*RUNG \w+ \(\* (.*) \*\)$`)

// refusedAs reports whether src holds a rung the import did not carry as
// nautilus logic, with a reason that starts with prefix: kept as Logix
// text (a @logix verbatim rung) or, when it could not be, as a comment.
func refusedAs(src, prefix string) bool {
	if strings.Contains(src, "// not imported ("+prefix) {
		return true
	}
	for _, v := range keptRungs(src) {
		if strings.HasPrefix(v.Reason, prefix) {
			return true
		}
	}
	return false
}

// keptRungs are the rungs of src kept as Logix text.
func keptRungs(src string) []ld.Verbatim {
	var out []ld.Verbatim
	for _, m := range rungHeaderRe.FindAllStringSubmatch(src, -1) {
		if v, ok, err := ld.ParseVerbatim(m[1]); ok && err == nil {
			out = append(out, v)
		}
	}
	return out
}

// A rung the import refuses is kept as its Logix text when every tag it
// names is a declared nautilus variable, and is a comment, as before, when
// one is not: a rack point named directly (a write the analysis would not
// see), a tag not in scope, a timer, counter or MSG instance (its preset
// and state live in the block call). A kept rung is carried: counted in
// the header, its pragma read back as written.
func TestImportKeepsRefusedRungAsLogixText(t *testing.T) {
	tags := []string{"a:BOOL", "f:BOOL", "y:BOOL", "s:BOOL", "n:DINT", "m:DINT", "t:TIMER=1500"}
	for _, c := range []struct {
		name, rung string
		kept       bool
		why        string // in the kept rung's reason, or the comment's
	}{
		// (an edge coil with a coil after it still splits the rung; a
		// coil mid-rung alone no longer does)
		{"kept", "ADD(n,1,n)OSR(s,f)OTE(y);", true, "split-prefix: the condition ahead of a mid-rung output holds ADD(n,1,n)"},
		{"rack point", "ADD(n,1,n)TON(t,?,?)XIC(Local:1:I.Data.3)OTE(y);", false, "not kept as Logix text: it names rack point Local:1:I.Data.3"},
		{"not in scope", "ADD(n,1,n)OTL(f)MOVE(66,zz);", false, "(undefined: tag zz is not in scope): "},
		{"timer instance", "ADD(n,1,n)TON(t,?,?)MOVE(1,m);", false, "not kept as Logix text: t is a TIMER instance"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rung))
			src := string(p.Files["Main.ld"])
			kept := keptRungs(src)
			if !c.kept {
				if len(kept) != 0 || !strings.Contains(src, "// not imported (") || !strings.Contains(src, c.why) || !strings.Contains(src, "0 of 1 rungs carried") {
					t.Errorf("want a comment saying %q:\n%s", c.why, src)
				}
				return
			}
			if len(kept) != 1 || kept[0].Text != c.rung || strings.Join(kept[0].Operands, ", ") != "n, s, f, y" || !strings.HasPrefix(kept[0].Reason, c.why) {
				t.Fatalf("kept %+v, want the rung's text with its operands:\n%s", kept, src)
			}
			if !strings.Contains(src, "1 of its rungs is kept as Logix text") || strings.Contains(src, "not imported") || strings.Contains(src, "NOT deployable") {
				t.Errorf("the header does not count it carried:\n%s", src)
			}
			if back, ok, err := ld.ParseVerbatim(kept[0].Pragma()); !ok || err != nil || back.Text != kept[0].Text || back.Reason != kept[0].Reason || strings.Join(back.Operands, ",") != strings.Join(kept[0].Operands, ",") {
				t.Errorf("the pragma does not read back as written: %+v %v %v", back, ok, err)
			}
			if p.Verbatim != 1 {
				t.Errorf("Verbatim = %d, want 1", p.Verbatim)
			}
		})
	}
}
