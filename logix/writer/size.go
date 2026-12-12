package writer

import (
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
)

// sizeOf folds `{ n := 8 (* @logix SIZE arr *) }` back into
// SIZE(arr,0,n). The import writes SIZE of a fixed array as its length;
// the pragma names the array. It folds only while the literal is still the
// array's length (an edit to either is refused, not silently written).
func (c *rungCtx) sizeOf(a ld.Assignment) (string, bool) {
	f := strings.Fields(a.Comment)
	arr := ""
	if len(f) == 3 && strings.EqualFold(f[0], "@logix") && strings.EqualFold(f[1], "SIZE") {
		arr = f[2]
	}
	// The marked name must be a one-dimensional array of the declared
	// length; a structure or a scalar is not one.
	n, isArray := 0, false
	if arr != "" && isRef(arr) {
		w := &stWriter{lw: c.lw}
		if m := arrayRe.FindStringSubmatch(strings.TrimSpace(w.rawType(parseSTExpr(arr)))); m != nil && m[3] == "" {
			lo, _ := strconv.Atoi(m[1])
			hi, _ := strconv.Atoi(m[2])
			n, isArray = hi-lo+1, true
		}
	}
	lit, ok := a.Value.(*ld.Lit)
	if !isArray || !ok || strings.TrimSpace(lit.Text) != strconv.Itoa(n) {
		c.lw.diag(ruleDataOp, c.r.Line, c.r.Name, "{ %s := %s }: the @logix SIZE pragma marks the length of a one-dimensional array (%q); the value must be that array's length (%d); fix it or delete the pragma", a.Target, a.Value.IEC(), arr, n)
		return "", false
	}
	src, ok1 := c.ref(arr)
	dst, ok2 := c.ref(a.Target)
	if !ok1 || !ok2 {
		return "", false
	}
	return "SIZE(" + src + ",0," + dst + ")", true
}
