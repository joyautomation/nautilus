package writer

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// STRING_TO_BOOL and STRING_TO_BYTE/WORD/DWORD/LWORD (#1375). TIA has no
// such instruction, so the writer calls a FUNCTION of its own that reads
// the text exactly as nautilus does (lang/ir conversions.go: convert,
// parseIntInto) and says whether it could. Text nautilus refuses faults the
// scan there (the block's naut_fault, as an array index out of bounds
// does), so the call is lifted ahead of its statement (liftParse). A
// helper accepts exactly what nautilus accepts or the conversion stays
// refused: a PLC that stops on text nautilus reads is the worst difference.
//
// nautilus reads, after strings.TrimSpace (the Unicode white space, as
// UTF-8 bytes here):
//   - a BOOL: TRUE, 1, BOOL#TRUE, FALSE, 0, BOOL#FALSE in any case (its
//     upper-casing also turns U+017F, the long s, into S).
//   - a bit string: with its "_" removed anywhere, an optional + or -,
//     then digits, or 2#, 8# or 16# and digits (a-f in either case), in
//     the width's range; "-0" is 0, any other minus is out of range.
// STRING_TO_TIME stays refused (its text is the whole IEC duration
// grammar), as do STRING_TO_INT and STRING_TO_REAL's differences, which
// are warnings.

const (
	strBoolHelper = "STR_BOOL"
	strBitsHelper = "STR_BITS"
)

// parseTarget is the type a conversion of STRING to BOOL or a bit string
// writes, "" when the call is another.
func parseTarget(name string) string {
	n := strings.ToUpper(name)
	n = strings.TrimPrefix(strings.TrimPrefix(n, "STRING_TO_"), "TO_")
	if n == "BOOL" || isBits(n) {
		return n
	}
	return ""
}

// parsesText reports a call by name that parseCall may write: it
// over-approximates (the argument's type is not looked at) for canFault.
func parsesText(name string) bool {
	u := strings.ToUpper(name)
	return parseTarget(name) != "" && (strings.HasPrefix(u, "STRING_TO_") || strings.HasPrefix(u, "TO_"))
}

// parseCall reports a call that liftParse writes: STRING_TO_<BOOL or bit
// string> (or TO_ of one) of a STRING.
func (pw *progWriter) parseCall(x *st.CallExpr) (to string, arg st.Expression, ok bool) {
	if x.Callee != nil {
		return "", nil, false
	}
	to = parseTarget(x.Name)
	if to == "" || !strings.HasPrefix(strings.ToUpper(x.Name), "STRING_TO_") && !strings.HasPrefix(strings.ToUpper(x.Name), "TO_") {
		return "", nil, false
	}
	args, ok := pw.positional(x)
	if !ok || len(args) != 1 || args[0] == nil || pw.typ(args[0]) != "STRING" {
		return "", nil, false
	}
	return to, args[0], true
}

var bitLimit = map[string]string{
	"BYTE": "255", "WORD": "65535", "DWORD": "4294967295", "LWORD": "18446744073709551615",
}

// liftParse writes the call ahead of its statement: the text into the
// helper, the fault when it could not read it, then the value as a temp.
func (pw *progWriter) liftParse(b *strings.Builder, x *st.CallExpr, to string, arg st.Expression, in string, at int, sc *liftScope) (st.Expression, bool) {
	a, ok := pw.lift(b, arg, in, at, sc)
	if !ok {
		return nil, false
	}
	if sc.impure {
		pw.gap("siemens/string", at, gapString, x.Name+" after a FUNCTION that writes a tag, in one statement", "nautilus calls the FUNCTION first; call it in a statement of its own")
		return nil, false
	}
	text := pw.expr(a, 0)
	if text == "" {
		return nil, false
	}
	okTmp := pw.hoistTemp("naut_sk", "BOOL")
	if to == "BOOL" {
		pw.w.useGuarded(strBoolHelper, pw.path)
		v := pw.hoistTemp("naut_sv", "BOOL")
		pw.emit(b, at, "%s#%s := %s(A := %s, Valid => #%s);\n", in, v, quote(pw.w.prefix+strBoolHelper), text, okTmp)
		pw.faultIf(b, in, at, "NOT #"+okTmp)
		return &st.IdentExpr{Name: v, Pos: x.Pos}, true
	}
	pw.w.useGuarded(strBitsHelper, pw.path)
	v := pw.hoistTemp("naut_sv", "ULINT")
	pw.emit(b, at, "%s#%s := %s(A := %s, MX := ULINT#%s, Valid => #%s);\n", in, v, quote(pw.w.prefix+strBitsHelper), text, bitLimit[to], okTmp)
	pw.faultIf(b, in, at, "NOT #"+okTmp)
	r := pw.hoistTemp("naut_sr", to)
	conv := "ULINT_TO_" + to + "(#" + v + ")"
	if to == "LWORD" {
		conv = "ULINT_TO_LWORD(#" + v + ")"
	}
	pw.emit(b, at, "%s#%s := %s;\n", in, r, conv)
	return &st.IdentExpr{Name: r, Pos: x.Pos}, true
}

