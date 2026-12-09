package st

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/ir"
)

// ConstInit folds vd's initial value exactly as lowering does
// (constValue): the same evaluator, so a value is nautilus's own and an
// initializer lowering refuses is refused with lowering's reason. file is
// the parsed source the declaration is in: its TYPEs and VAR_GLOBAL
// CONSTANT blocks are in scope. blocks are the POU's own VAR blocks; a
// VAR CONSTANT among them declared before vd is in scope too, as it is
// when the POU is lowered.
//
// A writer that translates a declaration (logix/writer) uses it for an
// initializer that is more than a literal (`y : DINT := 2 + 3`), which
// it would otherwise have no value for (#1816). A source that fails to
// declare its types or constants here fails the fold: the caller refuses
// the initializer rather than guess.
func ConstInit(file *Program, blocks []VarBlock, vd VarDecl) (ir.Value, error) {
	if vd.Initial == nil {
		return ir.Value{}, fmt.Errorf("%s has no initial value", vd.Name)
	}
	l, err := constLowerer(file, blocks, vd.Pos)
	if err != nil {
		return ir.Value{}, err
	}
	t, err := l.resolveType(vd.Type)
	if err != nil {
		return ir.Value{}, err
	}
	switch t.Kind {
	case ir.TypeBool, ir.TypeInt, ir.TypeReal, ir.TypeTime, ir.TypeString:
	default:
		return ir.Value{}, fmt.Errorf("a %s is not a value one initial value folds to", t)
	}
	if t.Enum != nil {
		return ir.Value{}, fmt.Errorf("an enumeration's initial value is one of its members")
	}
	return l.constValue(vd.Initial, t)
}

// constLowerer is a lowerer with file's TYPEs and constants and the VAR
// CONSTANTs of blocks declared before at. blocks' other variables are in
// scope as variables, so an expression that reads one is refused as
// lowering refuses it (no constant), not as an undeclared name; one whose
// type does not resolve here is left out.
func constLowerer(file *Program, blocks []VarBlock, at Pos) (*lowerer, error) {
	l := newLowerer(file, nil)
	if err := l.collectTypeShells(); err != nil {
		return nil, err
	}
	if err := l.collectGlobalConsts(); err != nil {
		return nil, err
	}
	if err := l.collectTypes(); err != nil {
		return nil, err
	}
	for _, vb := range blocks {
		if !vb.Constant {
			kind := varKindFor(vb.Kind)
			for _, vd := range vb.Variables {
				t, err := l.resolveType(vd.Type)
				if err != nil {
					continue
				}
				sym := symbol{name: vd.Name, slot: len(l.scope), typ: t, kind: kind}
				if kind == ir.VarGlobal {
					sym.slot, sym.global = -1, vd.Name
				}
				l.scope[ir.NameKey(vd.Name)] = sym
			}
			continue
		}
		for _, vd := range vb.Variables {
			if vd.Pos.Line > at.Line || vd.Pos.Line == at.Line && vd.Pos.Col >= at.Col {
				continue
			}
			if err := l.declareConst(vb, vd, l.consts); err != nil {
				return nil, err
			}
		}
	}
	return l, nil
}
