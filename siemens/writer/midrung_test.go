package writer

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// A ladder coil mid-rung or in a branch leg passes its power on (lang/ld,
// decision #80). The Siemens writer writes SCL from the same lowering the
// nautilus runtime runs, so it carries such a rung; these run the written
// SCL, statement by statement, over the truth tables lang/ld's runtime
// tests check (lang/ld/midrung_test.go).

// sclVM runs the boolean subset of SCL the writer emits for these rungs:
// assignments of NOT/AND/OR/parenthesised expressions over #variables,
// and R_TRIG / F_TRIG calls.
type sclVM struct {
	t     *testing.T
	stmts []string
	temps []string
	vals  map[string]bool
	prev  map[string]bool // an edge instance's last CLK
	kind  map[string]string
}

var (
	sclVarRe  = regexp.MustCompile(`^\s*("?[A-Za-z_][A-Za-z0-9_]*"?)\s*:\s*([A-Za-z_]+)\s*;`)
	sclCallRe = regexp.MustCompile(`^#([A-Za-z_][A-Za-z0-9_]*)\(CLK := (.*)\)$`)
	sclSetRe  = regexp.MustCompile(`^#("?[A-Za-z_][A-Za-z0-9_]*"?) := (.*)$`)
)

func newSCLVM(t *testing.T, scl string) *sclVM {
	t.Helper()
	vm := &sclVM{t: t, vals: map[string]bool{}, prev: map[string]bool{}, kind: map[string]string{}}
	body := scl[strings.Index(scl, "\nBEGIN")+len("\nBEGIN"):]
	body = body[:strings.Index(body, "END_FUNCTION_BLOCK")]
	for _, s := range strings.Split(body, ";") {
		if s = strings.TrimSpace(s); s != "" {
			vm.stmts = append(vm.stmts, s)
		}
	}
	temp := false
	for _, l := range strings.Split(scl[:strings.Index(scl, "\nBEGIN")], "\n") {
		switch strings.TrimSpace(l) {
		case "VAR_TEMP":
			temp = true
			continue
		case "END_VAR":
			temp = false
			continue
		}
		if m := sclVarRe.FindStringSubmatch(l); m != nil {
			name := strings.Trim(m[1], `"`)
			if temp {
				vm.temps = append(vm.temps, name)
			}
			if m[2] == "R_TRIG" || m[2] == "F_TRIG" {
				vm.kind[name] = m[2]
			}
		}
	}
	return vm
}

// scan runs the block once. A temp holds whatever was on the stack: TRUE
// here, so a read before the block's own write would show.
func (vm *sclVM) scan() {
	for _, n := range vm.temps {
		vm.vals[n] = true
	}
	for _, s := range vm.stmts {
		if m := sclCallRe.FindStringSubmatch(s); m != nil {
			clk := vm.eval(m[2])
			p := vm.prev[m[1]]
			switch vm.kind[m[1]] {
			case "R_TRIG":
				vm.vals[m[1]+".Q"] = clk && !p
			case "F_TRIG":
				vm.vals[m[1]+".Q"] = !clk && p
			default:
				vm.t.Fatalf("call of %s, not an edge instance", m[1])
			}
			vm.prev[m[1]] = clk
			continue
		}
		m := sclSetRe.FindStringSubmatch(s)
		if m == nil {
			vm.t.Fatalf("statement outside the test's SCL subset: %q", s)
		}
		vm.vals[strings.Trim(m[1], `"`)] = vm.eval(m[2])
	}
}

