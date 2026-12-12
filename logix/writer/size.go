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
	for i := 0; i+2 < len(f); i++ {
		if strings.EqualFold(f[i], "@logix") && strings.EqualFold(f[i+1], "SIZE") {
			arr = strings.TrimSuffix(f[i+2], "*)")
			break
		}
	}
	w := &stWriter{lw: c.lw}
	n, whole, _ := w.wholeCopy(parseSTExpr(arr), parseSTExpr(arr))
	lit, ok := a.Value.(*ld.Lit)
	if arr == "" || !whole || !ok || strings.TrimSpace(lit.Text) != strconv.Itoa(n) || strings.ContainsAny(arr, "[") && !isRef(arr) {
		c.lw.diag(ruleDataOp, c.r.Line, c.r.Name, "{ %s := %s }: the @logix SIZE pragma marks the length of an array %q; the value must be that array's length (%d); fix it or delete the pragma", a.Target, a.Value.IEC(), arr, n)
		return "", false
	}
	src, ok1 := c.ref(arr)
	dst, ok2 := c.ref(a.Target)
	if !ok1 || !ok2 {
		return "", false
	}
	return "SIZE(" + src + ",0," + dst + ")", true
}
