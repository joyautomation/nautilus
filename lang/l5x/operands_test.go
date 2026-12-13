package l5x

import (
	"reflect"
	"testing"
)

func TestRungOperands(t *testing.T) {
	cases := []struct {
		text                  string
		tags, modules, status []string
	}{
		{text: "XIC(Run)OTE(Motor);", tags: []string{"Run", "Motor"}},
		// members are not base names; a bit of a word is a member
		{text: "XIC(T1.DN)XIO(Word.3)OTE(Pump.Cmd);", tags: []string{"T1", "Word", "Pump"}},
		// an index expression's names are operands, the element's member is not
		{text: "MOV(Arr[Idx].Val,Out[2]);", tags: []string{"Arr", "Idx", "Out"}},
		// a CPT/CMP expression: names yes, functions, keywords and numbers no
		{text: "CPT(Dest,ABS(A) + B * 1.5e-3 MOD 16#FF AND NOT C)CMP(X > 2.5);", tags: []string{"Dest", "A", "B", "C", "X"}},
		// a timer with unset operands, repeated names once, folded
		{text: "TON(T1,?,?)XIC(t1.DN)OTE(Done);", tags: []string{"T1", "Done"}},
		// rack points and status flags are not tags
		{text: "XIC(Local:1:I.Data.3)XIC(S:FS)OTE(Local:2:O.Data[0].1);", modules: []string{"Local:1:I.Data.3", "Local:2:O.Data[0].1"}, status: []string{"S:FS"}},
		// a routine, a label, a GSV class and attribute are not tags
		{text: "JSR(Sub,1,In1,Out1)JMP(Skip)GSV(WallClockTime,,LocalDateTime,Clock[0]);", tags: []string{"In1", "Out1", "Clock"}},
		// a string literal's words are not names
		{text: "MOV('Not A Tag',S1);", tags: []string{"S1"}},
		{text: "COP(Src[0],Dst[0],10);", tags: []string{"Src", "Dst"}},
		{text: "NOP();"},
	}
	for _, c := range cases {
		got, err := RungOperands(c.text)
		if err != nil {
			t.Fatalf("%s: %v", c.text, err)
		}
		if !reflect.DeepEqual(got.Tags, c.tags) || !reflect.DeepEqual(got.Modules, c.modules) || !reflect.DeepEqual(got.Status, c.status) {
			t.Errorf("%s:\n got tags %q modules %q status %q\nwant tags %q modules %q status %q", c.text, got.Tags, got.Modules, got.Status, c.tags, c.modules, c.status)
		}
	}
	if _, err := RungOperands("XIC(A"); err == nil {
		t.Error("an unparsable rung must be an error")
	}
}

func TestSameNames(t *testing.T) {
	if !SameNames([]string{"Src", "dst", "Src"}, []string{"DST", " src"}) {
		t.Error("folded sets with repeats must match")
	}
	if SameNames([]string{"A", "B"}, []string{"A"}) || SameNames([]string{"A"}, []string{"B"}) {
		t.Error("different sets must not match")
	}
}
