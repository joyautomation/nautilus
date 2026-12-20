package importer

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
)

// Data instructions come across as the ladder assignment `{ y := expr }`:
// MOVE(a,b) is `{ b := a }`, ADD(a,b,d) is `{ d := a + b }`, CPT(d, expr)
// carries its expression with Logix's function names turned into IEC's,
// CLR(d) is `{ d := 0 }`. A compare with an expression (CMP) is the
// compare it means, with its sides as IEC expressions.
//
// The assignment does not say which instruction it was: ADD(a,b,d) and
// CPT(d,a+b) are both `{ d := a + b }`, and the writer picks the box from
// the shape. Where its pick is not the instruction the export had, the
// assignment names that one: `{ d := a + b (* @logix CPT *) }` (boxMark;
// logix/writer/box.go reads it).

// boxMark is the pragma that names the instruction of a data box the
// writer would give back as another one, "" for none. value is what the
// box computes, before the conversion its store makes. SQR and XPY have
// none, and come back as the CPT they are: Logix Designer v36 renamed them
// (SQRT, EXPT), so the name is not the same on every controller.
func boxMark(m, value string) string {
	switch m {
	case "CLR", "NEG", "MOD":
	case "CPT":
		// Only a CPT of one operation has the shape of a box of its own.
		// One marked without need is written as the CPT it is anyway, so
		// the test leans that way.
		if e, err := ld.ParseExpr(value); err != nil || !oneOperation(e) {
			return ""
		}
	default:
		return ""
	}
	return " (* @logix " + m + " *)"
}

// oneOperation reports an expression that is one operand, + - * / of two,
// or ABS of one: what MOVE, ADD, SUB, MUL, DIV and ABS state.
func oneOperation(e ld.Expr) bool {
	operand := func(e ld.Expr) bool {
		switch x := e.(type) {
		case *ld.Lit, *ld.Ref:
			return true
		case *ld.Call:
			// A conversion the box makes of an operand (DINT_TO_REAL(a),
			// TIME_TO_DINT(t.ET)) is the operand to the writer.
			return len(x.Args) == 1 && strings.Contains(strings.ToUpper(x.Name), "_TO_")
		}
		return false
	}
	switch x := e.(type) {
	case *ld.Binary:
		return strings.Contains("+-*/", x.Op) && operand(x.L) && operand(x.R)
	case *ld.Call:
		if strings.EqualFold(x.Name, "ABS") && len(x.Args) == 1 {
			return operand(x.Args[0])
		}
	}
	return operand(e)
}

