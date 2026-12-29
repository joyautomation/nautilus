package hmistyle

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"sort"
	"strings"
)

// The warnings Check gives, each a check.disable ID.
const (
	Rule         = "style/warning"
	RuleContrast = "style/contrast"
	RuleAlike    = "style/look-alike"
)

// Env is what the caller knows that the style file refers to.
type Env struct {
	// Components is each symbol's option list, by component name, a
	// project's own {Name}.component.json already merged in.
	Components map[string][]Option
	// Types is each asset type, by lower-case name.
	Types map[string]Type
	// Equipment is each plant id, by lower-case id.
	Equipment map[string]Equipment
	// Font says why a font file can't be used, nil when it can.
	Font func(path string) error
}

// Type is an asset type: its name and every component that draws it or any
// of its equipment.
type Type struct {
	Name       string
	Components []string
}

// Equipment is one piece of the plant and every component that draws it.
type Equipment struct {
	ID         string
	Components []string
}

// Problem is one thing wrong. An error has no Rule and no setting silences it.
type Problem struct {
	Rule, Msg string
}

// Check judges a style file against the lists and the project.
func Check(s *Style, env Env) (errs, warns []Problem) {
	c := &checker{env: env}
	project := ProjectOptions()

	// every option any symbol has: global may set one of those for all
	anywhere := map[string][]Option{}
	for _, name := range sorted(env.Components) {
		for _, o := range env.Components[name] {
			anywhere[o.ID] = append(anywhere[o.ID], o)
		}
	}
	for _, key := range sorted(s.Global) {
		where := "global: " + key
		if i := slices.IndexFunc(project, func(o Option) bool { return o.ID == key }); i >= 0 {
			c.value(where, project[i], s.Global[key])
			continue
		}
		if opts := anywhere[key]; len(opts) > 0 {
			c.anyValue(where, opts, s.Global[key])
			continue
		}
		var ids []string
		for _, o := range project {
			ids = append(ids, o.ID)
		}
		ids = append(ids, sorted(anywhere)...)
		c.warn("%s is not an option%s", where, suggest(key, ids))
	}
	for _, name := range sorted(s.Types) {
		t, ok := env.Types[strings.ToLower(name)]
		if !ok {
			var names []string
			for _, k := range sorted(env.Types) {
				names = append(names, env.Types[k].Name)
			}
			c.warn("types: %s is not an asset type%s", name, suggest(name, names))
			continue
		}
		c.section("types: "+name, s.Types[name], t.Components)
	}
	for _, id := range sorted(s.Equipment) {
		eq, ok := env.Equipment[strings.ToLower(id)]
		if !ok {
			var ids []string
			for _, k := range sorted(env.Equipment) {
				ids = append(ids, env.Equipment[k].ID)
			}
			c.warn("equipment: %s is not equipment in the plant%s", id, suggest(id, ids))
			continue
		}
		c.section("equipment: "+id, s.Equipment[id], eq.Components)
	}
	c.colours(s)
	return c.errs, c.warns
}

type checker struct {
	env   Env
	errs  []Problem
	warns []Problem
}

func (c *checker) warn(format string, a ...any) {
	c.warns = append(c.warns, Problem{Rule, fmt.Sprintf(format, a...)})
}

func (c *checker) fail(format string, a ...any) {
	c.errs = append(c.errs, Problem{Msg: fmt.Sprintf(format, a...)})
}

// section checks one types: or equipment: entry against the options of the
// components that draw it.
func (c *checker) section(where string, values map[string]any, components []string) {
	by := map[string][]Option{}
	for _, comp := range components {
		for _, o := range c.env.Components[comp] {
			by[o.ID] = append(by[o.ID], o)
		}
	}
	if len(by) == 0 {
		c.warn("%s: nothing that draws it has style options", where)
		return
	}
	for _, key := range sorted(values) {
		if opts := by[key]; len(opts) > 0 {
			c.anyValue(where+": "+key, opts, values[key])
			continue
		}
		c.warn("%s: %s is not one of its options%s", where, key, suggest(key, sorted(by)))
	}
}

// anyValue passes a value that suits one of the options that share its id,
// else reports against the first.
func (c *checker) anyValue(where string, opts []Option, v any) {
	for _, o := range opts {
		probe := &checker{env: c.env}
		probe.value(where, o, v)
		if len(probe.errs)+len(probe.warns) == 0 {
			return
		}
	}
	c.value(where, opts[0], v)
}

func (c *checker) value(where string, o Option, v any) {
	switch o.UI {
	case "slider":
		n, ok := number(v)
		if !ok {
			c.warn("%s: %v is not a number (set aside: the default is drawn)", where, v)
			return
		}
		if o.Min != nil && n < *o.Min {
			c.warn("%s: %v is under the minimum %v (drawn at %v)", where, v, *o.Min, *o.Min)
		}
		if o.Max != nil && n > *o.Max {
			c.warn("%s: %v is over the maximum %v (drawn at %v)", where, v, *o.Max, *o.Max)
		}
	case "switch":
		if _, ok := v.(bool); !ok {
			c.warn("%s: %v is not true or false (set aside: the default is drawn)", where, v)
		}
	case "choice":
		str, ok := v.(string)
		if ok && slices.Contains(o.Of, str) {
			return
		}
		if o.Files && ok {
			switch {
			case isWebAddress(str):
				c.fail("%s: a web address is refused; put the font file in the project", where)
				return
			case isFontFile(str):
				if c.env.Font == nil {
					return
				}
				switch err := c.env.Font(str); {
				case errors.Is(err, fs.ErrNotExist):
					c.fail("%s: the font file %s is not in the project", where, str)
				case err != nil:
					c.fail("%s: the font file %s can't be used: %v", where, str, err)
				}
				return
			}
		}
		c.warn("%s: %v is not one of %s%s", where, v, strings.Join(o.Of, ", "), suggest(str, o.Of))
	case "colour":
		c.colour(where, o, v)
	default:
		c.warn("%s: this version has no %q control (set aside)", where, o.UI)
	}
}

func (c *checker) colour(where string, o Option, v any) {
	switch x := v.(type) {
	case string:
		if _, ok := roles["dark"][x]; !ok {
			c.warn("%s: %q is not a colour role%s; give a role or {dark: \"#rrggbb\", light: \"#rrggbb\"}", where, x, suggest(x, sorted(roles["dark"])))
		} else if !o.State && slices.Contains(stateRoles, x) {
			c.warn("%s: %s is a state colour, which means something on a screen: pick another", where, x)
		}
	case map[string]any:
		for _, theme := range themes {
			if h, ok := x[theme].(string); !ok || !isHex(h) {
				c.warn("%s: a pair needs %s: \"#rrggbb\" (set aside: the default is drawn)", where, theme)
				return
			}
		}
		if len(x) != len(themes) {
			c.warn("%s: a pair has dark and light only", where)
		}
	default:
		c.warn("%s: %v is not a colour (set aside: the default is drawn)", where, v)
	}
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	return 0, false
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// suggest is " (did you mean X?)" for the nearest candidate, else "".
func suggest(got string, candidates []string) string {
	best, bestD := "", 3
	for _, c := range candidates {
		if d := distance(strings.ToLower(got), strings.ToLower(c)); d < bestD {
			best, bestD = c, d
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %s?)", best)
}

func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
