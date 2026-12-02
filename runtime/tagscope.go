package runtime

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// The project's tags are in scope in every PROGRAM without a VAR_EXTERNAL
// (#177/#210): the tag table is the declaration, as a Codesys GVL, a TIA
// PLC tag table or a Logix controller scope is. VAR_EXTERNAL stays legal
// as the explicit form, and must then agree with a type the tag states.
// A local VAR of the same name shadows the tag inside that program (naut
// check warns). FUNCTION_BLOCK and FUNCTION bodies do NOT see tags
// implicitly: a block that reaches a tag says so in its own VAR_EXTERNAL,
// so it stays self-contained and reusable across projects.
//
// TagScope is that table, resolved: each tag's type, from
//
//  1. its `type:` — any IEC elementary type (BOOL, SINT…ULINT, BYTE…LWORD,
//     REAL, LREAL, TIME, STRING), a TYPE the project's ST declares, or an
//     ARRAY of either; or else
//  2. its `init:` value — TRUE/FALSE is BOOL, a number REAL, a `T#…`
//     duration TIME, other text STRING (the inference a seed has always
//     had); or else
//  3. nothing: the tag is known but untyped, and a program naming it
//     without declaring it is told to give it a type.
//
// A program that declares the tag itself (VAR_EXTERNAL) keeps its own
// type, as before; programs that disagree about one tag's type are an
// error (CheckBindings), which a `type:` on the tag resolves.
type TagScope struct {
	// Implicit maps every tag name to its type; nil for an untyped tag.
	Implicit map[string]*ir.Type
	// Typed holds the tags whose type: states their type — the ones an
	// explicit declaration must agree with.
	Typed map[string]*ir.Type
	// Unresolved holds, for each tag whose type: names no type, why: a
	// program that names the tag is told that, not that it has no type.
	Unresolved map[string]error
}

// LowerOpts is the compile context a program in this project lowers with.
func (s TagScope) LowerOpts() st.LowerOpts {
	return st.LowerOpts{ImplicitGlobals: s.Implicit, TagTypes: s.Typed, TagTypeErrs: s.Unresolved}
}

// ResolveTagScope resolves tags against types, the project's TYPE table.
// A tag whose type: does not resolve is reported in errs (in tag order)
// and left untyped in the scope, so a lenient caller — the language
// server, mid-edit — still sees the rest.
func ResolveTagScope(tags []TagDef, types map[string]*ir.Type) (TagScope, []error) {
	s := TagScope{Implicit: map[string]*ir.Type{}, Typed: map[string]*ir.Type{}}
	var errs []error
	for _, d := range tags {
		if d.Name == "" {
			continue
		}
		if d.Type != "" {
			t, err := tagDefType(d, types)
			if err != nil {
				errs = append(errs, fmt.Errorf("tag %s: %w", d.Name, err))
				s.Implicit[d.Name] = nil
				if s.Unresolved == nil {
					s.Unresolved = map[string]error{}
				}
				s.Unresolved[d.Name] = err
				continue
			}
			s.Implicit[d.Name], s.Typed[d.Name] = t, t
			continue
		}
		s.Implicit[d.Name] = typeOfInit(d.Init)
	}
	return s, errs
}

// ResolveTagType resolves a tag's `type:` — an elementary type, a project
// TYPE, or an ARRAY of either — with a message that names what the
// project does declare when it is none of those.
func ResolveTagType(name string, types map[string]*ir.Type) (*ir.Type, error) {
	t, err := st.ResolveTypeName(name, types)
	if err == nil {
		return t, nil
	}
	if errors.Is(err, st.ErrFunctionBlockType) {
		// The name is known, as a block: say that, not "unknown type".
		return nil, err
	}
	return nil, fmt.Errorf("type %s is neither an IEC elementary type (BOOL, INT, DINT, REAL, "+
		"TIME, STRING, …) nor a TYPE this project's ST declares (known: %s) — %v", name, knownTypes(types), err)
}