// dataInstr lowers one data instruction to an assignment element, or
// reports that this one has no mapping.
func (rt *routine) dataInstr(in *l5x.Instr) (string, *refusal) {
	m := strings.ToUpper(in.Mnemonic)
	if m == "MOVE" || m == "MOV" {
		// MOVE(M.Flags, D): the message's status word (msg.go).
		if text, ok, err := rt.msgFlags(in); ok {
			return text, err
		}
	}
	args := in.Args
	pragma := "" // a comment the writer reads back (SIZE, boxMark)
	need := func(n int) *refusal {
		if len(args) != n {
			return refuse(m, "%d operands", len(args))
		}
		return nil
	}
	var target string
	var value string
	switch m {
	case "MOVE", "MOV":
		if err := need(2); err != nil {
			return "", err
		}
		src, err := rt.constOperand(args[0], args[1])
		if err != nil {
			return "", err
		}
		target, value = args[1], src
	case "ADD", "SUB", "MUL", "DIV", "MOD", "XPY":
		if err := need(3); err != nil {
			return "", err
		}
		ofA, ofB := []string{args[1], args[2]}, []string{args[0], args[2]}
		if m == "XPY" {
			ofA, ofB = powerTypes, powerTypes
		}
		a, err := rt.arithOperand(args[0], ofA...)
		if err != nil {
			return "", err
		}
		b, err := rt.arithOperand(args[1], ofB...)
		if err != nil {
			return "", err
		}
		a, b = rt.realOperand(args[0], a, args[1:2]), rt.realOperand(args[1], b, args[0:1])
		op := map[string]string{"ADD": "+", "SUB": "-", "MUL": "*", "DIV": "/", "MOD": "MOD", "XPY": "**"}[m]
		target, value = args[2], a+" "+op+" "+b
	case "NEG":
		if err := need(2); err != nil {
			return "", err
		}
		a, err := rt.arithOperand(args[0])
		if err != nil {
			return "", err
		}
		target, value = args[1], "-"+a
	case "ABS", "SQR":
		if err := need(2); err != nil {
			return "", err
		}
		a, err := rt.arithOperand(args[0], args[1])
		if err != nil {
			return "", err
		}
		fn := map[string]string{"ABS": "ABS", "SQR": "SQRT"}[m]
		target, value = args[1], fn+"("+a+")"
	case "SIZE":
		// SIZE(Source, 0, Dest): Dest := the array's length. The array is
		// a fixed size in nautilus, so it folds to a literal, as in ST.
		if err := need(3); err != nil {
			return "", err
		}
		if strings.TrimSpace(args[1]) != "0" {
			return "", refuse(m, "dimension %s of %s: only dimension 0 of a one-dimensional array maps", args[1], args[0])
		}
		op, bad := rt.copyOperand(m, args[0])
		if bad != nil {
			return "", bad
		}
		if op.array == "" || !op.whole {
			return "", refuse(m, "%s is not a whole array of a size the export declares", args[0])
		}
		if f := rt.sc.lookup(baseOf(args[0])); f != nil && f.param != nil && strings.EqualFold(op.array, baseOf(args[0])) {
			return "", refuse(m, "%s is an array parameter, whose size is the caller's array's, not the definition's", args[0])
		}
		if !strings.EqualFold(rt.operandType(args[2]), "DINT") {
			return "", refuse(m, "the destination %s is not a DINT", args[2])
		}
		// The pragma names the array, so the writer gives SIZE back
		// (logix/writer/size.go) when the literal is still its length.
		arr, err := rt.ref(args[0], "")
		if err != nil {
			return "", err
		}
		pragma = " (* @logix SIZE " + arr + " *)"
		target, value = args[2], strconv.Itoa(op.count)
	case "CLR":
		if err := need(1); err != nil {
			return "", err
		}
		target, value = args[0], "0"
		if f := rt.sc.lookup(baseOf(args[0])); f != nil {
			switch strings.ToUpper(f.dtype) {
			case "REAL", "LREAL":
				value = "0.0"
			}
		}
	case "CPT":
		if err := need(2); err != nil {
			return "", err
		}
		// A CPT with a real in it is computed in REAL on Logix: its DINT
		// operands convert (iecExpr, #782).
		if e, perr := ld.ParseExpr(args[1]); perr == nil {
			rt.exprTypes = append(exprOperands(e), args[0])
			for _, o := range exprOperands(e) {
				if rt.realOperandIs(o) {
					rt.realExpr, rt.exprTypes = true, []string{o}
				}
			}
		}
		v, err := rt.logixExpr(args[1])
		rt.realExpr, rt.exprTypes = false, nil
		if err != nil {
			return "", err
		}
		target, value = args[0], v
	default:
		return "", refuse(m, "a data operation with no assignment form")
	}
	if err := rt.presetWrite(target); err != nil {
		return "", err
	}
	t, err := rt.ref(target, "")
	if err != nil {
		return "", err
	}
	if timeMember(rt.operandType(target), t) && (rt.im.timerRun[strings.ToLower(baseOf(target))] || rt.hiddenTag(baseOf(target))) {
		// nautilus's TON/TOF computes ET, and takes PT from its call, every
		// scan: a write to either would be lost (#793). Logix lets a rung
		// set ACC or PRE of a running timer.
		if strings.HasSuffix(strings.ToUpper(t), ".ET") {
			return "", refuse("timer", "%s: written while a TON/TOF runs %s; a nautilus timer has no settable elapsed time (ET counts from IN alone), so the write would be lost; to restart it, drop its IN for a scan; to carry time across a stop, keep it in a TIME or DINT variable of your own and compare that", target, baseOf(target))
		}
		return "", refuse("timer", "%s: written while a TON/TOF runs %s; nautilus's timer takes PT from its call every scan, so the write would be lost; give the preset through the call (PT := a variable the logic sets)", target, baseOf(target))
	}
	if pragma == "" {
		pragma = boxMark(m, value)
	}
	if conv := rt.storeConversion(m, args, target, t); conv != "" {
		value = conv + "(" + value + ")"
		if strings.HasPrefix(conv, "REAL_TO_") || strings.HasPrefix(conv, "LREAL_TO_") {
			rt.realStoreNote()
		}
	}
	rt.markWritten(target)
	return "{ " + t + " := " + value + pragma + " }", nil
}

