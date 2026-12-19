package writer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// The nautilus system functions (#710 (b)) read a nautilus pair's state.
// A Logix controller runs none: in ST they are constants, FALSE (0) and 0
// takeovers, with no refusal, and one warning.
func TestSTSystemFunctionsAreConstants(t *testing.T) {
	src := "PROGRAM P\nVAR\n  a, b, c, d : BOOL; n : DINT;\nEND_VAR\n" +
		"a := TAKEOVER_SCAN();\nb := HOT_TAKEOVER();\nc := PEER_READY();\nd := TAKEOVER_HOLD();\nn := TAKEOVERS();\nEND_PROGRAM\n"
	var warned []string
	doc, diags, err := WriteST(src, Options{Controller: "C", Warn: func(w string) { warned = append(warned, w) }})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, joinDiags(diags))
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	// Logic gated on them is dead code on Logix: one warning per write,
	// not one per use (naut-lead).
	if len(warned) != 1 || warned[0] != PairStateWarning+" [logix/pair-state]" {
		t.Errorf("warnings %q, want the one pair-state warning, with its rule", warned)
	}
	text := f.Controller.Programs[0].Routines[0].Text
	for _, want := range []string{"a := 0;", "b := 0;", "c := 0;", "d := 0;", "n := 0;"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

// logix/pair-state is a warning a project (check: disable:, Options.Quiet)
// or the POU's @allow switches off; a pragma for another rule does not.
func TestPairStateWarningIsSilenceable(t *testing.T) {
	src := func(pragma string) string {
		return "PROGRAM P\n" + pragma + "VAR\n  a : BOOL;\nEND_VAR\na := PEER_READY();\nEND_PROGRAM\n"
	}
	for _, c := range []struct {
		name, pragma string
		quiet        map[string]bool
		want         int
	}{
		{"warned", "", nil, 1},
		{"check.disable", "", map[string]bool{PairStateRule: true}, 0},
		{"@allow in the POU", "(* @allow logix/pair-state: the pair runs elsewhere *)\n", nil, 0},
		{"another rule's @allow", "(* @allow logix/local-module *)\n", nil, 1},
		{"another rule disabled", "", map[string]bool{LocalModuleRule: true}, 1},
	} {
		var warned []string
		if _, diags, err := WriteST(src(c.pragma), Options{Controller: "C", Quiet: c.quiet, Warn: func(w string) { warned = append(warned, w) }}); err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", c.name, err, joinDiags(diags))
		}
		if len(warned) != c.want {
			t.Errorf("%s: warnings %q, want %d", c.name, warned, c.want)
		}
	}
}

// Every warning rule is in the rule table, and IsWarningRule tells a
// warning from an error and from no rule.
func TestWarningRulesAreRules(t *testing.T) {
	for _, id := range WarningRules() {
		if w, known := IsWarningRule(id); !w || !known {
			t.Errorf("%s: warning %v, known %v", id, w, known)
		}
	}
	if w, known := IsWarningRule("logix/fbd"); w || !known {
		t.Errorf("logix/fbd: warning %v, known %v; want an error rule", w, known)
	}
	if _, known := IsWarningRule("logix/nope"); known {
		t.Error("logix/nope is known")
	}
}

// Every rule the writer reports is in the rule table (Rules): what a
// pragma or check.disable names is judged by it, and an ID missing there
// would be called no rule at all.
func TestEveryRuleIsInTheTable(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	re := regexp.MustCompile(`(?m)^\s*\w+\s*=\s*"(logix/[a-z0-9-]+)"`)
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			n++
			if !isRule(m[1]) {
				t.Errorf("%s: rule %s is not in Rules", f, m[1])
			}
		}
	}
	if n < 25 {
		t.Errorf("found %d rule constants; the pattern no longer matches them", n)
	}
}

// The manifest schema's check.disable offers exactly the warning rules,
// beside the structure rules (lang/lint checks those).
func TestSchemaOffersTheWarningRules(t *testing.T) {
	raw, err := os.ReadFile("../../tools/vscode-iec/schemas/nautilus.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Check struct {
				Properties struct {
					Disable struct {
						Items struct {
							Enum []string `json:"enum"`
						} `json:"items"`
					} `json:"disable"`
				} `json:"properties"`
			} `json:"check"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	var logix []string
	for _, id := range schema.Properties.Check.Properties.Disable.Items.Enum {
		if strings.HasPrefix(id, "logix/") {
			logix = append(logix, id)
		}
	}
	sort.Strings(logix)
	if strings.Join(logix, ",") != strings.Join(WarningRules(), ",") {
		t.Errorf("the schema's check.disable offers %v, the warning rules are %v", logix, WarningRules())
	}
}

// naut check and the editor see the pair-state warning too, on its line,
// and an @allow over it switches it off there as well.
func TestPairStateWarningInCheck(t *testing.T) {
	src := "PROGRAM P\n%sVAR\n  a : BOOL;\nEND_VAR\na := PEER_READY();\nEND_PROGRAM\n"
	diags, warns, err := CheckProgramWarnings("P.st", strings.Replace(src, "%s", "", 1), nil)
	if err != nil || len(diags) > 0 || len(warns) != 1 || warns[0].Rule != PairStateRule || warns[0].Line != 5 {
		t.Errorf("check: %v %v %v, want one logix/pair-state warning on line 5", err, diags, warns)
	}
	_, warns, _ = CheckProgramWarnings("P.st", strings.Replace(src, "%s", "(* @allow logix/pair-state *)\n", 1), nil)
	if len(warns) != 0 {
		t.Errorf("with @allow: %v", warns)
	}
}

// A read of a runtime system tag is refused by name, at its line, in ST
// (#1808): left alone it is a controller tag that does not exist.
func TestRuntimeSystemTagReadIsRefusedByName(t *testing.T) {
	for _, tag := range []string{"__SubstitutesUnacked", "__Substitute_Expired", "__Substitute_Fault", "LS_1__Substituted"} {
		src := "PROGRAM P\nVAR\n  a : BOOL;\nEND_VAR\na := NOT " + tag + ";\nEND_PROGRAM\n"
		diags, _, err := CheckProgramWarnings("P.st", src, nil)
		if err != nil || len(diags) != 1 || diags[0].Rule != ruleSystemTag || diags[0].Line != 5 ||
			!strings.Contains(diags[0].Message, tag+" is a nautilus runtime system tag") ||
			!strings.Contains(diags[0].Message, "Logix target does not provide it yet (#1808)") {
			t.Errorf("%s: %v %v", tag, err, diags)
		}
	}

}

// A manifest tag a user named with the suffix is theirs, not the runtime's.
func TestManifestTagWithSystemSuffixIsNotRefused(t *testing.T) {
	src := "PROGRAM P\nVAR\n  a : BOOL;\nEND_VAR\na := Pump__Substituted;\nEND_PROGRAM\n"
	_, diags, _ := WriteST(src, Options{Controller: "C", Tags: map[string]string{"Pump__Substituted": "BOOL"}})
	for _, d := range diags {
		if d.Rule == ruleSystemTag {
			t.Errorf("refused a user tag: %v", d)
		}
	}
}
