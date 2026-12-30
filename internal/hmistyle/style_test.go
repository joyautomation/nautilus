package hmistyle

import (
	"bytes"
	"errors"
	"io/fs"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"
)

const kit = "../../hmi/src/lib/"

// The kit resolves with its own copies of the lists; a drifted one would
// have naut check judge a style the screen does not draw.
func TestKitCopiesMatch(t *testing.T) {
	for mine, theirs := range map[string]string{
		"lists/Conveyor.component.json":        kit + "components/Conveyor.component.json",
		"lists/Loop.component.json":            kit + "components/Loop.component.json",
		"lists/Motor.component.json":           kit + "components/Motor.component.json",
		"lists/Tank.component.json":            kit + "components/Tank.component.json",
		"lists/Pump.component.json":            kit + "components/Pump.component.json",
		"lists/PeristalticPump.component.json": kit + "components/PeristalticPump.component.json",
		"lists/Valve.component.json":           kit + "components/Valve.component.json",
		"lists/project.options.json":           kit + "project.options.json",
		"lists/roles.json":                     kit + "roles.json",
	} {
		a, err := os.ReadFile(mine)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(theirs)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s and %s differ", mine, theirs)
		}
	}
}

// The contrast and look-alike rules judge the colours the screen draws.
func TestRolesMatchPalette(t *testing.T) {
	css, err := os.ReadFile(kit + "palette.css")
	if err != nil {
		t.Fatal(err)
	}
	_, light, ok := strings.Cut(string(css), ":root[data-theme='light'],")
	if !ok {
		t.Fatal("no light block in palette.css")
	}
	dark := strings.TrimSuffix(string(css), light)
	for theme, block := range map[string]string{"dark": dark, "light": light} {
		for role, hex := range roles[theme] {
			m := regexp.MustCompile(`(?m)^\s*--` + role + `:\s*(#[0-9a-fA-F]{6})`).FindStringSubmatch(block)
			if m == nil || !strings.EqualFold(m[1], hex) {
				t.Errorf("%s --%s: palette.css has %v, hmistyle has %s", theme, role, m, hex)
			}
		}
	}
}

// The numbers in the design headline: the kit's closest pair, and one more.
func TestDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want float64
	}{
		{"serious", "crit", 7.2},
		{"warn", "crit", 14.9},
	} {
		got := oklabDistance(roles["light"][c.a], roles["light"][c.b])
		if math.Abs(got-c.want) > 0.05 {
			t.Errorf("light %s/%s = %.2f, want %.1f", c.a, c.b, got, c.want)
		}
	}
}

func testEnv() Env {
	return Env{
		Components: KitComponents(),
		Types:      map[string]Type{"pump": {"Pump", []string{"Pump"}}, "heater": {"Heater", []string{"Heater"}}},
		Equipment: map[string]Equipment{
			"p101": {"P101", []string{"Pump"}},
			"h1":   {"H1", []string{"Heater"}},
		},
		Font: func(p string) error {
			switch p {
			case "fonts/there.woff2":
				return nil
			case "fonts/big.woff2":
				return errors.New("it is over 2 MB")
			}
			return fs.ErrNotExist
		},
	}
}