// storeConversion is the IEC conversion a data box's store makes, or ""
// when it makes none nautilus would not make too (#777). A Logix box
// converts as it stores: a REAL result into an integer rounds, halves to
// even (REAL_TO_INT); an integer result into a narrower integer keeps the
// low bits (DINT_TO_INT, which wraps). nautilus refuses the first as a
// bare assignment and does not narrow the second, so the import writes the
// conversion; the writer folds it back into the box. The result's type is
// REAL when an operand is, else the widest operand that names a tag (an
// integer literal is read at the destination's width, a negative one at the
// type constOperand gives it).
func (rt *routine) storeConversion(m string, args []string, target, rendered string) string {
	var srcs []string
	switch m {
	case "MOVE", "MOV", "NEG", "ABS":
		srcs = args[:1]
	case "ADD", "SUB", "MUL", "DIV", "MOD":
		srcs = args[:2]
	case "CLR": // its 0 needs one only into a timer's PRE
	case "CPT":
		// The expression's operands: tags and literals, as they appear.
		e, err := ld.ParseExpr(args[1])
		if err != nil {
			return ""
		}
		srcs = exprOperands(e)
	default:
		return ""
	}
	// typeOf is srcType, with the type a negative constant is written with.
	typeOf := func(i int) string {
		if t := rt.srcType(srcs[i]); t != "" || !strings.HasPrefix(srcs[i], "-") {
			return t
		}
		others := append(slices.Delete(slices.Clone(srcs), i, i+1), target)
		lit, _ := rt.constOperand(srcs[i], others...)
		t, _, _ := strings.Cut(lit, "#")
		return t
	}
	dst := rt.operandType(target)
	if dst == "TIME" {
		// A timer's PRE that a TON/TOF runs on is written through its
		// DINT preset variable (t_PRE). Any other timer member stays the
		// TIME it is (.PT, .ET), and what goes in is Logix's milliseconds
		// (#793): a TIME as it is, an integer through <INT>_TO_TIME, and
		// arithmetic or a CPT (its timer operands already DINT
		// milliseconds, arithOperand) through DINT_TO_TIME.
		if timeMember("TIME", rendered) {
			if m != "MOV" && m != "MOVE" {
				for _, o := range srcs {
					if rt.realOperandIs(o) { // Logix computes the box in REAL
						return "REAL_TO_TIME"
					}
				}
				return "DINT_TO_TIME"
			}
			switch t := rt.srcType(srcs[0]); {
			case t == "TIME":
				return ""
			case intWidth[t] > 0:
				return t + "_TO_TIME"
			case t == "" && intLiteral(srcs[0]):
				return "DINT_TO_TIME"
			}
			return ""
		}
		dst = "DINT"
	}
	if dst == "REAL" {
		// IEC 61131-3's table takes an integer into a REAL implicitly
		// only up to 16 bits (REAL's mantissa); a box storing a DINT or a
		// LINT into one writes the conversion (#782).
		name, w := "", 0
		for i, a := range srcs {
			t := rt.operandType(a)
			if t == "" {
				t = typeOf(i)
			}
			if t == "REAL" || t == "LREAL" || t == "TIME" {
				return ""
			}
			if intWidth[t] > w {
				name, w = t, intWidth[t]
			}
		}
		if name == "DINT" || name == "LINT" {
			return name + "_TO_REAL"
		}
		return ""
	}
	if intWidth[dst] == 0 {
		return ""
	}
	from := ""
	for i, a := range srcs {
		t := typeOf(i)
		if t == "" && numLit.MatchString(a) && !fitsInt(a, dst) {
			// An integer literal the destination cannot hold is a DINT:
			// MOV(70000,i) keeps the low 16 bits on the controller.
			t = "DINT"
		}
		switch {
		case t == "TIME" && m != "MOV" && m != "MOVE":
			// In arithmetic a timer's ACC or PRE is already its DINT of
			// milliseconds (arithOperand, #793).
			if intWidth["DINT"] > intWidth[from] {
				from = "DINT"
			}
		case t == "TIME":
			// A timer's ACC or PRE: DINT milliseconds in Logix, a TIME in
			// nautilus, which no integer takes without the conversion.
			return "TIME_TO_" + dst
		case t == "LREAL" || from == "LREAL":
			from = "LREAL"
		case t == "REAL" || from == "REAL":
			from = "REAL"
		case intWidth[t] > intWidth[from]:
			from = t
		}
	}
	if from == "REAL" || from == "LREAL" || intWidth[from] > intWidth[dst] {
		return from + "_TO_" + dst
	}
	return ""
}

