package report

import (
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The canary project: every name it declares, every address, host, path,
// user and serial carries "canary" (any case) or is one of the canary
// addresses, so "no canary in the report" means nothing of it survived.
var canaryNames = []Name{
	{"project", "CanaryWorks"},
	{"program", "CanaryMain"},
	{"fb", "CanaryPID"},
	{"tag", "CanaryPump_7"},
	{"tag", "CanaryFlow"},
	{"tag", "CANARYLEVEL"},
	{"tag", "CanaryTank.Level"},
	{"device", "canary-vfd"},
	{"channel", "CanaryModbus"},
	{"user", "canary.operator"},
	// What naut report adds of its own (R2): the machine's host name, the
	// OS user and the project's auth areas, which no pattern can tell from
	// an English word.
	{"host", "canaryhost"},
	{"area", "canary-east"},
}

var canaryAddrs = []string{"10.99.88.77", "fe80::1ff:fe23:4567:890a", "00:1B:44:11:3A:B7", "2001:db8:ca:7::1"}

// leaked names what of the canary project s still carries.
func leaked(s string) []string {
	var out []string
	if i := strings.Index(strings.ToLower(s), "canary"); i >= 0 {
		out = append(out, "canary at "+s[max(0, i-20):min(len(s), i+30)])
	}
	for _, a := range canaryAddrs {
		if strings.Contains(strings.ToLower(s), strings.ToLower(a)) {
			out = append(out, a)
		}
	}
	return out
}

// What a check, a driver, a deploy and the audit journal actually say,
// with the canary project's names in them.
var canaryLines = []string{
	`undefined variable "CanaryPmp_8"`, // misspelled: declared nowhere
	`tag CanaryFlow has no driver`,
	`tag CANARYLEVEL is written by two tasks (CanaryMain, CanaryPID)`,
	`CanaryTank.Level: REAL to INT loses precision`,
	`program canarymain: FOR loop bound is not constant`,
	`source canary-vfd: dial tcp 10.99.88.77:502: i/o timeout`,
	`modbus: canary-vfd at plc-canary.site.local:502 refused the connection`,
	`opcua: opc.tcp://canary-gw.example.com:4840/ua: BadCertificateInvalid`,
	`sparkplug: mqtt://broker.canary.lan:1883 not reachable`,
	`open /home/canaryuser/sites/canary/nautilus.yaml: permission denied`,
	`C:\Users\canary\Documents\CanaryWorks\nautilus.yaml: not found`,
	`\\canary-nas\share\nautilus.yaml: access is denied`,
	`~/canary/plant.yaml: line 4: unknown key`,
	`siemens: CPU at [fe80::1ff:fe23:4567:890a]:102 answered: download refused`,
	`user canary.operator refused: tag.write needs operator in area canary-east`,
	`pairing with 2001:db8:ca:7::1 failed, witness at canary-witness:9443`,
	`notify canary.ops@client-canary.example failed`,
	`camera MAC 00:1B:44:11:3A:B7 serial SNCANARY4471A not found`,
	`Pump CanaryPump_7 at canaryhost: overload`,
	"line one is fine\nsecond line names CanaryWorks",
	`a "short" quote and a 'Canary' one and ` + "`canary`",
	`the HMI CanaryWorksHMI page failed`,
	`device type CanaryVFD_X200 has no profile`,
}

func TestCanaryLinesLeaveNothing(t *testing.T) {
	s := NewScrubber(canaryNames)
	for _, in := range canaryLines {
		out := s.Text(in)
		if l := leaked(out); l != nil {
			t.Errorf("%q\n  became %q\n  which still names %v", in, out, l)
		}
		if strings.Contains(out, "\n") {
			t.Errorf("%q became more than one line: %q", in, out)
		}
	}
}

// Useful text survives: the scrubber is not a blank-out.
func TestScrubbingKeepsWhatHelps(t *testing.T) {
	s := NewScrubber(canaryNames)
	for in, want := range map[string]string{
		`tag CanaryFlow has no driver`:                             `tag <tag1> has no driver`,
		`source canary-vfd: dial tcp 10.99.88.77:502: i/o timeout`: `source <device1>: dial tcp <addr>: i/o timeout`,
		`nautilus.yaml: line 12: unknown key "pollinterval"`:       `nautilus.yaml: line 12: unknown key "…"`,
		`runtime error: index out of range [3] with length 3`:      `runtime error: index out of range [3] with length 3`,
		`naut check: 3 errors, 1 warning`:                          `naut check: 3 errors, 1 warning`,
		`scan overran by 12.5 ms at 12:30:45`:                      `scan overran by 12.5 ms at 12:30:45`,
		// One case per rule, each giving its own placeholder.
		`see https://docs.example.com/x for more`: `see <url> for more`,
		`mail ops@site.example failed`:            `mail <email> failed`,
		`MAC 00:1B:44:11:3A:B7 seen`:              `MAC <mac> seen`,
		`peer fe80::1 down`:                       `peer <addr> down`,
		`open /var/lib/naut/state: denied`:        `open <path>: denied`,
		`read sites/plant/x.st failed`:            `read <path> failed`,
		"plc-1.site.local down":                   `<host> down`,
		"dial plc1:502 failed":                    `dial <addr> failed`,
		"first line\nsecond line":                 `first line`,
	} {
		if got := s.Text(in); got != want {
			t.Errorf("%q\n  got  %q\n  want %q", in, got, want)
		}
	}
}

func TestANameKeepsItsPlaceholder(t *testing.T) {
	s := NewScrubber(canaryNames)
	a := s.Text(`CanaryFlow low`)
	b := s.Text(`canaryflow high, CanaryPump_7 off`)
	if a != `<tag1> low` || b != `<tag1> high, <tag2> off` {
		t.Errorf("got %q and %q", a, b)
	}
	if got := s.Text(`CanaryFlowMeter`); got != `<name>` {
		t.Errorf("a longer word is not the name, but still an identifier: %q", got)
	}
}

func TestALineIsBounded(t *testing.T) {
	s := NewScrubber(nil)
	got := s.Text("a" + strings.Repeat("→", 300)) // the bound falls inside an →
	if len(got) > MaxLine+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("len %d: %q", len(got), got)
	}
	if !regexp.MustCompile(`^a(→)+…$`).MatchString(got) {
		t.Errorf("cut inside a UTF-8 sequence: %q", got[len(got)-8:])
	}
}

