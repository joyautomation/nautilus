package facade

import (
	"context"
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/siemens/live"
	"github.com/joyautomation/nautilus/siemens/webapi"
)

// ── discovery ───────────────────────────────────────────────────────────

// maxDepth bounds the browse into structs and instances.
const maxDepth = 4

// Discover browses the roots and returns what it can bind, and what it
// skipped with why. A root that does not exist is an error: it names the
// tags DB or a program the project says is there.
func Discover(ctx context.Context, c *webapi.Client, roots []Root) ([]Binding, []string, error) {
	bs, skipped, _, err := discover(ctx, c, roots)
	return bs, skipped, err
}

func scopeNote(prefix string) string {
	if prefix == "" {
		return ""
	}
	return " (program " + prefix + ")"
}

// discover is Discover, also counting the members whose browse failed: a
// re-discovery that could not browse all of the CPU (one in the middle of
// a download) is not a layout to adopt.
func discover(ctx context.Context, c *webapi.Client, roots []Root) ([]Binding, []string, int, error) {
	var bs []Binding
	var skipped []string
	failed := 0
	for _, r := range roots {
		sym, err := webapi.Symbol(r.DB)
		if err != nil {
			return nil, nil, 0, err
		}
		if err := walk(ctx, c, sym, r.Prefix, 0, &bs, &skipped, &failed); err != nil {
			if webapi.Code(err) == webapi.CodeNotAStructure { // the CPU's answer for an empty DB
				if r.Empty {
					skipped = append(skipped, r.DB+": no members (the project declares no variable in it)")
					continue
				}
				failed++
				skipped = append(skipped, fmt.Sprintf("%s: the CPU's block has no members, but the project declares variables in it%s: the CPU runs an older download of the project; run naut siemens deploy",
					r.DB, scopeNote(r.Prefix)))
				continue
			}
			return nil, nil, 0, fmt.Errorf("browse %s: %w", sym, err)
		}
	}
	return bs, skipped, failed, nil
}

func walk(ctx context.Context, c *webapi.Client, sym, name string, depth int, bs *[]Binding, skipped *[]string, failed *int) error {
	vs, err := c.Browse(ctx, sym, false)
	if err != nil {
		return err
	}
	for _, v := range vs {
		child := sym + "." + memberSymbol(v.Name)
		cname := v.Name
		if name != "" {
			cname = name + "." + v.Name
		}
		if v.HasChildren || strings.EqualFold(v.Datatype, "struct") {
			if depth+1 >= maxDepth {
				*skipped = append(*skipped, cname+": nested deeper than the facade browses")
				continue
			}
			if err := walk(ctx, c, child, cname, depth+1, bs, skipped, failed); err != nil {
				if !v.HasChildren && webapi.Code(err) == webapi.CodeNotAStructure {
					// Listed as a structure with no children (an FB
					// instance or struct with no members): the CPU's
					// answer for an empty one. Nothing to bind; not a
					// failed browse.
					continue
				}
				*failed++
				*skipped = append(*skipped, fmt.Sprintf("%s: %v", cname, err))
			}
			continue
		}
		if len(v.ArrayDimensions) > 0 {
			*skipped = append(*skipped, cname+": arrays are not bound yet")
			continue
		}
		t, ok := live.IECType(v.Datatype)
		if !ok {
			*skipped = append(*skipped, fmt.Sprintf("%s: type %s is not bound yet", cname, v.Datatype))
			continue
		}
		*bs = append(*bs, Binding{Name: cname, Symbol: child, Type: t, Parent: sym, Member: v.Name})
	}
	return nil
}

// memberSymbol quotes a member name that is not a plain identifier.
func memberSymbol(n string) string {
	if s, err := webapi.Symbol("x", n); err == nil {
		return strings.TrimPrefix(s, `"x".`)
	}
	return n
}

// points is the bindings as the poller's points.
func points(bs []Binding) []live.Point {
	out := make([]live.Point, len(bs))
	for i, b := range bs {
		out[i] = live.Point{Name: b.Name, Symbol: b.Symbol, Type: b.Type, Area: "DB"} // the facade binds data block members only
	}
	return out
}
