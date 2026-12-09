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
// when the POU is lowered. libs are the project's other sources (a
// library, a GVL): their TYPEs and VAR_GLOBAL CONSTANT blocks are in scope
// after file's own, as when the sources are composed for lowering; a name
// file declares wins.
//
// A writer that translates a declaration (logix/writer) uses it for an
// initializer that is more than a literal (`y : DINT := 2 + 3`), which
// it would otherwise have no value for (#1816). A source that fails to
// declare its types or constants here fails the fold: the caller refuses
// the initializer rather than guess.
func ConstInit(file *Program, blocks []VarBlock, vd VarDecl, libs ...*Program) (ir.Value, error) {
	if vd.Initial == nil {
		return ir.Value{}, fmt.Errorf("%s has no initial value", vd.Name)
	}
	l, err := constLowerer(composeDecls(file, libs), blocks, vd.Pos)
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

// composeDecls is a source holding file's TYPEs and VAR_GLOBAL CONSTANT
// blocks, then those of libs that file does not declare by name.
func composeDecls(file *Program, libs []*Program) *Program {
	if len(libs) == 0 {
		return file
	}
	out := &Program{Name: file.Name, TypeDecls: file.TypeDecls, GlobalConsts: file.GlobalConsts}
	types, consts := map[string]bool{}, map[string]bool{}
	for _, td := range file.TypeDecls {
		types[ir.NameKey(td.Name)] = true
	}
	for _, vb := range file.GlobalConsts {
		for _, vd := range vb.Variables {
			consts[ir.NameKey(vd.Name)] = true
		}
	}
	for _, lib := range libs {
		if lib == nil {
			continue
		}
		for _, td := range lib.TypeDecls {
			if !types[ir.NameKey(td.Name)] {
				types[ir.NameKey(td.Name)] = true
				out.TypeDecls = append(out.TypeDecls, td)
			}
		}
		for _, vb := range lib.GlobalConsts {
			kept := vb
			kept.Variables = nil
			for _, vd := range vb.Variables {
				if !consts[ir.NameKey(vd.Name)] {
					consts[ir.NameKey(vd.Name)] = true
					kept.Variables = append(kept.Variables, vd)
				}
			}
			out.GlobalConsts = append(out.GlobalConsts, kept)
		}
	}
	return out
}
