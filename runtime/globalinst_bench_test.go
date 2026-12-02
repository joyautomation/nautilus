package runtime_test

import (
	"fmt"
	"strings"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// The cost of a global block instance against a local one, per caller
// scan (#1661's cost gate): a block of in inputs, out outputs and loc
// internals, k instances, all called once a scan. busy makes every
// instance change every scan (a counter in an internal), the worst case,
// in which each one is published; quiet changes nothing, so nothing is.
//
//	go test -run '^$' -bench GlobalInstanceScan -benchmem ./runtime/
func BenchmarkGlobalInstanceScan(b *testing.B) {
	for _, sz := range []struct {
		name         string
		in, out, loc int
		k            int
	}{
		// The corpus's largest AOI instance (80 parameters, 102 locals),
		// its median (30, 6) at the most instances one program calls
		// (60), and 100 of the median.
		{"largest-1", 40, 40, 102, 1},
		{"median-60", 15, 15, 6, 60},
		{"median-100", 15, 15, 6, 100},
	} {
		for _, busy := range []bool{true, false} {
			for _, global := range []bool{false, true} {
				mode := map[bool]string{false: "local", true: "global"}[global]
				load := map[bool]string{false: "quiet", true: "busy"}[busy]
				b.Run(fmt.Sprintf("%s/%s/%s", sz.name, load, mode), func(b *testing.B) {
					lib, prog, tags := benchInstances(sz.in, sz.out, sz.loc, sz.k, busy, global)
					rt, err := runtime.New(runtime.Options{Program: prog, Libraries: []string{lib}, Driver: nio.NewMemory(), Tags: tags})
					if err != nil {
						b.Fatal(err)
					}
					p, store := rt.Program(), rt.Tags()
					for i := 0; i < 3; i++ {
						if err := p.Run(store); err != nil {
							b.Fatal(err)
						}
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if err := p.Run(store); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}

func benchInstances(in, out, loc, k int, busy, global bool) (lib, prog string, tags []runtime.TagDef) {
	var s strings.Builder
	s.WriteString("FUNCTION_BLOCK Blk\nVAR_INPUT\n")
	for i := 0; i < in; i++ {
		fmt.Fprintf(&s, "    I%d : REAL;\n", i)
	}
	s.WriteString("END_VAR\nVAR_OUTPUT\n")
	for i := 0; i < out; i++ {
		fmt.Fprintf(&s, "    O%d : REAL;\n", i)
	}
	s.WriteString("END_VAR\nVAR\n")
	for i := 0; i < loc; i++ {
		fmt.Fprintf(&s, "    L%d : DINT;\n", i)
	}
	s.WriteString("END_VAR\n")
	for i := 0; i < out; i++ {
		fmt.Fprintf(&s, "O%d := I%d * 2.0;\n", i, i%max(in, 1))
	}
	if busy && loc > 0 {
		s.WriteString("L0 := L0 + 1;\n")
	}
	s.WriteString("END_FUNCTION_BLOCK\n")

	var p strings.Builder
	p.WriteString("PROGRAM Caller\n")
	if global {
		p.WriteString("VAR_EXTERNAL\n")
	} else {
		p.WriteString("VAR\n")
	}
	for j := 0; j < k; j++ {
		fmt.Fprintf(&p, "    B%d : Blk;\n", j)
		if global {
			tags = append(tags, runtime.TagDef{Name: fmt.Sprintf("B%d", j), Role: runtime.RoleState, Type: "Blk"})
		}
	}
	p.WriteString("END_VAR\n")
	for j := 0; j < k; j++ {
		fmt.Fprintf(&p, "B%d(I0 := 1.5);\n", j)
	}
	p.WriteString("END_PROGRAM\n")
	return s.String(), p.String(), tags
}
