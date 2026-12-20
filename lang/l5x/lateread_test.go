package l5x

import (
	"strings"
	"testing"
)

// NamesTag finds a tag by any road: a member, bit or element of it, the
// whole structure it sits in, an element of its array at an index a tag
// gives (in doubt the same), a tag its index or the operand's index names,
// an alias either way, in any case. Another member, bit or literal element
// of the same tag is other storage. Counting writes, it takes a coil's
// tag, a box's destination and a call's operands but its inputs, never a
// pure read nor an index.
func TestNamesTag(t *testing.T) {
	alias := func(b string) string {
		return map[string]string{"cnta": "Cnt", "sa": "S.a", "sab": "SA", "ca": "c", "wd0": "Wd.0"}[b]
	}
	for _, c := range []struct {
		rung, target string
		writes       bool
		want         string // the instruction found, "" for none
	}{
		{"GT(Cnt,1)", "Cnt", false, "GT(Cnt,1)"},
		{"GT(cnt,1)", "CNT", false, "GT(cnt,1)"},
		{"GT(CntA,1)", "Cnt", false, "GT(CntA,1)"},
		{"GT(Cnt,1)", "CntA", false, "GT(Cnt,1)"},
		{"XIC(S.Flag)", "S.Level", false, ""},
		{"GT(S.a,1)", "S", false, "GT(S.a,1)"},
		{"GT(S.b,1)", "SA", false, ""},
		{"GT(S.a.x,1)", "SAB", false, "GT(S.a.x,1)"},
		{"COP(S,D,1)", "SA", false, "COP(S,D,1)"},
		{"XIC(Wd.1)", "Wd.0", false, ""},
		{"XIC(Wd.1)", "Wd0", false, ""},
		{"XIC(Wd.0)", "Wd0", false, "XIC(Wd.0)"},
		{"XIC(Wd)", "Wd.0", false, "XIC(Wd)"},
		{"GT(Arr[1],1)", "Arr[i]", false, "GT(Arr[1],1)"},
		{"GT(Arr[1].x,1)", "Arr[1]", false, "GT(Arr[1].x,1)"},
		{"GT(Arr[1].x,1)", "Arr[1].y", false, ""},
		{"GT(Arr[ 1 ],1)", "Arr[1]", false, "GT(Arr[ 1 ],1)"},
		{"GT(Arr[1,2],1)", "Arr[1,3]", false, ""},
		{"GT(Arr[01],1)", "Arr[1]", false, "GT(Arr[01],1)"},
		{"GT(Arr[01],1)", "Arr[2]", false, ""},
		{"GT(Arr[0, 01],1)", "Arr[0,1]", false, "GT(Arr[0, 01],1)"},
		{"GT(Arr[16#1],1)", "Arr[2]", false, "GT(Arr[16#1],1)"},
		{"XIC(Wd.00)", "Wd.0", false, "XIC(Wd.00)"},
		{"GT(Arr[1,],1)", "Arr[1,2]", false, "GT(Arr[1,],1)"},
		{"XIC(Wd.01)", "Wd.0", false, ""},
		{"GT(Arr[CA],1)", "C", false, "GT(Arr[CA],1)"},
		{"XIC(S.Flag)", "S", false, "XIC(S.Flag)"},
		{"COP(S,D,1)", "S.Level", false, "COP(S,D,1)"},
		{"GT(Arr[2],1)", "Arr[1]", false, ""},
		{"GT(Arr[i],1)", "i", false, "GT(Arr[i],1)"},
		{"MOVE(1,i)", "Arr[i]", false, "MOVE(1,i)"},
		{"XIC(Flags.3)", "Flags", false, "XIC(Flags.3)"},
		{"XIC(A)OTE(Y)", "Cnt", false, ""},
		{"GT(S.Cnt,1)", "Cnt", false, ""},
		{"GT(Cnt,1)", "Cnt", true, ""},
		{"XIC(Cnt)OTE(Y)", "Cnt", true, ""},
		{"OTE(Cnt)", "Cnt", true, "OTE(Cnt)"},
		{"MOVE(Cnt,D)", "Cnt", true, ""},
		{"MOVE(5,Cnt)", "Cnt", true, "MOVE(5,Cnt)"},
		{"MOVE(5,Arr[Cnt])", "Cnt", true, ""},
		{"MOVE(5,S.b)", "SA", true, ""},
		{"MOVE(5,S)", "SA", true, "MOVE(5,S)"},
		{"ADD(Cnt,1,Cnt)", "Cnt", true, "ADD(Cnt,1,Cnt)"},
		{"Tally(q,Cnt,R)", "Cnt", true, ""},
		{"Tally(q,R,Cnt)", "Cnt", true, "Tally(q,R,Cnt)"},
		{"Tally(Cnt,R,D)", "Cnt.N", true, "Tally(Cnt,R,D)"},
		{"Other(q,Cnt)", "Cnt", true, "Other(q,Cnt)"},
		{"[XIC(A) ,MOVE(5,CntA) ]", "Cnt", true, "MOVE(5,CntA)"},
	} {
		terms, err := ParseRung(c.rung + ";")
		if err != nil {
			t.Fatal(err)
		}
		var stores func(*Instr) []string
		if c.writes {
			stores = func(in *Instr) []string {
				if in.Mnemonic == "Tally" {
					return CallStores(in, []string{"Input", "Output"})
				}
				return Written(in)
			}
		}
		got := ""
		if in := NamesTag(Instrs(terms), c.target, alias, stores); in != nil {
			got = in.String()
		}
		if got != c.want {
			t.Errorf("NamesTag(%s, %s, writes %v) = %q, want %q", c.rung, c.target, c.writes, got, c.want)
		}
	}
	if got := strings.Join(OperandTags("Level[i].Hi[J]"), " "); got != "level i j" {
		t.Errorf("OperandTags = %q", got)
	}
}