// strParseHelpers are the helper functions of these conversions.
var strParseHelpers = map[string]bool{strBoolHelper: true, strBitsHelper: true}

// ws1 is the test that byte b is an ASCII white space.
func ws1(b string) string {
	return fmt.Sprintf("(#%s = 16#20 OR (#%s >= 16#09 AND #%s <= 16#0D))", b, b, b)
}

// ws3 is the test that b0 b1 b2 is a three-byte Unicode white space
// (U+1680, U+2000..U+200A, U+2028, U+2029, U+202F, U+205F, U+3000).
func ws3(b0, b1, b2 string) string {
	return fmt.Sprintf("((#%[1]s = 16#E1 AND #%[2]s = 16#9A AND #%[3]s = 16#80) OR (#%[1]s = 16#E3 AND #%[2]s = 16#80 AND #%[3]s = 16#80) OR (#%[1]s = 16#E2 AND ((#%[2]s = 16#80 AND ((#%[3]s >= 16#80 AND #%[3]s <= 16#8A) OR #%[3]s = 16#A8 OR #%[3]s = 16#A9 OR #%[3]s = 16#AF)) OR (#%[2]s = 16#81 AND #%[3]s = 16#9F))))", b0, b1, b2)
}

// trimSCL is strings.TrimSpace of #A: #lo..#hi, 1-based and inclusive
// (empty when #lo > #hi). It needs #n, #lo, #hi, #k : Int and #b0 #b1 #b2 : Byte.
func trimSCL() string {
	var b strings.Builder
	b.WriteString("\t#n := LEN(#A);\n\t#lo := 1;\n\t#hi := #n;\n")
	b.WriteString("\tWHILE #lo <= #hi DO\n\t\t#k := 0;\n\t\t#b0 := CHAR_TO_BYTE(#A[#lo]);\n")
	fmt.Fprintf(&b, "\t\tIF %s THEN\n\t\t\t#k := 1;\n", ws1("b0"))
	b.WriteString("\t\tELSIF #b0 = 16#C2 AND #lo + 1 <= #hi THEN\n\t\t\t#b1 := CHAR_TO_BYTE(#A[#lo + 1]);\n\t\t\tIF #b1 = 16#85 OR #b1 = 16#A0 THEN\n\t\t\t\t#k := 2;\n\t\t\tEND_IF;\n")
	b.WriteString("\t\tELSIF (#b0 = 16#E1 OR #b0 = 16#E2 OR #b0 = 16#E3) AND #lo + 2 <= #hi THEN\n\t\t\t#b1 := CHAR_TO_BYTE(#A[#lo + 1]);\n\t\t\t#b2 := CHAR_TO_BYTE(#A[#lo + 2]);\n")
	fmt.Fprintf(&b, "\t\t\tIF %s THEN\n\t\t\t\t#k := 3;\n\t\t\tEND_IF;\n\t\tEND_IF;\n", ws3("b0", "b1", "b2"))
	b.WriteString("\t\tIF #k = 0 THEN\n\t\t\tEXIT;\n\t\tEND_IF;\n\t\t#lo := #lo + #k;\n\tEND_WHILE;\n")
	b.WriteString("\tWHILE #hi >= #lo DO\n\t\t#k := 0;\n\t\t#b2 := CHAR_TO_BYTE(#A[#hi]);\n")
	fmt.Fprintf(&b, "\t\tIF %s THEN\n\t\t\t#k := 1;\n", ws1("b2"))
	b.WriteString("\t\tELSIF #hi - 1 >= #lo THEN\n\t\t\t#b1 := CHAR_TO_BYTE(#A[#hi - 1]);\n\t\t\tIF #b1 = 16#C2 AND (#b2 = 16#85 OR #b2 = 16#A0) THEN\n\t\t\t\t#k := 2;\n")
	b.WriteString("\t\t\tELSIF #hi - 2 >= #lo THEN\n\t\t\t\t#b0 := CHAR_TO_BYTE(#A[#hi - 2]);\n")
	fmt.Fprintf(&b, "\t\t\t\tIF %s THEN\n\t\t\t\t\t#k := 3;\n\t\t\t\tEND_IF;\n\t\t\tEND_IF;\n\t\tEND_IF;\n", ws3("b0", "b1", "b2"))
	b.WriteString("\t\tIF #k = 0 THEN\n\t\t\tEXIT;\n\t\tEND_IF;\n\t\t#hi := #hi - #k;\n\tEND_WHILE;\n")
	return b.String()
}

