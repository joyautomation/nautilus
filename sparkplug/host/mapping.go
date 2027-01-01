// mapping.go is the Sparkplug-name → nautilus-tag-name mapping (B1) and the
// manifest-derived indexes the driver reads on every message.
//
// The sanitizer mirrors eip/codegen's tagIdent, so both importers produce the
// same kind of identifier from a foreign name. Its one reserved output is the
// double underscore: because runs of "_" collapse, no real metric name can
// produce "__", which is what makes "<site>__Online" a safe marker for the
// driver-synthesized companion tags (docs/design/sparkplug-host.md §2, §3).

package host

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Roles a generated tag can take. They are the tag file's own spelling, so a
// TagSpec drops straight into internal/tagfile.Tag.
const (
	RoleInput  = "input"
	RoleOutput = "output"
)

// Companion tag suffixes. The double underscore is reserved — Sanitize
// collapses "_" runs, so no metric name can produce one.
const (
	suffixOnline    = "__Online"
	suffixOutages   = "__Outages"
	suffixLastBirth = "__LastBirthMs"
	suffixRebirth   = "__Rebirth"

	suffixReported     = "__Reported"
	suffixReportedGood = "__ReportedGood"
)

// ── The sanitizer ────────────────────────────────────────────────────────

// Sanitize converts a Sparkplug name into an ST/Go-safe identifier: every rune
// outside [A-Za-z0-9_] becomes "_", leading and trailing "_" are trimmed, runs
// of "_" collapse to one, and a name that is empty or starts with a digit is
// prefixed "M_".
//
//	"Well/Level"  → "Well_Level"
//	"1Pump"       → "M_1Pump"
//	"Motor °C"    → "Motor_C"
//	""            → "M_"
//
// Collisions are possible by construction ("A/B" and "A.B" agree) and are
// resolved by uniqueNames at generation time; composeTags rejects duplicates
// outright regardless.
func Sanitize(name string) string { return identGuard(sanitizeRunes(name)) }

// sanitizeRunes is Sanitize without the leading-digit guard — the form used
// for the segments of a composite tag name, where only the *first* segment
// can put a digit at the front.
func sanitizeRunes(name string) string {
	var sb strings.Builder
	sb.Grow(len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			sb.WriteRune(r)
		default:
			sb.WriteByte('_')
		}
	}
	id := strings.Trim(sb.String(), "_")
	for strings.Contains(id, "__") {
		id = strings.ReplaceAll(id, "__", "_")
	}
	return id
}

// identGuard prefixes "M_" when an identifier is empty or digit-initial.
func identGuard(id string) string {
	if id == "" || (id[0] >= '0' && id[0] <= '9') {
		return "M_" + id
	}
	return id
}

// TagName composes the nautilus tag name for one metric:
// "<prefix>_<sanitize(device)>_<sanitize(metric)>", with the device segment
// omitted for a node-level metric.
//
//	TagName("W6", "", "Well/Level")     → "W6_Well_Level"
//	TagName("W6", "PLC1", "Pump/Run")   → "W6_PLC1_Pump_Run"
func TagName(prefix, device, metric string) string {
	parts := make([]string, 0, 3)
	for _, seg := range [...]string{prefix, device, metric} {
		if seg == "" {
			continue
		}
		if s := sanitizeRunes(seg); s != "" {
			parts = append(parts, s)
		}
	}
	return identGuard(strings.Join(parts, "_"))
}

// uniqueName returns base, or base_2, base_3, ... if base is taken. It marks
// the result used. Ported from eip/codegen's uniqueName so both importers
// resolve collisions identically.
func uniqueName(base string, used map[string]bool) string {
	name := base
	for i := 2; used[name]; i++ {
		name = fmt.Sprintf("%s_%d", base, i)
	}
	used[name] = true
	return name
}

// uniqueNames resolves a whole slice of candidate names in order, so the
// result is positionally aligned with the input and deterministic: the first
// occurrence keeps the plain name, later ones get "_2", "_3", ...
func uniqueNames(names []string) []string {
	used := make(map[string]bool, len(names))
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = uniqueName(n, used)
	}
	return out
}