// realStoreNote says, once per import, where a REAL stored into an
// integer still differs: out of the integer's range, the controller keeps
// the low bits of the rounded value, and nautilus faults the scan.
func (rt *routine) realStoreNote() {
	if rt.im.realNoted {
		return
	}
	rt.im.realNoted = true
	rt.im.proj.note("", -1, "conversion", "a REAL stored into an integer comes across as REAL_TO_<type> (it rounds halves to even, as the controller does); a value out of the integer's range faults the nautilus scan, where the controller stores the low bits of the result")
}

// exprOperands lists an expression's tag references and literals, in
// their Logix spelling.
func exprOperands(e ld.Expr) []string {
	var out []string
	var walk func(ld.Expr)
	walk = func(e ld.Expr) {
		switch x := e.(type) {
		case *ld.Lit:
			out = append(out, x.Text)
		case *ld.Ref:
			out = append(out, x.Text)
		case *ld.Call:
			for _, a := range x.Args {
				walk(a)
			}
		case *ld.Unary:
			walk(x.X)
		case *ld.Binary:
			walk(x.L)
			walk(x.R)
		}
	}
	walk(e)
	return out
}

// fitsInt reports an integer literal that a dst integer holds as is
// (true for anything it cannot read, which then stays as written).
func fitsInt(lit, dst string) bool {
	n, ok := parseIntLit(lit)
	if !ok {
		return true
	}
	w := intWidth[dst]
	if w == 0 || w >= 64 {
		return true
	}
	lo, hi := -(int64(1) << (w - 1)), int64(1)<<(w-1)-1
	return n >= lo && n <= hi
}

// parseIntLit reads a decimal or base#digits integer literal.
func parseIntLit(s string) (int64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), "_", "")
	base := 10
	if i := strings.Index(s, "#"); i > 0 {
		b, err := strconv.Atoi(s[:i])
		if err != nil {
			return 0, false
		}
		base, s = b, s[i+1:]
	}
	n, err := strconv.ParseInt(s, base, 64)
	return n, err == nil
}

// intWidth is a Logix integer type's width, for which way a store narrows.
var intWidth = map[string]int{"SINT": 8, "INT": 16, "DINT": 32, "LINT": 64}

