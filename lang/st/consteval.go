package st

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/ir"
)

// ConstInit folds vd's initial value exactly as lowering does
// (constValue): the same evaluator, so a value is nautilus's own and an
// initializer lowering refuses is refused with lowering's reason.
//
// file is the parsed source the declaration is in, and libs the
// project's library sources (a GVL among them). They are composed as a
// project lowers them, libraries ahead of the file: their TYPEs and
// VAR_GLOBAL CONSTANT blocks are in scope, and one declared twice is
// refused as lowering refuses it. blocks are the POU's VAR blocks in the
// order lowering declares them: as written (a FUNCTION_BLOCK's slots lie
// in FBVarBlocks' order, but its declarations fold in source order). A VAR CONSTANT declared
// ahead of vd in that order is in scope; the other variables ahead of vd
// are in scope as variables, so an initializer that reads one is refused
// as lowering refuses it (no constant).
//
// A writer that translates a declaration (logix/writer) uses it for every
// scalar initializer (#1816): an expression has no other value there, and
// a literal is then checked as nautilus checks it (its type's range).
func ConstInit(file *Program, blocks []VarBlock, vd VarDecl, libs ...*Program) (ir.Value, error) {
	if vd.Initial == nil {
		return ir.Value{}, fmt.Errorf("%s has no initial value", vd.Name)
	}
	l, own, err := constLowerer(composeDecls(file, libs), blocks, &vd)
	if err != nil {
		return ir.Value{}, err
	}
	if own == nil {
		return ir.Value{}, fmt.Errorf("%s is not declared in the blocks given", vd.Name)
	}
	switch {
	case own.Kind == "VAR_IN_OUT":
		return ir.Value{}, fmt.Errorf("VAR_IN_OUT %s: no initial value — the caller's variable supplies it", vd.Name)
	case varKindFor(own.Kind) == ir.VarGlobal && !own.Constant:
		return ir.Value{}, fmt.Errorf("%s %s: an initial value is not applied to a tag — give it an init: in the manifest instead", own.Kind, vd.Name)
	}
	t, err := l.resolveType(vd.Type)
	if err != nil {
		return ir.Value{}, err
	}
	switch {
	case t.Kind == ir.TypeBool || t.Kind == ir.TypeInt || t.Kind == ir.TypeReal || t.Kind == ir.TypeTime || t.Kind == ir.TypeString:
	case t.Kind == ir.TypeArray && (t.Elem.Kind == ir.TypeBool || t.Elem.Kind == ir.TypeReal || t.Elem.Kind == ir.TypeInt && t.Elem.Enum == nil):
		// a one-dimensional array of numbers or BOOLs, from its [...] list
	default:
		return ir.Value{}, fmt.Errorf("a %s is not a value one initial value folds to", t)
	}
	return l.constValue(vd.Initial, t)
}

// ConstExpr folds e, an expression a POU's body reads where a typeName is
// expected (a timer's PT: TIME), as lowering folds it: folded is whether e
// is a constant (T#1s - T#5s, TO_TIME(-5000), N * 2), and v its value.
// An expression that reads a variable is no constant (folded false, no
// error): its value is the run time's. err is set when e neither lowers
// nor reads anything but constants, which no run time gives a value.
// file, blocks and libs are as for ConstInit; every block is declared, as
// for a statement after the declarations.
func ConstExpr(file *Program, blocks []VarBlock, e Expression, typeName string, libs ...*Program) (v ir.Value, folded bool, err error) {
	l, _, err := constLowerer(composeDecls(file, libs), blocks, nil)
	if err != nil {
		return ir.Value{}, false, err
	}
	t, err := l.resolveType(&ScalarType{Name: typeName})
	if err != nil {
		return ir.Value{}, false, err
	}
	x, err := l.lowerExprHint(e, t)
	if err != nil {
		for _, r := range ExprRefs(e) {
			if _, isConst := l.consts[ir.NameKey(r.Root)]; !isConst {
				// A name the folder does not know as a constant: a
				// variable it could not type, a manifest tag. Its value
				// is the run time's.
				return ir.Value{}, false, nil
			}
		}
		return ir.Value{}, false, err
	}
	v, folded = ir.ConstValue(x)
	return v, folded, nil
}

