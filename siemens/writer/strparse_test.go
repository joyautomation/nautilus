package writer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// refTrim mirrors trimSCL byte for byte: the bounds (0-based, hi
// exclusive) left after strings.TrimSpace's white space, read as bytes.
func refTrim(s string) (lo, hi int) {
	ws3 := func(b0, b1, b2 byte) bool {
		return b0 == 0xE1 && b1 == 0x9A && b2 == 0x80 || b0 == 0xE3 && b1 == 0x80 && b2 == 0x80 ||
			b0 == 0xE2 && (b1 == 0x80 && (b2 >= 0x80 && b2 <= 0x8A || b2 == 0xA8 || b2 == 0xA9 || b2 == 0xAF) || b1 == 0x81 && b2 == 0x9F)
	}
	one := func(b byte) bool { return b == 0x20 || b >= 0x09 && b <= 0x0D }
	hi = len(s)
	for lo < hi {
		k := 0
		b0 := s[lo]
		switch {
		case one(b0):
			k = 1
		case b0 == 0xC2 && lo+1 < hi:
			if s[lo+1] == 0x85 || s[lo+1] == 0xA0 {
				k = 2
			}
		case (b0 == 0xE1 || b0 == 0xE2 || b0 == 0xE3) && lo+2 < hi:
			if ws3(b0, s[lo+1], s[lo+2]) {
				k = 3
			}
		}
		if k == 0 {
			break
		}
		lo += k
	}
	for hi > lo {
		k := 0
		b2 := s[hi-1]
		if one(b2) {
			k = 1
		} else if hi-2 >= lo {
			b1 := s[hi-2]
			if b1 == 0xC2 && (b2 == 0x85 || b2 == 0xA0) {
				k = 2
			} else if hi-3 >= lo && ws3(s[hi-3], b1, b2) {
				k = 3
			}
		}
		if k == 0 {
			break
		}
		hi -= k
	}
	return lo, hi
}

// refBits mirrors the STR_BITS helper's state machine.
func refBits(s string, mx uint64) (uint64, bool) {
	lo, hi := refTrim(s)
	q, base, ndig, pv := 0, uint64(10), 0, 0
	bad, neg, hash, ovf := false, false, false, false
	var mag uint64
	for p := lo; p < hi; p++ {
		c := s[p]
		if c == '_' {
			continue
		}
		q++
		switch {
		case q == 1 && (c == '+' || c == '-'):
			neg = c == '-'
		case c == '#':
			if hash || !(ndig == 1 && (pv == 2 || pv == 8) || ndig == 2 && pv == 16) {
				bad = true
			} else {
				base, hash, ndig, mag, ovf = uint64(pv), true, 0, 0, false
			}
		default:
			d := -1
			switch {
			case c >= '0' && c <= '9':
				d = int(c - '0')
			case hash && base == 16 && c >= 'A' && c <= 'F':
				d = int(c-'A') + 10
			case hash && base == 16 && c >= 'a' && c <= 'f':
				d = int(c-'a') + 10
			}
			if d < 0 || uint64(d) >= base {
				bad = true
				continue
			}
			if !hash && ndig < 3 {
				pv = pv*10 + d
			}
			ndig++
			if mag > (^uint64(0)-uint64(d))/base {
				ovf = true
			} else {
				mag = mag*base + uint64(d)
			}
		}
	}
	ok := !bad && !ovf && ndig >= 1 && mag <= mx && (!neg || mag == 0)
	if !ok {
		return 0, false
	}
	return mag, true
}

// refBool mirrors the STR_BOOL helper.
func refBool(s string) (v, ok bool) {
	lo, hi := refTrim(s)
	var u []byte
	p := lo
	for p < hi && len(u) <= 9 {
		c := s[p]
		switch {
		case c >= 'a' && c <= 'z':
			u = append(u, c-0x20)
		default:
			u = append(u, c)
			if c == 0xC5 && p+1 < hi && s[p+1] == 0xBF {
				u[len(u)-1] = 'S'
				p++
			}
		}
		p++
	}
	if p < hi {
		return false, false
	}
	switch string(u) {
	case "TRUE", "1", "BOOL#TRUE":
		return true, true
	case "FALSE", "0", "BOOL#FALSE":
		return false, true
	}
	return false, false
}

