package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/mimicdoc"
	"github.com/joyautomation/nautilus/runtime"
)

// MimicReport is one checked *.mimic.json.
type MimicReport struct {
	File      string
	Equipment int
	Pipes     int
	// Tags is the tags the screen binds or writes, by their declared names.
	Tags []string
	// Unpiped are the MimicUnpipedRule warnings.
	Unpiped []string
	// PortsOutside are the MimicPortRule warnings.
	PortsOutside []string
}

// MimicPortRule warns of a port a pipe ends on that is a little outside
// its box. check.disable takes it. Past portFar it is an error.
const MimicPortRule = "mimics/port-outside"

const (
	// portFar is how far past an edge, as a fraction of the box, a port is
	// taken for a wrong unit and not a nozzle that stands proud.
	portFar = 0.5
	// portRounding is how far past an edge is only arithmetic.
	portRounding = 0.001
)

// The kit's equipment and the ports each has (hmi mimic.ts BUILTIN_PORTS):
// a pipe may end on these without a .component.json.
var builtinPorts = map[string][]string{
	"Tank": {"top", "left", "right", "bottom"}, "Pump": {"in", "out"}, "Valve": {"in", "out"},
	"Conveyor": {"in", "out"}, "PeristalticPump": {"in", "out"},
	"Heater": nil, "Motor": nil, "Loop": nil, "Gauge": nil, "Sparkline": nil, "CommandButton": nil, "WriteToggle": nil,
	"OffPage":       {"top", "left", "right", "bottom"},
	"SetpointGroup": nil,
}

// IsBuiltinSymbol reports whether name is one of the kit's own symbols.
func IsBuiltinSymbol(name string) bool {
	_, ok := builtinPorts[name]
	return ok
}

// BuiltinProps are the props the kit's symbol takes, nil when naut doesn't
// know them.
func BuiltinProps(name string) []string { return builtinProps[name] }

// builtinProps are the props each kit component takes (beyond label,
// width, height, look and write, which <Mimic> hands every one). A bind or
// a prop it doesn't take shows nothing.
var builtinProps = map[string][]string{
	"Tank": {"levelPct", "scale", "shape", "marks", "ranges", "marksSide", "alarm", "hatchAt", "highHigh", "high", "low", "lowLow"}, "Pump": {"running", "speedPct", "fault"}, "PeristalticPump": {"running", "speedPct", "fault"}, "Valve": {"openPct", "fault"},
	"Heater": {"powerPct"}, "Conveyor": {"running", "fault", "dir"}, "Motor": {"running", "speedPct", "fault"}, "Loop": {"pv", "sp", "outPct", "mode", "fault"}, "Gauge": {"value", "min", "max", "unit", "color", "setpoint", "decimals", "sweep", "gap", "thickness"},
	"Sparkline":     {"values", "color", "yMin", "yMax", "endIndex", "windowSize", "compact"},
	"CommandButton": {"tag", "kind", "pulseMs", "held", "disabled", "disabledReason"},
	"WriteToggle":   {"tag", "value", "present", "onColor", "offColor", "alarm", "invert", "readonly", "readonlyReason"},
	"OffPage":       {"dir"},
	"SetpointGroup": {"title", "items", "columns"},
}

// equipmentKeys are the keys a piece of equipment has; anything else in
// it is ignored when the screen runs.
var equipmentKeys = []string{"id", "component", "x", "y", "width", "height", "behind", "label", "props", "bind", "ports", "panel", "plant"}

// labelKeys are the keys a label has (hmi mimic.ts MimicLabel).
var labelKeys = []string{"text", "x", "y", "bind", "unit", "decimals", "trend", "min", "max", "at", "state", "values", "as", "align", "width"}

// stateKinds are a label state's kinds (StatusPill's).
var stateKinds = []string{"good", "warning", "serious", "critical", "off"}

// writers are the kit's controls: the `tag` prop is the tag they write.
var writers = map[string]bool{"CommandButton": true, "WriteToggle": true}

