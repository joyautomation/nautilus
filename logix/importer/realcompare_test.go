package importer

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// Logix converts the DINT side of a compare beside a REAL to REAL, a 32-bit
// float, so 16777217 (2^24+1) equals 16777216.0 there. The import writes
// that conversion (DINT_TO_REAL rounds to 32 bits), the program runs the
// same, and the writer folds the conversion back so the export is unchanged.
func TestMixedDintRealCompareIsSinglePrecision(t *testing.T) {
	tags := []string{"d:DINT", "r:REAL", "lo:DINT", "hi:DINT", "eq:BOOL", "gt:BOOL", "lt:BOOL", "cmp:BOOL"}
	rungs := []string{
		"EQU(d,r)OTE(eq);",
		"GRT(d,r)OTE(gt);",
		"LES(r,d)OTE(lt);",
		"CMP(d > r)OTE(cmp);",
	}
	p := mustImport(t, miniL5X(tags, rungs...))
	src := string(p.Files["Main.ld"])
	if n := strings.Count(src, "DINT_TO_REAL(d)"); n != 4 {
		t.Fatalf("want the DINT side converted in all 4 compares, got %d:\n%s", n, src)
	}
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		d      int64
		r      float64
		eq, gt bool
	}{
		{16777217, 16777216, true, false},  // Logix: 2^24+1 reads as 2^24
		{16777216, 16777218, false, false}, // r above: d < r is r > d
		{16777219, 16777220, true, false},  // 2^24+3 rounds to ...20 (ties to even)
		{16777217, 16777218, false, false}, // 2^24+1 -> ...16, below r
		{5, 5, true, false},
		{6, 5, false, true},
	} {
		if err := rt.Tags().Force("d", c.d); err != nil {
			t.Fatal(err)
		}
		if err := rt.Tags().Force("r", c.r); err != nil {
			t.Fatal(err)
		}
		rt.Scan()
		if e := rt.Stats().LastError; e != "" {
			t.Fatalf("scan: %s", e)
		}
		for name, want := range map[string]bool{"eq": c.eq, "gt": c.gt, "cmp": c.gt} {
			got, _ := rt.Tags().ReadGlobal(name)
			if got.B != want {
				t.Errorf("d=%d r=%v: %s = %v, Logix gives %v", c.d, c.r, name, got.B, want)
			}
		}
		// LES(r,d): r < d, both as 32-bit floats.
		wantLt := float32(c.r) < float32(c.d)
		if got, _ := rt.Tags().ReadGlobal("lt"); got.B != wantLt {
			t.Errorf("d=%d r=%v: LES(r,d) = %v, Logix gives %v", c.d, c.r, got.B, wantLt)
		}
	}
	// Lossless: the export carries the rungs as they were.
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	// The writer spells every compare as the short mnemonic; what matters
	// is that no conversion survives into the export.
	want := []string{"EQ(d,r)OTE(eq);", "GT(d,r)OTE(gt);", "LT(r,d)OTE(lt);", "GT(d,r)OTE(cmp);"}
	for i := range want {
		if strings.ReplaceAll(got[i], " ", "") != strings.ReplaceAll(want[i], " ", "") {
			t.Errorf("rung %d written back as %s, want %s", i, got[i], want[i])
		}
	}
}
