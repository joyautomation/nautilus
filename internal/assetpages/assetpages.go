// Package assetpages makes the HMI's asset and area descriptors (#714) from
// the plant model, the device rows and the I/O list's signals. It takes them
// as arguments and imports no manifest or list, so the CLI and the
// playground's wasm build the same pages from the same code.
package assetpages

import (
	"encoding/json"
	"strings"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/internal/plant"
)

// DeviceAssets are the asset pages (#714) a project's devices: rows make:
// one descriptor per device, for the HMI kit's <AssetPage/>. What the
// device answers is a reading (a true/false as words, a number with its
// unit), what the controller may write is a command (a BOOL) or a setpoint
// (a number), through the command tag the row declares. A device with no
// rows makes none.
func DeviceAssets(pl *plant.Plant, devs []devbind.DevicePoints) []json.RawMessage {
	var out []json.RawMessage
	inPlant := map[string]bool{}
	if pl != nil {
		for _, e := range pl.Equipment {
			if e.Device != "" {
				inPlant[strings.ToLower(e.Device)] = true
			}
		}
	}
	for _, d := range devs {
		if inPlant[strings.ToLower(d.Device)] {
			continue // the plant's equipment for it makes the page
		}
		if b, err := json.Marshal(DeviceAsset(d)); err == nil {
			out = append(out, b)
		}
	}
	return out
}

type assetReading struct {
	Tag      string   `json:"tag"`
	Label    string   `json:"label,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Decimals *int     `json:"decimals,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	On       string   `json:"on,omitempty"`
	Off      string   `json:"off,omitempty"`
	Alarm    bool     `json:"alarm,omitempty"`
	Scale    *float64 `json:"scale,omitempty"`
}

type assetCommand struct {
	Tag   string `json:"tag"`
	Label string `json:"label"`
}

type assetSetpoint struct {
	Tag      string   `json:"tag"`
	Label    string   `json:"label,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Decimals *int     `json:"decimals,omitempty"`
	Step     *float64 `json:"step,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Scale    *float64 `json:"scale,omitempty"`
}

func DeviceAsset(d devbind.DevicePoints) map[string]any {
	var readings []assetReading
	var commands []assetCommand
	var setpoints []assetSetpoint
	readings = append(readings, assetReading{Tag: d.Device + "__Online", Label: "Communication", On: "Answering", Off: "Not answering"})
	for _, pt := range d.Points {
		label := pointLabel(pt)
		member := d.Device + "." + pt.Name
		if pt.Writable {
			if d.Members {
				// The command's read-back is the point itself (design §10):
				// shown beside it, so the screen says what the device holds
				// next to what the program commanded.
				rb := assetReading{Tag: member, Label: label + " (read-back)", Unit: pt.Unit}
				if strings.EqualFold(pt.Type, "BOOL") {
					rb.On, rb.Off = "On", "Off"
				} else {
					rb.Decimals = decimalsOf(pt)
				}
				readings = append(readings, rb)
			}
			cmd := d.Command(pt.Name)
			if strings.EqualFold(pt.Type, "BOOL") {
				commands = append(commands, assetCommand{Tag: cmd, Label: label})
			} else {
				setpoints = append(setpoints, assetSetpoint{Tag: cmd, Label: label, Unit: pt.Unit, Decimals: decimalsOf(pt)})
			}
			continue
		}
		r := assetReading{Tag: member, Label: label, Unit: pt.Unit, Alarm: d.Alarms[strings.ToLower(pt.Name)]}
		switch {
		case strings.EqualFold(pt.Type, "BOOL") && r.Alarm:
			// no words of its own: the kit says Alarm / Normal for an alarmed BOOL
		case strings.EqualFold(pt.Type, "BOOL"):
			r.On, r.Off = "On", "Off"
		default:
			r.Decimals = decimalsOf(pt)
		}
		readings = append(readings, r)
	}
	// What the profile computes from a point (a bit of a status word, a
	// code): readings too, in words that answer the question they ask. One
	// the profile raises an alarm on is shown as abnormal when true.
	for _, dp := range d.Derived {
		label := dp.Desc
		if label == "" {
			label = dp.Name
		}
		r := assetReading{Tag: d.Device + "." + dp.Name, Label: label, Alarm: d.Alarms[strings.ToLower(dp.Name)]}
		if !r.Alarm { // an alarmed one takes the kit's Alarm / Normal, as a polled BOOL does
			r.On, r.Off = "Yes", "No"
		}
		readings = append(readings, r)
	}
	title := d.Desc
	if title == "" {
		title = d.Device
	}
	panel := map[string]any{"title": title, "readings": readings}
	if len(commands) > 0 {
		panel["commands"] = commands
	}
	if len(setpoints) > 0 {
		panel["setpoints"] = setpoints
	}
	return map[string]any{"id": d.Device, "title": title, "subtitle": d.Title, "equipment": d.Device, "panel": panel}
}