// operandType is the Logix elementary type an operand reads as: a
// literal's (REAL when it has a point or an exponent, "" for an integer,
// which takes the width it is stored at), or the type a tag reference
// reaches through its indexes, members and bits (a timer's ACC or PRE is
// TIME, as nautilus holds it). "" when it is not an elementary value or
// cannot be told.
func (rt *routine) operandType(a string) string {
	a = strings.TrimSpace(a)
	if numLit.MatchString(a) {
		if !strings.Contains(a, "#") && strings.ContainsAny(a, ".eE") {
			return "REAL"
		}
		return ""
	}
	f := rt.sc.lookup(baseOf(a))
	if f == nil || f.refused != nil {
		return ""
	}
	dtype, dims, rest := f.dtype, f.dims, a[len(baseOf(a)):]
	for rest != "" {
		switch rest[0] {
		case '[':
			j := strings.IndexByte(rest, ']')
			if j < 0 || dims == "" {
				return ""
			}
			dims, rest = "", rest[j+1:]
		case '.':
			j := 1
			for j < len(rest) && rest[j] != '.' && rest[j] != '[' {
				j++
			}
			name := rest[1:j]
			rest = rest[j:]
			if name != "" && name[0] >= '0' && name[0] <= '9' {
				dtype, dims = "BOOL", "" // a bit of an integer
				continue
			}
			if strings.EqualFold(dtype, "TIMER") && (strings.EqualFold(name, "ACC") || strings.EqualFold(name, "PRE")) {
				dtype, dims = "TIME", "" // ET and PT in nautilus
				continue
			}
			dt, dm, ok := rt.im.memberType(dtype, name)
			if !ok {
				return ""
			}
			dtype, dims = dt, dm
		default:
			return ""
		}
	}
	if dims != "" {
		return ""
	}
	up := strings.ToUpper(dtype)
	if up == "REAL" || up == "LREAL" || up == "TIME" || intWidth[up] > 0 || up == "UDINT" || up == "ULINT" { // Logix has neither; an export that names one is compared as a REAL would meet it (realcmp.go)
		return up
	}
	return ""
}

// srcType is operandType as the operand renders: a timer's PRE that a
// block runs on renders as its DINT preset variable (t_PRE), not the TIME
// PT, so it is a DINT.
func (rt *routine) srcType(a string) string {
	t := rt.operandType(a)
	if t == "TIME" {
		if r, err := rt.exprOperand(a); err == nil && !timeMember(t, r) {
			return "DINT"
		}
	}
	return t
}

// intLiteral reports an integer literal: decimal, or base#digits (16#EE,
// whose E is a digit, not an exponent).
func intLiteral(a string) bool {
	return numLit.MatchString(a) && (strings.Contains(a, "#") || !strings.ContainsAny(a, ".eE"))
}

// arithOperand is an arithmetic operand: a timer's ACC or PRE reads as
// the DINT of milliseconds Logix holds, TIME_TO_DINT(t.ET), since a TIME
// does not mix with an integer (#793). The writer reads it back as the
// member.
func (rt *routine) arithOperand(a string, others ...string) (string, *refusal) {
	r, err := rt.constOperand(a, others...)
	if err == nil && timeMember(rt.operandType(a), r) {
		return "TIME_TO_DINT(" + r + ")", nil
	}
	return r, err
}

// timeMember reports a rendered timer member that is a TIME (.ET, .PT);
// a timer's PRE written through its DINT preset variable is not one.
func timeMember(typ, rendered string) bool {
	up := strings.ToUpper(rendered)
	return typ == "TIME" && (strings.HasSuffix(up, ".ET") || strings.HasSuffix(up, ".PT"))
}

// realOperandIs reports an operand that makes Logix compute a box in
// REAL: a REAL or LREAL tag, or a real literal (1.5, 1e3).
func (rt *routine) realOperandIs(o string) bool {
	ot := rt.operandType(o)
	return ot == "REAL" || ot == "LREAL" || ot == "" && numLit.MatchString(o) && !strings.Contains(o, "#") && strings.ContainsAny(o, ".eE")
}

// realOperand is an arithmetic operand beside a real one (#782): Logix
// computes the box in REAL, converting a DINT or LINT operand as it goes,
// where nautilus refuses to mix one into a REAL implicitly (IEC's table);
// so the import writes the conversion, which the writer folds back. others
// are the box's other operands.
func (rt *routine) realOperand(a, rendered string, others []string) string {
	t := rt.operandType(a)
	if t == "TIME" && strings.HasPrefix(rendered, "TIME_TO_DINT(") {
		t = "TIME" // a timer's milliseconds (arithOperand): TIME_TO_REAL
	} else if t != "DINT" && t != "LINT" {
		return rendered
	}
	for _, o := range others {
		if rt.realOperandIs(o) {
			if t == "TIME" {
				return "TIME_TO_REAL(" + strings.TrimSuffix(strings.TrimPrefix(rendered, "TIME_TO_DINT("), ")") + ")"
			}
			return t + "_TO_REAL(" + rendered + ")"
		}
	}
	return rendered
}

