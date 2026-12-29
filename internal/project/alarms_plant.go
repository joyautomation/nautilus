package project

// The alarms an asset type declares (alarms: in asset-types/<Type>.asset.yaml,
// docs/design/plant-model.md): one rule per equipment of the type, naming the
// equipment's tag and the member. They come after the manifest's and the
// wiring's rules, so either of those on the same member wins, and a
// hand-written definition on the same member replaces the rule.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/plant"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// plantRule is one asset-type alarm as a rule, without its equipment.
func plantRule(a plant.TypeAlarm) (alarm.Rule, error) {
	r := alarm.Rule{Name: a.Name, Class: a.Class, Notes: a.Notes}
	if a.Priority != "" {
		pr, err := alarm.ParsePriority(a.Priority)
		if err != nil {
			return r, fmt.Errorf("priority: %w", err)
		}
		r.Priority = &pr
	}
	if a.OnDelay != "" {
		d, err := tuneDelay(a.OnDelay)
		if err != nil {
			return r, fmt.Errorf("on-delay: %w", err)
		}
		ad := alarm.Duration(d)
		r.OnDelay = &ad
	}
	return r, nil
}

// validatePlantAlarms refuses at load a priority or delay no alarm can have.
func validatePlantAlarms(pl *plant.Plant) error {
	for _, t := range pl.Types {
		for _, a := range t.Alarms {
			if _, err := plantRule(a); err != nil {
				return fmt.Errorf("asset type %s: alarms: %s: %w", t.Type, a.Member, err)
			}
		}
	}
	return nil
}

// foldedKey reports whether set holds name, case aside.
func foldedKey(set map[string]bool, name string) bool {
	for k, on := range set {
		if on && strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// checkPlantAlarms is the check's side of the types' alarms: each must be a
// BOOL member of its equipment's own tag, or no rule would claim it and the
// plant would look quiet. noAlarms are the types with alarms that the
// manifest, having no alarms: section, raises none of.
func (p *Project) checkPlantAlarms(rt *runtime.Runtime) (errs, noAlarms []string) {
	// rt nil: the tags' types are not known, so members are not checked
	var types map[string]*ir.Type
	if rt != nil {
		types = rt.Types()
	}
	said := map[string]bool{}
	for _, e := range p.Plant.Equipment {
		t := p.Plant.Type(e.Type)
		if t == nil || len(t.Alarms) == 0 || e.Tag == "" {
			continue
		}
		if p.Alarms == nil && !said[t.Type] {
			said[t.Type] = true
			noAlarms = append(noAlarms, t.Type)
		}
		where := fmt.Sprintf("plant: equipment %s (type %s): alarms", e.ID, t.Type)
		if strings.ContainsAny(e.Tag, ".[") {
			errs = append(errs, fmt.Sprintf("%s: tag %s is part of another tag; an alarmed equipment needs a tag of its own", where, e.Tag))
			continue
		}
		if rt == nil {
			continue
		}
		var def *ir.StructDef
		if v, err := rt.Tags().ReadGlobal(e.Tag); err == nil && v.Kind == ir.TypeStruct {
			def = v.Struct
		} else {
			for _, d := range p.Runtime.Tags {
				if ty, ok := types[d.Type]; ok && strings.EqualFold(d.Name, e.Tag) && ty.Kind == ir.TypeStruct {
					def = ty.Struct
				}
			}
		}
		if def == nil {
			errs = append(errs, fmt.Sprintf("%s: tag %s is not a struct, so it has no members to alarm", where, e.Tag))
			continue
		}
		for _, a := range t.Alarms {
			i := slices.IndexFunc(def.Fields, func(f ir.StructField) bool { return strings.EqualFold(f.Name, a.Member) })
			switch {
			case i < 0:
				errs = append(errs, fmt.Sprintf("%s: %s has no member %s", where, def.Name, a.Member))
			case def.Fields[i].Type.Kind != ir.TypeBool:
				errs = append(errs, fmt.Sprintf("%s: %s.%s is not a BOOL", where, def.Name, a.Member))
			}
		}
	}
	return errs, noAlarms
}

// plantAlarmRules are the asset types' alarms for the plant's equipment.
func (p *Project) plantAlarmRules() []alarm.File {
	if p.Plant == nil || p.Alarms == nil {
		return nil
	}
	written := map[string]bool{} // conditions a hand-written alarm watches
	for _, d := range p.Alarms.Defs {
		written[ir.NameKey(d.Tag)] = true
	}
	var rules []alarm.Rule
	for _, e := range p.Plant.Equipment {
		t := p.Plant.Type(e.Type)
		// a rule reaches a tag's own members: CheckPlant refuses a path
		if t == nil || e.Tag == "" || strings.ContainsAny(e.Tag, ".[") {
			continue
		}
		for _, a := range t.Alarms {
			path := e.Tag + "." + a.Member
			if written[ir.NameKey(path)] {
				continue
			}
			r, err := plantRule(a)
			if err != nil {
				continue // validatePlantAlarms refused it at load
			}
			r.Match = alarm.Match{Tag: e.Tag, Member: a.Member}
			r.Equipment = e.ID
			if w := p.wiredAlarms; w != nil {
				if foldedKey(w.off, path) {
					continue // the instance turned this member's alarm off
				}
				// held off while the connection the member comes from is down
				r.Enable = w.enable[ir.NameKey(path)]
			}
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return nil
	}
	return []alarm.File{{Path: "plant:", Rules: rules}}
}
