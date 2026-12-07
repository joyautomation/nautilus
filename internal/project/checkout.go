//go:build !js

package project

import (
	"fmt"
	"io/fs"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/checkout"
	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// loadCheckoutSheet reads and validates the sheet at path in the project (the
// browser build has none: checkout_js.go).
func loadCheckoutSheet(fsys fs.FS, fp string) (any, error) {
	raw, err := fs.ReadFile(fsys, fp)
	if err != nil {
		return nil, fmt.Errorf("checkout: no %s in the project: `naut checkout init` writes one from the project's I/O tags", fp)
	}
	var sh checkout.Sheet
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&sh); err != nil {
		return nil, fmt.Errorf("%s: %w", fp, err)
	}
	if err := sh.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", fp, err)
	}
	return &sh, nil
}

// CheckoutSheet is the checkout sheet, nil without a checkout: section.
func (p *Project) CheckoutSheet() *checkout.Sheet {
	sh, _ := p.checkout.(*checkout.Sheet)
	return sh
}

// CheckoutSheet is the checkout sheet the manifest names, nil without one
// (naut docs reads it without loading the whole project).
func (m *Manifest) CheckoutSheet() *checkout.Sheet {
	sh, _ := m.checkoutSheet.(*checkout.Sheet)
	return sh
}

// CheckCheckout is what `naut check` says about a checkout: every point
// names a tag the project has, a point that is forced is an output the
// controller drives, and a single-person sign-off is a warning.
func (p *Project) CheckCheckout(rt *runtime.Runtime) (errs, warns []string) {
	sheet := p.CheckoutSheet()
	if sheet == nil {
		return nil, nil
	}
	tags := rt.Tags()
	for _, pt := range sheet.Points {
		root := pt.Tag
		if i := strings.IndexAny(root, ".["); i > 0 {
			root = root[:i]
		}
		v, ok := tags.ReadPath(pt.Tag)
		if !ok {
			// A declared input with no init: is not in the store until a
			// driver delivers it, but it is still a tag the project has:
			// judge the point by the declaration (#1732).
			v, ok = p.declaredScalar(pt.Tag)
		}
		if !ok {
			errs = append(errs, fmt.Sprintf("checkout point %q: the project has no tag %q", pt.ID, pt.Tag))
			continue
		}
		if !scalarReading(v) {
			errs = append(errs, fmt.Sprintf("checkout point %q: %q is a struct or an array, not one I/O point: name a member (%s.Member or %s[0])", pt.ID, pt.Tag, pt.Tag, pt.Tag))
			continue
		}
		if _, out := tags.DeclaredOutput(root); !out && !p.drivenMember(pt.Tag) {
			why := notSent(p.devices, p.wired, pt.Tag)
			switch {
			case why != "" && pt.Method == checkout.Force:
				// written by the controller, but a force of it is never sent
				errs = append(errs, fmt.Sprintf("checkout point %q: %q is %s, and a force of it is never sent to the field (the program's view only), so it would record a force that did not happen: observe it (method: observe)", pt.ID, pt.Tag, why))
			case why != "":
				// an output observed, as naut checkout init writes it: no warning
			case pt.Method == checkout.Force:
				errs = append(errs, fmt.Sprintf("checkout point %q: %q is not an output the controller drives, so a force would not reach the field: observe it, or declare the tag role: output", pt.ID, pt.Tag))
			case checkout.Output(pt.Kind):
				warns = append(warns, fmt.Sprintf("checkout point %q is a %s but %q is not a declared output", pt.ID, pt.Kind, pt.Tag))
			}
		}
	}
	if p.Checkout.SignoffRule() == SignoffSingle {
		warns = append(warns, "checkout.signoff: single: the person who recorded a checkout's results may also seal it; the sealed record says single-person")
	}
	if names := p.Checkout.Attested(); len(names) > 0 {
		warns = append(warns, "checkout.real-io: the manifest says "+strings.Join(names, ", ")+" reach real field devices: the controller does not check that for them (a loopback or unreadable endpoint), and a sealed record lists them as attested")
	}
	return errs, warns
}

