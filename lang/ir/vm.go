package ir

import "fmt"

// Host exposes the surrounding PLC runtime to the IR VM.
// The engine integration (phase 3) adapts the tentacle variable store to this interface.
type Host interface {
	ReadGlobal(name string) (Value, error)
	WriteGlobal(name string, v Value) error
	NowMs() int64
}

// EvalCtx is the per-scan evaluation state. A fresh ctx is used per Run call;
// the Frame (retained state) is stable across scans.
type EvalCtx struct {
	Program *Program
	Frame   *Frame
	Host    Host

	// control-flow sentinels
	returning    bool
	exitLoop     bool // EXIT — break out of the innermost loop
	continueLoop bool // CONTINUE — skip to the next iteration
}

// DivZeroCounter is an optional Host extension. A host that implements it
// is told about every integer or REAL division (and MOD) by zero the VM
// evaluates, wherever it happens — program body, FUNCTION, or FB body —
// because they all share the host. The VM yields 0 and keeps going (see
// docs/functions.md, "Operators"); the counter is how a controller surfaces
// the fault without faulting the scan, the way Logix raises S:V.
type DivZeroCounter interface {
	DivZero()
}

// MemberWriter is an optional Host extension. An assignment that reaches
// into a global (`S.Speed := 60`, `Tbl[3] := 0`, `Line.Steps[2].Mode :=
// Run`) is a read-modify-write of the whole aggregate, because the host
// holds whole tags. A host that implements MemberWriter is handed the new
// whole value together with the path the program actually assigned, so it
// can land only that part and leave every other member as whatever it
// holds by then (#578: an external write to a sibling member that arrives
// mid-scan must not be overwritten by the program's stale copy). A host
// without it gets the whole value through WriteGlobal, as before, and so
// does any host for a path deeper than MaxMemberDepth.
type MemberWriter interface {
	WriteGlobalMember(name string, whole Value, path MemberPath) error
}

// MaxMemberDepth is the deepest member path a MemberWriter is handed; an
// assignment deeper than this is reported as a write of the whole global.
const MaxMemberDepth = 16

// MemberPath is the part of a global an assignment reached into, as a
// sequence of steps from the root: a struct member or a function-block pin
// (field, by index) or an array element (by 0-based offset into Arr, the
// declared lower bound already taken off), and, for an assignment to part
// of an integer — a bit (`S.Word.3 := TRUE`, `W.3 := TRUE`) or an IEC
// partial access (`W.%B1 := 16#FF`) — the bits of that integer it set
// (Bits). A path with no steps and Bits set is part of a global integer
// itself. It is a plain value, with no pointers, so handing one to a host
// costs no allocation.
type MemberPath struct {
	n     int
	idx   [MaxMemberDepth]int32
	field uint16 // bit i: step i is a field
	bits  uint64 // non-zero: only these bits of the integer at the path
}

// memberPath converts writeLValue's leaf-first chain; ok is false when the
// chain is deeper than MaxMemberDepth.
func memberPath(chain []accessor) (p MemberPath, ok bool) {
	if len(chain) > MaxMemberDepth {
		return p, false
	}
	p.n = len(chain)
	for i := range chain {
		a := chain[len(chain)-1-i]
		if a.isField {
			p.idx[i] = int32(a.fieldIdx)
			p.field |= 1 << uint(i)
		} else {
			p.idx[i] = int32(a.arrIdx)
		}
	}
	return p, true
}

// Len is the number of steps below the root.
func (p MemberPath) Len() int { return p.n }

// Step returns the i-th step below the root (0 = the root's own member or
// element): its index, and whether it is a field (else an array element).
func (p MemberPath) Step(i int) (index int, field bool) {
	return int(p.idx[i]), p.field&(1<<uint(i)) != 0
}

// Bits is the mask of the bits the assignment set in the integer the path
// ends at (bit i of the integer is bit i of the mask), or 0 when it
// assigned that value whole.
func (p MemberPath) Bits() uint64 { return p.bits }

func isZeroDivisor(v Value) bool {
	if v.Kind == TypeReal {
		return v.F == 0
	}
	return v.I == 0
}