// constOperand is exprOperand with a negative constant as the typed literal
// ladder takes (cmpLit): of the type of the first of others that has one, a
// box's other operand ahead of its destination.
func (rt *routine) constOperand(a string, others ...string) (string, *refusal) {
	if !numLit.MatchString(a) {
		return rt.exprOperand(a)
	}
	typ := ""
	for _, o := range others {
		if typ = rt.operandType(o); typ != "" {
			break
		}
	}
	return cmpLit(a, typ)
}

// powerTypes make a negative constant of ** a REAL: an integer one would
// make nautilus's power an LREAL, which no REAL takes.
var powerTypes = []string{"0.0"}

// exprOperand renders one instruction operand: a literal as is, a
// reference rewritten.
func (rt *routine) exprOperand(a string) (string, *refusal) {
	if numLit.MatchString(a) {
		return a, nil
	}
	return rt.ref(a, "")
}

// logixFnToIEC maps Logix expression functions to IEC's.
var logixFnToIEC = map[string]string{
	"ABS": "ABS", "SQR": "SQRT", "LN": "LN", "LOG": "LOG", "SIN": "SIN", "COS": "COS", "TAN": "TAN",
	"ASN": "ASIN", "ACS": "ACOS", "ATN": "ATAN", "TRN": "TRUNC",
}

// logixExpr parses a Logix expression (CPT's or CMP's) and prints it as
// IEC, references rewritten through the scope.
func (rt *routine) logixExpr(src string) (string, *refusal) {
	e, err := ld.ParseExpr(src)
	if err != nil {
		return "", refuse("expr", "%q: %v", src, err)
	}
	out, bad := rt.iecExpr(e)
	if bad != nil {
		return "", bad
	}
	return out.IEC(), nil
}

// iecExpr rewrites the tree: functions renamed, references resolved.
func (rt *routine) iecExpr(e ld.Expr) (ld.Expr, *refusal) {
	switch x := e.(type) {
	case *ld.Lit:
		if strings.EqualFold(x.Text, "TRUE") || strings.EqualFold(x.Text, "FALSE") {
			if rt.sc.lookup(x.Text) != nil {
				// Logix reads the tag; nautilus's text would read the literal:
				// the rung stays as its Logix text.
				return nil, refuse("expr", "%s is a tag, and the nautilus text would read the literal: it stays as Logix wrote it", x.Text)
			}
		}
		if !strings.HasPrefix(x.Text, "-") {
			return x, nil
		}
		text, err := rt.constOperand(x.Text, rt.exprTypes...)
		if err != nil {
			return nil, err
		}
		return &ld.Lit{Text: text}, nil
	case *ld.Ref:
		ref, err := rt.ref(x.Text, "")
		if err != nil {
			return nil, err
		}
		if timeMember(rt.operandType(x.Text), ref) {
			return &ld.Call{Name: "TIME_TO_DINT", Args: []ld.Expr{&ld.Ref{Text: ref}}}, nil
		}
		if t := rt.operandType(x.Text); rt.realExpr && (t == "DINT" || t == "LINT") {
			// Beside a real in a CPT: Logix computes it in REAL (#782).
			return &ld.Call{Name: t + "_TO_REAL", Args: []ld.Expr{&ld.Ref{Text: ref}}}, nil
		}
		return &ld.Ref{Text: ref}, nil
	case *ld.Unary:
		in, err := rt.iecExpr(x.X)
		if err != nil {
			return nil, err
		}
		return &ld.Unary{Op: x.Op, X: in}, nil
	case *ld.Binary:
		l, err := rt.iecOperand(x.Op, x.L)
		if err != nil {
			return nil, err
		}
		r, err := rt.iecOperand(x.Op, x.R)
		if err != nil {
			return nil, err
		}
		return &ld.Binary{Op: x.Op, L: l, R: r}, nil
	case *ld.Call:
		name := strings.ToUpper(x.Name)
		op := ""
		if name == "XPY" {
			op = "**"
		}
		var args []ld.Expr
		for _, a := range x.Args {
			v, err := rt.iecOperand(op, a)
			if err != nil {
				return nil, err
			}
			args = append(args, v)
		}
		if name == "XPY" && len(args) == 2 {
			return &ld.Binary{Op: "**", L: args[0], R: args[1]}, nil
		}
		to, ok := logixFnToIEC[name]
		if !ok || len(args) != 1 {
			return nil, refuse("expr", "the function %s has no IEC form", x.Name)
		}
		return &ld.Call{Name: to, Args: args}, nil
	}
	return nil, refuse("expr", "unreadable expression")
}