// declaredScalar stands in for a read of path when the store does not hold
// it yet: path is exactly a tag the project declares, with a type. A scalar
// type reads as its zero value; any other (a struct, an array, a block, or
// a type not resolvable without the programs) reads as an empty struct, so
// the caller's struct-or-array refusal applies. A member path, or an
// undeclared name, is not found.
func (p *Project) declaredScalar(path string) (any, bool) {
	for _, d := range p.Runtime.Tags {
		if d.Name == "" || d.Type == "" || !ir.SameName(d.Name, path) {
			continue
		}
		if t, err := runtime.ResolveTagType(d.Type, nil); err == nil && t.Kind != ir.TypeArray && t.Kind != ir.TypeStruct && t.Kind != ir.TypeFB {
			return ir.Zero(t), true
		}
		return map[string]any{}, true
	}
	return nil, false
}

// scalarReading reports whether a tag's value is one number, flag or text:
// a point is one I/O point, and what a result records fits a line of the
// file.
func scalarReading(v any) bool {
	if iv, ok := v.(ir.Value); ok {
		switch iv.Kind {
		case ir.TypeArray, ir.TypeStruct, ir.TypeFB:
			return false
		}
		return true
	}
	switch v.(type) {
	case map[string]any, []any:
		return false
	}
	return true
}

// drivenMember reports whether path is a member the controller writes to
// the field without its root being a declared output: a wiring instance's
// to: member, or a device's command (Cmd.<point> in members mode, a to:
// member too). A force on one counts as a write and goes out
// (runtime.TestPushForcedCommandGoesOut), so a checkout may force it (an
// I/O list row bound elsewhere, design §11). Not a both: member, whose
// force is the logic's view and is never sent
// (runtime.TestPushBothForceIsNoCommand), nor an event: command, whose
// forced value at its baseline sends nothing (runtime/instance_push.go):
// a checkout would record a force that did not happen (notSent).
func (p *Project) drivenMember(path string) bool {
	return forceSendsOut(p.devices, p.wired, path)
}

// ForceSendsOut is drivenMember for a manifest: `naut checkout init` writes
// method: force only for a point naut check accepts.
func (m *Manifest) ForceSendsOut(path string) bool {
	return forceSendsOut(m.devices, m.wired, path)
}

// NotSent says why a force of path, a member the controller writes, is
// never sent to the field ("a both: member", "an event: command"); "" when
// path is no such member.
func (m *Manifest) NotSent(path string) string { return notSent(m.devices, m.wired, path) }

func forceSendsOut(devs *devbind.Set, wired *wirebind.Set, path string) bool {
	for _, d := range devs.DevicePoints() {
		for _, pt := range d.Points {
			if pt.Writable && ir.SameName(d.Command(pt.Name), path) {
				// in members mode an event: point is an event command
				// (devbind: its Cmd member is event: true); in tags mode
				// its command tag is a level, and a force goes out
				return !(d.Members && pt.Event)
			}
		}
	}
	if wired == nil {
		return false
	}
	for _, in := range wired.Instances {
		for _, mem := range in.Members {
			if mem.Kind == wiring.To && !mem.Event && ir.SameName(in.Name+"."+mem.Path, path) {
				return true
			}
		}
	}
	return false
}

func notSent(devs *devbind.Set, wired *wirebind.Set, path string) string {
	for _, d := range devs.DevicePoints() {
		for _, pt := range d.Points {
			if d.Members && pt.Writable && pt.Event && ir.SameName(d.Command(pt.Name), path) {
				return "an event: command"
			}
		}
	}
	if wired == nil {
		return ""
	}
	for _, in := range wired.Instances {
		for _, mem := range in.Members {
			if !ir.SameName(in.Name+"."+mem.Path, path) {
				continue
			}
			switch {
			case mem.Kind == wiring.Both:
				return "a both: member"
			case mem.Kind == wiring.To && mem.Event:
				return "an event: command"
			}
		}
	}
	return ""
}