// ── Synthesized companion tags ───────────────────────────────────────────
//
// Every node gets an online flag, an outage counter, a last-birth timestamp
// and a rebirth trigger; every device gets an online flag and an outage
// counter. They are ordinary tags — ST
// interlocks on them and the HMI binds them — and the manifest may name them
// explicitly (the generator always does). An empty name in the manifest means
// "use the default", so a hand-written manifest gets them for free.

// TagPrefix is the tag-name prefix for this node's metrics: the manifest's
// prefix when set, else sanitize(edge_node_id).
func (n Node) TagPrefix() string {
	if n.Prefix != "" {
		return Sanitize(n.Prefix)
	}
	return Sanitize(n.EdgeNode)
}

// OnlineTagName is the node's BOOL online companion tag, "<prefix>__Online"
// unless the manifest names it.
func (n Node) OnlineTagName() string {
	if n.OnlineTag != "" {
		return n.OnlineTag
	}
	return n.TagPrefix() + suffixOnline
}

// OutagesTagName is the node's DINT outage counter, "<prefix>__Outages"
// unless the manifest names it: the times its __Online has gone false since
// the driver started. The first birth is not an outage, and neither is a
// node that has not birthed yet. optommp, plcnext and modbus deliver the
// same name (issue #449).
func (n Node) OutagesTagName() string {
	if n.OutagesTag != "" {
		return n.OutagesTag
	}
	return n.TagPrefix() + suffixOutages
}

// BirthTagName is the node's INT last-NBIRTH-epoch-ms companion tag,
// "<prefix>__LastBirthMs" unless the manifest names it.
func (n Node) BirthTagName() string {
	if n.BirthTag != "" {
		return n.BirthTag
	}
	return n.TagPrefix() + suffixLastBirth
}

// RebirthTagName is the node's BOOL *output* companion tag: a rising edge
// sends NCMD Node Control/Rebirth. "<prefix>__Rebirth" unless the manifest
// names it.
func (n Node) RebirthTagName() string {
	if n.RebirthTag != "" {
		return n.RebirthTag
	}
	return n.TagPrefix() + suffixRebirth
}

// DeviceOnlineTagName is a device's BOOL online companion tag,
// "<prefix>_<device>__Online" unless the manifest names it.
func (n Node) DeviceOnlineTagName(d Device) string {
	if d.OnlineTag != "" {
		return d.OnlineTag
	}
	return n.TagPrefix() + "_" + sanitizeRunes(d.Device) + suffixOnline
}

// DeviceOutagesTagName is a device's DINT outage counter,
// "<prefix>_<device>__Outages" unless the manifest names it.
func (n Node) DeviceOutagesTagName(d Device) string {
	if d.OutagesTag != "" {
		return d.OutagesTag
	}
	return n.TagPrefix() + "_" + sanitizeRunes(d.Device) + suffixOutages
}

// HasReported says whether the driver delivers the two companions of a
// written tag: every writable binding with a tag of its own. A struct
// wiring's members (named "P101.Speed") have none: a both: member shows the
// node's value itself, and the runtime refuses a driver input under an
// instance's name that is none of its members.
func (b Binding) HasReported() bool {
	return b.Writable && !b.Command && identRE.MatchString(b.Name)
}

// ReportedTagName is the written tag's read-only companion with the value
// the node last reported, "<tag>__Reported", of the written tag's type. The
// manifest cannot rename it, so a tool that writes the import files needs
// only the written tag's name.
func (b Binding) ReportedTagName() string { return b.Name + suffixReported }

// ReportedGoodTagName is the BOOL that is TRUE exactly while the quality of
// "<tag>__Reported" is Good: "<tag>__ReportedGood". A program cannot read a
// tag's quality, so this is how it sees it.
func (b Binding) ReportedGoodTagName() string { return b.Name + suffixReportedGood }

// ── Generated tag specs ──────────────────────────────────────────────────

