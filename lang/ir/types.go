package ir

import (
	"fmt"
	"strings"
	"sync"
)

// TypeKind identifies the runtime representation of a value.
type TypeKind uint8

const (
	TypeVoid TypeKind = iota
	TypeBool
	TypeInt    // canonical integer: int64. All ST integer widths collapse here in phase 1.
	TypeReal   // canonical real: float64. LREAL and REAL collapse here in phase 1.
	TypeTime   // duration in milliseconds, stored in I.
	TypeString // UTF-8 string, stored in S.
	TypeStruct // UDT instance (phase 2+).
	TypeArray  // fixed-size array (phase 2+).
	TypeFB     // function block instance (phase 4+).
)

func (k TypeKind) String() string {
	switch k {
	case TypeVoid:
		return "VOID"
	case TypeBool:
		return "BOOL"
	case TypeInt:
		return "INT"
	case TypeReal:
		return "REAL"
	case TypeTime:
		return "TIME"
	case TypeString:
		return "STRING"
	case TypeStruct:
		return "STRUCT"
	case TypeArray:
		return "ARRAY"
	case TypeFB:
		return "FB"
	}
	return "?"
}

// Type is the resolved type of an IR value. Compound types carry extra data.
type Type struct {
	Kind       TypeKind
	Struct     *StructDef // Kind == TypeStruct
	Elem       *Type      // Kind == TypeArray
	ArrLen     int        // Kind == TypeArray
	ArrLoBound int        // Kind == TypeArray — IEC arrays may start at any integer
	FB         *FBDef     // Kind == TypeFB

	// Name is the declared elementary type when it is not the canonical
	// one: every integer width collapses to TypeInt (int64), but a DINT is
	// still a DINT in a diagnostic and has 32 bits to address (#222). Empty
	// for the canonical singletons. Equal ignores it.
	Name string
	// Computed, on a named TypeInt, marks the result of integer arithmetic
	// (DINT + DINT is a computed DINT, #326) rather than a declared
	// variable. Arithmetic never wraps, so the value may hold more bits than
	// the name has; a conversion reads it as LINT and keeps them all, where
	// a declared DINT is read as a DINT. Equal ignores it.
	Computed bool
	// Enum, on a TypeInt, makes this an enumerated type (#238): the value
	// is the member's integer, and the type carries the member names. Two
	// enum types are Equal only when they are the same declaration.
	Enum *EnumDef
}

// EnumDef is an IEC enumerated data type: TYPE Mode : (Idle, Run := 10,
// Fault) := Idle; END_TYPE. A value of the type is a TypeInt Value whose I
// is the member's integer and whose S is the member's name — the name rides
// with the value so the tag store, the HMI JSON and an editor's live values
// can show it with no type information of their own; the VM, Sparkplug and
// Modbus use only I.
type EnumDef struct {
	Name    string
	Members []EnumMember // declaration order
	// Default is the initial member's integer: the type's `:= Idle`, or the
	// first member when none is given.
	Default int64
}

// EnumMember is one named value of an enumerated type.
type EnumMember struct {
	Name  string
	Value int64
}

// Member finds a member by name, case-insensitively.
func (d *EnumDef) Member(name string) (EnumMember, bool) {
	if d == nil {
		return EnumMember{}, false
	}
	for _, m := range d.Members {
		if SameName(m.Name, name) {
			return m, true
		}
	}
	return EnumMember{}, false
}

// NameOf is the member name for an integer, "" when no member has it (an
// out-of-range value converted in with TO_<Enum>).
func (d *EnumDef) NameOf(v int64) string {
	if d == nil {
		return ""
	}
	for _, m := range d.Members {
		if m.Value == v {
			return m.Name
		}
	}
	return ""
}

// Val is the Value of the member with integer v, named.
func (d *EnumDef) Val(v int64) Value {
	return Value{Kind: TypeInt, I: v, S: d.NameOf(v)}
}

// intTypes are the declared integer types, one singleton each, so a
// diagnostic names DINT or WORD rather than the canonical INT.
// A variable initializer, not init(), so the conversion table (also built
// at package initialization) sees them.
var intTypes = func() map[string]*Type {
	m := map[string]*Type{}
	for _, n := range []string{"SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT", "BYTE", "WORD", "DWORD", "LWORD"} {
		m[n] = &Type{Kind: TypeInt, Name: n}
	}
	return m
}()

