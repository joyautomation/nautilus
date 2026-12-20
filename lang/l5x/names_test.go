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

// A type's member takes every word but the literals: and_ is its And. Any
// other name keeps the operators as no name.
func TestLogixMemberName(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"mod_", "mod"}, {"And_", "And"}, {"not_", "not"}, {"or_", "or"}, {"xor_", "xor"},
		{"if_", "if"}, {"retain_", "retain"}, {"Speed", "Speed"}, {"Speed_", "Speed_"},
		{"true_", "true_"}, {"False_", "False_"}, // the literals stay refused
	} {
		if got := LogixMemberName(c.in); got != c.want {
			t.Errorf("LogixMemberName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, c := range []struct {
		in string
		ok bool
	}{{"mod_", false}, {"and_", false}, {"true_", true}, {"False_", true}, {"retain_", false}} {
		if _, ok := MemberOperatorName(c.in); ok != c.ok {
			t.Errorf("MemberOperatorName(%q) = %v, want %v", c.in, ok, c.ok)
		}
	}
	for _, w := range []string{"IF", "end_case", "Return", "xor", "MOD"} {
		if !ReservedWord(w) {
			t.Errorf("%s is one of the 25 words", w)
		}
	}
	for _, w := range []string{"retain", "var", "Program", "Continue", "true", "Xic", "timer"} {
		if ReservedWord(w) {
			t.Errorf("%s is a name Logix takes", w)
		}
	}
	// In text a member is the member's, whatever else the name is.
	for _, c := range []struct {
		st       bool
		in, want string
	}{
		{false, "XIC(t.mod_)GT(t.And_,1)XIC(mod_)", "XIC(t.mod)GT(t.And,1)XIC(mod_)"},
		{true, "x := t.or_ + t.not_; mod_ := 1;", "x := t.or + t.not; mod_ := 1;"},
		{false, "XIC(t.true_)", "XIC(t.true_)"},
	} {
		if got := LogixNames(c.in, c.st); got != c.want {
			t.Errorf("LogixNames(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