func (vm *sclVM) eval(expr string) bool {
	toks := regexp.MustCompile(`#"[^"]+"|#[A-Za-z_][A-Za-z0-9_]*(?:\.Q)?|\(|\)|[A-Za-z_]+`).FindAllString(expr, -1)
	if strings.Join(toks, "") != strings.ReplaceAll(expr, " ", "") {
		vm.t.Fatalf("expression outside the test's SCL subset: %q", expr)
	}
	pos := 0
	var or, and, unary func() bool
	unary = func() bool {
		tok := toks[pos]
		pos++
		switch {
		case tok == "NOT":
			return !unary()
		case tok == "(":
			v := or()
			pos++ // )
			return v
		case tok == "TRUE":
			return true
		case tok == "FALSE":
			return false
		case strings.HasPrefix(tok, "#"):
			return vm.vals[strings.Trim(tok[1:], `"`)]
		}
		vm.t.Fatalf("unexpected %q in %q", tok, expr)
		return false
	}
	and = func() bool {
		v := unary()
		for pos < len(toks) && toks[pos] == "AND" {
			pos++
			r := unary()
			v = v && r
		}
		return v
	}
	or = func() bool {
		v := and()
		for pos < len(toks) && toks[pos] == "OR" {
			pos++
			r := and()
			v = v || r
		}
		return v
	}
	v := or()
	if pos != len(toks) {
		vm.t.Fatalf("trailing %v in %q", toks[pos:], expr)
	}
	return v
}

func midrungSCL(t *testing.T, rung string, names ...string) string {
	t.Helper()
	var vars strings.Builder
	for _, n := range names {
		fmt.Fprintf(&vars, "%s : BOOL; ", n)
	}
	src := "PROGRAM P\nVAR " + vars.String() + "END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "P.ld", Source: src}}, BlockPrefix: "naut_"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%s: %v %v", rung, err, diags)
	}
	return string(out.Files[0].Data)
}

func TestMidRungCoilTruthTablesInSCL(t *testing.T) {
	type tc struct {
		rung      string
		ins, outs []string
		want      func(in, before []bool) []bool
	}
	cases := []tc{
		{"A ( X ) B ( Y )", []string{"A", "B"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
			return []bool{in[0], in[0] && in[1]}
		}},
		// the coil's own tag read later on the same rung
		{"A ( X ) X ( Y )", []string{"A"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
			return []bool{in[0], in[0]}
		}},
		// store-power: an NC contact on the coil's own tag after it
		{"/X ( X ) /X ( Y ) ( Z )", nil, []string{"X", "Y", "Z"}, func(_, b []bool) []bool {
			p := !b[0]
			return []bool{p, p && !p, p && !p}
		}},
		{"A ( X ) B ( X ) X ( Y )", []string{"A", "B"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
			x := in[0] && in[1]
			return []bool{x, x}
		}},
		// OTL / OTU mid-rung
		{"A ( S X ) B ( R X ) /X ( Y )", []string{"A", "B"}, []string{"X", "Y"}, func(in, b []bool) []bool {
			x := b[0] || in[0]
			x = x && !(in[0] && in[1])
			return []bool{x, in[0] && in[1] && !x}
		}},
		// coils in legs
		{"A [ B ( X ) | C ( Y ) ] D ( Z )", []string{"A", "B", "C", "D"}, []string{"X", "Y", "Z"}, func(in, _ []bool) []bool {
			a, b, c, d := in[0], in[1], in[2], in[3]
			return []bool{a && b, a && c, a && (b || c) && d}
		}},
		{"A [ ( X ) | C ] D ( Z )", []string{"A", "C", "D"}, []string{"X", "Z"}, func(in, _ []bool) []bool {
			return []bool{in[0], in[0] && in[2]}
		}},
		{"A [ B ( X ) | C ( Y ) ]", []string{"A", "B", "C"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
			return []bool{in[0] && in[1], in[0] && in[2]}
		}},
		{"[ X | A ( X ) ] ( Y )", []string{"A"}, []string{"X", "Y"}, func(in, b []bool) []bool {
			return []bool{in[0], b[0] || in[0]}
		}},
		// nested depth
		{"A [ B [ C ( X ) | ( Y ) ] ( W ) | E ] ( Z )", []string{"A", "B", "C", "E"}, []string{"X", "Y", "W", "Z"}, func(in, _ []bool) []bool {
			a, b, c, e := in[0], in[1], in[2], in[3]
			return []bool{a && b && c, a && b, a && b, a && (b || e)}
		}},
		{"X [ A | [ A | /A ( X ) ] ( Y ) ] ( Z )", []string{"A"}, []string{"X", "Y", "Z"}, func(in, b []bool) []bool {
			a, x0 := in[0], b[0]
			return []bool{x0 && !a, x0, x0}
		}},
	}
	for _, c := range cases {
		scl := midrungSCL(t, c.rung, append(append([]string{}, c.ins...), c.outs...)...)
		n := len(c.ins) + len(c.outs)
		for m := 0; m < 1<<n; m++ {
			vm := newSCLVM(t, scl)
			v := make([]bool, n)
			for i := range v {
				v[i] = m&(1<<i) != 0
			}
			names := append(append([]string{}, c.ins...), c.outs...)
			for i, name := range names {
				vm.vals[name] = v[i]
			}
			vm.scan()
			got := make([]bool, len(c.outs))
			for i, o := range c.outs {
				got[i] = vm.vals[o]
			}
			if w := c.want(v[:len(c.ins)], v[len(c.ins):]); fmt.Sprint(got) != fmt.Sprint(w) {
				t.Fatalf("%s: %v=%v, %v before=%v: got %v, want %v\n%s", c.rung, c.ins, v[:len(c.ins)], c.outs, v[len(c.ins):], got, w, scl)
			}
		}
	}
}