// parseTable is the text every STRING_TO_ conversion is tried on: the
// plain, the edge and every bad-text class nautilus faults on.
var parseTable = []string{
	"", " ", "0", "1", "7", "-0", "+0", "-1", "+5", "255", "256", "65535", "65536", "4294967295", "4294967296",
	"18446744073709551615", "18446744073709551616", "99999999999999999999", "  42  ", "\t42\n", " 42 ", " 42　", " 42 ", "42 ", " 42 ",
	"1_000", "_1", "1_", "_", "__1__2__", "- 5", "+-5", "-+5", "--5", "5-", "5+", "1 2", "4x", "2,5", "1.5", "1e3", "0x1F", "0b101",
	"2#1010", "8#17", "16#FF", "16#ff", "16#Ff", "16#fF_0", "2#", "16#", "#", "#1", "2#102", "8#8", "8#7", "16#G", "16#1#2", "3#1", "10#5", "02#1", "016#1", "2##1",
	"-16#0", "+16#FF", "-2#1", "16#FFFFFFFFFFFFFFFF", "16#10000000000000000", "2#11111111", "2#100000000", "-8#0", "16#-1", "16#+1", "+ 16#1",
	"TRUE", "true", "True", "tRuE", " fAlSe ", "FALSE", "false", "BOOL#TRUE", "bool#false", "Bool#True", "BOOL#", "BOOL#1", "yes", "no", "T", "F", "TRUEE", "01", "00", "10", "-1", "1.0",
	"FALſE", "falſe", "BOOL#FALſE", "ſ", "FALSE ", "BOOL#FALSE x", "BOOL # TRUE", "Å", "Å¿",
	"\xc2", "\xc2\xa0", "\xe2\x80", "\xe2\x80\x80", "\xe2\xc2\xa042", "42\xe2", "\xff", "4é2", "٣", "１２",
	strings.Repeat("1", 30), strings.Repeat("0", 30) + "7", strings.Repeat(" ", 200) + "7",
}

// TestStringParseHelpersMatchNautilus runs every text of the table through
// nautilus's own conversion and through the Go mirror of the helper's SCL:
// the same value or the same fault, for BOOL and each bit string. The
// bench later runs the same table through the S7-1500.
func TestStringParseHelpersMatchNautilus(t *testing.T) {
	widths := map[string]uint64{"BYTE": 255, "WORD": 65535, "DWORD": 4294967295, "LWORD": ^uint64(0)}
	for _, s := range parseTable {
		got, err := ir.Builtins["STRING_TO_BOOL"].Fn([]ir.Value{ir.StringVal(s)})
		v, ok := refBool(s)
		if (err == nil) != ok || ok && got.B != v {
			t.Errorf("STRING_TO_BOOL(%q): nautilus %v, %v; helper %v, %v", s, got.B, err, v, ok)
		}
		for to, mx := range widths {
			got, err := ir.Builtins["STRING_TO_"+to].Fn([]ir.Value{ir.StringVal(s)})
			v, ok := refBits(s, mx)
			if (err == nil) != ok || ok && uint64(got.I) != v {
				t.Errorf("STRING_TO_%s(%q): nautilus %d, %v; helper %d, %v", to, s, uint64(got.I), err, v, ok)
			}
		}
	}
}

// TestStringParseSCL: the helper SCL carries the same structure as its
// mirror (a guard per grammar rule), and a program calling the conversions
// gets the helper, the lifted fault and the value as a temp.
func TestStringParseSCL(t *testing.T) {
	bits := string(strParseSource("naut_", strBitsHelper))
	for _, want := range []string{"FUNCTION \"naut_STR_BITS\" : ULInt", "Valid : Bool", "16#5F", "16#23", "#mag <= #MX", "NOT #neg OR #mag = 0", "16#E2", "16#C2"} {
		if !strings.Contains(bits, want) {
			t.Errorf("STR_BITS missing %q", want)
		}
	}
	bl := string(strParseSource("naut_", strBoolHelper))
	for _, want := range []string{"FUNCTION \"naut_STR_BOOL\" : Bool", "16#BF", "#m = 10 AND #u[1] = 16#42"} {
		if !strings.Contains(bl, want) {
			t.Errorf("STR_BOOL missing %q", want)
		}
	}
	// each pattern of STR_BOOL, as the bytes of the upper-cased text
	for _, c := range []string{"TRUE", "1", "BOOL#TRUE", "FALSE", "0", "BOOL#FALSE"} {
		want := fmt.Sprintf("IF #m = %d", len(c))
		for i := 0; i < len(c); i++ {
			want += fmt.Sprintf(" AND #u[%d] = 16#%02X", i+1, c[i])
		}
		if !strings.Contains(bl, want+" THEN") {
			t.Errorf("STR_BOOL missing the pattern %q", c)
		}
	}
	out, diags, _ := Write(stringsInput("PROGRAM main\nVAR_EXTERNAL Msg : STRING; Go : BOOL; END_VAR\nVAR w : WORD; lw : LWORD; b : BYTE; dw : DWORD; END_VAR\nGo := STRING_TO_BOOL(Msg);\nw := STRING_TO_WORD(Msg);\nlw := TO_LWORD(Msg);\nb := STRING_TO_BYTE(Msg);\ndw := STRING_TO_DWORD(Msg);\nEND_PROGRAM\n"))
	if len(diags) > 0 {
		t.Fatalf("refused: %v", diags)
	}
	var got string
	for _, f := range out.Files {
		got += string(f.Data)
	}
	for _, want := range []string{
		`"naut_STR_BOOL"(A := "naut_Tags".Msg, Valid => #naut_sk1)`,
		"IF NOT #naut_sk1 THEN\n\t\t#naut_fault.faulted := TRUE;",
		`MX := ULINT#65535, Valid =>`,
		`MX := ULINT#18446744073709551615, Valid =>`,
		`MX := ULINT#255, Valid =>`,
		`MX := ULINT#4294967295, Valid =>`,
		"#naut_sr5 := ULINT_TO_WORD(#naut_sv4);",
		"#naut_sr8 := ULINT_TO_LWORD(#naut_sv7);",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
}
