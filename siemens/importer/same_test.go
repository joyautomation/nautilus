package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/siemens/scl"
)

const sameDecl = `   VAR
      n : INT;
      m : INT;
      d : DINT;
      u : UINT;
      l : LINT;
      r : REAL;
      w : WORD;
      b : BOOL;
      txt : STRING[20];
      t : TON_TIME;
      naut_t_last : Struct
         Q : Bool;
         ET : Time;
      END_STRUCT;
      naut_fault : "naut_Fault";
      mine : "naut_Fault";
   END_VAR
`

func sclBlock(t *testing.T, code string) *scl.Block {
	t.Helper()
	b, err := scl.ReadSource([]byte("FUNCTION_BLOCK \"naut_X\"\n{ S7_Optimized_Access := 'TRUE' }\nVERSION : 0.1\n" + sameDecl + "\nBEGIN\n" + code + "\nEND_FUNCTION_BLOCK\n"))
	if err != nil {
		t.Fatalf("%v\n%s", err, code)
	}
	return b
}

const (
	callT   = "#t(IN := #b, PT := T#1s, Q => #naut_t_last.Q, ET => #naut_t_last.ET);\n"
	readT   = "IF #t.Q THEN #n := 1; END_IF;"
	readL   = "IF #naut_t_last.Q THEN #n := 1; END_IF;"
	wrapINT = "LINT_TO_INT((((%) + LINT#32768) MOD LINT#65536 + LINT#65536) MOD LINT#65536 - LINT#32768)"
)

func wrapped(v string) string { return strings.Replace(wrapINT, "%", v, 1) }