// exprIntTypes are intTypes' computed twins: the type of an arithmetic
// result, one singleton per width.
var exprIntTypes = func() map[string]*Type {
	m := map[string]*Type{}
	for n := range intTypes {
		m[n] = &Type{Kind: TypeInt, Name: n, Computed: true}
	}
	return m
}()

// IntNamed is the integer type declared as name (DINT, WORD, ...); nil
// when name is not an IEC integer type. Every one is TypeInt at run time.
func IntNamed(name string) *Type { return intTypes[name] }

// BitWidth is the number of addressable bits of an integer type: 8 for
// SINT/USINT/BYTE, 16 for INT/UINT/WORD, 32 for DINT/UDINT/DWORD, 64 for
// the L-types and for the canonical (undeclared-width) INT of an
// expression result. 0 for a type that is not an integer.
func (t *Type) BitWidth() int {
	if t == nil || t.Kind != TypeInt || t.Enum != nil {
		return 0
	}
	switch t.Name {
	case "SINT", "USINT", "BYTE":
		return 8
	case "INT", "UINT", "WORD":
		return 16
	case "DINT", "UDINT", "DWORD":
		return 32
	}
	return 64
}

// SignBit is the bit a signed integer type narrower than the VM's 64 bits
// keeps its sign in: 7 for SINT, 15 for INT, 31 for DINT. 0 for every
// other type: LINT's sign is the VM's own bit 63, and an unsigned or
// bit-string type has none. A write that sets or clears this bit sets the
// value's sign, so the bits above it, up to 63, follow it (#611).
func (t *Type) SignBit() int {
	if !t.IsInteger() {
		return 0
	}
	if class, width := intClass(t.Name); class == 's' && width < 64 {
		return width - 1
	}
	return 0
}

// implicitTo is IEC 61131-3 ed. 3's implicit conversions among the
// integers and bit strings (Figure 11, as reproduced in PLCnext Engineer's
// reference): the types each one widens to without a conversion function.
// Within the signed, the unsigned and the bit-string family a narrower
// type goes into a wider one, and an unsigned type into a wider signed
// one; nothing goes from signed to unsigned, or between the bit strings
// and the integers.
var implicitTo = map[string][]string{
	"SINT":  {"INT", "DINT", "LINT"},
	"INT":   {"DINT", "LINT"},
	"DINT":  {"LINT"},
	"USINT": {"UINT", "UDINT", "ULINT", "INT", "DINT", "LINT"},
	"UINT":  {"UDINT", "ULINT", "DINT", "LINT"},
	"UDINT": {"ULINT", "LINT"},
	"BYTE":  {"WORD", "DWORD", "LWORD"},
	"WORD":  {"DWORD", "LWORD"},
	"DWORD": {"LWORD"},
}

// ImplicitConversion reports whether a value of the integer or bit-string
// type from goes into a variable of type to without a conversion function
// (IEC 61131-3 Figure 11): the same type, or a widening the figure allows.
func ImplicitConversion(from, to string) bool {
	if from == to {
		return true
	}
	for _, t := range implicitTo[from] {
		if t == to {
			return true
		}
	}
	return false
}

// IsBitString reports a bit-string type name (BYTE, WORD, DWORD, LWORD).
func IsBitString(name string) bool { c, _ := intClass(name); return c == 'b' }

// realFrom is IEC 61131-3's table (Figure 11) into REAL and LREAL: the
// integers whose every value the type's mantissa holds, and REAL into
// LREAL. LREAL into REAL, DINT into REAL and the 64-bit integers into
// either need a conversion function.
var realFrom = map[string][]string{
	"REAL":  {"SINT", "INT", "USINT", "UINT"},
	"LREAL": {"SINT", "INT", "DINT", "USINT", "UINT", "UDINT", "REAL"},
}

// ImplicitRealConversion reports whether a value of type from goes into a
// REAL or an LREAL (to) without a conversion function.
func ImplicitRealConversion(from, to string) bool {
	for _, f := range realFrom[to] {
		if f == from {
			return true
		}
	}
	return false
}

