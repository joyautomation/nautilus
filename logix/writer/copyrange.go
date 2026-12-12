package writer

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
)

// rangePragma reads `@logix COPRANGE k n` / `CPSRANGE k n` from an
// assignment's comment: the byte-range copy the import spelled member by
// member (logix/importer/copyrange.go), k assignments ending on this one,
// n the COP's length. instr is "" for none.
func rangePragma(a ld.Assignment) (instr string, k, n int, sig string) {
	f := strings.Fields(a.Comment)
	if len(f) < 2 || f[0] != "@logix" {
		return "", 0, 0, ""
	}
	up := strings.ToUpper(f[1])
	if up != "COPRANGE" && up != "CPSRANGE" {
		return "", 0, 0, ""
	}
	instr = strings.TrimSuffix(up, "RANGE")
	if len(f) != 5 {
		return instr, 0, 0, "" // malformed: refused as a broken run
	}
	k, e1 := strconv.Atoi(f[2])
	n, e2 := strconv.Atoi(f[3])
	if e1 != nil || e2 != nil {
		return instr, 0, 0, ""
	}
	return instr, k, n, strings.ToLower(f[4])
}

// rangeSig is importer.RangeSig: a hash of the length, both structures'
// member lists and the member assignments.
func rangeSig(instr string, n int, src, dst, stmts []string) string {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s|", strings.ToUpper(instr))
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }
	fmt.Fprintf(h, "%d|%s|%s|%s", n, norm(strings.Join(src, ",")), norm(strings.Join(dst, ",")), norm(strings.Join(stmts, ";")))
	return fmt.Sprintf("%08x", h.Sum32())
}

// memberNamesOf lists the members of the structure a reference's parent
// names ("arr[i]" of "arr[i].qos"), as the library declares them.
func (c *rungCtx) memberNamesOf(ref string) []string {
	cut := strings.LastIndexByte(ref, '.')
	if cut < 0 {
		return nil
	}
	w := &stWriter{lw: c.lw}
	u := c.lw.types[strings.ToLower(strings.TrimSpace(w.rawType(parseSTExpr(ref[:cut]))))]
	if u == nil {
		return nil
	}
	var out []string
	for _, m := range u.Members {
		out = append(out, m.Name+":"+memberClass(m, 0))
	}
	return out
}

// memberClass is importer.memberClass from the nautilus types: what the
// member's memory layout depends on.
func memberClass(m udtMember, depth int) string {
	dim := ""
	if m.Dim > 0 {
		dim = "[" + strconv.Itoa(m.Dim) + "]"
	}
	switch {
	case m.Str:
		return "STRING" + dim
	case m.Struct != nil && depth <= 8:
		var parts []string
		for _, sm := range m.Struct.Members {
			parts = append(parts, memberClass(sm, depth+1))
		}
		return "{" + strings.Join(parts, ",") + "}" + dim
	}
	return strings.ToUpper(m.DataType) + dim
}

// rangeRuns finds the byte-range copies a box's pragmas mark, keyed by the
// run's first assignment. A run an edit broke is refused by name.
type rangeRun struct {
	end   int
	instr string
	n     int
	sig   string
	bad   string
}

func rangeRuns(as []ld.Assignment) map[int]rangeRun {
	runs := map[int]rangeRun{}
	for i, a := range as {
		instr, k, n, sig := rangePragma(a)
		if instr == "" {
			continue
		}
		start := i - k + 1
		run := rangeRun{end: i, instr: instr, n: n, sig: sig}
		if k < 1 || n < 2 || start < 0 {
			run.bad = "marks " + strconv.Itoa(k) + " assignments of a length of " + strconv.Itoa(n) + ", and the box has " + strconv.Itoa(i+1) + " up to it"
			start = i
		} else {
			for j := start; j <= i; j++ {
				if j < i {
					if in, _, _, _ := rangePragma(as[j]); in != "" {
						run.bad = "overlaps another marked copy"
					}
				}
				fb, _ := splitRef(as[start].Target)
				fv, _ := splitRef(refText(as[start].Value))
				tb, _ := splitRef(as[j].Target)
				vb, _ := splitRef(refText(as[j].Value))
				if refText(as[j].Value) == "" || !strings.EqualFold(fb, tb) || !strings.EqualFold(fv, vb) {
					run.bad = "is not " + strconv.Itoa(k) + " plain copies from one tag into another"
				}
			}
		}
		runs[start] = run
	}
	return runs
}

// rangeText gives the run back as COP(first source, first target, n): the
// first assignment copies the operand the range started at.
func (c *rungCtx) rangeText(as []ld.Assignment, i int, run rangeRun) (string, bool) {
	marked := ld.PrintAssignments(as[i : run.end+1])
	if run.bad != "" {
		c.lw.diag(ruleDataOp, c.r.Line, c.r.Name, "{ %s }: the @logix %sRANGE pragma %s; fix the run or delete the pragma", marked, run.instr, run.bad)
		return "", false
	}
	// The pragma holds only if the marked assignments, the length and both
	// structures are exactly what the import wrote.
	var stmts []string
	for _, a := range as[i : run.end+1] {
		stmts = append(stmts, a.Target+" := "+refText(a.Value))
	}
	if rangeSig(run.instr, run.n, c.memberNamesOf(refText(as[i].Value)), c.memberNamesOf(as[i].Target), stmts) != run.sig {
		c.lw.diag(ruleDataOp, c.r.Line, c.r.Name, "{ %s }: the @logix %sRANGE pragma no longer matches what the import wrote (an assignment, the length or a structure's members changed); restore it or write the copy as a COP of your own", marked, run.instr)
		return "", false
	}
	src, ok1 := c.ref(refText(as[i].Value))
	dst, ok2 := c.ref(as[i].Target)
	if !ok1 || !ok2 {
		return "", false
	}
	return run.instr + "(" + src + "," + dst + "," + strconv.Itoa(run.n) + ")", true
}
