package hmistyle

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

var themes = []string{"dark", "light"}

// roles are the kit's colour roles and what they are in each theme
// (hmi/src/lib/palette.css; TestRolesMatchPalette). Only the ones a style
// value can name or a rule can judge.
var roles = map[string]map[string]string{
	"dark": {
		"bg": "#0d0d0d", "surface": "#1a1a19", "surface-2": "#232321",
		"ink": "#ffffff", "ink-2": "#c3c2b7", "muted": "#8d8b85", "edge": "#7a7973",
		"s1": "#3987e5", "s2": "#c98500", "s3": "#199e70", "s5": "#9085e9",
		"good": "#0ca30c", "warn": "#fab219", "serious": "#ec835a", "crit": "#da6666",
		"accent": "#06b6d4",
	},
	"light": {
		"bg": "#f3f2ee", "surface": "#ffffff", "surface-2": "#e9e7e0",
		"ink": "#1b1a17", "ink-2": "#45443d", "muted": "#68665e", "edge": "#7e7c74",
		"s1": "#2768c0", "s2": "#9c6a00", "s3": "#157a55", "s5": "#6357cf",
		"good": "#097709", "warn": "#88600a", "serious": "#a54e2d", "crit": "#c22f2f",
		"accent": "#0e7490",
	},
}

var (
	stateRoles = []string{"good", "warn", "serious", "crit"}
	backRoles  = []string{"bg", "surface", "surface-2"}
)

// roleOf is the palette role each project colour option sets.
var roleOf = map[string]string{
	"accent": "accent", "outline": "edge", "background": "bg",
	"good": "good", "warning": "warn", "serious": "serious", "critical": "crit",
}

// alikeBar is the OKLab distance x 100 under which two colours that mean
// different things are too close. The kit's closest pair is 7.2.
const alikeBar = 7

// colours runs the contrast and look-alike rules over the palette as the
// project changed it. A pair is judged only when the project changed a side
// of it, so an untouched project gets no warning.
func (c *checker) colours(s *Style) {
	effective := map[string]map[string]string{}
	changed := map[string]map[string]bool{}
	for _, theme := range themes {
		effective[theme], changed[theme] = map[string]string{}, map[string]bool{}
		for k, v := range roles[theme] {
			effective[theme][k] = v
		}
		for id, role := range roleOf {
			hex := hexOf(s.Global[id], theme)
			if hex != "" && hex != roles[theme][role] {
				effective[theme][role] = hex
				changed[theme][role] = true
			}
		}
	}
	c.contrast(effective, changed)
	c.alike(effective, changed)
	c.close(s, effective)
}

// hexOf is what a colour value draws in a theme, "" when it isn't one. A
// role name draws as that role does untouched: a role set to another changed
// role is rare enough not to chase.
func hexOf(v any, theme string) string {
	switch x := v.(type) {
	case string:
		return roles[theme][x]
	case map[string]any:
		if h, ok := x[theme].(string); ok && isHex(h) {
			return strings.ToLower(h)
		}
	}
	return ""
}

func (c *checker) contrast(effective map[string]map[string]string, changed map[string]map[string]bool) {
	type bar struct {
		fg   string
		text bool
	}
	var bars []bar
	for _, r := range stateRoles {
		bars = append(bars, bar{r, true})
	}
	bars = append(bars, bar{"ink", true}, bar{"ink-2", true}, bar{"muted", true}, bar{"edge", false}, bar{"accent", false})
	for _, theme := range themes {
		for _, b := range bars {
			need := 3.0
			if b.text {
				need = 4.5
			}
			for _, bg := range backRoles {
				if !changed[theme][b.fg] && !changed[theme][bg] {
					continue
				}
				got := contrastRatio(effective[theme][b.fg], effective[theme][bg])
				if got >= need {
					continue
				}
				as := "as a shape (needs 3:1)"
				if got >= 3 {
					as = "as text (needs 4.5:1)"
				}
				c.warns = append(c.warns, Problem{RuleContrast, fmt.Sprintf("%s theme: %s on %s is %.1f:1, hard to see %s", theme, b.fg, bg, got, as)})
			}
		}
	}
}