// tagDefType resolves d's type: as ResolveTagType does, except that a
// state tag may hold one function-block instance — a global instance,
// which one program calls (globalinst.go). A project block resolves to a
// shell (st.InstanceTypeName) until a compiled program supplies its
// FBDef.
func tagDefType(d TagDef, types map[string]*ir.Type) (*ir.Type, error) {
	t, err := ResolveTagType(d.Type, types)
	if err == nil || d.Role != RoleState || !errors.Is(err, st.ErrFunctionBlockType) {
		return t, err
	}
	if it, ok := st.InstanceTypeName(d.Type, types); ok {
		return it, nil
	}
	return nil, err
}

// typeOfInit is the type a seed implies: the same inference the tag store
// makes from a bare value. A struct-shaped init with no type: has none.
func typeOfInit(v any) *ir.Type {
	switch v.(type) {
	case bool:
		return ir.BoolT
	case string:
		// An ST duration literal is a TIME; any other text a STRING.
		if x := strings.ToUpper(strings.TrimSpace(v.(string))); strings.HasPrefix(x, "T#") || strings.HasPrefix(x, "TIME#") {
			if _, err := ir.ParseDuration(x); err == nil {
				return ir.TimeT
			}
		}
		return ir.StringT
	case int, int64, uint64, float64:
		return ir.RealT
	}
	return nil
}

// sourceTypes is the TYPE table a program's composed source declares,
// resolved without lowering it: what a tag's type: resolves against
// before any program has compiled. Best effort — a source that does not
// parse contributes nothing here and reports its own error when it
// compiles. The error is why the table is empty; a caller that cannot
// resolve a tag's type: should report it rather than blame the TYPEs.
func sourceTypes(src string) (map[string]*ir.Type, error) {
	prog, err := parseSource(src)
	if err != nil {
		return nil, err
	}
	types, err := st.Types(prog)
	if err != nil {
		return nil, err
	}
	return types, nil
}

// binding is one program's view of one tag.
type binding struct {
	task string
	t    *ir.Type
	pou  string
}

// checkBindings reports a tag that two programs bind with different types
// — one declaring `Count : DINT` while another reads Count implicitly as
// the REAL its `init: 0` implies, say. The tag store holds one value, so
// one of them would read it wrong. It also refuses a manifest tag a
// program declares (VAR_EXTERNAL, VAR_GLOBAL) as a function block or a
// type holding one, as the tag model refuses that type: — a GVL's own
// global (TagDef.GVL) is not held to it.
func checkBindings(main *Program, tasks []*taskRun, tags []TagDef) error {
	tagged := make(map[string]string, len(tags))
	gvl := map[string]bool{}
	state := map[string]bool{}
	for _, d := range tags {
		tagged[ir.NameKey(d.Name)] = d.Name
		if d.GVL {
			gvl[ir.NameKey(d.Name)] = true
		}
		if d.Role == RoleState {
			state[ir.NameKey(d.Name)] = true
		}
	}
	callers := map[string]binding{}
	seen := map[string]binding{}
	check := func(task string, prog *Program) error {
		// Within one program first: the PROGRAM, a block it instantiates
		// and a FUNCTION it calls each declare the tag they bind, and one
		// tag has one type (nautilus#590).
		if c := prog.BindingConflicts(); len(c) > 0 {
			return fmt.Errorf("tag %s is %s in %s but %s in %s, both run by task %s — a tag has one type; "+
				"declare it the same way in each", c[0].Name, c[0].First, c[0].FirstPOU, c[0].Second, c[0].SecondPOU, task)
		}
		// One program calls a global block instance: it owns the
		// instance's state, and the others read its inputs and outputs
		// and write its inputs (globalinst.go).
		for _, n := range prog.InstanceCalls() {
			k := ir.NameKey(n)
			here := binding{task: task, pou: prog.POU()}
			if prev, ok := callers[k]; ok && prev.pou != here.pou {
				return fmt.Errorf("global block instance %s is called by program %s (task %s) and program %s (task %s) — "+
					"a global instance has one caller; call it from one program and read its outputs in the other",
					n, prev.pou, prev.task, here.pou, here.task)
			}
			callers[k] = here
		}
		globals := prog.Globals()
		names := make([]string, 0, len(globals))
		for n := range globals {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			t := globals[n]
			k := ir.NameKey(n)
			tag, isTag := tagged[k]
			if !isTag || t == nil {
				continue
			}
			// The tag model refuses `type: TON` and `type: ARRAY OF TON`;
			// an untyped manifest tag a program declares as one is the
			// same tag, and is refused the same way.
			// A state tag may hold one block instance itself (a global
			// instance); never an array of them or a STRUCT with one.
			if !gvl[k] && !(state[k] && t.Kind == ir.TypeFB) {
				if err := st.FunctionBlockIn(t); err != nil {
					return fmt.Errorf("tag %s: program %s declares it %s — %w", tag, prog.POU(), st.TypeSpelling(t), err)
				}
			}
			prev, ok := seen[k]
			if !ok {
				seen[k] = binding{task: task, t: t}
				continue
			}
			if prev.t.Kind == ir.TypeFB && t.Kind == ir.TypeFB && prev.t.FB != nil && t.FB != nil && ir.SameShape(prev.t, t) &&
				!ir.SameBlockLayout(prev.t.FB, t.FB) {
				// Every program reads a global instance's members by the
				// layout it compiled: one block, one layout.
				return fmt.Errorf("tag %s holds block %s, which task %s and task %s compile differently — "+
					"give both tasks the same library", tag, st.TypeSpelling(t), prev.task, task)
			}
			if !ir.SameShape(prev.t, t) {
				return fmt.Errorf("tag %s is %s in task %s but %s in task %s — a tag has one type; "+
					"give it a type: in the manifest (a program that does not declare it takes its "+
					"type from type:, else from init:)", tag, prev.t, prev.task, t, task)
			}
		}
		return nil
	}
	if err := check(MainTaskName, main); err != nil {
		return err
	}
	for _, tr := range tasks {
		if err := check(tr.name, tr.prog); err != nil {
			return err
		}
	}
	return nil
}