func check(t *testing.T, yml string) (errs, warns []Problem) {
	t.Helper()
	s, err := Parse([]byte(yml), "style.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return Check(s, testEnv())
}

// An untouched project gets no warning, nor one that sets only the kit's
// own values.
func TestCleanStyles(t *testing.T) {
	for name, yml := range map[string]string{
		"empty":                        "",
		"empty maps":                   "global: {}\ntypes: {}\nequipment: {}\n",
		"the example":                  "global:\n  font: system\n  accent: { dark: \"#4aa3ff\", light: \"#1f5fae\" }\ntypes:\n  Pump: { outline-width: 2, running-as: state colour }\nequipment:\n  P101: { body: s1 }\n",
		"case folds":                   "types:\n  pUMP: { spin: false }\nequipment:\n  p101: { spin: true }\n",
		"global for a symbol's option": "global: { outline-width: 4, font: fonts/there.woff2 }\n",
		"the kit's own colours":        "global: { good: good, warning: warn, critical: crit, background: bg }\n",
	} {
		errs, warns := check(t, yml)
		if len(errs)+len(warns) != 0 {
			t.Errorf("%s: %v %v", name, errs, warns)
		}
	}
}

func TestCheckFindings(t *testing.T) {
	for _, c := range []struct {
		yml, rule, want string
	}{
		{"global: { fnot: system }", Rule, "did you mean font?"},
		{"global: { text-size: 90 }", Rule, "under the minimum 100"},
		{"global: { text-size: big }", Rule, "not a number"},
		{"types: { Pmup: { spin: true } }", Rule, "did you mean Pump?"},
		{"types: { Heater: { spin: true } }", Rule, "nothing that draws it has style options"},
		{"types: { Pump: { spn: true } }", Rule, "did you mean spin?"},
		{"types: { Pump: { spin: 3 } }", Rule, "not true or false"},
		{"types: { Pump: { outline-width: 9 } }", Rule, "over the maximum 6"},
		{"types: { Pump: { running-as: flashing } }", Rule, "not one of solid, state colour"},
		{"types: { Pump: { body: purple } }", Rule, "not a colour role"},
		{"types: { Pump: { body: crit } }", Rule, "is a state colour"},
		{"types: { Pump: { body: { dark: \"#000000\" } } }", Rule, "a pair needs light"},
		{"equipment: { P102: { spin: true } }", Rule, "did you mean P101?"},
		{"global: { warning: { dark: \"#da6a66\", light: \"#c23030\" } }", RuleAlike, "warn and crit look alike"},
		{"global: { background: { dark: \"#777777\", light: \"#f3f2ee\" } }", RuleContrast, "dark theme: "},
		{"types: { Pump: { body: { dark: \"#d96666\", light: \"#c22f2f\" } } }", RuleAlike, "looks like the crit colour"},
		{"global: { accent: { dark: \"#0ca30c\", light: \"#097709\" } }", RuleAlike, "looks like the good colour"},
	} {
		errs, warns := check(t, c.yml)
		if len(errs) != 0 {
			t.Errorf("%s: errors %v", c.yml, errs)
		}
		found := false
		for _, w := range warns {
			found = found || w.Rule == c.rule && strings.Contains(w.Msg, c.want)
		}
		if !found {
			t.Errorf("%s: no %s warning with %q in %v", c.yml, c.rule, c.want, warns)
		}
	}
}

func TestErrors(t *testing.T) {
	for yml, want := range map[string]string{
		"global: { font: \"https://fonts.example.com/a.woff2\" }": "web address is refused",
		"global: { font: fonts/gone.woff2 }":                      "is not in the project",
		"global: { font: fonts/big.woff2 }":                       "over 2 MB",
	} {
		errs, _ := check(t, yml)
		if len(errs) != 1 || !strings.Contains(errs[0].Msg, want) {
			t.Errorf("%s: %v", yml, errs)
		}
	}
	for _, yml := range []string{"globl: {}", "types: [a]", "global: 3", "types: { Pump: 3 }", "{", "global: {}\n---\nglobal: { fnot: 1 }\n"} {
		if _, err := Parse([]byte(yml), "style.yaml"); err == nil {
			t.Errorf("%q parsed", yml)
		}
	}
}

// Every shipped option has a control the list of kinds names, a name and a
// default its own rules accept.
func TestShippedLists(t *testing.T) {
	all := map[string][]Option{"project": ProjectOptions()}
	for n, o := range KitComponents() {
		all[n] = o
	}
	for name, opts := range all {
		for _, o := range opts {
			c := &checker{}
			if o.UI != "colour" {
				c.value(o.ID, o, o.Default)
			} else if _, ok := roles["dark"][o.Default.(string)]; !ok {
				t.Errorf("%s: %s: default %v is not a role", name, o.ID, o.Default)
			}
			if o.Name == "" || len(c.errs)+len(c.warns) != 0 {
				t.Errorf("%s: %s: name %q, %v %v", name, o.ID, o.Name, c.errs, c.warns)
			}
		}
	}
}

func TestParseListWithoutOptions(t *testing.T) {
	if _, ok, err := ParseList([]byte(`{"ports":[]}`)); ok || err != nil {
		t.Errorf("ok %v err %v", ok, err)
	}
	if _, ok, err := ParseList([]byte(`{"options":[]}`)); !ok || err != nil {
		t.Errorf("empty list: ok %v err %v", ok, err)
	}
	for _, raw := range []string{`{"options":[{"ui":"switch"}]}`, `{"options":[{"id":"a"},{"id":"a"}]}`} {
		if _, _, err := ParseList([]byte(raw)); err == nil {
			t.Errorf("%s parsed", raw)
		}
	}
}
