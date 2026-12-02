package st

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Global function-block instances (IEC 61131-3 VAR_GLOBAL of a block type,
// reached through VAR_EXTERNAL).
//
// A tag may hold a block instance. One PROGRAM calls it; that program owns
// its state and may use it as it uses a local instance. Every other POU
// reads its inputs and outputs and writes its inputs, which the caller's
// next call takes in. The IEC reading is that outputs are written only by
// the block and internals are not visible outside it; a vendor's
// controller-scoped block tag (a Logix AOI tag) follows the same rule.
//
// Within one source this file checks what one POU does. That two PROGRAMs
// call the same instance is the project's to see (runtime: one caller per
// global instance), since each PROGRAM lowers on its own.

// instUse is one access to a member of a global block instance.
type instUse struct {
	global string // the tag as written
	def    *ir.FBDef
	slot   int
	pos    Pos
	write  bool
}

// globalInstance reports whether e is a global block instance itself (not
// an element or member of one): the GlobalRef and its block.
func globalInstance(e ir.Expr) (*ir.GlobalRef, *ir.FBDef, bool) {
	g, ok := e.(*ir.GlobalRef)
	if !ok || g.T == nil || g.T.Kind != ir.TypeFB || g.T.FB == nil {
		return nil, nil, false
	}
	return g, g.T.FB, true
}

// noteInstRead records a member read on a global block instance.
func (l *lowerer) noteInstRead(obj ir.Expr, idx int, pos Pos) {
	if g, def, ok := globalInstance(obj); ok {
		l.instUses = append(l.instUses, instUse{global: g.Name, def: def, slot: idx, pos: pos})
	}
}

// noteInstWrite records an assignment that reaches into a global block
// instance: the member directly under the instance is what it writes.
func (l *lowerer) noteInstWrite(lv ir.LValue, pos Pos) {
	var top *ir.MemberRef
	for cur := ir.Expr(lv); ; {
		switch n := cur.(type) {
		case *ir.MemberRef:
			if _, _, ok := globalInstance(n.Object); ok {
				top = n
			}
			cur = n.Object
			continue
		case *ir.IndexRef:
			cur = n.Array
			continue
		case *ir.BitRef:
			// Mix1.N.3 := TRUE writes N.
			cur = n.Object
			continue
		}
		break
	}
	if top == nil {
		return
	}
	g, def, _ := globalInstance(top.Object)
	l.instUses = append(l.instUses, instUse{global: g.Name, def: def, slot: top.FieldIdx, pos: pos, write: true})
}

// noteInstCall records that this POU calls global instance name.
func (l *lowerer) noteInstCall(name string) {
	if l.irProg.GlobalInstanceCalls == nil {
		l.irProg.GlobalInstanceCalls = map[string]bool{}
	}
	l.irProg.GlobalInstanceCalls[name] = true
}

// checkInstUses applies the member rule once the POU's body is lowered,
// when it is known whether this POU calls each instance: the caller may
// read and write any member, as of a local instance; any other POU reads
// inputs and outputs and writes inputs.
func (l *lowerer) checkInstUses() error {
	// Writes first: an assignment's target is also lowered as a member
	// access, which records a read of the same member.
	for _, writes := range []bool{true, false} {
		if err := l.checkInstPass(writes); err != nil {
			return err
		}
	}
	return nil
}

func (l *lowerer) checkInstPass(writes bool) error {
	for _, u := range l.instUses {
		if u.write != writes || l.isProgram && l.callsInstance(u.global) {
			continue
		}
		member := u.def.Slot(u.slot).Name
		switch {
		case u.write && !u.def.IsInput(u.slot):
			return errAt(u.pos, fmt.Errorf("%s.%s is %s of the global block instance %s; only the program that calls %s writes it — others write its inputs",
				u.global, member, slotRole(u.def, u.slot), u.global, u.global))
		case !u.def.IsInput(u.slot) && !u.def.IsOutput(u.slot):
			return errAt(u.pos, fmt.Errorf("%s.%s is %s of the global block instance %s; only the program that calls %s reads it — others read its inputs and outputs",
				u.global, member, slotRole(u.def, u.slot), u.global, u.global))
		}
	}
	return nil
}

func (l *lowerer) callsInstance(name string) bool {
	for n := range l.irProg.GlobalInstanceCalls {
		if ir.NameKey(n) == ir.NameKey(name) {
			return true
		}
	}
	return false
}

// slotRole names what a block's slot is, for a diagnostic.
func slotRole(def *ir.FBDef, i int) string {
	switch {
	case def.IsInput(i):
		return "an input"
	case def.IsOutput(i):
		return "an output"
	case def.IsInOut(i):
		return "an in-out"
	}
	return "an internal variable"
}

// noWholeInstance refuses a block held in a tag — a global instance, or a
// block inside one or inside any other tag — used as a whole value: an
// assignment's source or target, an argument, an output binding. The store
// hands every program the same copy, so a value use would alias it (or
// replace it wholesale); a global instance is used by its members and by
// its one caller's call.
func (l *lowerer) noWholeInstance(e ir.Expr, n Node) error {
	if e == nil || e.ExprType() == nil || e.ExprType().Kind != ir.TypeFB {
		return nil
	}
	cur := e
	for {
		switch x := cur.(type) {
		case *ir.MemberRef:
			cur = x.Object
			continue
		case *ir.IndexRef:
			cur = x.Array
			continue
		case *ir.GlobalRef:
			return errNode(n, fmt.Errorf("%s is a block held in the tag %s; use its members, or call it from its one program — not the whole block as a value", exprLabel(n.(Expression)), x.Name))
		}
		return nil
	}
}