// Run executes one scan of the program body against the frame.
//
// Every VAR_TEMP slot (Program.Temps) starts the call at its declared
// initial value, or its type's zero: IEC 61131-3 temporaries are scratch for
// one execution of the POU and never carry a value from the previous scan or
// call (#203). A FUNCTION_BLOCK body runs through here on each call with
// the instance's slots as the frame, so its temps reset per call too.
func Run(prog *Program, frame *Frame, host Host) error {
	for _, i := range prog.Temps {
		prog.Slots[i].resetInto(&frame.Slots[i])
	}
	ctx := &EvalCtx{Program: prog, Frame: frame, Host: host}
	return execBlock(ctx, prog.Body)
}

func execBlock(ctx *EvalCtx, stmts []Stmt) error {
	for _, s := range stmts {
		if err := execStmt(ctx, s); err != nil {
			return err
		}
		if ctx.returning || ctx.exitLoop || ctx.continueLoop {
			return nil
		}
	}
	return nil
}

func execStmt(ctx *EvalCtx, s Stmt) error {
	switch n := s.(type) {
	case *Assign:
		v, err := evalExpr(ctx, n.Value)
		if err != nil {
			return err
		}
		if n.Wrap != nil && v.Kind == TypeInt {
			v.I = n.Wrap.Apply(v.I)
		}
		return writeLValue(ctx, n.Target, v)

	case *If:
		cv, err := evalExpr(ctx, n.Cond)
		if err != nil {
			return err
		}
		if cv.B {
			return execBlock(ctx, n.Then)
		}
		return execBlock(ctx, n.Else)

	case *For:
		startV, err := evalExpr(ctx, n.Start)
		if err != nil {
			return err
		}
		endV, err := evalExpr(ctx, n.End)
		if err != nil {
			return err
		}
		step := int64(1)
		if n.Step != nil {
			sv, err := evalExpr(ctx, n.Step)
			if err != nil {
				return err
			}
			step = sv.I
		}
		if step == 0 {
			return fmt.Errorf("FOR step is zero")
		}
		i := startV.I
		for (step > 0 && i <= endV.I) || (step < 0 && i >= endV.I) {
			if n.Ranged && (i < n.Lo || i > n.Hi) {
				return fmt.Errorf("FOR %s: %d is outside %s (%d..%d)", n.Var, i, n.Type, n.Lo, n.Hi)
			}
			ctx.Frame.Slots[n.Slot] = IntVal(i)
			if s := ctx.Frame.inout.slotRec(n.Slot); s != nil {
				s.mark(MemberPath{}, false) // a FOR counter: the pin whole
			}
			if err := execBlock(ctx, n.Body); err != nil {
				return err
			}
			if ctx.returning {
				return nil
			}
			if ctx.exitLoop {
				ctx.exitLoop = false
				return nil
			}
			if ctx.continueLoop {
				ctx.continueLoop = false
			}
			next := i + step // wraps at 64 bits, as the exit value does
			if (step > 0 && next < i) || (step < 0 && next > i) {
				// Past the 64-bit range: no further pass can run.
				i = next
				break
			}
			i = next
		}
		if n.Wrap != nil {
			i = n.Wrap.Apply(i)
		}
		ctx.Frame.Slots[n.Slot] = IntVal(i)
		if s := ctx.Frame.inout.slotRec(n.Slot); s != nil {
			s.mark(MemberPath{}, false)
		}
		return nil

	case *While:
		const guard = 1_000_000 // bound to prevent scan-hang from runaway loop
		for i := 0; i < guard; i++ {
			cv, err := evalExpr(ctx, n.Cond)
			if err != nil {
				return err
			}
			if !cv.B {
				return nil
			}
			if err := execBlock(ctx, n.Body); err != nil {
				return err
			}
			if ctx.returning {
				return nil
			}
			if ctx.exitLoop {
				ctx.exitLoop = false
				return nil
			}
			if ctx.continueLoop {
				ctx.continueLoop = false
			}
		}
		return fmt.Errorf("WHILE exceeded iteration guard")

	case *Repeat:
		const guard = 1_000_000
		for i := 0; i < guard; i++ {
			if err := execBlock(ctx, n.Body); err != nil {
				return err
			}
			if ctx.returning {
				return nil
			}
			if ctx.exitLoop {
				ctx.exitLoop = false
				return nil
			}
			if ctx.continueLoop {
				ctx.continueLoop = false
			}
			cv, err := evalExpr(ctx, n.Cond)
			if err != nil {
				return err
			}
			if cv.B {
				return nil
			}
		}
		return fmt.Errorf("REPEAT exceeded iteration guard")

	case *Case:
		sv, err := evalExpr(ctx, n.Expr)
		if err != nil {
			return err
		}
		for _, cl := range n.Clauses {
			for _, vExpr := range cl.Values {
				vv, err := evalExpr(ctx, vExpr)
				if err != nil {
					return err
				}
				if valEq(sv, vv) {
					return execBlock(ctx, cl.Body)
				}
			}
			for _, r := range cl.Ranges {
				lo, err := evalExpr(ctx, r.Lo)
				if err != nil {
					return err
				}
				hi, err := evalExpr(ctx, r.Hi)
				if err != nil {
					return err
				}
				if compareValues(sv, lo) >= 0 && compareValues(sv, hi) <= 0 {
					return execBlock(ctx, cl.Body)
				}
			}
		}
		return execBlock(ctx, n.Else)

	case *Return:
		ctx.returning = true
		return nil

	case *Exit:
		ctx.exitLoop = true
		return nil

	case *Continue:
		ctx.continueLoop = true
		return nil

	case *ExprStmt:
		_, err := evalExpr(ctx, n.X)
		return err

	case *FBCall:
		var inst *FBInstance
		if n.Instance != nil {
			v, err := evalExpr(ctx, n.Instance)
			if err != nil {
				return err
			}
			inst = v.FB
		} else {
			inst = ctx.Frame.Slots[n.InstanceSlot].FB
		}
		if inst == nil {
			return fmt.Errorf("FB call on uninitialised instance at slot %d", n.InstanceSlot)
		}
		for _, in := range n.Inputs {
			v, err := evalExpr(ctx, in.Value)
			if err != nil {
				return err
			}
			if in.SlotIdx < 0 || in.SlotIdx >= len(inst.Slots) {
				return fmt.Errorf("FB input slot %d out of range", in.SlotIdx)
			}
			// Copy-in: the pin gets its own storage so the block cannot
			// reach back through a shared slice into the caller's variable.
			// A VAR_IN_OUT pin is copied back out after Step instead.
			inst.Slots[in.SlotIdx] = CopyValue(coerceValue(v, n.Def.Slot(in.SlotIdx).Type))
		}
		// VAR_IN_OUT pins of a block type: the caller's instances
		// themselves, for this call only (FBRef). Every pin is restored
		// to its placeholder below, whatever Step returns.
		var held [4]Value
		saved := held[:0]
		for _, r := range n.Refs {
			if r.SlotIdx < 0 || r.SlotIdx >= len(inst.Slots) {
				restoreRefs(inst, n.Refs, saved)
				return fmt.Errorf("FB in-out slot %d out of range", r.SlotIdx)
			}
			v, err := evalExpr(ctx, r.Target)
			if err != nil {
				restoreRefs(inst, n.Refs, saved)
				return err
			}
			if v.Kind != TypeFB || v.FB == nil {
				restoreRefs(inst, n.Refs, saved)
				return fmt.Errorf("FB %s VAR_IN_OUT %s: no instance to pass", n.Def.Name, n.Def.Slot(r.SlotIdx).Name)
			}
			saved = append(saved, inst.Slots[r.SlotIdx])
			inst.Slots[r.SlotIdx] = Value{Kind: TypeFB, FB: v.FB}
		}
		if len(saved) > 0 {
			// A Step that panics (and a host that recovers it) still
			// leaves no reference behind; the restore below is the
			// ordinary path, and restoring twice changes nothing.
			defer restoreRefs(inst, n.Refs, saved)
		}
		stepCtx := FBStepCtx{NowMs: ctx.Host.NowMs(), Host: ctx.Host}
		// A user block's body records what it assigns into its in-out
		// pins, so the copy-back can say exactly that (inout.go). A
		// built-in's pins are written in Go, out of the VM's sight, and
		// keep the whole copy-back.
		var rec *inOutRec
		var frame *Frame
		if n.Def.Body != nil && len(n.Def.InOuts) > 0 {
			if live := inst.StepFrame().inout; live != nil {
				// An instance already being stepped, re-entered: its copy-in
				// replaces the outer call's pins, so the outer call takes
				// them whole, and this call is not recorded (the old rule).
				for i := range live.slots {
					live.slots[i].all, live.slots[i].paths = true, live.slots[i].paths[:0]
				}
			} else if rec = inst.startInOut(n.Def); rec != nil {
				frame = inst.StepFrame()
				frame.inout = rec
			}
		}
		err := n.Def.Step(inst, stepCtx)
		restoreRefs(inst, n.Refs, saved)
		if frame != nil {
			frame.inout = nil
		}
		if err != nil {
			return err
		}
		for _, out := range n.Outputs {
			if out.SlotIdx < 0 || out.SlotIdx >= len(inst.Slots) {
				return fmt.Errorf("FB output slot %d out of range", out.SlotIdx)
			}
			if rec != nil && n.Def.IsInOut(out.SlotIdx) {
				if err := copyBack(ctx, out.Target, inst.Slots[out.SlotIdx], rec.slotRec(out.SlotIdx)); err != nil {
					return err
				}
				continue
			}
			v := inst.Slots[out.SlotIdx]
			if out.Wrap != nil && v.Kind == TypeInt {
				v.I = out.Wrap.Apply(v.I)
			}
			if out.Real && v.Kind == TypeInt {
				v = RealVal(float64(v.I))
			}
			if err := writeLValue(ctx, out.Target, v); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("unknown stmt %T", s)
}

// accessor is one step along a nested lvalue path: either an array subscript
// (arrIdx set) or a struct field (fieldIdx set, isField=true).
type accessor struct {
	arrIdx   int
	fieldIdx int
	isField  bool
}

func writeLValue(ctx *EvalCtx, lv LValue, v Value) error {
	return writeLValueBits(ctx, lv, v, 0)
}

// writeLValueBits is writeLValue for a value of which only bits were
// assigned (0: all of it). A global reports them to a MemberWriter host, so
// a bit write does not count as a write of the whole word.
func writeLValueBits(ctx *EvalCtx, lv LValue, v Value, bits uint64) error {
	// A bit of an integer: read the word, set or clear the bit, write the
	// word back through whatever lvalue it is.
	if b, ok := lv.(*BitRef); ok {
		word, err := evalExpr(ctx, b.Object)
		if err != nil {
			return err
		}
		m := b.mask()
		if b.Width > 1 {
			word.I = word.I&^(m<<uint(b.Bit)) | (v.I&m)<<uint(b.Bit)
		} else if v.B {
			word.I |= m << uint(b.Bit)
		} else {
			word.I &^= m << uint(b.Bit)
		}
		// The bits set in the word: the part's, or, for a bit of a part
		// (w.%B1.3), the bits the outer write set within the part.
		part := uint64(m)
		if bits != 0 {
			part &= bits
		}
		part <<= uint(b.Bit)
		// The sign bit of a signed word narrower than 64 bits (#611): the
		// VM holds the word sign-extended, so setting or clearing the sign
		// sets every bit above it too, and those bits are assigned with it.
		// Reporting them keeps a commit that merges by bit (#578) from
		// pairing the program's sign with an outside writer's upper bits.
		if s := uint(b.Sign); s != 0 && part>>s&1 != 0 {
			word.I = word.I << (63 - s) >> (63 - s)
			part |= ^uint64(0) << s
		}
		return writeLValueBits(ctx, b.Object, word, part)
	}
	// Collect accessors while descending to the root slot / global.
	// The chain is built leaf-first and applied root-first below.
	var chain []accessor
	cur := lv
	for {
		switch n := cur.(type) {
		case *SlotRef:
			if s := ctx.Frame.inout.slotRec(n.Slot); s != nil {
				p, ok := memberPath(chain)
				p.bits = bits
				s.mark(p, ok)
			}
			return storeAtRoot(&ctx.Frame.Slots[n.Slot], chain, v)
		case *GlobalRef:
			return writeGlobalChain(ctx, n, chain, v, bits)
		case *IndexRef:
			iv, err := evalExpr(ctx, n.Index)
			if err != nil {
				return err
			}
			chain = append(chain, accessor{arrIdx: int(iv.I)})
			inner, ok := n.Array.(LValue)
			if !ok {
				return fmt.Errorf("cannot assign through non-lvalue array base %T", n.Array)
			}
			cur = inner
		case *MemberRef:
			chain = append(chain, accessor{fieldIdx: n.FieldIdx, isField: true})
			inner, ok := n.Object.(LValue)
			if !ok {
				return fmt.Errorf("cannot assign through non-lvalue object base %T", n.Object)
			}
			cur = inner
		default:
			return fmt.Errorf("unknown lvalue %T", lv)
		}
	}
}

// writeGlobalChain stores v at chain (leaf first) inside global n, of which
// only bits were assigned (0: all of it).
func writeGlobalChain(ctx *EvalCtx, n *GlobalRef, chain []accessor, v Value, bits uint64) error {
	if len(chain) == 0 {
		if bits != 0 {
			if mw, ok := ctx.Host.(MemberWriter); ok {
				return mw.WriteGlobalMember(n.Name, v, MemberPath{bits: bits})
			}
		}
		// CloneValue: a block in the value (a tag's array of them) must
		// not stay shared with the program's copy (globalinst.go).
		return ctx.Host.WriteGlobal(n.Name, CloneValue(v))
	}
	// Reaching into a field/element of a global: the tag store holds the
	// whole aggregate, so read-modify-write it. This is the same thing a
	// program used to have to spell out by hand ("copy → mutate the local →
	// assign the whole struct back").
	cur, err := ctx.Host.ReadGlobal(n.Name)
	if err != nil {
		return err
	}
	// CloneValue, not CopyValue: the store's value is shared with every
	// reader, and a block in it (a global instance, or a GVL's array of
	// them) must be copied too, so the write never lands in the stored one.
	cur = CloneValue(coerceValue(cur, n.T))
	if err := storeAtRoot(&cur, chain, v); err != nil {
		return fmt.Errorf("assign to %s: %w", n.Name, err)
	}
	if mw, ok := ctx.Host.(MemberWriter); ok {
		if p, ok := memberPath(chain); ok {
			p.bits = bits
			return mw.WriteGlobalMember(n.Name, cur, p)
		}
	}
	return ctx.Host.WriteGlobal(n.Name, cur)
}

// storeAtRoot walks the chain (built leaf-first) in reverse so we traverse
// the aggregate from root outward, then writes v at the leaf position.
func storeAtRoot(root *Value, chain []accessor, v Value) error {
	target := root
	for i := len(chain) - 1; i >= 0; i-- {
		a := chain[i]
		if a.isField {
			// A function-block instance addresses its pins by slot, not by
			// struct field — `t1.PT := T#5S` and `fb.OUT.VALUE` both land here.
			if target.Kind == TypeFB {
				if target.FB == nil || a.fieldIdx < 0 || a.fieldIdx >= len(target.FB.Slots) {
					return fmt.Errorf("FB pin index %d out of bounds", a.fieldIdx)
				}
				target = &target.FB.Slots[a.fieldIdx]
				continue
			}
			if a.fieldIdx < 0 || a.fieldIdx >= len(target.Fld) {
				return fmt.Errorf("field index %d out of bounds", a.fieldIdx)
			}
			target = &target.Fld[a.fieldIdx]
		} else {
			if a.arrIdx < 0 || a.arrIdx >= len(target.Arr) {
				return fmt.Errorf("index %d out of bounds [0..%d]", a.arrIdx, len(target.Arr)-1)
			}
			target = &target.Arr[a.arrIdx]
		}
	}
	*target = CopyValue(v)
	return nil
}

func evalExpr(ctx *EvalCtx, e Expr) (Value, error) {
	switch n := e.(type) {
	case *Lit:
		return n.V, nil
	case *SlotRef:
		return ctx.Frame.Slots[n.Slot], nil
	case *GlobalRef:
		v, err := ctx.Host.ReadGlobal(n.Name)
		if err != nil {
			return Value{}, err
		}
		return coerceValue(v, n.T), nil
	case *BinOp:
		l, err := evalExpr(ctx, n.L)
		if err != nil {
			return Value{}, err
		}
		r, err := evalExpr(ctx, n.R)
		if err != nil {
			return Value{}, err
		}
		if (n.Op == OpDiv || n.Op == OpMod) && isZeroDivisor(r) {
			if c, ok := ctx.Host.(DivZeroCounter); ok {
				c.DivZero()
			}
		}
		return evalBin(n.Op, l, r, n.T), nil
	case *UnOp:
		x, err := evalExpr(ctx, n.X)
		if err != nil {
			return Value{}, err
		}
		return evalUn(n.Op, x, n.T), nil
	case *IndexRef:
		arr, err := evalExpr(ctx, n.Array)
		if err != nil {
			return Value{}, err
		}
		iv, err := evalExpr(ctx, n.Index)
		if err != nil {
			return Value{}, err
		}
		if iv.I < 0 || int(iv.I) >= len(arr.Arr) {
			return Value{}, ctx.Frame.indexErr(iv.I, len(arr.Arr)-1)
		}
		return arr.Arr[iv.I], nil
	case *BitRef:
		obj, err := evalExpr(ctx, n.Object)
		if err != nil {
			return Value{}, err
		}
		if n.Width > 1 {
			return IntVal(obj.I >> uint(n.Bit) & n.mask()), nil
		}
		return BoolVal(obj.I>>uint(n.Bit)&1 != 0), nil
	case *MemberRef:
		obj, err := evalExpr(ctx, n.Object)
		if err != nil {
			return Value{}, err
		}
		if obj.Kind == TypeFB {
			if obj.FB == nil || n.FieldIdx < 0 || n.FieldIdx >= len(obj.FB.Slots) {
				return Value{}, fmt.Errorf("FB member index %d out of bounds", n.FieldIdx)
			}
			return obj.FB.Slots[n.FieldIdx], nil
		}
		if n.FieldIdx < 0 || n.FieldIdx >= len(obj.Fld) {
			return Value{}, fmt.Errorf("field index %d out of bounds", n.FieldIdx)
		}
		return obj.Fld[n.FieldIdx], nil
	case *Call:
		if n.Fn == nil && n.HostFn == nil {
			return Value{}, fmt.Errorf("call %q has no resolved Fn", n.Name)
		}
		// Arguments go on the frame's scratch stack, not a fresh slice:
		// reserve a window, fill it (a nested call stacks above it, so the
		// window is re-sliced after each argument in case the stack grew),
		// call, pop. Builtins never retain their args slice.
		fr := ctx.Frame
		base := len(fr.scratch)
		for range n.Args {
			fr.scratch = append(fr.scratch, Value{})
		}
		for i, a := range n.Args {
			v, err := evalExpr(ctx, a)
			if err != nil {
				fr.scratch = fr.scratch[:base]
				return Value{}, err
			}
			fr.scratch[base+i] = v
		}
		args := fr.scratch[base : base+len(n.Args) : base+len(n.Args)]
		var res Value
		var err error
		if n.HostFn != nil {
			res, err = n.HostFn(ctx.Host, args)
		} else {
			res, err = n.Fn(args)
		}
		clear(fr.scratch[base:])
		fr.scratch = fr.scratch[:base]
		return res, err
	case *UserCall:
		if n.Def == nil || n.Def.Run == nil {
			return Value{}, fmt.Errorf("user function call has no resolved Def")
		}
		frame := n.Def.acquireFrame()
		for i, a := range n.Args {
			v, err := evalExpr(ctx, a)
			if err != nil {
				n.Def.releaseFrame(frame)
				return Value{}, err
			}
			frame.Slots[i] = CopyValue(coerceValue(v, n.Def.Inputs[i].Type))
		}
		if err := n.Def.Run(frame, ctx.Host); err != nil {
			n.Def.releaseFrame(frame)
			return Value{}, err
		}
		ret := frame.Slots[n.Def.ReturnSlot]
		n.Def.releaseFrame(frame)
		return ret, nil
	}
	return Value{}, fmt.Errorf("unknown expr %T", e)
}

func evalBin(op BinKind, l, r Value, t *Type) Value {
	switch op {
	case OpAdd:
		if t.Kind == TypeReal {
			return RealVal(asFloat(l) + asFloat(r))
		}
		return Value{Kind: t.Kind, I: l.I + r.I}
	case OpSub:
		if t.Kind == TypeReal {
			return RealVal(asFloat(l) - asFloat(r))
		}
		return Value{Kind: t.Kind, I: l.I - r.I}
	case OpMul:
		if t.Kind == TypeReal {
			return RealVal(asFloat(l) * asFloat(r))
		}
		return Value{Kind: t.Kind, I: l.I * r.I}
	case OpDiv:
		if t.Kind == TypeReal {
			rf := asFloat(r)
			if rf == 0 {
				return RealVal(0)
			}
			return RealVal(asFloat(l) / rf)
		}
		if r.I == 0 {
			return Value{Kind: t.Kind}
		}
		return Value{Kind: t.Kind, I: l.I / r.I}
	case OpMod:
		if r.I == 0 {
			return Value{Kind: t.Kind}
		}
		return Value{Kind: t.Kind, I: l.I % r.I}
	case OpEq:
		return BoolVal(valEq(l, r))
	case OpNeq:
		return BoolVal(!valEq(l, r))
	case OpLt:
		if l.Kind == TypeReal || r.Kind == TypeReal {
			return BoolVal(asFloat(l) < asFloat(r))
		}
		return BoolVal(l.I < r.I)
	case OpLte:
		if l.Kind == TypeReal || r.Kind == TypeReal {
			return BoolVal(asFloat(l) <= asFloat(r))
		}
		return BoolVal(l.I <= r.I)
	case OpGt:
		if l.Kind == TypeReal || r.Kind == TypeReal {
			return BoolVal(asFloat(l) > asFloat(r))
		}
		return BoolVal(l.I > r.I)
	case OpGte:
		if l.Kind == TypeReal || r.Kind == TypeReal {
			return BoolVal(asFloat(l) >= asFloat(r))
		}
		return BoolVal(l.I >= r.I)
	case OpAnd:
		if t.Kind == TypeBool {
			return BoolVal(l.B && r.B)
		}
		return Value{Kind: t.Kind, I: l.I & r.I}
	case OpOr:
		if t.Kind == TypeBool {
			return BoolVal(l.B || r.B)
		}
		return Value{Kind: t.Kind, I: l.I | r.I}
	case OpXor:
		if t.Kind == TypeBool {
			return BoolVal(l.B != r.B)
		}
		return Value{Kind: t.Kind, I: l.I ^ r.I}
	}
	return Value{}
}

func evalUn(op UnKind, x Value, t *Type) Value {
	switch op {
	case OpNeg:
		if t.Kind == TypeReal {
			return RealVal(-x.F)
		}
		return Value{Kind: t.Kind, I: -x.I}
	case OpNot:
		if t.Kind == TypeBool {
			return BoolVal(!x.B)
		}
		return Value{Kind: t.Kind, I: ^x.I}
	}
	return Value{}
}

func valEq(l, r Value) bool {
	if l.Kind == TypeReal || r.Kind == TypeReal {
		return asFloat(l) == asFloat(r)
	}
	if l.Kind != r.Kind {
		return false
	}
	switch l.Kind {
	case TypeBool:
		return l.B == r.B
	case TypeInt, TypeTime:
		return l.I == r.I
	case TypeString:
		return l.S == r.S
	}
	return false
}

func asFloat(v Value) float64 {
	if v.Kind == TypeReal {
		return v.F
	}
	return float64(v.I)
}

// coerceValue narrows a host-supplied Value to the IR-declared type t.
// The host doesn't know which static type a program assigned to a global,
// so we may receive (e.g.) a Real for an INT-declared var. This function
// reconciles Kind, falling back to Zero(t) when coercion isn't sensible.
// CoerceValue converts v to type t using IEC 61131-3 implicit coercion
// rules. Exported so the test-runner can bind Starlark-supplied arguments
// to FB/FUNCTION input slots in a way that matches in-program calls.
func CoerceValue(v Value, t *Type) Value { return coerceValue(v, t) }

func coerceValue(v Value, t *Type) Value {
	if t != nil && t.Enum != nil {
		return coerceEnum(v, t.Enum)
	}
	if t == nil || v.Kind == t.Kind || IsAny(t) {
		return v
	}
	switch t.Kind {
	case TypeInt, TypeTime:
		switch v.Kind {
		case TypeInt, TypeTime:
			return Value{Kind: t.Kind, I: v.I}
		case TypeReal:
			return Value{Kind: t.Kind, I: int64(v.F)}
		case TypeBool:
			if v.B {
				return Value{Kind: t.Kind, I: 1}
			}
			return Value{Kind: t.Kind}
		}
	case TypeReal:
		switch v.Kind {
		case TypeInt, TypeTime:
			return RealVal(float64(v.I))
		case TypeBool:
			if v.B {
				return RealVal(1)
			}
			return RealVal(0)
		}
	case TypeBool:
		switch v.Kind {
		case TypeInt, TypeTime:
			return BoolVal(v.I != 0)
		case TypeReal:
			return BoolVal(v.F != 0)
		}
	case TypeString:
		if v.Kind == TypeString {
			return v
		}
	}
	return Zero(t)
}

// coerceEnum brings a host-supplied value into an enumerated type: an
// integer keeps its value and gains the member's name (a tag a driver wrote
// as a plain number reads back named); a string names a member, so an
// operator or a tag table may write "Run" (an unknown name is the type's
// default). This is the conversion a typed tag store applies on write.
func coerceEnum(v Value, d *EnumDef) Value {
	switch v.Kind {
	case TypeInt, TypeTime:
		if v.Kind == TypeInt && v.S != "" && d.NameOf(v.I) == v.S {
			return v
		}
		return d.Val(v.I)
	case TypeReal:
		return d.Val(int64(v.F))
	case TypeBool:
		if v.B {
			return d.Val(1)
		}
		return d.Val(0)
	case TypeString:
		if m, ok := d.Member(v.S); ok {
			return Value{Kind: TypeInt, I: m.Value, S: m.Name}
		}
	}
	return d.Val(d.Default)
}

// ConstValue evaluates e at compile time when it is a constant expression:
// literals combined by operators and built-in functions (which are pure —
// a BuiltinFn sees only its arguments). ok is false for anything that
// reads a variable, a tag or calls a user POU, or that faults. The lowering
// pass uses it to fold named constants, CASE labels and array bounds.
func ConstValue(e Expr) (Value, bool) {
	if !isConstExpr(e) {
		return Value{}, false
	}
	v, err := evalExpr(&EvalCtx{Frame: &Frame{}}, e)
	if err != nil {
		return Value{}, false
	}
	return v, true
}

func isConstExpr(e Expr) bool {
	switch n := e.(type) {
	case *Lit:
		return true
	case *BinOp:
		return isConstExpr(n.L) && isConstExpr(n.R)
	case *UnOp:
		return isConstExpr(n.X)
	case *Call:
		// A builtin with no arguments can only be a source (a clock, a
		// first-scan flag), never a constant.
		if n.Fn == nil || len(n.Args) == 0 {
			return false
		}
		for _, a := range n.Args {
			if !isConstExpr(a) {
				return false
			}
		}
		return true
	}
	return false
}

// restoreRefs puts back the placeholder of each in-out block pin bound so
// far (saved, in n.Refs order): after a call, a frame holds no reference
// to the caller's instances.
func restoreRefs(inst *FBInstance, refs []FBRef, saved []Value) {
	for i, v := range saved {
		inst.Slots[refs[i].SlotIdx] = v
	}
}