// alikePairs are the colours that must not look alike: the alarm priorities
// (and quality, which shares their colours) and the equipment states.
var alikePairs = [][2]string{
	{"good", "warn"}, {"good", "serious"}, {"good", "crit"},
	{"warn", "serious"}, {"warn", "crit"}, {"serious", "crit"},
	{"good", "muted"}, {"crit", "muted"},
}

func (c *checker) alike(effective map[string]map[string]string, changed map[string]map[string]bool) {
	for _, p := range alikePairs {
		for _, theme := range themes {
			if !changed[theme][p[0]] && !changed[theme][p[1]] {
				continue
			}
			if d := oklabDistance(effective[theme][p[0]], effective[theme][p[1]]); d < alikeBar {
				c.warns = append(c.warns, Problem{RuleAlike, fmt.Sprintf("%s theme: %s and %s look alike (%.1f apart, under %d): an operator may read one as the other", theme, p[0], p[1], d, alikeBar)})
			}
		}
	}
}

// close warns of a colour that carries no meaning set close to one that does.
func (c *checker) close(s *Style, effective map[string]map[string]string) {
	stateOption := map[string]bool{}
	for _, o := range ProjectOptions() {
		stateOption[o.ID] = o.State
	}
	colourIDs := map[string]bool{"accent": true, "outline": true}
	for _, opts := range c.env.Components {
		for _, o := range opts {
			if o.UI == "colour" && !o.State {
				colourIDs[o.ID] = true
			}
		}
	}
	judge := func(where string, values map[string]any) {
		for _, id := range sorted(values) {
			if !colourIDs[id] || stateOption[id] {
				continue
			}
			// a state role by name is already warned of (colour)
			if r, ok := values[id].(string); ok && slices.Contains(stateRoles, r) {
				continue
			}
			for _, theme := range themes {
				hex := hexOf(values[id], theme)
				if hex == "" {
					continue
				}
				for _, state := range stateRoles {
					if d := oklabDistance(hex, effective[theme][state]); d < alikeBar {
						c.warns = append(c.warns, Problem{RuleAlike, fmt.Sprintf("%s: %s: in the %s theme it looks like the %s colour (%.1f apart), which means something on a screen", where, id, theme, state, d)})
					}
				}
			}
		}
	}
	judge("global", s.Global)
	for _, n := range sorted(s.Types) {
		judge("types: "+n, s.Types[n])
	}
	for _, n := range sorted(s.Equipment) {
		judge("equipment: "+n, s.Equipment[n])
	}
}

func isHex(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	_, err := strconv.ParseUint(s[1:], 16, 32)
	return err == nil
}

// linear is an sRGB hex as linear light.
func linear(hex string) [3]float64 {
	var out [3]float64
	n, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	for i := range out {
		x := float64(n>>(16-8*i)&0xff) / 255
		if x <= 0.04045 {
			out[i] = x / 12.92
		} else {
			out[i] = math.Pow((x+0.055)/1.055, 2.4)
		}
	}
	return out
}

func contrastRatio(a, b string) float64 {
	lum := func(h string) float64 {
		c := linear(h)
		return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2]
	}
	hi, lo := lum(a), lum(b)
	if lo > hi {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

func oklab(hex string) [3]float64 {
	r := linear(hex)
	l := math.Cbrt(0.4122214708*r[0] + 0.5363325363*r[1] + 0.0514459929*r[2])
	m := math.Cbrt(0.2119034982*r[0] + 0.6806995451*r[1] + 0.1073969566*r[2])
	s := math.Cbrt(0.0883024619*r[0] + 0.2817188376*r[1] + 0.6299787005*r[2])
	return [3]float64{
		0.2104542553*l + 0.793617785*m - 0.0040720468*s,
		1.9779984951*l - 2.428592205*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.808675766*s,
	}
}

func oklabDistance(a, b string) float64 {
	x, y := oklab(a), oklab(b)
	return 100 * math.Sqrt((x[0]-y[0])*(x[0]-y[0])+(x[1]-y[1])*(x[1]-y[1])+(x[2]-y[2])*(x[2]-y[2]))
}