// RealResult is the type of a computation that involves a real (#782,
// IEC 61131-3's table): LREAL when an operand is an LREAL, or an integer a
// REAL's mantissa cannot hold every value of (DINT, UDINT: they go into an
// LREAL implicitly); else REAL. An operand that converts implicitly into
// neither (LINT, ULINT, a bit string) is an error naming the conversion,
// rather than a REAL that hides it.
func RealResult(ts []*Type) (*Type, error) {
	lreal := false
	for _, t := range ts {
		switch {
		case t == nil:
		case t.Kind == TypeReal && t.Name == "LREAL":
			lreal = true
		case t.Kind == TypeInt && t.Enum == nil && t.Name != "":
			switch {
			case ImplicitRealConversion(t.Name, "REAL"):
			case ImplicitRealConversion(t.Name, "LREAL"):
				lreal = true
			default:
				return nil, fmt.Errorf("%s does not convert implicitly to REAL or LREAL; write %s_TO_LREAL(…)", t.Name, t.Name)
			}
		}
	}
	if lreal {
		return lrealT, nil
	}
	return RealT, nil
}

// Computed is the computed twin of a declared integer type: the type of
// a result (a negation, an ABS) that may need the width cut when it is
// stored (#782). Any other type is returned as it is.
func Computed(t *Type) *Type {
	if t != nil && t.Kind == TypeInt && t.Enum == nil && t.Name != "" {
		if c, ok := exprIntTypes[t.Name]; ok {
			return c
		}
	}
	return t
}

// intClass sorts the declared integer names into the three families the
// common-type rule ranks within: signed (SINT..LINT), unsigned
// (USINT..ULINT) and bit strings (BYTE..LWORD).
func intClass(name string) (class byte, width int) {
	switch name {
	case "SINT":
		return 's', 8
	case "INT":
		return 's', 16
	case "DINT":
		return 's', 32
	case "LINT":
		return 's', 64
	case "USINT":
		return 'u', 8
	case "UINT":
		return 'u', 16
	case "UDINT":
		return 'u', 32
	case "ULINT":
		return 'u', 64
	case "BYTE":
		return 'b', 8
	case "WORD":
		return 'b', 16
	case "DWORD":
		return 'b', 32
	case "LWORD":
		return 'b', 64
	}
	return 0, 0
}

var intByClass = map[byte]map[int]string{
	's': {8: "SINT", 16: "INT", 32: "DINT", 64: "LINT"},
	'u': {8: "USINT", 16: "UINT", 32: "UDINT", 64: "ULINT"},
	'b': {8: "BYTE", 16: "WORD", 32: "DWORD", 64: "LWORD"},
}

// CommonInt is the type of integer arithmetic (+ - * / MOD, and the ADD,
// SUB, MUL, DIV and MOD blocks) on two integer operands: the narrowest type
// both widen to without loss, IEC 61131-3's implicit widening (#326).
//
//   - The same type gives that type: DINT + DINT is DINT.
//   - An operand with no declared width (a literal, or the result of a
//     function that has none) takes the other's type: DINT + 1 is DINT.
//   - Two signed, two unsigned or two bit-string types give the wider:
//     INT + DINT is DINT, BYTE * WORD is WORD.
//   - Signed with unsigned gives the narrowest signed type that holds both:
//     INT + USINT is INT, INT + UINT is DINT, DINT + UDINT is LINT. A ULINT
//     with a signed type has no such type; it gives LINT.
//   - A bit string with a number counts as the unsigned type of its width
//     (WORD + INT is DINT, as UINT + INT is).
//
// Neither operand an integer, or both undeclared, gives the canonical IntT.
// The result is Computed: its value is never wrapped to the width, so a
// conversion of it keeps every bit (TO_DINT(x + x) with INT x = 30000 is
// 60000), as a conversion of an undeclared-width expression always has.
func CommonInt(lt, rt *Type) *Type {
	if !lt.IsInteger() || !rt.IsInteger() {
		return IntT
	}
	switch {
	case lt.Name == "" && rt.Name == "":
		return IntT
	case lt.Name == "":
		return exprIntTypes[rt.Name]
	case rt.Name == "" || lt.Name == rt.Name:
		return exprIntTypes[lt.Name]
	}
	lc, lw := intClass(lt.Name)
	rc, rw := intClass(rt.Name)
	if lc == 0 || rc == 0 {
		return IntT
	}
	if lc != rc {
		// A bit string mixed with a number reads as its unsigned width.
		if lc == 'b' {
			lc = 'u'
		}
		if rc == 'b' {
			rc = 'u'
		}
	}
	name := "LINT"
	switch {
	case lc == rc:
		name = intByClass[lc][max(lw, rw)]
	default:
		sw, uw := lw, rw
		if lc == 'u' {
			sw, uw = rw, lw
		}
		if sw > uw {
			name = intByClass['s'][sw]
		} else if uw < 64 {
			name = intByClass['s'][2*uw]
		}
	}
	return exprIntTypes[name]
}