// ShadowedTags lists a PROGRAM's own variables — VAR, VAR_TEMP, VAR
// CONSTANT, … — that share a name with a project tag. IEC scoping lets a
// local hide the global of the same name, so this compiles; inside that
// program the name is the local, and the tag goes unread and unwritten,
// which is `naut check`'s warning to give. prog is the file's own parse
// (no prelude); FUNCTION_BLOCK and FUNCTION locals never shadow a tag,
// since a block does not see tags implicitly.
func ShadowedTags(prog *st.Program, tags []TagDef) []st.VarDecl {
	if prog == nil || len(tags) == 0 {
		return nil
	}
	names := make(map[string]bool, len(tags))
	for _, d := range tags {
		names[ir.NameKey(d.Name)] = true
	}
	var out []st.VarDecl
	for _, vb := range prog.VarBlocks {
		if vb.FileScope || vb.Kind == "VAR_GLOBAL" || vb.Kind == "VAR_EXTERNAL" {
			continue
		}
		for _, vd := range vb.Variables {
			if names[ir.NameKey(vd.Name)] {
				out = append(out, vd)
			}
		}
	}
	return out
}

// tagTypes finds the declared type of every tag that has one: by a
// program's binding (VAR_EXTERNAL/VAR_GLOBAL), or by the tag's own type:,
// which wins. Keyed by ir.NameKey. An operator's or a test's write is
// coerced through it (ir.SetFieldTyped): an enumeration takes a member
// name, an array index counts from the declared lower bound.
func tagTypes(tags []TagDef, types, globals map[string]*ir.Type) map[string]*ir.Type {
	out := map[string]*ir.Type{}
	for name, t := range globals {
		if t != nil {
			out[ir.NameKey(name)] = t
		}
	}
	for _, d := range tags {
		if d.Type == "" {
			continue
		}
		if t, err := tagDefType(d, types); err == nil && t != nil {
			if t.Kind == ir.TypeFB && out[ir.NameKey(d.Name)] != nil {
				continue // the programs' block, with its FBDef
			}
			out[ir.NameKey(d.Name)] = t
		}
	}
	return out
}
