package writer

// The hardware configuration (logix-authoring.md §6, decision 1; #275):
// the controller's chassis, its I/O modules and the adapters and modules
// beyond it, which the alias tags of an imported program land on. Logix
// Designer keeps it in the project's <Modules> section, and a project
// carries it as an L5X of its own (target.logix.hardware, hardware.L5X by
// `naut logix import`): the writer copies that section into the project
// as it is, in place of the Local module it would otherwise generate,
// and invents nothing — a module's configuration, connections and
// identity are Logix Designer's own.
//
// An alias of a rack point is checked against it at write time and by
// naut check --target logix (logix/io-module, AliasProblems): Local:1:I.Data.3 needs a module in slot 1 of the
// controller's chassis, Remote1:1:I.Data.0 one in slot 1 under the
// adapter Remote1, Drive1:I.Speed a module named Drive1. Without the
// module the SDK imports the project and then fails the build with
// RxTAG_ALIAS_TARGET_NOT_FOUND, naming no tag.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
)

// Hardware is a project's I/O configuration: the <Modules> section of an
// L5X, and the modules in it.
type Hardware struct {
	// File names the L5X it came from, for diagnostics.
	File string
	// Modules are the modules, the controller's own Local module among
	// them; XML is the <Modules> element as the file has it.
	Modules []*l5x.Module
	XML     string
	// EthernetNetwork is the controller's <EthernetNetwork> as the file
	// has it (a CompactLogix 5370's ring supervisor settings), "" for
	// none: written in place of Logix Designer's default, so a download
	// never resets a ring supervisor the controller is set up as.
	EthernetNetwork string
}

// ParseHardware reads the hardware configuration from an L5X: a Logix
// Designer export of the whole project, or the hardware-only file
// `naut logix import` writes. Only its <Modules> section is used.
func ParseHardware(file string, raw []byte) (*Hardware, error) {
	f, err := l5x.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	c := f.Controller
	if c == nil || strings.TrimSpace(c.ModulesXML) == "" {
		return nil, fmt.Errorf("%s: no <Modules> section; the hardware configuration is the <Modules> of a Logix Designer export", file)
	}
	h := &Hardware{File: file, Modules: c.Modules, XML: c.ModulesXML, EthernetNetwork: c.EthernetNetworkXML}
	if h.local() == nil {
		return nil, fmt.Errorf("%s: its <Modules> has no Local module (the controller's own); export the whole project from Logix Designer", file)
	}
	return h, nil
}

func (h *Hardware) local() *l5x.Module {
	for _, m := range h.Modules {
		if m.Name == "Local" {
			return m
		}
	}
	return nil
}

// modulesXML is the section as the writer emits it: the file's own
// bytes with its line ends made the writer's (XML reads CRLF as LF, so
// nothing changes).
func (h *Hardware) modulesXML() string {
	return strings.ReplaceAll(strings.TrimSpace(h.XML), "\r\n", "\n")
}

// checkHardware runs the hardware rules: the configuration's Local module
// is the target's controller, and every alias of a rack point names a
// module the configuration has.
func (lw *lowered) checkHardware() {
	h := lw.opts.Hardware
	if h != nil {
		lm := h.local()
		switch {
		case !strings.EqualFold(lm.CatalogNumber, lw.opts.ProcessorType):
			lw.diag(ruleHardware, 0, "", "%s: its Local module is a %s, and the target's processor is %s; set target.logix.processor to %s, or export the hardware configuration from a %s project",
				h.File, lm.CatalogNumber, lw.opts.ProcessorType, lm.CatalogNumber, lw.opts.ProcessorType)
		case lm.Major != lw.opts.MajorRev || lm.Minor != lw.opts.MinorRev:
			lw.diag(ruleHardware, 0, "", "%s: its Local module is at revision %s.%s, and the target's revision is %s.%s; set target.logix.revision to \"%s.%s\", or export the hardware configuration from a project at %s.%s",
				h.File, lm.Major, lm.Minor, lw.opts.MajorRev, lw.opts.MinorRev, lm.Major, lm.Minor, lw.opts.MajorRev, lw.opts.MinorRev)
		default:
			lw.checkEmbedded(h)
		}
	}
	// Every alias of the project, written or not, so naut check (which
	// runs AliasProblems over the same aliases) and the write agree; a tag
	// the program names is reported at its line.
	lines := map[string]int{}
	for _, t := range lw.ctrlTags {
		if t.Alias != "" {
			lines[ir.NameKey(t.Name)] = t.Line
		}
	}
	for _, p := range AliasProblems(h, lw.opts.Aliases) {
		line := lines[ir.NameKey(p.Tag)]
		if !p.Warning {
			lw.diag(p.Rule, line, "", "%s", p.Msg)
			continue
		}
		if lw.opts.Quiet[p.Rule] || allowed(lw.allows, p.Rule, line) {
			continue
		}
		lw.warns = append(lw.warns, Diag{Rule: p.Rule, Line: line, Message: p.Msg})
		if lw.opts.Warn != nil {
			lw.opts.Warn(tagged(p.Rule, p.Msg))
		}
	}
}