// fill sets every string in v (recursively: fields, pointers, slices) to
// text naming the canary project, and every slice to two entries.
func fill(v reflect.Value, canary string) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(canary)
	case reflect.Int:
		v.SetInt(7)
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fill(v.Elem(), canary)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 2, 2)
		for i := range 2 {
			fill(s.Index(i), canary)
		}
		v.Set(s)
	case reflect.Struct:
		for i := range v.NumField() {
			fill(v.Field(i), canary)
		}
	default:
		panic("fill: add " + v.Kind().String())
	}
}

// Every string field, whatever is added later, is either an allowed value
// or scrubbed: a report filled with the canary project everywhere comes out
// naming none of it.
func TestEveryFieldIsScrubbed(t *testing.T) {
	// Free text naming the canary project, and values shaped like the
	// allowed ones (a version, an arch, a verb, a flag, a rule, an audit
	// class) that carry it anyway.
	for _, canary := range []string{
		`CanaryPump_7 at 10.99.88.77 in /home/canaryuser/site, host canary-gw.example.com, "CanaryQuoted"`,
		"canary", "v1.0.0-canary", "1.0.0-canary.1", "--canary", "canary/pump.st", "canary.write", "area.canary",
		"10.99.88.77", "plc-canary", "go1.25-canary",
	} {
		var r Report
		fill(reflect.ValueOf(&r).Elem(), canary)
		out := r.Scrubbed(NewScrubber(canaryNames)).Markdown()
		if l := leaked(out); l != nil {
			t.Errorf("a report filled with %q still names %v:\n%s", canary, l, out)
		}
	}
}