// TestSame: what the proof of a pull takes for one program, and what it must
// not. Each "" is a program that does something else.
func TestSame(t *testing.T) {
	const equal = "equal"
	for _, tc := range []struct{ name, cpu, ours, want string }{
		{"the same", "#n := #m;", "#n := #m;", equal},
		{"parentheses that say nothing", "#b := (#n > 1) AND ((#m < 2));", "#b := #n > 1 AND #m < 2;", equal},
		{"&", "#b := #b & #b;", "#b := #b AND #b;", equal},
		{"case of a name", "#N := #M;", "#n := #m;", equal},
		{"empty statements", ";#n := #m;;", "#n := #m;", equal},
		{"an empty ELSE", "IF #b THEN #n := 1; ELSE ; END_IF;", "IF #b THEN #n := 1; END_IF;", equal},
		{"one duration", "#t(IN := #b, PT := T#1m30s);", "#t(IN := #b, PT := T#90s);", equal},
		{"one number", "#r := 1.50; #n := 1_000;", "#r := 1.5; #n := 1000;", equal},
		{"labels in another order", "CASE #n OF 1..3, 5: #m := 1; END_CASE;", "CASE #n OF 5, 1..3: #m := 1; END_CASE;", equal},
		{"a comment", "#n := #m; // hi", "#n := #m;", formComment},
		{"+=", "#r += 1.5;", "#r := #r + 1.5;", formAssign},
		{"-= of a sum", "#r -= #r + 1.0;", "#r := #r - (#r + 1.0);", formAssign},
		{"plain +", "#n := #n + 1;", "#n := " + wrapped("INT_TO_LINT(#n) + 1") + ";", formArith},
		{"plain + - *", "#n := (#n - #m) * 3 + -#m;", "#n := " + wrapped("(INT_TO_LINT(#n) - INT_TO_LINT(#m)) * 3 + -INT_TO_LINT(#m)") + ";", formArith},
		{"plain unsigned", "#u := #u - 1;", "#u := LINT_TO_UINT(((UINT_TO_LINT(#u) - 1) MOD LINT#65536 + LINT#65536) MOD LINT#65536);", formArith},
		{"a timer below its call", callT + readT, callT + readL, formTimer},
		{"our fault record's line", "#naut_fault.line := 12;", "#naut_fault.line := 14;", equal},

		{"grouping", "#r := #r - (#r - 1.0);", "#r := #r - #r - 1.0;", ""},
		{"-= without its grouping", "#r -= #r + 1.0;", "#r := #r - #r + 1.0;", ""},
		{"NOT before =", "#b := NOT #b = #b;", "#b := NOT (#b = #b);", ""},
		{"a number and a bit string", "#w := 15;", "#w := 16#0F;", ""},
		{"a number TIA rounds", "#r := 0.09999999999999999999;", "#r := 0.1;", ""},
		{"arguments swapped", "#n := LIMIT(MN := 1, IN := #m, MX := 9);", "#n := LIMIT(MN := 9, IN := #m, MX := 1);", ""},
		{"an argument by another name", "#n := SEL(G := #b, IN0 := #n, IN1 := #m);", "#n := SEL(G := #b, IN1 := #n, IN0 := #m);", ""},
		{"positions swapped", "#r := FOO(#r, 1.0);", "#r := FOO(1.0, #r);", ""},
		{"a timer's argument", "#t(IN := #b, PT := T#1s);", "#t(IN := NOT #b, PT := T#1s);", ""},
		{"text", "#txt := 'a';", "#txt := 'A';", ""},
		{"a duration", "#t(IN := #b, PT := T#1m);", "#t(IN := #b, PT := T#1ms);", ""},
		{"order", "#n := 1; #m := 2;", "#m := 2; #n := 1;", ""},
		{"an ELSE that does something", "IF #b THEN #n := 1; ELSE #n := 2; END_IF;", "IF #b THEN #n := 1; END_IF;", ""},
		{"a statement in another arm", "IF #b THEN #n := 1; #m := 1; ELSE #n := 2; END_IF;", "IF #b THEN #n := 1; ELSE #m := 1; #n := 2; END_IF;", ""},
		{"a statement after instead of inside", "IF #b THEN #n := 1; END_IF; #m := 1;", "IF #b THEN #n := 1; #m := 1; END_IF;", ""},
		{"another selector", "CASE #n OF 1: #b := TRUE; END_CASE;", "CASE #m OF 1: #b := TRUE; END_CASE;", ""},
		{"another condition", "IF #n > 1 THEN #b := TRUE; END_IF;", "IF #n >= 1 THEN #b := TRUE; END_IF;", ""},
		{"CASE labels", "CASE #n OF 1, 2: #m := 1; END_CASE;", "CASE #n OF 1..2: #m := 1; END_CASE;", ""},

		{"arms in another order", "CASE #n OF 1: #m := 1; 1..2: #m := 2; END_CASE;", "CASE #n OF 1..2: #m := 2; 1: #m := 1; END_CASE;", ""},

		{"plain /", "#n := #n / 2;", "#n := " + wrapped("INT_TO_LINT(#n) / 2") + ";", ""},
		{"plain MOD", "#n := #n MOD 2;", "#n := " + wrapped("INT_TO_LINT(#n) MOD 2") + ";", ""},
		{"/ inside +", "#n := #n / 2 + 1;", "#n := " + wrapped("INT_TO_LINT(#n) / 2 + 1") + ";", ""},
		{"a wider operand", "#n := #d + 1;", "#n := " + wrapped("DINT_TO_LINT(#d) + 1") + ";", ""},
		{"narrow sum into a wide target", "#d := #n + #m;", "#d := LINT_TO_DINT((((INT_TO_LINT(#n) + INT_TO_LINT(#m)) + LINT#2147483648) MOD LINT#4294967296 + LINT#4294967296) MOD LINT#4294967296 - LINT#2147483648);", ""},
		{"narrow sum into LINT", "#l := #n + #m;", "#l := INT_TO_LINT(#n) + INT_TO_LINT(#m);", ""},
		{"a comparison of a sum", "#b := #n + 1 > #m;", "#b := INT_TO_LINT(#n) + 1 > INT_TO_LINT(#m);", ""},
		{"a constant the type does not hold", "#n := #n + 40000;", "#n := " + wrapped("INT_TO_LINT(#n) + 40000") + ";", ""},
		{"a typed constant", "#n := #n + DINT#1;", "#n := " + wrapped("INT_TO_LINT(#n) + DINT#1") + ";", ""},
		{"other plain arithmetic", "#n := #n - 1;", "#n := " + wrapped("INT_TO_LINT(#n) + 1") + ";", ""},
		{"minus unsigned", "#u := #u + -#u;", "#u := LINT_TO_UINT(((UINT_TO_LINT(#u) + -UINT_TO_LINT(#u)) MOD LINT#65536 + LINT#65536) MOD LINT#65536);", ""},
		{"a wrap someone changed", "#n := " + strings.Replace(wrapped("INT_TO_LINT(#n) + 1"), "LINT#32768)", "LINT#32767)", 1) + ";", "#n := " + wrapped("INT_TO_LINT(#n) + 1") + ";", ""},
		{"no wrap around a conversion", "#n := LINT_TO_INT(INT_TO_LINT(#n) + 1);", "#n := " + wrapped("INT_TO_LINT(#n) + 1") + ";", ""},

		{"a timer above its call", readT + callT, readL + callT, ""},
		{"a timer called now and then", "IF #b THEN " + callT + " END_IF;" + readT, "IF #b THEN " + callT + " END_IF;" + readL, ""},
		{"a timer called with EN", strings.Replace(callT, "IN", "EN := #b, IN", 1) + readT, strings.Replace(callT, "IN", "EN := #b, IN", 1) + readL, ""},
		{"a timer in its own call", strings.Replace(callT, ":= #b", ":= NOT #t.Q", 1), strings.Replace(callT, ":= #b", ":= NOT #naut_t_last.Q", 1), ""},
		{"a timer with another touch", callT + "#t.PT := T#2s;" + readT, callT + "#t.PT := T#2s;" + readL, ""},
		{"a timer reset", callT + "RESET_TIMER(#t);" + readT, callT + "RESET_TIMER(#t);" + readL, ""},
		{"a latch someone writes", callT + "#naut_t_last.Q := TRUE;" + readT, callT + "#naut_t_last.Q := TRUE;" + readL, ""},
		{"a timer whose latch is not bound", "#t(IN := #b, PT := T#1s);" + readT, "#t(IN := #b, PT := T#1s);" + readL, ""},
		{"a line in another record", "#mine.line := 12;", "#mine.line := 14;", ""},
		{"another fault field", "#naut_fault.faulted := TRUE;", "#naut_fault.faulted := FALSE;", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			notes, stop := Same(sclBlock(t, tc.cpu), sclBlock(t, tc.ours), "naut_")
			switch {
			case tc.want == "":
				if stop == nil {
					t.Errorf("taken for the same: %v", notes)
				}
			case stop != nil:
				t.Errorf("not the same: %v", stop)
			case tc.want == equal:
				if len(notes) > 0 {
					t.Errorf("notes %v", notes)
				}
			case len(notes) != 1 || notes[0].Form != tc.want:
				t.Errorf("notes %v, want %q", notes, tc.want)
			}
		})
	}
}