// Edge coils mid-rung: the one-shot sees the power that reached the coil,
// what follows sees that power, and the one-shot's memory is a static of
// the block (it must survive the scan), while the stored power is a temp.
func TestMidRungEdgeCoilsInSCL(t *testing.T) {
	scl := midrungSCL(t, "A ( P X ) ( N F ) B ( Y ) ( Z )", "A", "B", "X", "F", "Y", "Z")
	statics := declSection(scl, "VAR")
	if !strings.Contains(statics, "rt_r_X : R_TRIG;") || !strings.Contains(statics, "ft_r_F : F_TRIG;") {
		t.Fatalf("the edge instances must be statics:\n%s", scl)
	}
	vm := newSCLVM(t, scl)
	steps := []struct{ a, b, x, f, y, z bool }{
		{false, true, false, false, false, false},
		{true, true, true, false, true, true},
		{true, true, false, false, true, true},
		{true, false, false, false, false, false},
		{false, false, false, true, false, false},
		{false, false, false, false, false, false},
	}
	for i, s := range steps {
		vm.vals["A"], vm.vals["B"] = s.a, s.b
		vm.scan()
		got := []bool{vm.vals["X"], vm.vals["F"], vm.vals["Y"], vm.vals["Z"]}
		if w := []bool{s.x, s.f, s.y, s.z}; fmt.Sprint(got) != fmt.Sprint(w) {
			t.Fatalf("step %d: X F Y Z = %v, want %v\n%s", i, got, w, scl)
		}
	}
	// A rising-edge contact on the tag a rising-edge coil wrote: its own
	// instance, also a static.
	scl = midrungSCL(t, "A ( P X ) +X ( Y )", "A", "X", "Y")
	if s := declSection(scl, "VAR"); !strings.Contains(s, "rt_r_X : R_TRIG;") || !strings.Contains(s, "rt_r_X_2 : R_TRIG;") {
		t.Fatalf("want two static R_TRIGs:\n%s", scl)
	}
}

// The stored power is a temp of the block (VAR_TEMP), never a static and
// so never a member of the instance DB, and a user variable cannot take
// its name: the rung is refused, naming it.
func TestStoredPowerIsATempAndItsNameIsTaken(t *testing.T) {
	scl := midrungSCL(t, "/X ( X ) /X ( Y )", "X", "Y")
	if !strings.Contains(declSection(scl, "VAR_TEMP"), `"r__p1" : BOOL;`) || strings.Contains(declSection(scl, "VAR"), "r__p1") {
		t.Fatalf("want r__p1 in VAR_TEMP only:\n%s", scl)
	}
	src := "PROGRAM P\nVAR X : BOOL; Y : BOOL; r__p1 : BOOL; END_VAR\nLD\n  RUNG r /X ( X ) /X ( Y )\nEND_LD\nEND_PROGRAM\n"
	_, _, err := Write(Input{Programs: []Program{{Path: "P.ld", Source: src}}, BlockPrefix: "naut_"})
	if err == nil || !strings.Contains(err.Error(), "r__p1 is the name of the BOOL this rung stores its power in") {
		t.Fatalf("a user variable named r__p1: want it refused by name, got %v", err)
	}
}