// iecOperand is iecExpr for an operand of op.
func (rt *routine) iecOperand(op string, e ld.Expr) (ld.Expr, *refusal) {
	if _, lit := e.(*ld.Lit); lit && op == "**" {
		defer func(types []string) { rt.exprTypes = types }(rt.exprTypes)
		rt.exprTypes = powerTypes
	}
	return rt.iecExpr(e)
}

// cmpInstr lowers CMP(expr): the top-level comparison becomes the
// compare contact, its sides IEC expressions.
func (rt *routine) cmpInstr(in *l5x.Instr) (string, *refusal) {
	if len(in.Args) != 1 {
		return "", refuse("CMP", "%d operands", len(in.Args))
	}
	e, err := ld.ParseExpr(in.Args[0])
	if err != nil {
		return "", refuse("CMP", "%q: %v", in.Args[0], err)
	}
	b, ok := e.(*ld.Binary)
	fn, isCmp := cmpOp[b2op(b)]
	if !ok || !isCmp {
		return "", refuse("CMP", "an expression that is not a comparison at its top: %s", in.Args[0])
	}
	// Logix compares in REAL once a side is real: a DINT operand converts
	// (and rounds to 32 bits), so the import writes that conversion.
	_, lRef := b.L.(*ld.Ref)
	_, lLit := b.L.(*ld.Lit)
	_, rRef := b.R.(*ld.Ref)
	_, rLit := b.R.(*ld.Lit)
	if (lRef || lLit) && (rRef || rLit) {
		// Two bare operands: the shared rule (realcmp.go).
		l, bad := rt.iecExpr(b.L)
		if bad != nil {
			return "", bad
		}
		r, bad := rt.iecExpr(b.R)
		if bad != nil {
			return "", bad
		}
		ls, rs := b.L.IEC(), b.R.IEC()
		return fmt.Sprintf("%s(%s, %s)", fn, rt.compareOperand(ls, l.IEC(), rs), rt.compareOperand(rs, r.IEC(), ls)), nil
	}
	exprOps := exprOperands(e)
	for _, o := range exprOps {
		if rt.realOperandIs(o) && !rt.inexactRealLiteral(exprOps) {
			rt.realExpr, rt.exprTypes = true, []string{o}
		}
	}
	defer func() { rt.realExpr, rt.exprTypes = false, nil }()
	l, bad := rt.iecExpr(b.L)
	if bad != nil {
		return "", bad
	}
	r, bad := rt.iecExpr(b.R)
	if bad != nil {
		return "", bad
	}
	return fmt.Sprintf("%s(%s, %s)", fn, l.IEC(), r.IEC()), nil
}

func b2op(b *ld.Binary) string {
	if b == nil {
		return ""
	}
	return b.Op
}

// litValue is a numeric literal's value, read as numLit spells it: a
// decimal or REAL, with a sign, an exponent, or base#digits with
// underscores.
func litValue(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	var v float64
	if strings.Contains(s, "#") {
		n, ok := parseIntLit(s)
		if !ok {
			return 0, false
		}
		v = float64(n)
	} else {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		v = f
	}
	if neg {
		v = -v
	}
	return v, true
}