// fields lists every field path of t.
func fields(t reflect.Type, prefix string, out *[]string) {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice:
		fields(t.Elem(), prefix+"[]", out)
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			*out = append(*out, prefix+f.Name+" "+f.Type.Kind().String())
			fields(f.Type, prefix+f.Name+".", out)
		}
	}
}

// The allowlist: what a report may carry. A new field fails here until it
// is listed, and TestEveryFieldIsScrubbed until Scrubbed handles it.
func TestTheFieldsAreTheAllowlist(t *testing.T) {
	want := []string{
		"Arch string", "Check ptr", "Check.[]Diagnostics slice", "Check.[]Diagnostics.[]FileKind string",
		"Check.[]Diagnostics.[]Line int", "Check.[]Diagnostics.[]Message string", "Check.[]Diagnostics.[]Rule string",
		"Check.[]Diagnostics.[]Severity string", "Check.[]Errors int", "Check.[]Infos int", "Check.[]Warnings int",
		"Command struct", "Command.Flags slice", "Command.Verb slice", "Errors slice", "Extension string",
		"Go string", "Naut string", "OS string", "OSRelease string", "Refusals slice", "Refusals.[]Action string",
		"Refusals.[]Class string", "Refusals.[]Count int", "Refusals.[]Result string", "VSCode string",
	}
	var got []string
	fields(reflect.TypeFor[Report](), "", &got)
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the report's fields changed:\n got  %q\n want %q\nList a new field here only once Scrubbed allows or scrubs it.", got, want)
	}
}

func TestAllowedValuesStayReadable(t *testing.T) {
	r := Report{
		Naut: "v0.23.1-3-gabc1234", Go: "go1.25.4", OS: "linux", Arch: "arm64", OSRelease: "ubuntu 24.04",
		Command:  Command{Verb: []string{"siemens", "deploy"}, Flags: []string{"--target", "-m", "--token=" + "secret"}},
		Check:    &CheckSummary{Errors: 1, Diagnostics: []Diagnostic{{Rule: "logix/fb", Severity: "error", FileKind: ".st", Line: 4, Message: "x"}}},
		Refusals: []Refusal{{Action: "tag.write", Result: "refused", Class: "auth", Count: 3}},
	}
	got := r.Scrubbed(NewScrubber(nil)).Report()
	if got.Naut != "v0.23.1-3-gabc1234" || got.Go != "go1.25.4" || got.OS != "linux" || got.Arch != "arm64" || got.OSRelease != "ubuntu 24.04" {
		t.Errorf("platform: %+v", got)
	}
	if !reflect.DeepEqual(got.Command, Command{Verb: []string{"siemens", "deploy"}, Flags: []string{"--target", "-m"}}) {
		t.Errorf("a flag with a value is dropped, never shown: %+v", got.Command)
	}
	if d := got.Check.Diagnostics[0]; d.Rule != "logix/fb" || d.FileKind != ".st" || d.Severity != "error" {
		t.Errorf("diagnostic: %+v", d)
	}
	if got.Refusals[0] != r.Refusals[0] {
		t.Errorf("refusal: %+v", got.Refusals[0])
	}
}

func TestBounds(t *testing.T) {
	r := Report{Errors: make([]string, MaxErrors+5), Check: &CheckSummary{Diagnostics: make([]Diagnostic, MaxDiagnostics+5)}}
	for i := range r.Errors {
		r.Errors[i] = "boom"
	}
	got := r.Scrubbed(NewScrubber(nil)).Report()
	if len(got.Errors) != MaxErrors || len(got.Check.Diagnostics) != MaxDiagnostics {
		t.Errorf("%d errors, %d diagnostics", len(got.Errors), len(got.Check.Diagnostics))
	}
}