// pointLabel is a point's words: its description, else its name.
func pointLabel(pt devprofile.Point) string {
	if pt.Desc != "" {
		return pt.Desc
	}
	return pt.Name
}

// decimalsOf: a whole-number type shows none, a REAL one.
func decimalsOf(pt devprofile.Point) *int { return decimalsFor(pt.Type) }

func decimalsFor(typ string) *int {
	n := 1
	switch strings.ToUpper(typ) {
	case "INT", "UINT", "DINT", "UDINT", "WORD", "DWORD", "SINT", "USINT", "LINT", "ULINT", "BYTE":
		n = 0
	}
	return &n
}

// Signal is one I/O list row (design §9), handed in by the manifest: the
// equipment it belongs to and the tag that shows it.
type Signal struct {
	// Equipment is the plant id; Name the signal's name after it.
	Equipment, Name string
	// Tag is what the page reads: the row's tag, or for a row bound
	// elsewhere what the field delivers (its command when it delivers
	// nothing).
	Tag string
	// Kind is DI, DO, AI or AO; Type the tag's IEC type.
	Kind, Type string
	Unit, Desc string
	// Min and Max are the row's engineering range, when it gives one.
	Min, Max *float64
}

// SignalPanel is the panel of equipment that has only I/O list signals
// (design §9): every signal is a reading, outputs included, since an
// operator button on a tag the program writes would just be overwritten.
func SignalPanel(sigs []Signal) map[string]any {
	readings := []assetReading{}
	for _, sg := range sigs {
		label := sg.Desc
		if label == "" {
			label = sg.Name
		}
		r := assetReading{Tag: sg.Tag, Label: label, Unit: sg.Unit}
		if sg.Kind == "DI" || sg.Kind == "DO" {
			r.On, r.Off = "On", "Off"
		} else {
			r.Decimals, r.Min, r.Max = decimalsFor(sg.Type), sg.Min, sg.Max
		}
		readings = append(readings, r)
	}
	return map[string]any{"readings": readings}
}