// Singleton scalar types. Use these instead of allocating new *Type for every reference.
var (
	BoolT   = &Type{Kind: TypeBool}
	IntT    = &Type{Kind: TypeInt}
	RealT   = &Type{Kind: TypeReal}
	TimeT   = &Type{Kind: TypeTime}
	StringT = &Type{Kind: TypeString}
	VoidT   = &Type{Kind: TypeVoid}
)

// StructDef describes a UDT. Populated by phase 2.
type StructDef struct {
	Name string
	// Base names the struct this one was declared to extend (`STRUCT
	// EXTENDS Motor`), "" when none. Tools (the LSP, stgen) read it; the
	// members are already flattened into Fields, base members first, so the
	// runtime, retain, the wire formats and the writers never look at it.
	Base   string
	Fields []StructField
	// FieldIndex maps field name to its slot index in Value.Fld.
	FieldIndex map[string]int
}

// StructField is a single named field within a UDT.
type StructField struct {
	Name string
	Type *Type
	// Init is the member's declared initial value (`Temp : REAL := 72.5;`
	// inside the STRUCT); a zero Value.Kind means "use Zero(Type)", as on
	// VarSlot and FBSlot. Every value of the struct type starts here —
	// Zero(t) of the struct, so a manifest tag of the type, a VAR of it, an
	// array element and a nested member alike — unless a manifest init:
	// or a declaration's own initial value overrides the member.
	Init Value
}

// initial is the member's starting value: Init when declared, else the
// zero of its type (which, for a struct-typed member, is that struct's
// own member initial values).
func (f StructField) initial() Value {
	if f.Init.Kind != TypeVoid {
		return CloneValue(f.Init)
	}
	return Zero(f.Type)
}

// FBDef describes a function block type. Slots are laid out
// Inputs ‖ Outputs ‖ InOuts ‖ Internals so call sites can address inputs by
// SlotIndex and read outputs/internals through MemberRef. Step runs
// the FB body once per scan with the instance's slot vector and a
// host-provided context (NowMs etc.).
//
// InOuts are VAR_IN_OUT pins: the call site must bind each to an
// assignable variable, whose value is copied in before Step and copied
// back out after it (see the FBCall lowering in lang/st).
type FBDef struct {
	Name      string
	Inputs    []FBSlot
	Outputs   []FBSlot
	InOuts    []FBSlot
	Internals []FBSlot
	SlotIndex map[string]int
	Step      FBStepFn

	// Globals are the PLC variables this FB type's OWN body binds via
	// VAR_EXTERNAL/VAR_GLOBAL, with the type each was declared as — the
	// FB-scoped counterpart of Program.Globals. A library FUNCTION_BLOCK
	// compiles and runs correctly with one of these: the VM resolves the
	// tag through whichever program's instance steps the FB, not through
	// any top-level declaration of its own — so a caller has to walk every
	// instantiated FB's Globals (Program.GlobalsDeep does this) to see the
	// tags a program actually touches. Populated once, at Lower time
	// (lang/st), for user-defined FBs; nil for built-ins, which have no
	// source body to declare one.
	Globals map[string]*Type

	// Uses records how this FB type's own body reads/writes its Globals —
	// the FB-scoped counterpart of Program.GlobalUses. Populated alongside
	// Globals.
	Uses GlobalUse

	// TimeBase lists the internal slots that hold an absolute time on the
	// host's clock (FBStepCtx.NowMs), 0 meaning idle: a TON's start, a
	// TOF's stop, a PID's last call. A pair's hot takeover (#710 S2) moves
	// a frame from one controller's clock to another's, so it shifts each
	// of them (RebaseFrame). A built-in that keeps NowMs in a slot must
	// list it: TestTimeBaseCoversEveryClockSlot runs every registered FB on
	// two clocks and fails on a slot that differs by the offset unlisted.
	TimeBase []TimeBaseSlot

	// HostLocal lists the internal slots that hold a handle into this
	// host's own tables (a READ or WRITE request's ticket), 0 meaning
	// none. On another controller the number names nothing, or another
	// request: a pair's hot takeover zeroes them (ForgetHost), and the
	// block reports its request lost.
	HostLocal []int

	// Body is the lowered body Step runs, nil for a built-in. Introspection
	// only (the VM runs Step): it is how Program.ReadBeforeWrite follows a
	// call into the block in scan order, and how GlobalUses reaches the
	// FUNCTIONs the body calls.
	Body *Program
}

