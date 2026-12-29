//go:build js

package runtime

import (
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// The playground's wasm keeps no retain store, so no tag is restored,
// nothing is refused and no load leaves a fault there (retainrefuse_store.go is the controller's).

func (r *Runtime) restoreTag(string, any) []error { return nil }

func (r *Runtime) noteRefusedTags([]error, bool) {}

func (r *Runtime) warnRefused(string, string, []error) {}

func dropNulls(_ ir.Value, _ *ir.Type, saved any, _ string) (any, []error) { return saved, nil }

func counted(errs []error) []error { return errs }

func (r *Runtime) raiseSubstituteFault(*bool, string) {}

func (t *Tags) clearLoadFaultsLocked(evs []SubstituteEvent, _ int64) []SubstituteEvent { return evs }

func (r *Runtime) resetRetainReport(bool)                                  {}
func (r *Runtime) noteRefusedSubstitutes([]SubstituteEvent)                {}
func (r *Runtime) noteGoneTag(string, any)                                 {}
func (r *Runtime) noteGoneLocals(string, *Program, map[string]any)         {}
func (r *Runtime) noteRefused(RetainRefused, any, any)                     {}
func goneMembers(ir.Value, *ir.Type, any, string, bool, func(string, any)) {}

func (r *Runtime) warnOutOfRange(retain.State) {}