// TestSameDeclarations: what is outside the code counts.
func TestSameDeclarations(t *testing.T) {
	a, b := sclBlock(t, "#n := 1;"), sclBlock(t, "#n := 1;")
	b.Sections[0].Members[0].Type = "DINT"
	if _, stop := Same(a, b, "naut_"); stop == nil || !strings.Contains(stop.Why, "type of n") {
		t.Errorf("got %v", stop)
	}
}

// TestSum: a hash of the program, not of its layout, comments or ST lines.
func TestSum(t *testing.T) {
	sum := func(code string) string { return Sum(sclBlock(t, code), "naut_") }
	base := sum("IF #b THEN #n := 1; END_IF; #m := 2; #naut_fault.line := 4;")
	if got := sum("// a\nIF #b THEN\n\n#n := 1; END_IF;\n#m := 2; #naut_fault.line := 9;"); got != base {
		t.Error("layout, a comment or a fault's line counts")
	}
	for _, code := range []string{
		"IF #b THEN #n := 1; #m := 2; END_IF; #naut_fault.line := 4;",
		"IF #b THEN #n := 2; END_IF; #m := 2; #naut_fault.line := 4;",
		"IF #b THEN #n := 1; ELSE #m := 2; END_IF; #naut_fault.line := 4;",
		"IF NOT #b THEN #n := 1; END_IF; #m := 2; #naut_fault.line := 4;",
		"IF #b THEN #n := 1; END_IF; #m := 2;",
	} {
		if sum(code) == base {
			t.Errorf("no other sum: %s", code)
		}
	}
	other := sclBlock(t, "IF #b THEN #n := 1; END_IF; #m := 2; #naut_fault.line := 4;")
	other.Sections[0].Members[0].Retain = true
	if Sum(other, "naut_") == base {
		t.Error("a declaration does not count")
	}
}

// TestAsTIAReads: a source without a byte order mark is Windows-1252 to TIA.
func TestAsTIAReads(t *testing.T) {
	if got := string(AsTIAReads([]byte("±0 –"))); got != "Â±0 â€“" {
		t.Errorf("got %q", got)
	}
}