// FBSlot is a single named slot on a function block instance (or a
// FUNCTION's frame).
type FBSlot struct {
	Name string
	Type *Type
	// Init is the declared initial value (`x : REAL := 2.0`); a zero
	// Value.Kind means "use Zero(Type)", as on VarSlot. NewFBInstance and
	// NewFuncFrame start the slot here.
	Init Value
	// Constant marks a VAR CONSTANT slot: its value is always Init, so an
	// online edit rebinding an instance (MigrateFrame) never carries the
	// old value over the new declaration.
	Constant bool
	// Temp marks a VAR_TEMP slot: reset at the start of every call (the
	// body's Program.Temps does it) and never carried by MigrateFrame.
	Temp bool
	// Retain marks a block's VAR RETAIN member: it is kept over a restart
	// in every instance, one declared without RETAIN too. It is not part
	// of the block's layout.
	Retain bool
}

// SlotInitial is s's starting value: Init when declared, else the type's
// zero.
func SlotInitial(s FBSlot) Value { return s.initial() }

// initial is the slot's starting value: Init when declared, else the
// type's zero.
func (s FBSlot) initial() Value {
	if s.Init.Kind != TypeVoid {
		return CloneValue(s.Init)
	}
	return Zero(s.Type)
}

// FBStepCtx is the per-cycle context handed to an FB's Step. Built-in FBs
// only need NowMs (timers); user-defined FBs need Host so their lowered
// bodies can call other FBs that themselves need NowMs.
type FBStepCtx struct {
	NowMs int64
	Host  Host // nil for tests that don't drive any host-touching FBs
}

// FBStepFn runs one cycle of an FB. It mutates inst.Slots in place
// (outputs + internal state); inputs are written by the caller before
// invoking Step.
type FBStepFn func(inst *FBInstance, ctx FBStepCtx) error

// Slot returns the i'th slot of the Inputs ‖ Outputs ‖ InOuts ‖ Internals
// layout without materialising the combined slice — the VM's per-scan path,
// kept allocation-free.
func (d *FBDef) Slot(i int) FBSlot {
	if i < len(d.Inputs) {
		return d.Inputs[i]
	}
	i -= len(d.Inputs)
	if i < len(d.Outputs) {
		return d.Outputs[i]
	}
	i -= len(d.Outputs)
	if i < len(d.InOuts) {
		return d.InOuts[i]
	}
	return d.Internals[i-len(d.InOuts)]
}

// AllSlots returns the FB's slot layout as a single ordered slice
// matching the runtime FBInstance.Slots layout.
func (d *FBDef) AllSlots() []FBSlot {
	out := make([]FBSlot, 0, len(d.Inputs)+len(d.Outputs)+len(d.InOuts)+len(d.Internals))
	out = append(out, d.Inputs...)
	out = append(out, d.Outputs...)
	out = append(out, d.InOuts...)
	out = append(out, d.Internals...)
	return out
}

// KeepsTime reports a block that keeps time against the controller's clock
// (TON, TOF, TP, PID: a hidden TIME slot). Its state means nothing after a
// restart, so it is never retained.
func (d *FBDef) KeepsTime() bool {
	for _, s := range d.AllSlots() {
		if strings.HasPrefix(s.Name, "_") && s.Type != nil && s.Type.Kind == TypeTime {
			return true
		}
	}
	return false
}

// IsInput reports whether slot index i is a VAR_INPUT pin.
func (d *FBDef) IsInput(i int) bool { return i >= 0 && i < len(d.Inputs) }