// What the reviewer of #1607 got through the first scrubber, with NOTHING
// declared: each line must lose every fragment listed with it.
var undeclaredLeaks = map[string][]string{
	"peer ::ffff:10.1.2.3 down":                 {"10.1.2.3", ".1.2.3", "168"},
	"peer ::ffff:192.168.1.1 down":              {"192.168", "168.1.1"},
	"ip10.0.0.1 and 10.0.0.1x and 10.0.0.1.5":   {"10.0", "0.0.1"},
	"at 0300.0250.0001.0001":                    {"0300", "0250"},
	"at 3232235777":                             {"3232235777"},
	"host ip-10-0-0-1 down":                     {"10-0-0-1"},
	"lookup acme-plc: no such host":             {"acme"},
	"dial tcp: lookup dairy on 10.0.0.53":       {"dairy", "10.0.0.53"},
	"Linux dairy-gw 6.1.0":                      {"dairy"},
	"mail bob@host and joe@localhost failed":    {"bob@", "joe@"},
	`C:/Users/jsmith/x.st`:                      {"jsmith"},
	`C:\Program Files\Foo Bar\x`:                {"Foo", "Bar"},
	"open /home/jsmith/my project/x.st: denied": {"jsmith"},
	"read oakstreet/pumps.st failed":            {"oakstreet"},
	"My Riverbend.st failed":                    {"Riverbend"},
	"~bob/x and $HOME/x and %USERPROFILE%\\x":   {"bob", "HOME", "USERPROFILE"},
	"serial ABCDEFGH":                           {"ABCDEFGH"},
	"serial 12345678 and S/N 1234567":           {"12345678", "1234567"},
	"part ABC-1234-XYZ":                         {"ABC", "XYZ"},
	"MAC 0011.2233.4455 and 001122334455":       {"0011", "001122334455"},
	"call 555-123-4567":                         {"555-123", "4567"},
	"tag riverbendplant and xriverbend":         {"riverbend"},
	"Ｐump_1 and Pu\u200bmp_1":                   {"Ｐ", "\u200b"},
	"\u202eevil":                                {"\u202e"},
	"Acme Corp Plant":                           {"Acme"},
}

func TestUndeclaredLeaksAreScrubbed(t *testing.T) {
	s := NewScrubber(nil)
	for in, gone := range undeclaredLeaks {
		out := s.Text(in)
		for _, g := range gone {
			if strings.Contains(strings.ToLower(out), strings.ToLower(g)) {
				t.Errorf("%q\n  became %q\n  which still carries %q", in, out, g)
			}
		}
	}
}

// Declared names match through their separators and case.
func TestDeclaredNameVariants(t *testing.T) {
	s := NewScrubber([]Name{{"tag", "Pump_1"}, {"tag", "Tank 3"}})
	for _, in := range []string{"Pump_1", "Pump-1", "pump 1", "PUMP.1", "Pump1", "tank  3", "Tank\u00a03", "tank_3"} {
		if out := s.Text("x " + in + " y"); strings.Contains(strings.ToLower(out), "pump") || strings.Contains(strings.ToLower(out), "tank") {
			t.Errorf("%q became %q", in, out)
		}
	}
	// Every spelling is the same tag, under the same placeholder.
	if a, b := s.Text("Pump-1 off"), s.Text("PUMP.1 off"); a != "<tag1> off" || b != "<tag1> off" {
		t.Errorf("got %q and %q", a, b)
	}
	// And the name's words are not kept by the vocabulary elsewhere.
	if out := s.Text("the pump stopped"); strings.Contains(out, "pump") {
		t.Errorf("a declared name's word survived: %q", out)
	}
}

// On GitHub a table cell is markup: placeholders must stay visible, and
// nothing may notify, link or hide.
func TestMarkdownCellsAreInert(t *testing.T) {
	r := Report{Naut: "v1.0.0", OS: "linux", Arch: "amd64", Check: &CheckSummary{Diagnostics: []Diagnostic{{Rule: "x", Severity: "error", FileKind: ".st", Message: "tag <tag1> @octocat [x](y) <!-- hide | more"}}}}
	md := Safe{r}.Markdown() // the escaping itself, on text Text could have left
	row := ""
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "| error |") {
			row = l
		}
	}
	for _, bad := range []string{"<tag1>", "@octocat", "[x](y)", "<!--", "| more"} {
		if strings.Contains(row, bad) {
			t.Errorf("row carries %q: %s", bad, row)
		}
	}
	if !strings.Contains(row, "&lt;tag1&gt;") {
		t.Errorf("the placeholder is not shown: %s", row)
	}
}