// PlantAssets are the asset pages the plant model makes (#714): one per
// equipment, titled and placed by the plant. A device's page is made from
// its profile's points; a tag's from its asset type, each entry's {tag}
// filled with the equipment's tag; equipment with only I/O list signals
// from its signals (SignalPanel).
func PlantAssets(pl *plant.Plant, devs []devbind.DevicePoints, sigs []Signal) []json.RawMessage {
	if pl == nil {
		return nil
	}
	areas := map[string]string{}
	for _, a := range pl.Areas {
		label := a.Label
		if label == "" {
			label = a.ID
		}
		areas[strings.ToLower(a.ID)] = label
	}
	devices := map[string]devbind.DevicePoints{}
	for _, d := range devs {
		devices[strings.ToLower(d.Device)] = d
	}
	signals := map[string][]Signal{}
	for _, sg := range sigs {
		k := strings.ToLower(sg.Equipment)
		signals[k] = append(signals[k], sg)
	}
	var out []json.RawMessage
	for _, e := range pl.Equipment {
		var a map[string]any
		key := TagRoot(e.Tag)
		if e.Device != "" {
			d, ok := devices[strings.ToLower(e.Device)]
			if !ok {
				continue // naut check says so
			}
			a = DeviceAsset(d)
			key = e.Device
		} else if e.Tag == "" {
			sg := signals[strings.ToLower(e.ID)]
			if len(sg) == 0 {
				continue // naut check says so
			}
			a = map[string]any{"panel": SignalPanel(sg)}
			key = e.ID // an alarm on it names the equipment
		} else if t := pl.Type(e.Type); t != nil {
			a = map[string]any{"panel": TypePanel(t, e.Tag)}
		} else {
			continue
		}
		title := e.Label
		if title == "" {
			title = e.ID
		}
		a["id"], a["title"], a["equipment"] = e.ID, title, key
		if p, ok := a["panel"].(map[string]any); ok {
			p["title"] = title
		}
		if t := pl.Type(e.Type); t != nil && len(t.Trend) > 0 && e.Tag != "" {
			var tr []string
			for _, tpl := range t.Trend {
				tr = append(tr, plant.Expand(tpl, e.Tag))
			}
			a["trend"] = tr
		}
		var sub []string
		if e.Class != "" {
			sub = append(sub, e.Class)
		} else if t := pl.Type(e.Type); t != nil && t.Class != "" {
			sub = append(sub, t.Class)
		}
		if label, ok := areas[strings.ToLower(e.Area)]; ok {
			a["area"] = label
			sub = append(sub, label)
		}
		if len(sub) > 0 {
			a["subtitle"] = strings.Join(sub, " · ")
		}
		if b, err := json.Marshal(a); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// TypePanel is an asset type's panel for the equipment whose tag is tag.
func TypePanel(t *plant.AssetType, tag string) map[string]any {
	x := func(s string) string { return plant.Expand(s, tag) }
	var readings []assetReading
	for _, r := range t.Readings {
		readings = append(readings, assetReading{Tag: x(r.Tag), Label: r.Label, Unit: r.Unit, Decimals: r.Decimals, Min: r.Min, Max: r.Max, On: r.On, Off: r.Off, Alarm: r.Alarm, Scale: r.Scale})
	}
	panel := map[string]any{"readings": readings}
	if len(t.Setpoints) > 0 {
		var sp []assetSetpoint
		for _, s := range t.Setpoints {
			sp = append(sp, assetSetpoint{Tag: x(s.Tag), Label: s.Label, Unit: s.Unit, Decimals: s.Decimals, Step: s.Step, Min: s.Min, Max: s.Max, Scale: s.Scale})
		}
		panel["setpoints"] = sp
	}
	if len(t.Commands) > 0 {
		var cs []map[string]any
		for _, c := range t.Commands {
			m := map[string]any{"tag": x(c.Tag), "label": c.Label}
			if c.Kind != "" {
				m["kind"] = c.Kind
			}
			if c.Held != "" {
				m["held"] = x(c.Held)
			}
			cs = append(cs, m)
		}
		panel["commands"] = cs
	}
	if len(t.Toggles) > 0 {
		var ts []map[string]any
		for _, g := range t.Toggles {
			m := map[string]any{"tag": x(g.Tag), "label": g.Label}
			if g.Invert {
				m["invert"] = true
			}
			ts = append(ts, m)
		}
		panel["toggles"] = ts
	}
	if l := t.Loop; l != nil {
		m := map[string]any{"pv": x(l.PV), "sp": x(l.SP), "out": x(l.Out), "manual": x(l.Manual), "mode": x(l.Mode)}
		if l.Unit != "" {
			m["unit"] = l.Unit
		}
		if l.Lo != "" {
			m["lo"] = x(l.Lo)
		}
		if l.Hi != "" {
			m["hi"] = x(l.Hi)
		}
		if l.OutLo != "" {
			m["outLo"] = x(l.OutLo)
		}
		if l.OutHi != "" {
			m["outHi"] = x(l.OutHi)
		}
		panel["loop"] = m
	}
	return panel
}

// TagRoot is a tag path's first element: the alarm engine's default
// equipment for an alarm on Plant.Pump1.Fault is "Plant".
func TagRoot(tag string) string {
	if i := strings.IndexAny(tag, ".["); i > 0 {
		return tag[:i]
	}
	return tag
}

// PlantAreas are the plant model's areas for the HMI's area pages: each
// with the ids of its equipment that have a page, in the plant's order.
func PlantAreas(pl *plant.Plant, assets []json.RawMessage) []json.RawMessage {
	if pl == nil {
		return nil
	}
	has := map[string]bool{}
	for _, raw := range assets {
		var a struct{ ID string }
		if json.Unmarshal(raw, &a) == nil {
			has[strings.ToLower(a.ID)] = true
		}
	}
	var out []json.RawMessage
	for _, a := range pl.Areas {
		d := map[string]any{"id": a.ID, "label": a.Label}
		if a.Label == "" {
			d["label"] = a.ID
		}
		ids := []string{}
		for _, e := range pl.Equipment {
			if strings.EqualFold(e.Area, a.ID) && has[strings.ToLower(e.ID)] {
				ids = append(ids, e.ID)
			}
		}
		d["assets"] = ids
		if b, err := json.Marshal(d); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// For is every asset descriptor a project's plant, devices and I/O list
// signals make (the plant's pages first), and the plant's areas listing
// them.
func For(pl *plant.Plant, devs []devbind.DevicePoints, sigs []Signal) (assets, areas []json.RawMessage) {
	assets = append(PlantAssets(pl, devs, sigs), DeviceAssets(pl, devs)...)
	return assets, PlantAreas(pl, assets)
}