// IsOutput reports whether slot index i is a VAR_OUTPUT pin.
func (d *FBDef) IsOutput(i int) bool {
	return i >= len(d.Inputs) && i < len(d.Inputs)+len(d.Outputs)
}

// OutputType is the declared type of output slot i, or nil when i is not
// an output.
func (d *FBDef) OutputType(i int) *Type {
	if !d.IsOutput(i) {
		return nil
	}
	return d.Outputs[i-len(d.Inputs)].Type
}

// IsInOut reports whether slot index i is a VAR_IN_OUT pin.
func (d *FBDef) IsInOut(i int) bool {
	lo := len(d.Inputs) + len(d.Outputs)
	return i >= lo && i < lo+len(d.InOuts)
}

// IsInOutBlock reports whether slot i is a VAR_IN_OUT of a block type: a
// pin the caller's instance is passed to by reference, call by call
// (FBRef). Between calls it holds a placeholder, which is no state of this
// instance's: a report, a retain save and a watch leave it out.
func (d *FBDef) IsInOutBlock(i int) bool {
	if !d.IsInOut(i) {
		return false
	}
	t := d.InOuts[i-len(d.Inputs)-len(d.Outputs)].Type
	return t != nil && t.Kind == TypeFB
}

// FuncDef describes a stateless IEC FUNCTION: a callable POU with typed
// inputs and a single typed return value, allocated fresh per call. The
// frame layout is Inputs ‖ Locals ‖ ReturnSlot. Run executes one call:
// the caller writes argument values into the first len(Inputs) slots
// and reads the result from ReturnSlot afterward.
type FuncDef struct {
	Name       string
	Inputs     []FBSlot
	Locals     []FBSlot
	ReturnType *Type
	// ReturnSlot is the index in the per-call frame holding the return
	// value (also exposed inside the body under the function's own name).
	ReturnSlot int
	// FrameSize is len(Inputs)+len(Locals)+1, sized to allocate the
	// per-call Frame.Slots slice without reaching into Inputs/Locals.
	FrameSize int
	Run       FuncRunFn
	// Body is the lowered body Run executes. Introspection only (the VM
	// runs Run): Program.GlobalUses and Program.ReadBeforeWrite follow a
	// call into it, since a FUNCTION's VAR_EXTERNAL reads and writes the
	// tag store like the program that calls it.
	Body *Program
	// frames recycles per-call frames — see acquireFrame.
	frames sync.Pool
}

// FuncRunFn executes one call of a user function. The caller supplies a
// fresh frame with input slots pre-populated; the implementation runs
// the body and leaves the result in frame.Slots[def.ReturnSlot].
type FuncRunFn func(frame *Frame, host Host) error

// String renders the type for diagnostic messages.
func (t *Type) String() string {
	if t == nil {
		return "?"
	}
	switch t.Kind {
	case TypeStruct:
		if t.Struct != nil && t.Struct.Name != "" {
			return t.Struct.Name
		}
		return "STRUCT"
	case TypeArray:
		elem := "?"
		if t.Elem != nil {
			elem = t.Elem.String()
		}
		return "ARRAY OF " + elem
	}
	if t.Enum != nil {
		return t.Enum.Name
	}
	if t.Name != "" {
		return t.Name
	}
	return t.Kind.String()
}

// IsNumeric reports whether t permits arithmetic operators. An enumerated
// type does not: its values are names, compared but never computed with.
func (t *Type) IsNumeric() bool {
	if t == nil || t.Enum != nil {
		return false
	}
	return t.Kind == TypeInt || t.Kind == TypeReal || t.Kind == TypeTime
}

// IsInteger reports a plain integer type (any width, not an enumeration).
func (t *Type) IsInteger() bool {
	return t != nil && t.Kind == TypeInt && t.Enum == nil
}

// Equal reports structural equality of two types.
func (t *Type) Equal(other *Type) bool {
	if t == other {
		return true
	}
	if t == nil || other == nil {
		return false
	}
	if t.Kind != other.Kind {
		return false
	}
	switch t.Kind {
	case TypeStruct:
		return t.Struct == other.Struct
	case TypeArray:
		return t.ArrLen == other.ArrLen && t.ArrLoBound == other.ArrLoBound && t.Elem.Equal(other.Elem)
	case TypeFB:
		return t.FB == other.FB
	case TypeInt:
		return t.Enum == other.Enum
	}
	return true
}