// The Fable review of #1607 (e934ac89): what still passed.
func TestFableReviewInputs(t *testing.T) {
	s := NewScrubber([]Name{{"tag", "LT101"}, {"tag", "FillValve"}, {"project", "OakStreetLS"}, {"contact", "+19725551234"}})
	for in, gone := range map[string][]string{
		"level LT-101 bad and LT 101 and lt101":               {"lt", "101"},
		"Fill Valve stuck":                                    {"fill", "valve"},
		"Oak Street LS offline":                               {"oak", "street"},
		"sms to (972) 555-1234 failed":                        {"972", "555", "1234"},
		"call +1 972 555 1234 or 555-1234":                    {"972", "555", "1234"},
		"zip 75001 serial 44710":                              {"75001", "44710"},
		"lookup water: no such host":                          {"water"},
		"x509: CN=plant-gw,O=North Water Authority,L=Phoenix": {"plant-gw", "north", "water", "authority", "phoenix"},
		"mqtt client id naut-phoenix-east-01 rejected":        {"phoenix", "east"},
		"pod x in namespace bay-city-prod failed":             {"bay", "city"},
		"１０.１.２.３ and Ｐump":                                   {"１", "10.1.2.3", "Ｐ"},
		"Zu\u0308rich and Ⓐⓒⓜⓔ":                               {"zurich", "Ⓐ"},
		"GE ABB BP unit":                                      {"ge ", " bp"}, // ABB is a vendor the repo names; two-letter initials are not kept
	} {
		out := strings.ToLower(s.Text(in))
		for _, g := range gone {
			if strings.Contains(out, strings.ToLower(g)) {
				t.Errorf("%q\n  became %q\n  which still carries %q", in, out, g)
			}
		}
	}
	if got := s.Text("Zu\u0308rich"); got != "<word>" {
		t.Errorf("a decomposed place name is one word, scrubbed: %q", got)
	}
	if got := s.Text("at 2026-12-01T10:00:00Z the scan overran"); got != "at 2026-12-01T10:00:00Z the scan overran" {
		t.Errorf("a timestamp is kept whole: %q", got)
	}
}

// A cell cannot end in a backslash that eats its pipe, or open a code span.
func TestMarkdownCellEscapesBackslashAndBacktick(t *testing.T) {
	r := Report{Naut: "v1.0.0", OS: "linux", Arch: "amd64", Check: &CheckSummary{Diagnostics: []Diagnostic{{Rule: "x", Severity: "error", FileKind: ".st", Message: "a ` b \\"}}}}
	row := ""
	for _, l := range strings.Split(Safe{r}.Markdown(), "\n") {
		if strings.HasPrefix(l, "| error |") {
			row = l
		}
	}
	if !strings.HasSuffix(row, "a ' b \\\\ |") {
		t.Errorf("row: %q", row)
	}
}

// People and places never reach the vocabulary: a list kept apart from
// vocab_deny.txt, so a regenerated list or a hand edit that lets one in
// fails here.
func TestNoPersonOrPlaceInVocabulary(t *testing.T) {
	never := listFile(t, "testdata/never.txt")
	if len(never) < 100 {
		t.Fatalf("testdata/never.txt has %d words", len(never))
	}
	var in []string
	for _, w := range never {
		if vocab[w] {
			in = append(in, w)
		}
	}
	if len(in) > 0 {
		t.Errorf("vocab.txt keeps %d person or place name(s) %v: add them to vocab_deny.txt and go generate ./internal/report", len(in), in)
	}
}

// A flag or verb shaped like ours but naming the client is dropped, even
// beside a valid verb.
func TestCommandKeepsOnlyOurWords(t *testing.T) {
	r := Report{Command: Command{Verb: []string{"check", "oakstreet"}, Flags: []string{"--target", "--oakstreet", "-m"}}}
	got := r.Scrubbed(NewScrubber(nil)).Report().Command
	if !reflect.DeepEqual(got, Command{Verb: []string{"check"}, Flags: []string{"--target", "-m"}}) {
		t.Errorf("%+v", got)
	}
}

