package writer

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// The expected texts of the conversions between STRING and the integer,
// bit string, BOOL and TIME types, as nautilus (naut run) gives them:
// testdata/strconv-table.txt. The bench runs the same rows on the S7-1500
// (#1375). Regenerate with UPDATE_STRCONV=1 after nautilus's own change.
func strconvTable() string {
	var b strings.Builder
	b.WriteString("# fn | input | nautilus result (FAULT when the scan faults)\n")
	type tv struct {
		name string
		vals []int64
	}
	for _, c := range []tv{
		{"SINT", []int64{0, -128, 127}}, {"INT", []int64{0, -32768, 32767}}, {"DINT", []int64{0, -2147483648, 2147483647}},
		{"LINT", []int64{0, math.MinInt64, math.MaxInt64}}, {"USINT", []int64{0, 255}}, {"UINT", []int64{0, 65535}},
		{"UDINT", []int64{0, 4294967295}}, {"ULINT", []int64{0, -1}}, {"BYTE", []int64{0, 255}}, {"WORD", []int64{0, 65535}},
		{"DWORD", []int64{0, 4294967295}}, {"LWORD", []int64{0, -1}}, {"TIME", []int64{0, 5000, -5000, math.MaxInt64, math.MinInt64}},
	} {
		for _, v := range c.vals {
			val := ir.IntVal(v)
			if c.name == "TIME" {
				val = ir.TimeVal(v)
			}
			r, err := ir.Builtins[c.name+"_TO_STRING"].Fn([]ir.Value{val})
			shown := fmt.Sprintf("%d", v)
			if c.name == "ULINT" || c.name == "LWORD" {
				shown = fmt.Sprintf("%d", uint64(v))
			}
			fmt.Fprintf(&b, "%s_TO_STRING | %s | %s\n", c.name, shown, result(r, err, func(v ir.Value) string { return v.S }))
		}
	}
	for _, v := range []bool{false, true} {
		r, err := ir.Builtins["BOOL_TO_STRING"].Fn([]ir.Value{ir.BoolVal(v)})
		fmt.Fprintf(&b, "BOOL_TO_STRING | %v | %s\n", v, result(r, err, func(v ir.Value) string { return v.S }))
	}
	for _, s := range parseTable {
		if strings.ContainsAny(s, "\n\t\r") || !isPrintable(s) {
			continue
		}
		r, err := ir.Builtins["STRING_TO_BOOL"].Fn([]ir.Value{ir.StringVal(s)})
		fmt.Fprintf(&b, "STRING_TO_BOOL | %q | %s\n", s, result(r, err, func(v ir.Value) string { return fmt.Sprint(v.B) }))
		for _, to := range []string{"BYTE", "WORD", "DWORD", "LWORD"} {
			r, err := ir.Builtins["STRING_TO_"+to].Fn([]ir.Value{ir.StringVal(s)})
			fmt.Fprintf(&b, "STRING_TO_%s | %q | %s\n", to, s, result(r, err, func(v ir.Value) string { return fmt.Sprint(uint64(v.I)) }))
		}
	}
	return b.String()
}

func isPrintable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func result(v ir.Value, err error, f func(ir.Value) string) string {
	if err != nil {
		return "FAULT"
	}
	return f(v)
}

func TestStringConversionTable(t *testing.T) {
	got := strconvTable()
	const path = "testdata/strconv-table.txt"
	if os.Getenv("UPDATE_STRCONV") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Error("nautilus's conversions no longer give the texts in " + path + " (UPDATE_STRCONV=1 regenerates it)")
	}
}
