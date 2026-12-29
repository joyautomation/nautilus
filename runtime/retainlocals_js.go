//go:build js

package runtime

import "github.com/joyautomation/nautilus/lang/ir"

// The playground's wasm keeps no retain store, so no VAR RETAIN local is
// saved or restored there (retainlocals.go is the controller's).

// RetainedLocals answers nothing in a js build, which keeps no retain store.
func (p *Program) RetainedLocals() map[string]any { return nil }

// RestoreLocals does nothing in a js build, which keeps no retain store.
func (p *Program) RestoreLocals(map[string]any) []error { return nil }

func retainedLocalsOf(*ir.Program, *ir.Frame) map[string]any { return nil }

func restoreLocal(cur ir.Value, _ *ir.Type, _ any, _ string) (ir.Value, []error) { return cur, nil }

func clockFB(*ir.FBDef) bool { return false }

func retainLocal(ir.Value, *ir.Type) (any, bool) { return nil, false }