// The Fable re-check of #1607 (514dfc2b).
func TestFableRecheck(t *testing.T) {
	s := NewScrubber([]Name{{"tag", "OK_Lamp"}, {"tag", "Check_Valve"}})
	if got := s.Text("serial 4471-20-33"); got != "serial <num>" {
		t.Errorf("a date-shaped serial is a number: %q", got)
	}
	if got := s.Text("ok"); got != "<word>" {
		t.Errorf("a declared name's two-letter word is not kept: %q", got)
	}
	r := Report{Naut: "0.23.2-0.20261201180710-514dfc2b429c+dirty", Command: Command{Verb: []string{"check"}}, Check: &CheckSummary{Diagnostics: []Diagnostic{{Rule: "LD001", Severity: "error", FileKind: ".ld"}, {Rule: "logix/fn", Severity: "error", FileKind: ".st"}}}}
	got := r.Scrubbed(s).Report()
	if got.Naut != r.Naut {
		t.Errorf("a source build's version: %q", got.Naut)
	}
	if len(got.Command.Verb) != 0 {
		t.Errorf("a verb that is a declared name's word is dropped: %v", got.Command.Verb)
	}
	if got.Check.Diagnostics[0].Rule != "LD001" || got.Check.Diagnostics[1].Rule != "logix/fn" {
		t.Errorf("rule codes: %+v", got.Check.Diagnostics)
	}
}

// The lookup, keyed and RDN rules leave our own prose alone (#1568) and
// still take a name, including one made of vocabulary words.
func TestLookupKeyedAndRDNRules(t *testing.T) {
	for in, want := range map[string]string{
		"cannot resolve type of expression":   "cannot resolve type of expression",
		"nodes both resolve to the tag":       "nodes both resolve to the tag",
		"lookup water: no such host":          "lookup <host>: no such host",
		"cannot resolve water":                "cannot resolve <host>",
		"namespace 3 not found":               "namespace 3 not found",
		"namespace not on server":             "namespace not on server",
		"auth.oidc.client-id is empty":        "auth.oidc.client-id is empty",
		"namespace water failed":              "namespace <name> failed",
		"namespace=production":                "namespace=<name>",
		"client id water rejected":            "client id <name> rejected",
		"client id: 3-water rejected":         "client id: <name> rejected",
		"scan L=10 failed":                    "scan L=10 failed",
		"pump ST=running":                     "pump ST=running",
		"retry O=3":                           "retry O=3",
		"O=water failed":                      "O=<name>",
		"subject L=10":                        "subject L=<name>",
		"O=3 Water":                           "O=<name>",
		"bad O=3,L=10":                        "bad O=<name>,L=<name>",
		"bad O=water,L=production is running": "bad O=<name>,L=<name>",

		"certificate O=open water rejected":               "certificate O=<name>",
		"certificate O=1010 data systems is not trusted":  "certificate O=<name>",
		"peer certificate O=2020 water district: expired": "peer certificate O=<name>",
		"ST=running water works":                          "ST=<name>",
		"cannot resolve subject O=open water":             "cannot resolve <host> O=<name>",
		"certificate O=3":                                 "certificate O=<name>",
		"O=3,STREET=main":                                 "O=<name>,STREET=main",
		"namespace index-water":                           "namespace <name>",
		"namespace: index:plant":                          "namespace: <name>",
		"namespace=array-oak-street":                      "namespace=<name>",
		"client id 4471 rejected":                         "client id <name> rejected",
		"auth.oidc.client-id:8443 refused":                "auth.oidc.client-id:<name> refused",
		"open /O=open water":                              "open <path>",
	} {
		if got := NewScrubber(nil).Text(in); got != want {
			t.Errorf("%q\n  became %q\n  want   %q", in, got, want)
		}
	}
}