// FBVarBlocks are fb's VAR blocks in the order its slots lie
// (FBDef.AllSlots; lowerFBBody declares them in source order): VAR_INPUT,
// VAR_OUTPUT, VAR_IN_OUT, the block's own VARs
// (VAR CONSTANT among them), then VAR_GLOBAL and VAR_EXTERNAL, each group
// as written.
func FBVarBlocks(fb *FunctionBlockDecl) []VarBlock {
	var inputs, outputs, inouts, internals, globals []VarBlock
	for _, vb := range fb.VarBlocks {
		switch vb.Kind {
		case "VAR_INPUT":
			inputs = append(inputs, vb)
		case "VAR_OUTPUT":
			outputs = append(outputs, vb)
		case "VAR_IN_OUT":
			inouts = append(inouts, vb)
		case "VAR_GLOBAL", "VAR_EXTERNAL":
			globals = append(globals, vb)
		default:
			internals = append(internals, vb)
		}
	}
	var blocks []VarBlock
	blocks = append(blocks, inputs...)
	blocks = append(blocks, outputs...)
	blocks = append(blocks, inouts...)
	blocks = append(blocks, internals...)
	return append(blocks, globals...)
}

// constLowerer is a lowerer with file's TYPEs and constants, and blocks'
// declarations up to stop declared as collectVars declares them: a VAR
// CONSTANT folded into the POU's constants (a VAR_GLOBAL CONSTANT with
// lowering's duplicate check), any other variable in scope as a variable
// (one whose type does not resolve here is left out). own is the block
// stop is declared in; with stop nil every block is declared.
func constLowerer(file *Program, blocks []VarBlock, stop *VarDecl) (l *lowerer, own *VarBlock, err error) {
	l = newLowerer(file, nil)
	if err := l.collectTypeShells(); err != nil {
		return nil, nil, err
	}
	if err := l.collectGlobalConsts(); err != nil {
		return nil, nil, err
	}
	if err := l.collectTypes(); err != nil {
		return nil, nil, err
	}
	for i, vb := range blocks {
		kind := varKindFor(vb.Kind)
		for _, vd := range vb.Variables {
			if stop != nil && vd.Name == stop.Name && vd.Pos == stop.Pos {
				return l, &blocks[i], nil
			}
			switch {
			case vb.Constant && kind == ir.VarGlobal:
				if err := l.declareConst(vb, vd, l.consts); err != nil {
					return nil, nil, err
				}
			case vb.Constant:
				// As collectVars: a local constant takes its place in the
				// POU's constants, over a project constant of its name.
				t, err := l.resolveType(vd.Type)
				if err != nil {
					return nil, nil, errAt(vd.Pos, fmt.Errorf("VAR %s: %w", vd.Name, err))
				}
				v := ir.Zero(t)
				if vd.Initial != nil {
					if v, err = l.constValue(vd.Initial, t); err != nil {
						return nil, nil, errAt(vd.Pos, fmt.Errorf("VAR %s initial: %w", vd.Name, err))
					}
				}
				l.consts[ir.NameKey(vd.Name)] = constSym{name: vd.Name, val: v, typ: t, what: "VAR CONSTANT"}
			default:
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
		}
	}
	return l, nil, nil
}

// composeDecls is the source a project lowers file in: the libraries'
// TYPEs and VAR_GLOBAL CONSTANT blocks ahead of file's own
// (stproject.PreludeParts joins them ahead), so a name declared twice is
// refused as lowering refuses it.
func composeDecls(file *Program, libs []*Program) *Program {
	if len(libs) == 0 {
		return file
	}
	out := &Program{Name: file.Name}
	for _, lib := range libs {
		if lib == nil {
			continue
		}
		out.TypeDecls = append(out.TypeDecls, lib.TypeDecls...)
		out.GlobalConsts = append(out.GlobalConsts, lib.GlobalConsts...)
	}
	out.TypeDecls = append(out.TypeDecls, file.TypeDecls...)
	out.GlobalConsts = append(out.GlobalConsts, file.GlobalConsts...)
	return out
}
