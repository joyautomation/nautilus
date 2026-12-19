package l5x

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/st"
)

// LogixName is Ident's inverse for every word of the language, in any case,
// but the operators and literals, which no Logix name is.
func TestLogixNameIsTheInverseOfIdent(t *testing.T) {
	for _, kw := range st.KeywordNames() {
		for _, n := range []string{kw, strings.ToLower(kw), kw[:1] + strings.ToLower(kw[1:])} {
			id := Ident(n)
			if id != n+"_" {
				t.Fatalf("Ident(%s) = %s", n, id)
			}
			word, operator := OperatorName(id)
			if want := notLogixNames[kw]; operator != want || want && word != kw {
				t.Errorf("OperatorName(%s) = %q, %v", id, word, operator)
			}
			if operator {
				if got := LogixName(id); got != id {
					t.Errorf("LogixName(%s) = %s: an operator is no Logix name", id, got)
				}
				continue
			}
			if got := LogixName(id); got != n {
				t.Errorf("LogixName(%s) = %s, want %s", id, got, n)
			}
			if got := Ident(LogixName(id)); got != id {
				t.Errorf("Ident(LogixName(%s)) = %s", id, got)
			}
			if got := LogixName(n); got != n {
				t.Errorf("LogixName(%s) = %s: a name already the controller's stays", n, got)
			}
		}
	}
	for _, n := range []string{"", "_", "Speed", "Speed_", "Retain__", "_Retain_", "Line_Retain_", "Time_", "Retain"} {
		if got := LogixName(n); got != n {
			t.Errorf("LogixName(%q) = %q, want it unchanged", n, got)
		}
	}
}

func TestLogixNamesInText(t *testing.T) {
	for _, c := range []struct {
		st        bool
		in, wants string
	}{
		{false, "XIC(retain_.of_[3].to_)OTE(Out_.exit_)", "XIC(retain.of[3].to)OTE(Out_.exit)"},
		{false, "Retain_(inst,var_,m1.retain)", "Retain(inst,var,m1.retain)"},
		{false, "[XIC(a) ,XIO(type_) ]MOVE(16#00FF_,x)", "[XIC(a) ,XIO(type) ]MOVE(16#00FF_,x)"},
		{false, "CONCAT('retain_ it',retain_,d)", "CONCAT('retain_ it',retain,d)"},
		{false, "MOVE('a$'b retain_ c$$',retain_)", "MOVE('a$'b retain_ c$$',retain)"},
		{false, "XIC(mod_)OTE(true_)", "XIC(mod_)OTE(true_)"},
		{true, "retain_ := m.of_; // retain_ here\n(* of_ (* to_ *) by_ *) s := 'to_$' by_'; exit_ := 1;", "retain := m.of; // retain_ here\n(* of_ (* to_ *) by_ *) s := 'to_$' by_'; exit := 1;"},
	} {
		if got := LogixNames(c.in, c.st); got != c.wants {
			t.Errorf("LogixNames(%q)\n got %q\nwant %q", c.in, got, c.wants)
		}
	}
}