// checkEmbedded is EmbeddedModuleWarning at write time: a warning
// (LocalModuleRule) unless the project quiets the rule (check.disable).
// It is the project's, at no line of a POU, so no @allow covers it.
func (lw *lowered) checkEmbedded(h *Hardware) {
	msg := EmbeddedModuleWarning(h, lw.opts.ProcessorType)
	if msg == "" || lw.opts.Quiet[LocalModuleRule] {
		return
	}
	lw.warns = append(lw.warns, Diag{Rule: LocalModuleRule, Message: msg})
	if lw.opts.Warn != nil {
		lw.opts.Warn(tagged(LocalModuleRule, msg))
	}
}

// HasEmbeddedIO reports whether the processor is one whose controller
// carries an embedded Discrete_IO module (a CompactLogix 5370 L1), by its
// catalog number alone: the module is the hardware's, whatever the
// firmware, even where nautilus knows its bytes only at v38.
func HasEmbeddedIO(processor string) bool {
	m, ok := localModules[strings.ToUpper(strings.TrimSpace(processor))]
	return ok && m.EmbeddedMinor != ""
}

// IsEmbeddedDiscreteIO reports whether m is a controller's embedded
// Discrete_IO module: catalog number Embedded, ProductType 7, ProductCode
// 1140, on the Local module.
func IsEmbeddedDiscreteIO(m *l5x.Module) bool {
	return strings.EqualFold(m.CatalogNumber, "Embedded") && m.ProductType == "7" && m.ProductCode == "1140" && m.ParentModule == "Local"
}

// EmbeddedModuleWarning is "" unless the processor has an embedded
// Discrete_IO module (HasEmbeddedIO) and the hardware configuration h
// lacks it. Then it is the warning (rule LocalModuleRule) the write and
// naut check give: the writer emits the configuration's modules and not
// its own embeddedDiscreteIO, so Logix Designer adds the module at its
// defaults on import, over whatever configuration the controller has, and
// the controller's export differs from the project by it (logix diff).
// naut logix import writes such a configuration for an export that lacks
// the module, so the warning stands for the project.
func EmbeddedModuleWarning(h *Hardware, processor string) string {
	if h == nil || !HasEmbeddedIO(processor) {
		return ""
	}
	for _, m := range h.Modules {
		if IsEmbeddedDiscreteIO(m) {
			return ""
		}
	}
	return fmt.Sprintf("%s: the %s's embedded Discrete_IO module is not in it, so Logix Designer adds the module at its default configuration when it imports the project, whatever the controller's own is, and the controller's export differs from the project by it (logix diff); export the whole project from Logix Designer, its modules included, and re-run naut logix import, or export the hardware configuration from a project of the controller",
		h.File, processor)
}

// IOModuleRule is logix/io-module: an alias of a rack point whose module
// the hardware configuration lacks. AliasSharedRule is logix/alias-shared:
// two tags aliasing one rack output point (AliasSharedInputRule, a
// warning, is an input point's). HardwareRule is logix/hardware, the
// hardware configuration itself.
const (
	IOModuleRule    = ruleIOModule
	AliasSharedRule = ruleAliasShared
	HardwareRule    = ruleHardware
)

// AliasProblem is one alias of a rack point the project cannot carry: its
// module is not in the hardware configuration (IOModuleRule), or another
// tag aliases the same output point (AliasSharedRule); or, a warning, the
// same input point (AliasSharedInputRule).
type AliasProblem struct {
	Rule       string
	Tag, Alias string
	// Warning: the write goes on; a project's check.disable or a POU's
	// @allow switches it off.
	Warning bool
	// Msg is the diagnostic, naming the tag, the alias and what to do.
	Msg string
}