type mimicFile struct {
	Canvas struct {
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"canvas"`
	Equipment []struct {
		ID        string            `json:"id"`
		Plant     string            `json:"plant"`
		Component string            `json:"component"`
		Bind      map[string]string `json:"bind"`
		Props     map[string]any    `json:"props"`
		Panel     json.RawMessage   `json:"panel"`
		// any: a size written as text is not this check's to refuse
		Width  any `json:"width"`
		Height any `json:"height"`
		// Ports, when the equipment has its own, replace the component's.
		Ports []ScreenPort `json:"ports"`
	} `json:"equipment"`
	Pipes []struct {
		ID      string            `json:"id"`
		Points  [][]float64       `json:"points"`
		Routing string            `json:"routing"`
		From    *pipeEnd          `json:"from"`
		To      *pipeEnd          `json:"to"`
		Bind    map[string]string `json:"bind"`
	} `json:"pipes"`
	Labels []struct {
		Text  string    `json:"text"`
		Bind  string    `json:"bind"`
		Align string    `json:"align"`
		As    string    `json:"as"`
		X     float64   `json:"x"`
		Y     float64   `json:"y"`
		At    []float64 `json:"at"`
		State []struct {
			When string `json:"when"`
			Text string `json:"text"`
			Kind string `json:"kind"`
		} `json:"state"`
	} `json:"labels"`
}

// mimicPanel is an equipment's panel (hmi mimic.ts MimicPanel): only what
// the check reads.
type mimicPanel struct {
	Text     string `json:"text"`
	Readings []struct {
		Tag string `json:"tag"`
	} `json:"readings"`
	Setpoints []struct {
		Tag string `json:"tag"`
	} `json:"setpoints"`
	Commands []struct {
		Tag   string `json:"tag"`
		Label string `json:"label"`
		Held  string `json:"held"`
	} `json:"commands"`
	Toggles []struct {
		Tag string `json:"tag"`
	} `json:"toggles"`
	Loop *struct {
		PV     string `json:"pv"`
		SP     string `json:"sp"`
		Out    string `json:"out"`
		Manual string `json:"manual"`
		Mode   string `json:"mode"`
		Lo     string `json:"lo"`
		Hi     string `json:"hi"`
		OutLo  string `json:"outLo"`
		OutHi  string `json:"outHi"`
	} `json:"loop"`
	Links []string `json:"links"`
}

type pipeEnd struct {
	Equip string `json:"equip"`
	Port  string `json:"port"`
	// Pipe: this end tees into another pipe (routing "auto" only).
	Pipe string `json:"pipe"`
}

// CheckMimics checks every *.mimic.json against the project, offline, as
// CheckScenes does scenes: each tag a binding, a label or a control names
// is declared (a control's is one the tag API lets it write); each
// component is the kit's or the project's own {Name}.svelte; equipment ids
// are unique; each pipe end names equipment that's there, at a port it has
// (the kit's, or its {Name}.component.json's).
//
// A control may write a member of a tag (P101.Start): rt gives the tags'
// types, and the path is checked to be one the tag API can write. With no
// runtime (nil) such a write is an error, which says noRuntime.
//
// strict is false for a manifest other than the project's own (-m line.yaml):
// a screen is drawn for the project's nautilus.yaml, and a second manifest
// may leave tags it binds out on purpose, so those are warnings there.
func (p *Project) CheckMimics(fsys fs.FS, rt *runtime.Runtime, strict bool, noRuntime ...error) ([]MimicReport, []string, []string) {
	tags := map[string]runtime.TagDef{}
	for _, d := range p.Runtime.Tags {
		tags[d.Name] = d
	}
	files, sources, own := scanScreens(fsys)
	var reports []MimicReport
	var errs, warns []string
	unshown := map[string]bool{} // project components without examples, said once
	for _, f := range files {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f, err))
			continue
		}
		// a unit's copies are equipment, pipes and labels like any other
		if x, _, err := mimicdoc.ExpandUnits(raw); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f, err))
			continue
		} else {
			raw = x
		}
		var m mimicFile
		if err := json.Unmarshal(raw, &m); err != nil {
			errs = append(errs, fmt.Sprintf("%s: not a mimic: %v", f, err))
			continue
		}
		say := func(format string, a ...any) { errs = append(errs, f+": "+fmt.Sprintf(format, a...)) }
		// the screen scales by it: without one the page is blank
		if m.Canvas.Width <= 0 || m.Canvas.Height <= 0 {
			say("a mimic needs a top-level canvas with a width and height above 0: \"canvas\": {\"width\": 800, \"height\": 480}")
		}
		var used []string
		// declared looks a tag up and counts it as the screen's.
		declared := func(t string) (runtime.TagDef, bool) {
			d, ok := tags[t]
			if ok {
				used = append(used, t)
			}
			return d, ok
		}
		// written is declared for a control's target, which may be a member
		// of a tag. why says what is wrong with the path, "" when the tag
		// itself isn't declared.
		written := func(t string) (d runtime.TagDef, ok bool, why string) {
			if d, ok = declared(t); ok {
				return d, true, ""
			}
			i := strings.IndexAny(t, ".[")
			if i <= 0 {
				return d, false, ""
			}
			if d, ok = declared(t[:i]); !ok {
				return d, false, ""
			}
			if rt == nil {
				say("cannot check %s: %v", t, errors.Join(noRuntime...))
				return d, true, ""
			}
			why = p.writeProblem(rt, t)
			return d, why == "", why
		}
		// missing is the error for a target that isn't there.
		missing := func(who, t, why string) {
			if why != "" {
				say("%s writes %s: %s", who, t, why)
				return
			}
			say("%s writes %s, which the project doesn't declare%s", who, t, nearest(t, tags))
		}
		tag := func(where, name string) {
			root := strings.TrimPrefix(strings.TrimSpace(name), "!")
			if i := strings.IndexAny(root, ".["); i > 0 {
				root = root[:i]
			}
			if root == "" {
				return
			}
			if _, ok := declared(root); !ok {
				if strict {
					say("%s binds %s, which the project doesn't declare%s", where, name, nearest(root, tags))
				} else {
					warns = append(warns, fmt.Sprintf("%s: %s binds %s, which this manifest doesn't declare (the screen shows nothing for it here)", f, where, name))
				}
			}
		}
		// keys equipment doesn't have, and props a kit component doesn't take
		var keyed struct {
			Equipment []map[string]json.RawMessage `json:"equipment"`
			Labels    []map[string]json.RawMessage `json:"labels"`
		}
		_ = json.Unmarshal(raw, &keyed)
		// one warning for each mistake, naming the first piece that makes it
		// (a unit's copies make it together)
		type noted struct {
			ids []string
			say func(id, more string) string
		}
		var order []string
		notes := map[string]*noted{}
		note := func(key, id string, say func(id, more string) string) {
			if notes[key] == nil {
				notes[key] = &noted{say: say}
				order = append(order, key)
			}
			notes[key].ids = append(notes[key].ids, id)
		}
		for i, e := range keyed.Equipment {
			if i >= len(m.Equipment) {
				break
			}
			eq := m.Equipment[i]
			takes, kit := builtinProps[eq.Component]
			has := func(k string) bool {
				for _, t := range append(takes, "label", "width", "height", "look", "write") {
					if t == k {
						return true
					}
				}
				return false
			}
			for _, k := range sortedKeys(e) {
				if hasKey(equipmentKeys, k) || k == "fromUnit" {
					continue
				}
				hint := "a component's own props go in \"props\", its live ones in \"bind\""
				if kit && has(k) {
					hint = fmt.Sprintf("put it in \"props\": {%q: %s}", k, string(e[k]))
				}
				note("top\x00"+k+"\x00"+hint, eq.ID, func(id, more string) string {
					return fmt.Sprintf("%s: equipment %s%s has %q, which equipment doesn't have (it has %s), so the screen ignores it: %s", f, id, more, k, strings.Join(equipmentKeys, ", "), hint)
				})
			}
			if !kit {
				continue
			}
			for _, part := range []struct {
				name string
				keys []string
			}{{"bind", sortedKeys(eq.Bind)}, {"props", sortedKeys(eq.Props)}} {
				for _, k := range part.keys {
					if !has(k) {
						note(eq.Component+"\x00"+part.name+"\x00"+k, eq.ID, func(id, more string) string {
							return fmt.Sprintf("%s: equipment %s's %s%s has %s, which %s doesn't take, so it shows nothing (%s takes %s)", f, id, part.name, more, k, eq.Component, eq.Component, strings.Join(takes, ", "))
						})
					}
				}
			}
		}
		for _, k := range order {
			n := notes[k]
			more := ""
			if len(n.ids) > 1 {
				more = fmt.Sprintf(" (and %d more like it)", len(n.ids)-1)
			}
			warns = append(warns, n.say(n.ids[0], more))
		}
		ports := map[string][]string{} // equipment id -> its ports
		components := map[string]string{}
		seen := map[string]bool{}
		for _, eq := range m.Equipment {
			where := "equipment " + eq.ID
			if eq.ID == "" {
				say("equipment with no id (component %s)", eq.Component)
			} else if seen[eq.ID] {
				say("two pieces of equipment are %s", eq.ID)
			}
			seen[eq.ID] = true
			components[eq.ID] = eq.Component
			if bp, ok := builtinPorts[eq.Component]; ok {
				ports[eq.ID] = bp
			} else if len(sources[eq.Component]) == 0 {
				say("%s is a %s, and there is no %s.svelte in the project (the kit's own are %s)", where, eq.Component, eq.Component, strings.Join(sortedKeys(builtinPorts), ", "))
			} else {
				ports[eq.ID] = own[eq.Component].PortNames()
				if len(own[eq.Component].Examples) == 0 && !unshown[eq.Component] {
					unshown[eq.Component] = true
					warns = append(warns, fmt.Sprintf("%s: %s has no examples: give its %s.component.json \"examples\", the props for each state it draws (\"examples\": {\"running\": {...}, \"faulted\": {...}}). The screens' /components page draws each one, and naut check renders it", f, eq.Component, eq.Component))
				}
			}
			for _, prop := range sortedKeys(eq.Bind) {
				tag(where+"'s "+prop, eq.Bind[prop])
			}
			// a copy of a kit symbol reads and writes tags as that one does
			kind := eq.Component
			if like := own[kind].Like; like != "" && !IsBuiltinSymbol(kind) {
				kind = like
			}
			if kind == "SetpointGroup" {
				items, _ := eq.Props["items"].([]any)
				if len(items) == 0 {
					say("%s is a SetpointGroup with no items (props.items: [{\"tag\": ..., \"label\": ...}])", where)
				}
				for i, it := range items {
					m, _ := it.(map[string]any)
					t, _ := m["tag"].(string)
					if t == "" {
						say("%s's item %d has no tag", where, i+1)
					} else if d, ok, why := written(t); !ok {
						missing(fmt.Sprintf("%s's item %d", where, i+1), t, why)
					} else if d.Role == runtime.RoleInput {
						warns = append(warns, fmt.Sprintf("%s: %s's item %d writes %s, an input: the tag API refuses a write to an input a driver owns", f, where, i+1, t))
					}
				}
			}
			if kind == "Tank" {
				marks, _ := eq.Props["marks"].([]any)
				for i, it := range marks {
					m, _ := it.(map[string]any)
					t, _ := m["tag"].(string)
					_, isNum := m["value"].(float64)
					if l, _ := m["label"].(string); l == "" {
						say("%s's mark %d has no label", where, i+1)
					}
					switch a := m["alarm"].(type) {
					case nil, bool:
					case string:
						if a != "high" && a != "low" {
							say("%s's mark %d has alarm %q; it is true, \"high\" or \"low\"", where, i+1, a)
						}
					default:
						say("%s's mark %d has alarm %v; it is true, \"high\" or \"low\"", where, i+1, a)
					}
					if t != "" {
						tag(fmt.Sprintf("%s's mark %d", where, i+1), t)
					} else if !isNum {
						say("%s's mark %d has no tag and no value", where, i+1)
					}
				}
				ranges, _ := eq.Props["ranges"].([]any)
				for i, it := range ranges {
					r, _ := it.(map[string]any)
					if l, _ := r["label"].(string); l == "" {
						say("%s's range %d has no label", where, i+1)
					}
					for _, end := range []string{"on", "off"} {
						switch v := r[end].(type) {
						case float64:
						case string:
							tag(fmt.Sprintf("%s's range %d (%s)", where, i+1, end), v)
						default:
							say("%s's range %d has no %s level: a number in %% or a tag", where, i+1, end)
						}
					}
				}
			}
			if writers[kind] {
				t, _ := eq.Props["tag"].(string)
				if t == "" {
					say("%s is a %s with no tag to write (props.tag)", where, eq.Component)
				} else if d, ok, why := written(t); !ok {
					missing(where, t, why)
				} else if d.Role == runtime.RoleInput {
					warns = append(warns, fmt.Sprintf("%s: %s writes %s, an input: the tag API refuses a write to an input a driver owns", f, where, t))
				}
			}
		}
		portSaid := map[string]bool{} // a port outside its box, said once
		var portsOutside []string
		// outside judges the port a pipe ends on: a port is a fraction of
		// its box, and one written in pixels sends the pipe off the screen.
		outside := func(pipe, equip, port string) {
			for _, eq := range m.Equipment {
				if eq.ID != equip {
					continue
				}
				list, from := eq.Ports, "the equipment's ports"
				if list == nil {
					if IsBuiltinSymbol(eq.Component) {
						return
					}
					list, from = own[eq.Component].Ports, eq.Component+".component.json"
				}
				for _, p := range list {
					if p.Name != port {
						continue
					}
					var bad, would []string
					far := false
					for _, a := range []struct {
						axis string
						v    any
						size float64
						of   string
					}{{"x", p.X, number(eq.Width), "width"}, {"y", p.Y, number(eq.Height), "height"}} {
						v, ok := a.v.(float64)
						if !ok || (v >= -portRounding && v <= 1+portRounding) {
							continue
						}
						bad = append(bad, fmt.Sprintf("%s %g", a.axis, v))
						if v < -portFar || v > 1+portFar {
							far = true
							if a.size > 0 && p.Part == "" && v >= 0 && v <= a.size {
								would = append(would, fmt.Sprintf("%s %g", a.axis, math.Round(v/a.size*1000)/1000))
							} else {
								of := a.of
								if p.Part != "" {
									of = "part's " + of
								}
								would = append(would, fmt.Sprintf("%s is its distance in from the %s divided by the %s", a.axis, map[string]string{"x": "left", "y": "top"}[a.axis], of))
							}
						}
					}
					// a part's fraction may be well outside it and still inside
					// the box, which only the drawing knows: pixels are warned
					// of, and a nozzle standing off a part is left alone
					if p.Part != "" && !far {
						return
					}
					whose := eq.Component
					if eq.Ports != nil {
						whose = eq.ID
					}
					key := fmt.Sprintf("%s\x00%s\x00%s\x00%v", whose, port, from, bad)
					if len(bad) == 0 || portSaid[key] {
						return
					}
					portSaid[key] = true
					of := "box"
					if p.Part != "" {
						of = "part " + p.Part
					}
					what := fmt.Sprintf("pipe %s ends on %s's port %q, which %s puts at %s; x and y are fractions of the %s, 0 to 1 (the middle of the right edge is x 1, y 0.5)", pipe, equip, port, from, strings.Join(bad, ", "), of)
					what = fmt.Sprintf("%s (a %s): %s", eq.ID, eq.Component, what)
					switch {
					case p.Part != "":
						portsOutside = append(portsOutside, fmt.Sprintf("%s: %s. If those are pixels: %s (check: disable: [%s] switches this off)", f, what, strings.Join(would, ", "), MimicPortRule))
					case far:
						say("%s. If those are pixels: %s", what, strings.Join(would, ", "))
					default:
						portsOutside = append(portsOutside, fmt.Sprintf("%s: %s, so the pipe ends just off the drawing (check: disable: [%s] switches this off)", f, what, MimicPortRule))
					}
					return
				}
				return
			}
		}
		pipeIDs := map[string]bool{}
		for _, pp := range m.Pipes {
			pipeIDs[pp.ID] = true
		}
		for _, pp := range m.Pipes {
			where := "pipe " + pp.ID
			if pp.Routing != "" && pp.Routing != "direct" && pp.Routing != "orthogonal" && pp.Routing != "auto" {
				say("%s has routing %q; routing is \"auto\" (the screen routes it), \"orthogonal\" or \"direct\"", where, pp.Routing)
			}
			// a pipe draws through its points and its anchored ends; with both
			// ends anchored it needs no points at all
			anchored := func(e *pipeEnd) bool { return e != nil && (e.Equip != "" || e.Pipe != "") }
			if n := len(pp.Points) + btoi(anchored(pp.From)) + btoi(anchored(pp.To)); n < 2 {
				say("%s has nothing to draw: give it points, or anchor both ends with from and to", where)
			}
			for _, end := range []*pipeEnd{pp.From, pp.To} {
				if end != nil && end.Pipe != "" {
					switch {
					case pp.Routing != "auto":
						say("%s ends on pipe %s, which only a routed pipe can (\"routing\": \"auto\")", where, end.Pipe)
					case end.Pipe == pp.ID:
						say("%s ends on itself", where)
					case !pipeIDs[end.Pipe]:
						say("%s ends on pipe %s, which isn't on the screen", where, end.Pipe)
					}
					continue
				}
				if end == nil || end.Equip == "" {
					continue
				}
				comp, ok := components[end.Equip]
				if !ok {
					say("%s ends on %s, which isn't on the screen", where, end.Equip)
					continue
				}
				if end.Port != "" && !hasPort(ports[end.Equip], end.Port) {
					have := "no ports"
					if len(ports[end.Equip]) > 0 {
						have = "ports " + strings.Join(ports[end.Equip], ", ")
					}
					hint := ""
					if _, kit := builtinPorts[comp]; !kit {
						hint = " (a component's ports are in its " + comp + ".component.json)"
					}
					say("%s ends on %s's port %q; a %s has %s%s", where, end.Equip, end.Port, comp, have, hint)
				}
				outside(pp.ID, end.Equip, end.Port)
			}
			for _, prop := range sortedKeys(pp.Bind) {
				tag(where+"'s "+prop, pp.Bind[prop])
			}
		}
		labelSaid := map[string]bool{} // a key a label doesn't have, said once
		for i, l := range m.Labels {
			where := fmt.Sprintf("label %d", i+1)
			if l.Text != "" {
				where = "label " + l.Text
			}
			if l.Bind != "" {
				tag(where, l.Bind)
			}
			if i < len(keyed.Labels) {
				for _, k := range sortedKeys(keyed.Labels[i]) {
					if !hasKey(labelKeys, k) && k != "fromUnit" && !labelSaid[k] {
						labelSaid[k] = true
						warns = append(warns, fmt.Sprintf("%s: %s has %q, which a label doesn't have (it has %s), so the screen ignores it", f, where, k, strings.Join(labelKeys, ", ")))
					}
				}
			}
			if l.As != "" && l.As != "chip" && l.As != "text" && l.As != "row" {
				say("%s's as is %q; it is chip (the default), text (bare, outlined) or row (a name cell and a value cell)", where, l.As)
			}
			if l.Align != "" && l.Align != "left" && l.Align != "center" {
				say("%s's align is %q; it is left (x is its left edge) or center (x is its middle)", where, l.Align)
			}
			// a sense line runs from the label to a point on the drawing
			if l.At != nil {
				if len(l.At) != 2 {
					say("%s's at is %v; give the point it measures as [x, y]", where, l.At)
				} else if c := m.Canvas; c.Width > 0 && (l.At[0] < 0 || l.At[1] < 0 || l.At[0] > c.Width || l.At[1] > c.Height) {
					say("%s's at [%g, %g] is off the %gx%g canvas", where, l.At[0], l.At[1], c.Width, c.Height)
				}
			}
			// a state chip: the first state whose tag is true, else the one
			// with no tag; one with no tag ends the list
			for j, s := range l.State {
				sw := fmt.Sprintf("%s's state %d", where, j+1)
				if s.Text == "" {
					say("%s has no text", sw)
				}
				if s.Kind != "" && !hasKey(stateKinds, s.Kind) {
					say("%s's kind is %q; it is one of %s", sw, s.Kind, strings.Join(stateKinds, ", "))
				}
				if s.When != "" {
					tag(sw, s.When)
				} else if j < len(l.State)-1 {
					say("%s has no when, so it always shows and the states after it never do; put it last", sw)
				}
			}
			if l.State != nil && l.Bind != "" && l.As != "row" {
				say("%s has both bind and state; a label shows a value or a state, so make two labels, or make it \"as\": \"row\", which shows both", where)
			}
		}
		// panels: what each reads and writes is declared, and a panel named
		// by id is one that's there
		for _, eq := range m.Equipment {
			if len(eq.Panel) == 0 || string(eq.Panel) == "null" {
				continue
			}
			where := "equipment " + eq.ID + "'s panel"
			var ref string
			if json.Unmarshal(eq.Panel, &ref) == nil {
				if ref == eq.ID {
					say("%s names itself; give it the panel itself ({\"readings\": [...], \"setpoints\": [...], \"commands\": [...]})", where)
				} else if _, ok := components[ref]; !ok {
					say("%s opens %s's, which isn't on the screen", where, ref)
				}
				continue
			}
			var pn mimicPanel
			if err := json.Unmarshal(eq.Panel, &pn); err != nil {
				say("%s isn't a panel (an object of readings, setpoints, commands, toggles) or an equipment id: %v", where, err)
				continue
			}
			if len(pn.Readings)+len(pn.Setpoints)+len(pn.Commands)+len(pn.Toggles) == 0 && pn.Text == "" && pn.Loop == nil {
				say("%s is empty: give it readings, setpoints, commands, toggles or loop", where)
			}
			writes := func(kind string, i int, t string) {
				if t == "" {
					say("%s's %s %d has no tag", where, kind, i+1)
				} else if d, ok, why := written(t); !ok {
					missing(fmt.Sprintf("%s's %s %d", where, kind, i+1), t, why)
				} else if d.Role == runtime.RoleInput {
					warns = append(warns, fmt.Sprintf("%s: %s's %s %d writes %s, an input: the tag API refuses a write to an input a driver owns", f, where, kind, i+1, t))
				}
			}
			for i, r := range pn.Readings {
				if r.Tag == "" {
					say("%s's reading %d has no tag", where, i+1)
				} else {
					tag(fmt.Sprintf("%s's reading %d", where, i+1), r.Tag)
				}
			}
			for i, x := range pn.Setpoints {
				writes("setpoint", i, x.Tag)
			}
			for i, x := range pn.Commands {
				writes("command", i, x.Tag)
				if x.Label == "" {
					say("%s's command %d has no label", where, i+1)
				}
				if x.Held != "" {
					tag(fmt.Sprintf("%s's command %d's held", where, i+1), x.Held)
				}
			}
			for i, x := range pn.Toggles {
				writes("toggle", i, x.Tag)
			}
			if l := pn.Loop; l != nil {
				for i, t := range []string{l.PV, l.Out} {
					if t == "" {
						say("%s's loop needs pv, sp, out, manual and mode", where)
					} else {
						tag(fmt.Sprintf("%s's loop reading %d", where, i+1), t)
					}
				}
				for i, t := range []string{l.Lo, l.Hi, l.OutLo, l.OutHi} {
					if t != "" {
						tag(fmt.Sprintf("%s's loop range %d", where, i+1), t)
					}
				}
				for i, t := range []string{l.SP, l.Manual, l.Mode} {
					writes("loop setting", i, t)
				}
			}
			for _, id := range pn.Links {
				if _, ok := components[id]; !ok {
					say("%s links to %s, which isn't on the screen", where, id)
				}
			}
		}
		reports = append(reports, MimicReport{File: f, Equipment: len(m.Equipment), Pipes: len(m.Pipes), Tags: used, Unpiped: unpipedWarnings(f, raw, own), PortsOutside: portsOutside})
	}
	return reports, errs, warns
}

// ScreenComponent is what a {Name}.component.json says that naut reads.
type ScreenComponent struct {
	// Like is the kit symbol a copy was made from (naut hmi copy).
	Like     string                     `json:"like"`
	Ports    []ScreenPort               `json:"ports"`
	Examples map[string]json.RawMessage `json:"examples"`
}

// ScreenPort is a sidecar's port. X and Y are fractions of the box, or of
// Part when it names one.
type ScreenPort struct {
	Name string `json:"name"`
	Part string `json:"part"`
	X    any    `json:"x"`
	Y    any    `json:"y"`
}

// PortNames are the component's ports by name.
func (c ScreenComponent) PortNames() []string {
	var out []string
	for _, p := range c.Ports {
		out = append(out, p.Name)
	}
	return out
}

// ScreenComponents is each {Name}.component.json of the project by name.
func ScreenComponents(fsys fs.FS) map[string]ScreenComponent {
	_, _, own := scanScreens(fsys)
	return own
}

// scanScreens finds the project's mimics, its {Name}.svelte components and
// what their {Name}.component.json say: ports, the kit symbol copied, and
// examples (named sets of props, one per state the component draws).
func scanScreens(fsys fs.FS) (mimics []string, sources map[string][]string, own map[string]ScreenComponent) {
	sources, own = map[string][]string{}, map[string]ScreenComponent{}
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		n := d.Name()
		if d.IsDir() {
			if p != "." && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "build" || n == "dist" || isProject(fsys, p)) {
				return fs.SkipDir
			}
			return nil
		}
		switch {
		case strings.HasSuffix(n, ".mimic.json"):
			mimics = append(mimics, p)
		case strings.HasSuffix(n, ".svelte") && !strings.HasPrefix(n, "+"):
			name := strings.TrimSuffix(n, ".svelte")
			sources[name] = append(sources[name], p)
		case strings.HasSuffix(n, ".component.json"):
			var sc ScreenComponent
			if raw, err := fs.ReadFile(fsys, p); err == nil && json.Unmarshal(raw, &sc) == nil {
				own[strings.TrimSuffix(n, ".component.json")] = sc
			}
		}
		return nil
	})
	sort.Strings(mimics)
	return mimics, sources, own
}

// number is v when it is a number, else 0.
func number(v any) float64 {
	n, _ := v.(float64)
	return n
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func hasPort(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// nearest suggests a declared tag that differs only in case.
func nearest(name string, tags map[string]runtime.TagDef) string {
	for t := range tags {
		if strings.EqualFold(t, name) {
			return " (did you mean " + t + "?)"
		}
	}
	return ""
}

func hasKey(keys []string, k string) bool {
	for _, x := range keys {
		if x == k {
			return true
		}
	}
	return false
}