const parseHeader = "{ S7_Optimized_Access := 'TRUE' }\nVERSION : 0.1\n"

// strParseSource is the SCL of one of the two helpers.
func strParseSource(prefix, fn string) []byte {
	name := prefix + fn
	var b strings.Builder
	if fn == strBoolHelper {
		fmt.Fprintf(&b, "FUNCTION %s : Bool\n%s", quote(name), parseHeader)
		b.WriteString("   VAR_INPUT \n      A : String;\n   END_VAR\n   VAR_OUTPUT \n      Valid : Bool;\n   END_VAR\n")
		b.WriteString("   VAR_TEMP \n      n : Int;\n      lo : Int;\n      hi : Int;\n      k : Int;\n      m : Int;\n      p : Int;\n      b0 : Byte;\n      b1 : Byte;\n      b2 : Byte;\n      u : Array[1..10] of Byte;\n   END_VAR\n\nBEGIN\n")
		b.WriteString("\t// nautilus: TRUE, 1, BOOL#TRUE, FALSE, 0, BOOL#FALSE after TrimSpace, any case.\n")
		b.WriteString(trimSCL())
		fmt.Fprintf(&b, "\t#%s := FALSE;\n\t#Valid := FALSE;\n\t#m := 0;\n", name)
		b.WriteString("\t#p := #lo;\n\tWHILE #p <= #hi AND #m <= 9 DO\n\t\t#b0 := CHAR_TO_BYTE(#A[#p]);\n\t\t#m := #m + 1;\n")
		b.WriteString("\t\tIF #b0 >= 16#61 AND #b0 <= 16#7A THEN\n\t\t\t#u[#m] := INT_TO_BYTE(BYTE_TO_INT(#b0) - 32);\n")
		b.WriteString("\t\tELSE\n\t\t\t#u[#m] := #b0;\n")
		b.WriteString("\t\t\tIF #b0 = 16#C5 AND #p + 1 <= #hi THEN\n\t\t\t\tIF CHAR_TO_BYTE(#A[#p + 1]) = 16#BF THEN\n\t\t\t\t\t#u[#m] := 16#53; // U+017F upper-cases to S\n\t\t\t\t\t#p := #p + 1;\n\t\t\t\tEND_IF;\n\t\t\tEND_IF;\n\t\tEND_IF;\n\t\t#p := #p + 1;\n\tEND_WHILE;\n")
		b.WriteString("\tIF #p > #hi THEN\n")
		for _, c := range []struct {
			text string
			v    bool
		}{{"TRUE", true}, {"1", true}, {"BOOL#TRUE", true}, {"FALSE", false}, {"0", false}, {"BOOL#FALSE", false}} {
			fmt.Fprintf(&b, "\t\tIF #m = %d", len(c.text))
			for i := 0; i < len(c.text); i++ {
				fmt.Fprintf(&b, " AND #u[%d] = 16#%02X", i+1, c.text[i])
			}
			fmt.Fprintf(&b, " THEN\n\t\t\t#Valid := TRUE;\n\t\t\t#%s := %s;\n\t\tEND_IF;\n", name, map[bool]string{true: "TRUE", false: "FALSE"}[c.v])
		}
		b.WriteString("\tEND_IF;\n")
		b.WriteString("END_FUNCTION\n")
		return []byte(b.String())
	}
	fmt.Fprintf(&b, "FUNCTION %s : ULInt\n%s", quote(name), parseHeader)
	b.WriteString("   VAR_INPUT \n      A : String;\n      MX : ULInt;\n   END_VAR\n   VAR_OUTPUT \n      Valid : Bool;\n   END_VAR\n")
	b.WriteString("   VAR_TEMP \n      n : Int;\n      lo : Int;\n      hi : Int;\n      k : Int;\n      p : Int;\n      q : Int;\n      base : Int;\n      ndig : Int;\n      pv : Int;\n      d : Int;\n      b0 : Byte;\n      b1 : Byte;\n      b2 : Byte;\n      bad : Bool;\n      neg : Bool;\n      hash : Bool;\n      ovf : Bool;\n      mag : ULInt;\n   END_VAR\n\nBEGIN\n")
	b.WriteString("\t// nautilus parseIntInto: TrimSpace, every _ removed, + or -, then digits or 2#, 8#, 16# and digits.\n")
	b.WriteString(trimSCL())
	b.WriteString("\t#q := 0;\n\t#base := 10;\n\t#ndig := 0;\n\t#pv := 0;\n\t#bad := FALSE;\n\t#neg := FALSE;\n\t#hash := FALSE;\n\t#ovf := FALSE;\n\t#mag := 0;\n")
	b.WriteString("\tFOR #p := #lo TO #hi DO\n\t\t#b0 := CHAR_TO_BYTE(#A[#p]);\n\t\tIF #b0 <> 16#5F THEN\n\t\t\t#q := #q + 1;\n")
	b.WriteString("\t\t\tIF #q = 1 AND (#b0 = 16#2B OR #b0 = 16#2D) THEN\n\t\t\t\t#neg := #b0 = 16#2D;\n")
	b.WriteString("\t\t\tELSIF #b0 = 16#23 THEN\n")
	b.WriteString("\t\t\t\tIF #hash OR NOT ((#ndig = 1 AND (#pv = 2 OR #pv = 8)) OR (#ndig = 2 AND #pv = 16)) THEN\n\t\t\t\t\t#bad := TRUE;\n\t\t\t\tELSE\n\t\t\t\t\t#base := #pv;\n\t\t\t\t\t#hash := TRUE;\n\t\t\t\t\t#ndig := 0;\n\t\t\t\t\t#mag := 0;\n\t\t\t\t\t#ovf := FALSE;\n\t\t\t\tEND_IF;\n")
	b.WriteString("\t\t\tELSE\n\t\t\t\t#d := -1;\n\t\t\t\tIF #b0 >= 16#30 AND #b0 <= 16#39 THEN\n\t\t\t\t\t#d := BYTE_TO_INT(#b0) - 48;\n")
	b.WriteString("\t\t\t\tELSIF #hash AND #base = 16 AND #b0 >= 16#41 AND #b0 <= 16#46 THEN\n\t\t\t\t\t#d := BYTE_TO_INT(#b0) - 55;\n")
	b.WriteString("\t\t\t\tELSIF #hash AND #base = 16 AND #b0 >= 16#61 AND #b0 <= 16#66 THEN\n\t\t\t\t\t#d := BYTE_TO_INT(#b0) - 87;\n\t\t\t\tEND_IF;\n")
	b.WriteString("\t\t\t\tIF #d < 0 OR #d >= #base THEN\n\t\t\t\t\t#bad := TRUE;\n\t\t\t\tELSE\n")
	b.WriteString("\t\t\t\t\tIF NOT #hash AND #ndig < 3 THEN\n\t\t\t\t\t\t#pv := #pv * 10 + #d;\n\t\t\t\t\tEND_IF;\n\t\t\t\t\t#ndig := #ndig + 1;\n")
	b.WriteString("\t\t\t\t\tIF #mag > (LWORD_TO_ULINT(16#FFFFFFFFFFFFFFFF) - INT_TO_ULINT(#d)) / INT_TO_ULINT(#base) THEN\n\t\t\t\t\t\t#ovf := TRUE;\n\t\t\t\t\tELSE\n\t\t\t\t\t\t#mag := #mag * INT_TO_ULINT(#base) + INT_TO_ULINT(#d);\n\t\t\t\t\tEND_IF;\n\t\t\t\tEND_IF;\n\t\t\tEND_IF;\n\t\tEND_IF;\n\tEND_FOR;\n")
	b.WriteString("\t#Valid := NOT #bad AND NOT #ovf AND #ndig >= 1 AND #mag <= #MX AND (NOT #neg OR #mag = 0);\n")
	fmt.Fprintf(&b, "\tIF #Valid THEN\n\t\t#%s := #mag;\n\tELSE\n\t\t#%s := 0;\n\tEND_IF;\n", name, name)
	b.WriteString("END_FUNCTION\n")
	return []byte(b.String())
}