// TagSpec is one line of the generated tag file: what the manifest implies a
// nautilus tag must be, independent of how it is rendered. The codegen tier
// turns these into internal/tagfile.Tag values.
type TagSpec struct {
	// Name is the nautilus tag name.
	Name string
	// Role is RoleInput or RoleOutput. Writable bindings and the rebirth
	// companion are outputs; everything else is an input.
	Role string
	// Type names a types: entry for a Template-shaped tag, and is empty for a
	// scalar — whose type comes from the value the driver delivers.
	Type string
	// Init is an output's initial value, so the tag exists from scan one:
	// the binding's init when it has one, else the type zero. Nil for inputs
	// and for struct-shaped outputs, which have no scalar literal.
	Init any
	// Unit is the binding's engineering unit, for the tag file's `unit:`.
	Unit string
	// Datatype is the Sparkplug datatype NAME the tag's value takes — the
	// binding's own type for a scalar, the LEAF member's type for a member
	// binding. Empty for struct-shaped tags and for the companions. The tag
	// renderer follows it when it types an init: literal.
	Datatype string
	// Desc is the binding's description, verbatim. Empty for the synthesized
	// companions and for any binding whose source did not describe it.
	Desc string
}

// TagSpecs returns every tag this manifest implies — the synthesized
// companions and the bindings — sorted by name, so a regenerated tag file
// diffs cleanly against the last one.
func (m Manifest) TagSpecs() []TagSpec {
	types := m.typeIndex()
	out := make([]TagSpec, 0, len(m.Tags)+4*len(m.Nodes))

	for _, n := range m.Nodes {
		for _, name := range [...]string{n.OnlineTagName(), n.OutagesTagName(), n.BirthTagName()} {
			if name != "" {
				out = append(out, TagSpec{Name: name, Role: RoleInput})
			}
		}
		if name := n.RebirthTagName(); name != "" {
			out = append(out, TagSpec{Name: name, Role: RoleOutput, Init: false})
		}
		for _, dv := range n.Devices {
			for _, name := range [...]string{n.DeviceOnlineTagName(dv), n.DeviceOutagesTagName(dv)} {
				if name != "" {
					out = append(out, TagSpec{Name: name, Role: RoleInput})
				}
			}
		}
	}

	for _, b := range m.Bindings() {
		if b.HasReported() {
			rep := TagSpec{Name: b.ReportedTagName(), Role: RoleInput, Unit: b.Unit}
			if _, isStruct := types[b.Type]; isStruct && b.Member == "" {
				rep.Type = b.Type
			}
			out = append(out, rep, TagSpec{Name: b.ReportedGoodTagName(), Role: RoleInput})
		}
		// A member binding is a SCALAR output carrying the leaf member's
		// type, not the struct's: the whole point is that the operator writes
		// one control, so the tag an HMI binds is a BOOL or a LREAL.
		if b.Member != "" {
			spec := TagSpec{Name: b.Name, Role: RoleOutput, Init: b.Init, Desc: b.Desc, Unit: b.Unit}
			if f, _, err := m.ResolveMember(b.Type, b.Member); err == nil {
				spec.Datatype = f.Type
				if spec.Init == nil {
					spec.Init = zeroInit(f.Type)
				}
			}
			out = append(out, spec)
			continue
		}
		spec := TagSpec{Name: b.Name, Role: RoleInput, Desc: b.Desc, Unit: b.Unit}
		if _, isStruct := types[b.Type]; isStruct {
			spec.Type = b.Type
		} else {
			spec.Datatype = b.Type
		}
		if b.Writable {
			spec.Role = RoleOutput
			spec.Init = b.Init
			if spec.Init == nil {
				spec.Init = zeroInit(b.Type)
			}
		}
		out = append(out, spec)
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// zeroInit is the tag-file literal for a Sparkplug datatype's zero value.
// Struct-shaped types have none (nil), so a writable Template binding
// generates without an init.
func zeroInit(typeName string) any {
	t, ok := scalarType(typeName)
	if !ok {
		return nil
	}
	switch t.Kind {
	case ir.TypeBool:
		return false
	case ir.TypeInt:
		return int64(0)
	case ir.TypeReal:
		return 0.0
	case ir.TypeString:
		return ""
	}
	return nil
}

// ── Driver indexes ───────────────────────────────────────────────────────

// buildIndexes validates the manifest and fills the driver's read-only,
// manifest-derived indexes. New calls it once; everything it writes is read
// without a lock afterwards.
func (d *Driver) buildIndexes() error {
	m := d.manifest
	if err := m.Validate(); err != nil {
		return err
	}
	defs, err := m.structDefs()
	if err != nil {
		return err
	}
	d.defs = defs
	d.typeDefs = m.typeIndex()

	d.nodeCfg = make(map[string]Node, len(m.Nodes))
	for _, n := range m.Nodes {
		d.nodeCfg[n.EdgeNode] = n
	}

	d.inputs = nil
	d.byName = make(map[string]Binding)
	d.byMetric = make(map[metricKey]Binding, len(m.Tags))
	d.members = make(map[string]memberOut)
	d.memberOf = make(map[metricKey][]string)
	for _, b := range m.Bindings() {
		// Validate has already rejected an unresolvable type; this catches a
		// Driver built from a Manifest literal that skipped the loader.
		if _, err := bindingType(b, d.defs); err != nil {
			return err
		}
		// A member binding is output-only, so it never enters byMetric (no
		// inbound message routes to it) and never enters inputs. Its write
		// plan is resolved here, once.
		if b.Member != "" {
			f, refs, err := m.ResolveMember(b.Type, b.Member)
			if err != nil {
				return fmt.Errorf("host: binding %q: %w", b.Name, err)
			}
			leaf, ok := scalarType(f.Type)
			if !ok {
				return fmt.Errorf("host: binding %q: member %q has unrepresentable type %q",
					b.Name, b.Member, f.Type)
			}
			d.byName[b.Name] = b
			mo := memberOut{
				path:     MemberPath(b.Member),
				refs:     refs,
				leaf:     leaf,
				datatype: f.Type,
			}
			if len(f.Enum) > 0 {
				mo.enum = map[string]int64{}
				for _, e := range f.Enum {
					mo.enum[strings.ToUpper(e.Name)] = e.Value
				}
			}
			d.members[b.Name] = mo
			// The reverse index: when the parent metric arrives, these are
			// the outputs whose baseline it settles (adoptMembersLocked).
			pk := metricKey{EdgeNode: b.Node, Device: b.Device, Metric: b.Metric}
			d.memberOf[pk] = append(d.memberOf[pk], b.Name)
			continue
		}
		d.byMetric[metricKey{EdgeNode: b.Node, Device: b.Device, Metric: b.Metric}] = b
		if b.Writable {
			d.byName[b.Name] = b
		} else {
			d.inputs = append(d.inputs, b)
		}
	}

	d.synthInputs = nil
	d.synthOutputs = nil
	d.reported = nil
	for _, b := range m.Bindings() {
		if b.HasReported() {
			d.reported = append(d.reported, b)
			d.synthInputs = append(d.synthInputs, b.ReportedTagName(), b.ReportedGoodTagName())
		}
	}
	d.rebirthTags = make(map[string]string, len(m.Nodes))
	for _, n := range m.Nodes {
		for _, name := range [...]string{n.OnlineTagName(), n.OutagesTagName(), n.BirthTagName()} {
			if name != "" {
				d.synthInputs = append(d.synthInputs, name)
			}
		}
		for _, dv := range n.Devices {
			for _, name := range [...]string{n.DeviceOnlineTagName(dv), n.DeviceOutagesTagName(dv)} {
				if name != "" {
					d.synthInputs = append(d.synthInputs, name)
				}
			}
		}
		if name := n.RebirthTagName(); name != "" {
			d.synthOutputs = append(d.synthOutputs, name)
			d.rebirthTags[name] = n.EdgeNode
		}
	}
	sort.Strings(d.synthInputs)
	sort.Strings(d.synthOutputs)
	return nil
}

// InputNames returns every tag the driver delivers values for: the read-only
// bindings plus the synthesized companions (__Online, __Outages,
// __LastBirthMs, and a written tag's __Reported and __ReportedGood) — for runtime.Options.Inputs.
//
// The companions are present from t=0 even though a data metric stays absent
// from the snapshot until it is first seen, so alarm logic can interlock on
// __Online before the first birth (docs/design/sparkplug-host.md §2).
func (d *Driver) InputNames() []string {
	out := make([]string, 0, len(d.inputs)+len(d.synthInputs))
	for _, b := range d.inputs {
		out = append(out, b.Name)
	}
	out = append(out, d.synthInputs...)
	sort.Strings(out)
	return out
}

// OnlineTags is io.OnlineTagger: every node's and device's __Online
// companion, as the manifest names it.
func (d *Driver) OnlineTags() []string {
	var out []string
	for _, n := range d.manifest.Nodes {
		if name := n.OnlineTagName(); name != "" {
			out = append(out, name)
		}
		for _, dv := range n.Devices {
			if name := n.DeviceOnlineTagName(dv); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

// InputType names the IEC type an input delivers — for a manifest tag with
// no type: that no program declares, so it can still start at the zero of
// the right type before its site births (runtime.TagDef.DriverType). A
// Sparkplug datatype maps to the IEC type of the same width (the generated
// ST's mapping), a Template to the TYPE generated for it, an array to
// ARRAY[0..n-1] OF either; __Online companions are BOOL, __Outages DINT and
// __LastBirthMs LINT (epoch milliseconds); a written tag's __Reported has
// its type and __ReportedGood is BOOL. "" for a name the driver does not
// deliver or a datatype IEC has no spelling for (DataSet, Bytes, File).
func (d *Driver) InputType(name string) string {
	for _, n := range d.manifest.Nodes {
		switch name {
		case "":
		case n.OnlineTagName():
			return "BOOL"
		case n.OutagesTagName():
			return "DINT"
		case n.BirthTagName():
			return "LINT"
		}
		for _, dv := range n.Devices {
			switch name {
			case n.DeviceOnlineTagName(dv):
				return "BOOL"
			case n.DeviceOutagesTagName(dv):
				return "DINT"
			}
		}
	}
	for _, b := range d.reported {
		switch name {
		case b.ReportedGoodTagName():
			return "BOOL"
		case b.ReportedTagName():
			if b.Member != "" {
				return iecDatatype(d.members[b.Name].datatype)
			}
			return d.deliveredType(b)
		}
	}
	for _, b := range d.inputs {
		if b.Name == name {
			return d.deliveredType(b)
		}
	}
	return ""
}

// deliveredType is the IEC type of the value a whole-metric binding holds.
func (d *Driver) deliveredType(b Binding) string {
	elem := iecDatatype(b.Type)
	if elem == "" {
		if _, isStruct := d.defs[b.Type]; !isStruct {
			return ""
		}
		elem = b.Type
	}
	if b.ArrayLen > 0 {
		return fmt.Sprintf("ARRAY[0..%d] OF %s", b.ArrayLen-1, elem)
	}
	return elem
}

// iecDatatype is a Sparkplug datatype's IEC spelling — codegen's stType,
// for the scalars — or "" for anything else.
func iecDatatype(sparkplugType string) string {
	switch sparkplugType {
	case "Boolean":
		return "BOOL"
	case "Int8":
		return "SINT"
	case "Int16":
		return "INT"
	case "Int32":
		return "DINT"
	case "Int64", "DateTime":
		return "LINT"
	case "UInt8":
		return "USINT"
	case "UInt16":
		return "UINT"
	case "UInt32":
		return "UDINT"
	case "UInt64":
		return "ULINT"
	case "Float":
		return "REAL"
	case "Double":
		return "LREAL"
	case "String", "Text", "UUID":
		return "STRING"
	}
	return ""
}

// OutputNames returns the tags the driver accepts writes for: the writable
// bindings (NCMD/DCMD) plus the synthesized __Rebirth triggers — for
// runtime.Options.Outputs.
func (d *Driver) OutputNames() []string {
	out := make([]string, 0, len(d.byName)+len(d.synthOutputs))
	for n := range d.byName {
		out = append(out, n)
	}
	out = append(out, d.synthOutputs...)
	sort.Strings(out)
	return out
}

// StructDefs returns the ir.StructDefs the manifest's types: block lowers to,
// keyed by type name — the shapes a Template-typed tag's value carries.
func (d *Driver) StructDefs() map[string]*ir.StructDef {
	out := make(map[string]*ir.StructDef, len(d.defs))
	for k, v := range d.defs {
		out[k] = v
	}
	return out
}