// AliasProblems is the logix/io-module and logix/alias-shared rules over
// a project's aliases (tag name -> alias target, Options.Aliases), sorted
// by tag name. h is nil for a project with no target.logix.hardware, where
// every alias of a rack point is a problem. Two tags on one rack point
// (Logix compares names without case) are a problem at the second, by
// name: an error on an output point, where both would drive it, and a
// warning on any other, which Logix allows and imported controllers have. An alias of a tag is not checked. The writer runs it at write time
// and naut check --target logix runs it too, so the two refuse the same
// aliases.
func AliasProblems(h *Hardware, aliases map[string]string) []AliasProblem {
	names := make([]string, 0, len(aliases))
	for n := range aliases {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []AliasProblem
	first := map[string]string{} // the point, folded -> the first tag on it
	for _, n := range names {
		a := aliases[n]
		parent, slot, ok := RackPoint(a)
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(a))
		if prev, dup := first[key]; dup {
			if strings.EqualFold(rackImage(a), "O") {
				out = append(out, AliasProblem{Rule: ruleAliasShared, Tag: n, Alias: a, Msg: fmt.Sprintf("%s and %s are both aliases of the output point %s: two tags would drive one output. Remove one alias, or point it at its own channel", prev, n, a)})
			} else {
				out = append(out, AliasProblem{Rule: AliasSharedInputRule, Tag: n, Alias: a, Warning: true, Msg: fmt.Sprintf("%s and %s are both aliases of %s: Logix allows it, and the program reads one signal under two names. Keep one, or say why both stay with check: disable: [%s]", prev, n, a, AliasSharedInputRule)})
			}
			continue
		}
		first[key] = n
		if msg := h.missing(parent, slot); msg != "" {
			out = append(out, AliasProblem{Rule: ruleIOModule, Tag: n, Alias: a, Msg: fmt.Sprintf("%s is an alias of %s, %s", n, a, msg)})
		}
	}
	return out
}

// RackPoint splits an alias target that is a module's I/O point into the
// module it names: Local:1:I.Data.3 is slot "1" under "Local" (the
// controller's chassis), Remote1:1:I.Data.0 slot "1" under the adapter
// Remote1, Drive1:I.Speed the module "Drive1" itself (slot ""). ok is
// false for an alias of a tag.
func RackPoint(target string) (parent, slot string, ok bool) {
	base := target
	if i := strings.IndexAny(base, ".["); i >= 0 {
		base = base[:i]
	}
	parts := strings.Split(base, ":")
	switch {
	case len(parts) == 3 && parts[0] != "" && isDigits(parts[1]):
		return parts[0], parts[1], true
	case len(parts) == 2 && parts[0] != "" && !strings.EqualFold(parts[0], "Program"):
		return parts[0], "", true
	}
	return "", "", false
}

// rackImage is the module image a rack point's alias addresses: "I" in
// Local:1:I.Data.3 and Drive1:I.Speed, "O" in Local:2:O.Data.0 (as
// iolist.RackImage reads a card's alias).
func rackImage(target string) string {
	base := target
	if i := strings.IndexAny(base, ".["); i >= 0 {
		base = base[:i]
	}
	return base[strings.LastIndex(base, ":")+1:]
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// missing is "" when the configuration has the module a rack point names,
// and otherwise the end of the diagnostic: what is missing and what to do.
func (h *Hardware) missing(parent, slot string) string {
	what := "the module " + parent
	if slot != "" {
		what = fmt.Sprintf("the module in slot %s of %s", slot, parent)
		if strings.EqualFold(parent, "Local") {
			what = fmt.Sprintf("the module in slot %s of the controller's chassis (Local)", slot)
		}
	}
	if h == nil {
		return "a point of " + what + ", and the project has no hardware configuration to carry it: set target.logix.hardware to an L5X export of the project with its I/O modules (`naut logix import --project` writes one, hardware.L5X), or the Logix build fails with RxTAG_ALIAS_TARGET_NOT_FOUND"
	}
	byName := map[string]*l5x.Module{}
	for _, m := range h.Modules {
		byName[strings.ToLower(m.Name)] = m
	}
	if slot == "" {
		if byName[strings.ToLower(parent)] != nil {
			return ""
		}
		return fmt.Sprintf("and %s has no module named %s; it has %s. Add the module in Logix Designer and export the project over %s, or correct the alias", h.File, parent, h.inventory(), h.File)
	}
	if !strings.EqualFold(parent, "Local") && byName[strings.ToLower(parent)] == nil {
		return fmt.Sprintf("and %s has no adapter named %s; it has %s. Add it in Logix Designer and export the project over %s, or correct the alias", h.File, parent, h.inventory(), h.File)
	}
	for _, m := range h.Modules {
		if strings.EqualFold(m.ParentModule, parent) && !strings.EqualFold(m.Name, parent) && m.Slot() == slot {
			return ""
		}
	}
	return fmt.Sprintf("and %s has no %s; it has %s. Add the module in Logix Designer and export the project over %s, or correct the alias", h.File, strings.TrimPrefix(what, "the "), h.inventory(), h.File)
}

// inventory lists the configuration's modules for a diagnostic, each
// where an alias would name it: Local:1 DI_Slot1 (1756-IB16).
func (h *Hardware) inventory() string {
	var out []string
	for _, m := range h.Modules {
		if m.Name == "Local" {
			continue
		}
		at := m.Name
		if s := m.Slot(); isDigits(s) {
			at = m.ParentModule + ":" + s + " " + m.Name
		}
		out = append(out, fmt.Sprintf("%s (%s)", at, m.CatalogNumber))
	}
	if len(out) == 0 {
		return "only the controller"
	}
	return strings.Join(out, ", ")
}