// cmpLit is a numeric literal as a ladder operand: a negative one is a
// typed literal (DINT#-1), since a bare minus is no LD operator. A literal
// with a point or exponent is a REAL whatever the other operand is; an
// integer takes the other operand's integer type when it fits it, else
// DINT, and one past a DINT (or a negative one with a radix, whose
// spelling a decimal would change) is refused. The literal's own digits
// are kept, so the writer gives back what the export had.
func cmpLit(lit, otherType string) (string, *refusal) {
	lit = strings.TrimSpace(lit)
	if !strings.HasPrefix(lit, "-") {
		return lit, nil
	}
	if strings.Contains(lit, "#") {
		return "", refuse("literal", "%s: a negative literal with a radix has no typed form that keeps its spelling", lit)
	}
	if strings.ContainsAny(lit, ".eE") {
		return "REAL#" + lit, nil
	}
	v, ok := litValue(lit)
	if !ok || v < -2147483648 {
		return "", refuse("literal", "%s: past a DINT", lit)
	}
	typ := strings.ToUpper(otherType)
	switch typ {
	case "REAL", "LREAL":
		return typ + "#" + lit, nil
	}
	if w, isInt := intWidth[typ]; !isInt || w > 32 || v < -float64(int64(1)<<(w-1)) {
		typ = "DINT"
	}
	return typ + "#" + lit, nil
}

// limitInstr lowers LIMIT(low, test, high). With literal bounds in order it
// is the two compares it is. Otherwise (a variable bound, or low above
// high) Logix tests the band when low <= high and OUTSIDE it when low >
// high (test >= low OR test <= high), so the general exact form is
//
//	(L <= H AND L <= T AND T <= H) OR (L > H AND (T >= L OR T <= H))
//
// written as a three-leg branch the Logix writer folds back to LIMIT
// (logix/writer/limit.go keeps the two shapes in step).
func (rt *routine) limitInstr(in *l5x.Instr) ([]string, *refusal) {
	if len(in.Args) != 3 {
		return nil, refuse("LIMIT", "%d operands", len(in.Args))
	}
	lo, test, hi := in.Args[0], in.Args[1], in.Args[2]
	t, err := rt.constOperand(test, lo, hi)
	if err != nil {
		return nil, err
	}
	tt := rt.operandType(test)
	if numLit.MatchString(lo) && numLit.MatchString(hi) {
		loV, ok1 := litValue(lo)
		hiV, ok2 := litValue(hi)
		if !ok1 || !ok2 {
			return nil, refuse("LIMIT", "a bound this import cannot read as a number (%s, %s)", lo, hi)
		}
		if loV <= hiV {
			cl, err := cmpLit(lo, tt)
			if err != nil {
				return nil, err
			}
			ch, err := cmpLit(hi, tt)
			if err != nil {
				return nil, err
			}
			rt.limits = append(rt.limits, [4]string{"pair", cl, t, ch})
			// The header names the LIMIT by its operands as spelled; the
			// compares carry the REAL conversions (realcmp.go).
			cv := rt.compareOperands([]string{lo, test, hi}, []string{cl, t, ch})
			return []string{"GE(" + cv[1] + ", " + cv[0] + ")", "LE(" + cv[1] + ", " + cv[2] + ")"}, nil
		}
	}
	l, err := rt.exprOperand(lo)
	if err != nil {
		return nil, err
	}
	h, err := rt.exprOperand(hi)
	if err != nil {
		return nil, err
	}
	if l, err = cmpLit(l, tt); err != nil {
		return nil, err
	}
	if h, err = cmpLit(h, tt); err != nil {
		return nil, err
	}
	rt.limits = append(rt.limits, [4]string{"branch", l, t, h})
	cv := rt.compareOperands([]string{lo, test, hi}, []string{l, t, h})
	l, t, h = cv[0], cv[1], cv[2]
	return []string{fmt.Sprintf("[ LE(%[1]s, %[3]s) GE(%[2]s, %[1]s) LE(%[2]s, %[3]s) | GT(%[1]s, %[3]s) GE(%[2]s, %[1]s) | GT(%[1]s, %[3]s) LE(%[2]s, %[3]s) ]", l, t, h)}, nil
}
