package writer

import (
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
)

// rangePragma reads `@logix COPRANGE k n` / `CPSRANGE k n` from an
// assignment's comment: the byte-range copy the import spelled member by
// member (logix/importer/copyrange.go), k assignments ending on this one,
// n the COP's length. instr is "" for none.
func rangePragma(a ld.Assignment) (instr string, k, n int) {
	f := strings.Fields(strings.ToUpper(a.Comment))
	for i := 0; i+3 < len(f); i++ {
		if f[i] != "@LOGIX" || (f[i+1] != "COPRANGE" && f[i+1] != "CPSRANGE") {
			continue
		}
		k, e1 := strconv.Atoi(f[i+2])
		n, e2 := strconv.Atoi(strings.TrimSuffix(f[i+3], "*)"))
		if e1 != nil || e2 != nil {
			return "", 0, 0
		}
		return strings.TrimSuffix(f[i+1], "RANGE"), k, n
	}
	return "", 0, 0
}

// rangeRuns finds the byte-range copies a box's pragmas mark, keyed by the
// run's first assignment. A run an edit broke is refused by name.
type rangeRun struct {
	end   int
	instr string
	n     int
	bad   string
}

func rangeRuns(as []ld.Assignment) map[int]rangeRun {
	runs := map[int]rangeRun{}
	for i, a := range as {
		instr, k, n := rangePragma(a)
		if instr == "" {
			continue
		}
		start := i - k + 1
		run := rangeRun{end: i, instr: instr, n: n}
		if k < 1 || n < 2 || start < 0 {
			run.bad = "marks " + strconv.Itoa(k) + " assignments of a length of " + strconv.Itoa(n) + ", and the box has " + strconv.Itoa(i+1) + " up to it"
			start = i
		} else {
			for j := start; j <= i; j++ {
				if j < i {
					if in, _, _ := rangePragma(as[j]); in != "" {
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
	src, ok1 := c.ref(refText(as[i].Value))
	dst, ok2 := c.ref(as[i].Target)
	if !ok1 || !ok2 {
		return "", false
	}
	return run.instr + "(" + src + "," + dst + "," + strconv.Itoa(run.n) + ")", true
}
