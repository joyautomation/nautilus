package ld

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// echoCase is one rung of testdata/midrung_echo.json: run on a Logix
// controller (v38) by the Logix writer's spelling, every row recorded.
type echoCase struct {
	Name    string           `json:"name"`
	Rung    string           `json:"rung"`
	Ins     []string         `json:"ins"`
	Outs    []string         `json:"outs"`
	Logix   []string         `json:"logix"`
	Consts  map[string]int64 `json:"consts"`
	Kind    string           `json:"kind"`
	Steps   [][]int          `json:"steps"`
	After   []int            `json:"after"`
	Emitted bool             `json:"emitted"`
	Agrees  bool             `json:"agrees"`
	Refused string           `json:"refused"`
	// Init: outputs set before the first step (seq only), after the
	// storage was cleared.
	Init []string `json:"init"`
	// DifferRows are rows measured to differ for a reason outside the
	// coil (Note says which): checked to still differ, never to agree.
	DifferRows []int  `json:"differ_rows"`
	Note       string `json:"note"`
}

func loadEchoCases(t *testing.T) []echoCase {
	t.Helper()
	b, err := os.ReadFile("testdata/midrung_echo.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Cases []echoCase }
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Cases) == 0 {
		t.Fatal("no cases")
	}
	return doc.Cases
}

func echoSrc(c echoCase) string {
	var decl strings.Builder
	for _, v := range append(append([]string{}, c.Ins...), c.Outs...) {
		fmt.Fprintf(&decl, "%s : BOOL; ", v)
	}
	for _, k := range echoConstKeys(c.Consts) {
		fmt.Fprintf(&decl, "%s : DINT; ", k)
	}
	var local string
	switch {
	case strings.Contains(c.Rung, ":CTU("):
		local = "VAR c1 : CTU; END_VAR\n"
	case strings.Contains(c.Rung, ":TOF("):
		local = "VAR t : TOF; END_VAR\n"
	case strings.Contains(c.Rung, ":TON("):
		local = "VAR t : TON; END_VAR\n"
	}
	return "PROGRAM p\nVAR_EXTERNAL " + decl.String() + "END_VAR\n" + local + "LD\n  RUNG r " + c.Rung + "\nEND_LD\nEND_PROGRAM"
}

// The nautilus scan of every measured rung agrees with the controller's,
// row by row: the PR1 truth tables (midrung_test.go) were worked out by
// hand, these were run. The rows that do not agree are the Logix
// spellings the writer does not use (ONS mid-rung) or refuses (a coil
// whose tag a helper rung reads); they are pinned as disagreeing so a
// change that made them agree is looked at.
func TestMidRungScanAgreesWithLogixRowByRow(t *testing.T) {
	for _, c := range loadEchoCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			vs := append(append([]string{}, c.Ins...), c.Outs...)
			pack := func(h *ldHost) int {
				n := 0
				for k, v := range vs {
					if h.vals[v].B {
						n |= 1 << k
					}
				}
				return n
			}
			scan, h := runLD(t, echoSrc(c))
			var bad []string
			differ := map[int]bool{}
			for _, i := range c.DifferRows {
				differ[i] = true
			}
			row := 0
			check := func(name string, got, want int) {
				defer func() { row++ }()
				if differ[row] {
					if got == want {
						t.Errorf("%s: measured to differ (%s), and now agrees", name, c.Note)
					}
					return
				}
				if got != want {
					bad = append(bad, fmt.Sprintf("%s: nautilus %s, Logix %s", name, echoBits(vs, got), echoBits(vs, want)))
				}
			}
			switch c.Kind {
			case "table":
				if len(c.After) != 1<<len(vs) {
					t.Fatalf("%d rows, want %d", len(c.After), 1<<len(vs))
				}
				for i, want := range c.After {
					set := map[string]ir.Value{}
					for k, v := range vs {
						set[v] = b2v(i&(1<<k) != 0)
					}
					for k, n := range c.Consts {
						set[k] = ir.IntVal(n)
					}
					scan(set)
					check("before "+echoBits(vs, i), pack(h), want)
				}
			case "seq":
				if len(c.After) != len(c.Steps) {
					t.Fatalf("%d rows, %d steps", len(c.After), len(c.Steps))
				}
				for j, st := range c.Steps {
					set := map[string]ir.Value{}
					for k, v := range c.Ins {
						set[v] = b2v(st[k] != 0)
					}
					for k, n := range c.Consts {
						set[k] = ir.IntVal(n)
					}
					if j == 0 {
						for _, v := range c.Init {
							set[v] = b2v(true)
						}
					}
					h.now = int64(10 * (j + 1)) // 10 ms a step, well inside any preset
					scan(set)
					check(fmt.Sprintf("step %d %v", j, st), pack(h), c.After[j])
				}
			default:
				t.Fatalf("kind %q", c.Kind)
			}
			switch {
			case c.Agrees && len(bad) > 0:
				t.Errorf("%s (Logix %s): %d of %d rows differ:\n%s", c.Rung, strings.Join(c.Logix, " / "), len(bad), len(c.After), strings.Join(bad, "\n"))
			case !c.Agrees && len(bad) == 0:
				t.Errorf("%s (Logix %s) was measured to differ, and now agrees on every row", c.Rung, strings.Join(c.Logix, " / "))
			}
		})
	}
}

func echoBits(vs []string, n int) string {
	p := make([]string, len(vs))
	for k, v := range vs {
		p[k] = fmt.Sprintf("%s=%d", v, n>>k&1)
	}
	return strings.Join(p, " ")
}

func echoConstKeys(m map[string]int64) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
