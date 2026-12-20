package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// acdUp is a controller's project: two programs, a timer preset's worth of
// values, a forced tag and a module. acdFile is another one for the same
// controller: Spare and Old are gone, Main differs, New is new.
const acdUp = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="C" TargetType="Controller" ContainsContext="false">
<Controller Use="Target" Name="C" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes>
<DataType Name="Lone" Family="NoFamily" Class="User"><Members><Member Name="Spot" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType>
</DataTypes>
<Modules>
<Module Name="Rack" CatalogNumber="1756-IB16" Vendor="1" ProductType="7" ProductCode="11" Major="3" Minor="1" ParentModule="Local" ParentModPortId="1" Inhibited="false" MajorFault="false"/>
</Modules>
<Tags>
<Tag Name="Old" TagType="Base" DataType="DINT"><Data Format="L5K">7</Data><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="7"/></Data></Tag>
<Tag Name="Level" TagType="Base" DataType="DINT"><Data Format="L5K">50</Data><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="50"/></Data></Tag>
</Tags>
<Programs>
<Program Name="P" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[Level := 1;]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
<Program Name="Spare" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[Old := 2;]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`

// swapped is doc with each from replaced by its to; every from must be there.
func swapped(t *testing.T, doc string, fromTo ...string) string {
	t.Helper()
	for i := 0; i < len(fromTo); i += 2 {
		if !strings.Contains(doc, fromTo[i]) {
			t.Fatalf("no %q in the document", fromTo[i])
		}
		doc = strings.Replace(doc, fromTo[i], fromTo[i+1], 1)
	}
	return doc
}

func acdFile(t *testing.T) string {
	a, b := strings.Index(acdUp, `<Program Name="Spare"`), strings.Index(acdUp, "</Programs>")
	return swapped(t, acdUp[:a]+acdUp[b:], `Name="Lone"`, `Name="Other"`, `<Tag Name="Old"`, `<Tag Name="New"`, "Level := 1;", "Level := 2;", "50</Data>", "40</Data>", `Value="50"`, `Value="40"`)
}

// acdConfirmed plans d over a controller holding up and returns what confirms it.
func acdConfirmed(t *testing.T, f *fakeAgent, o Options, d ACDDownload) (Options, *ACDPlan) {
	t.Helper()
	p, err := PlanACD(context.Background(), o, d)
	if err != nil {
		t.Fatal(err)
	}
	if p.Refused != "" {
		t.Fatalf("refused: %s", p.Refused)
	}
	o.Plan = p.Token
	return o, p
}

func acdAgent(t *testing.T, up string) (*fakeAgent, Options) {
	f, c := newFakeAgent(t, []byte(up))
	return f, f.checked(Options{Client: c, ProgramMode: true, Confirm: "C", ByFlags: ByFlagsAllowed})
}

// The plan names what is lost, replaced and new, the controller, the file,
// and what it cannot check; nothing is sent.
func TestACDPlanSaysWhatIsLost(t *testing.T) {
	up := swapped(t, acdUp,
		`<Routine Name="Main" Type="ST">`+"\n<STContent>", `<Routine Name="Main" Type="ST">`+"\n"+`<STContent OnlineEditType="Original">`,
		`<Tag Name="Old" TagType="Base" DataType="DINT">`, `<Tag Name="Old" TagType="Base" DataType="DINT"><ForceData Format="L5K"/>`)
	f, o := acdAgent(t, up)
	file := acdFile(t)
	p, err := PlanACD(context.Background(), o, ACDDownload{File: "backup.ACD", Raw: []byte(file), DiscardEdits: true})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(file))
	got := strings.Join(p.Lines(), "\n")
	for _, want := range []string{
		"DOWNLOAD to C at EmulateEthernet\\10.0.0.9 (plan " + p.Token + ")",
		"controller: C, 1756-L85E rev 38.11, serial 16#00C0_FFEE",
		"file:       backup.ACD, C, 1756-L85E rev 38.11, sha256 " + hex.EncodeToString(sum[:])[:16],
		"mode: Run now; it STAYS in Program mode after the download\n  THE CONTROLLER STOPS",
		"\n    program Spare\n", "\n    tag Old\n", "\n    routine Spare/Main\n",
		"\n    routine P/Main: ", "\n  new, only in the file: 2\n    tag New\n    udt Other\n",
		"LOST, online edits pending on the controller: 1\n    P/Main\n",
		"forced on the controller: 1\n    Old\n", "whether forces are enabled",
		"tag values: EVERY tag starts at the file's value. 1 differ from the controller's in the value alone",
		"change counters are read again", "good for 15m",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the plan does not say %q:\n%s", want, got)
		}
	}
	lost := got[strings.Index(got, "LOST, only"):strings.Index(got, "REPLACED, the file")]
	if strings.Contains(lost, "New") || strings.Contains(lost, "Level") {
		t.Errorf("lost:\n%s", lost)
	}
	if called(f, "/download") != 0 || len(f.modeSets) > 0 {
		t.Errorf("a plan wrote to the controller: %v", f.calls)
	}
	if acd, err := p.Before(context.Background()); err != nil || string(acd) != "UPLOADED" {
		t.Errorf("the controller's project: %q, %v", acd, err)
	}
}

// A plan is confirmed by its own token while nothing it names moved. A tag's
// value moves every scan and leaves it good.
func TestACDPlanTokenGoesStale(t *testing.T) {
	was := downloadClock
	t.Cleanup(func() { downloadClock = was })
	start := time.Unix(1_800_000_000, 0)
	for name, c := range map[string]struct {
		do   func(f *fakeAgent, o *Options, d *ACDDownload)
		late time.Duration
		says string // "" when the plan stays good
	}{
		"nothing moved": {},
		"a value moved": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			f.running = []byte(swapped(t, string(f.running), "50</Data>", "51</Data>", `Value="50"`, `Value="51"`))
		}},
		"a routine on the controller": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			f.running = []byte(swapped(t, string(f.running), "Old := 2;", "Old := 3;"))
		}, says: "is not this one"},
		"a program's attributes": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			f.running = []byte(swapped(t, string(f.running), `Disabled="false"`, `Disabled="true"`))
		}, says: "is not this one"},
		"a module's configuration": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			f.running = []byte(swapped(t, string(f.running), `Inhibited="false"`, `Inhibited="true"`))
		}, says: "is not this one"},
		"a force": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			f.running = []byte(swapped(t, string(f.running), `<Tag Name="Old" TagType="Base" DataType="DINT">`, `<Tag Name="Old" TagType="Base" DataType="DINT"><ForceData Format="L5K"/>`))
		}, says: "is not this one"},
		"an edit pending in a routine it loses": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			up := string(f.running)
			i := strings.Index(up, `<Program Name="Spare"`)
			f.running = []byte(up[:i] + swapped(t, up[i:], "<STContent>", `<STContent OnlineEditType="Original">`))
		}, says: "is not this one"},
		"a data type it loses": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			f.running = []byte(swapped(t, string(f.running), `Name="Spot" DataType="DINT"`, `Name="Spot" DataType="REAL"`))
		}, says: "is not this one"},
		// The file's tag has neither element; the plan quotes the first.
		"a second difference in a tag it replaces": {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) {
			f.running = []byte(swapped(t, string(f.running), `<Second Is="1"/>`, `<Second Is="2"/>`))
		}, says: "is not this one"},
		"it stopped":                    {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) { f.mode = "Program" }, says: "is not this one"},
		"another controller":            {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) { f.identity.Serial = 7; f.route.id = f.identity }, says: "is not this one"},
		"the counters":                  {do: func(f *fakeAgent, _ *Options, _ *ACDDownload) { f.downloads++ }, says: "is not this one"},
		"the counters are not read now": {do: func(_ *fakeAgent, o *Options, _ *ACDDownload) { o.ChangeSignal = nil }, says: "is not this one"},
		"the file":                      {do: func(_ *fakeAgent, _ *Options, d *ACDDownload) { d.Raw = append(d.Raw, '\n') }, says: "is not this one"},
		"an option":                     {do: func(_ *fakeAgent, _ *Options, d *ACDDownload) { d.DiscardEdits = false }, says: "is not this one"},
		"no token":                      {do: func(_ *fakeAgent, o *Options, _ *ACDDownload) { o.Plan = "" }, says: "plan first"},
		"its time edited":               {do: func(_ *fakeAgent, o *Options, _ *ACDDownload) { o.Plan += "0" }, says: "is not this one"},
		"another name typed":            {do: func(_ *fakeAgent, o *Options, _ *ACDDownload) { o.Confirm = "c" }, says: `"c" is not the controller's name "C"`},
		"not allowed":                   {do: func(_ *fakeAgent, o *Options, _ *ACDDownload) { o.ByFlags = ByFlagsRefused }, says: "target.logix.downloads"},
		"almost too old":                {late: planMaxAge},
		"too old":                       {late: planMaxAge + time.Second, says: "made 15m1s ago"},
		"from the future":               {late: -planMaxAge - time.Second, says: "made later than this computer"},
	} {
		t.Run(name, func(t *testing.T) {
			downloadClock = func() time.Time { return start }
			f, o := acdAgent(t, swapped(t, acdUp, `<Tag Name="Level" TagType="Base" DataType="DINT">`, `<Tag Name="Level" TagType="Base" DataType="DINT"><First Is="1"/><Second Is="1"/>`))
			d := ACDDownload{File: "backup.ACD", Raw: []byte(acdFile(t)), DiscardEdits: true}
			o, first := acdConfirmed(t, f, o, d)
			if c.do != nil {
				c.do(f, &o, &d)
			}
			now := start.Add(c.late)
			downloadClock = func() time.Time { return now }
			p, err := PlanACD(context.Background(), o, d)
			if err != nil {
				t.Fatal(err)
			}
			err = p.Confirm()
			if c.says == "" {
				if err != nil || p.Token != first.Token {
					t.Fatalf("a good plan: %v (token %s, was %s)", err, p.Token, first.Token)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("confirmed: %v, want %q", err, c.says)
			}
			// What it prints instead is a plan of now, good from now.
			var again *ACDPlanAgainError
			if errors.As(err, &again) {
				o.Plan = p.Token
				p, err = PlanACD(context.Background(), o, d)
				if err != nil || p.Confirm() != nil {
					t.Errorf("the new plan: %v, %v", err, p.Confirm())
				}
			}
		})
	}
}

// What no token lets through, and the options that let the rest.
func TestACDPlanRefusals(t *testing.T) {
	const edit, safety = `<STContent OnlineEditType="Original">`, `<Program Class="Safety" Name="P"`
	for name, c := range map[string]struct {
		up, file []string // edits of the same project
		d        ACDDownload
		serial   string
		says     []string // nil: it goes
	}{
		"the same project":                        {},
		"a safety controller":                     {up: []string{`<Program Name="P"`, safety}, says: []string{"the controller is a safety controller"}},
		"a safety project":                        {file: []string{`<Program Name="P"`, safety}, says: []string{"backup.ACD is a safety controller's project"}},
		"a safety processor":                      {up: []string{"1756-L85E", "1756-L84ES"}, says: []string{"the controller is a safety controller"}},
		"a file for one":                          {file: []string{"1756-L85E", "1756-L84ES"}, says: []string{"backup.ACD is a safety controller's project"}},
		"another processor":                       {file: []string{"1756-L85E", "1756-L84E"}, says: []string{"the controller is a 1756-L85E, and this project is for a 1756-L84E"}},
		"pending edits":                           {up: []string{"<STContent>", edit}, says: []string{"online edits are pending on the controller in P/Main", "--discard-edits"}},
		"pending edits, discarded":                {up: []string{"<STContent>", edit}, d: ACDDownload{DiscardEdits: true}},
		"edits in the file alone":                 {file: []string{"<STContent>", edit}},
		"another project":                         {up: []string{`"Target" Name="C"`, `"Target" Name="Boiler"`}, says: []string{`the controller holds project "Boiler", and this file is project "C"`, "--replaces Boiler"}},
		"another project, named":                  {up: []string{`"Target" Name="C"`, `"Target" Name="Boiler"`}, d: ACDDownload{Replaces: "Boiler"}},
		"another project, another named":          {up: []string{`"Target" Name="C"`, `"Target" Name="Boiler"`}, d: ACDDownload{Replaces: "Skid"}, says: []string{`--replaces Skid, and the controller holds project "Boiler"`}},
		"its serial pinned":                       {serial: "16#00C0_FFEE"},
		"another serial pinned":                   {serial: "16#0000_0007", says: []string{"this is another controller"}},
		"edits and another processor, both":       {up: []string{"<STContent>", edit}, file: []string{"1756-L85E", "1756-L84E"}, says: []string{"1756-L84E; online edits"}},
		"--replaces with the same name, unneeded": {d: ACDDownload{Replaces: "C"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, o := acdAgent(t, swapped(t, acdUp, c.up...))
			o.Target.Serial = c.serial
			c.d.File, c.d.Raw = "backup.ACD", []byte(swapped(t, acdUp, c.file...))
			p, err := PlanACD(context.Background(), o, c.d)
			if err != nil {
				t.Fatal(err)
			}
			if c.says == nil {
				if p.Refused != "" {
					t.Fatalf("refused: %s", p.Refused)
				}
				return
			}
			o.Plan, o.Confirm = p.Token, p.Confirmation()
			p, err = PlanACD(context.Background(), o, c.d)
			if err != nil {
				t.Fatal(err)
			}
			err = p.Confirm()
			for _, want := range c.says {
				if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(strings.Join(p.Lines(), "\n"), "REFUSED: ") {
					t.Errorf("confirmed with its own token and name: %v, want %q", err, want)
				}
			}
		})
	}
}

// A controller with no project has nothing to lose; its plan still holds to
// the file and the unit, and the ACD's own project is still looked at.
func TestACDPlanOfAnEmptyController(t *testing.T) {
	f, o := acdAgent(t, "")
	f.running = nil
	d := ACDDownload{File: "backup.ACD", Raw: []byte(acdUp)}
	o, p := acdConfirmed(t, f, o, d)
	got := strings.Join(p.Lines(), "\n")
	if !p.Empty || !strings.Contains(got, "holds no project, so nothing on it is lost; serial 16#00C0_FFEE") || strings.Contains(got, "LOST") {
		t.Errorf("the plan:\n%s", got)
	}
	if p, err := PlanACD(context.Background(), o, d); err != nil || p.Confirm() != nil || p.Recheck(context.Background(), "") != nil {
		t.Errorf("confirmed: %v, %v", err, p.Confirm())
	}
	f.identity.Serial = 7
	if p, err := PlanACD(context.Background(), o, d); err != nil || p.Confirm() == nil {
		t.Errorf("another unit: %v, confirmed", err)
	}
	f.identity.Serial = 0xC0FFEE
	d.Raw = []byte(swapped(t, acdUp, `<Program Name="P"`, `<Program Class="Safety" Name="P"`))
	if p, err := PlanACD(context.Background(), o, d); err != nil || !strings.Contains(p.Refused, "safety") {
		t.Errorf("a safety project: %v, refused %q", err, p.Refused)
	}
}

// A source-protected item the file has too is not lost, and whether its code
// is the same is not said: Logix encodes the same code otherwise in another
// export, so the encoded text is in no verdict and not in the token. One
// whose header differs is replaced and another plan, one only the file has
// is new.
func TestACDPlanProtectedItems(t *testing.T) {
	was := downloadClock
	t.Cleanup(func() { downloadClock = was })
	downloadClock = func() time.Time { return time.Unix(1_800_000_000, 0) }
	block := func(edited, param, code string) []string {
		return []string{"</DataTypes>", `</DataTypes><AddOnInstructionDefinitions><EncodedData EncodedType="AddOnInstructionDefinition" Name="Prot" Revision="1.0" EditedDate="` + edited + `"><Parameters><Parameter Name="` + param + `" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/></Parameters>` + code + `</EncodedData></AddOnInstructionDefinitions>`}
	}
	routine := func(typ, code string) []string {
		return []string{"</Routines>", `<EncodedData EncodedType="Routine" Name="Sec" Type="` + typ + `">` + code + `</EncodedData></Routines>`}
	}
	program := func(config, code string) []string {
		return []string{"</Programs>", `<EncodedData EncodedType="Program" Name="Hid" EncryptionConfig="` + config + `">` + code + `</EncodedData></Programs>`}
	}
	const (
		same     = "the file has what the controller has, as far as it can be read\n  source-protected: 1 on both sides, whether their code is the same can't be told; a change to it after this plan's upload that leaves its header as it is shows in the change counters only\n"
		replaced = "REPLACED, the file has it otherwise (upload: the controller, project: the file): 1\n    "
	)
	for name, c := range map[string]struct {
		up, file []string
		want     string
		recoded  []string // the controller's, encoded otherwise
		changed  []string // the controller's, with another header
	}{
		"block on both":             {block("D1", "In", "QUJD"), block("D1", "In", "QUJD"), same, block("D1", "In", "R0hJ"), block("D2", "In", "QUJD")},
		"block encoded otherwise":   {block("D1", "In", "QUJD"), block("D1", "In", "WFla"), same, block("D1", "In", "R0hJ"), block("D1", "Other", "QUJD")},
		"block's date differs":      {block("D1", "In", "QUJD"), block("D2", "In", "QUJD"), replaced + "aoi Prot: source-protected: what can be read", block("D1", "In", "R0hJ"), block("D3", "In", "QUJD")},
		"block's pin differs":       {block("D1", "In", "QUJD"), block("D1", "Other", "QUJD"), replaced + "aoi Prot: source-protected: what can be read", block("D1", "In", "R0hJ"), block("D1", "Third", "QUJD")},
		"block only here":           {block("D1", "In", "QUJD"), nil, "LOST, only on the controller: 1\n    aoi Prot\n", block("D1", "In", "R0hJ"), block("D2", "In", "QUJD")},
		"block only in the file":    {nil, block("D1", "In", "QUJD"), "new, only in the file: 1\n    aoi Prot (source-protected)\n", nil, nil},
		"routine encoded otherwise": {routine("RLL", "QUJD"), routine("RLL", "WFla"), same, routine("RLL", "R0hJ"), routine("ST", "QUJD")},
		"routine differs":           {routine("RLL", "QUJD"), routine("ST", "QUJD"), replaced + "routine P/Sec: source-protected: what can be read", routine("RLL", "R0hJ"), routine("FBD", "QUJD")},
		"routine only here":         {routine("RLL", "QUJD"), nil, "LOST, only on the controller: 1\n    routine P/Sec\n", routine("RLL", "R0hJ"), routine("ST", "QUJD")},
		"routine only in the file":  {nil, routine("RLL", "QUJD"), "new, only in the file: 1\n    routine P/Sec (source-protected)\n", nil, nil},
		"program encoded otherwise": {program("9", "QUJD"), program("9", "WFla"), same, program("9", "R0hJ"), program("8", "QUJD")},
	} {
		t.Run(name, func(t *testing.T) {
			f, o := acdAgent(t, swapped(t, acdUp, c.up...))
			d := ACDDownload{File: "backup.ACD", Raw: []byte(swapped(t, acdUp, c.file...))}
			o, p := acdConfirmed(t, f, o, d)
			got := strings.Join(p.Lines(), "\n")
			if !strings.Contains(got, c.want) || c.want != same && (strings.Contains(got, "the file has what") || strings.Contains(got, "on both sides")) {
				t.Errorf("want %q:\n%s", c.want, got)
			}
			if c.up == nil {
				return
			}
			f.running = []byte(swapped(t, acdUp, c.recoded...))
			if p, err := PlanACD(context.Background(), o, d); err != nil || p.Confirm() != nil {
				t.Errorf("the same code encoded otherwise: %v, confirm: %v", err, p.Confirm())
			}
			f.running = []byte(swapped(t, acdUp, c.changed...))
			if p, err := PlanACD(context.Background(), o, d); err != nil || p.Confirm() == nil {
				t.Errorf("another header on the controller: %v, confirmed", err)
			}
		})
	}
	// Without the change counters nothing would show it, and the plan says so.
	a := &ACDPlan{DownloadPlan: &DownloadPlan{Unchecked: "no host"}, SHA256: strings.Repeat("0", 64), Protected: 1}
	if got := strings.Join(a.Lines(), "\n"); !strings.Contains(got, "in the change counters only, which are not checked\n") {
		t.Errorf("counters not read:\n%s", got)
	}
}

// What an empty controller is comes from its identity.
func TestACDPlanEmptyControllersProcessor(t *testing.T) {
	for product, c := range map[string]struct{ file, says string }{
		"1756-L85E":                  {"1756-L85E", ""},
		"1756-L85E/B":                {"1756-L85E", ""},
		"1756-L85EK":                 {"1756-L85E", ""},
		"1769-L33ER/A LOGIX5333ER":   {"1769-L33ER", ""},
		"Emulate 5580 Controller":    {"1756-L85E", ""},
		"5069-L310ER":                {"1756-L85E", "the controller is a 5069-L310ER, and this project is for a 1756-L85E"},
		"1769-L33ERM/A LOGIX5333ERM": {"1769-L33ER", "the controller is a 1769-L33ERM/A"},
		"1756-L84ES/B":               {"1756-L84ES", "safety"},
	} {
		f, o := acdAgent(t, "")
		f.running, f.identity.ProductName = nil, product
		p, err := PlanACD(context.Background(), o, ACDDownload{File: "b.ACD", Raw: []byte(swapped(t, acdUp, "1756-L85E", c.file))})
		if err != nil {
			t.Fatal(err)
		}
		if c.says == "" && p.Refused != "" || !strings.Contains(p.Refused, c.says) {
			t.Errorf("%s: refused %q, want %q", product, p.Refused, c.says)
		}
	}
	for processor, is := range map[string]bool{"1756-L84ES": true, "1756-L73S": true, "5069-L320ERMS2K": true, "5069-L306ERS2": true, "1756-L85E": false, "1756-L73": false, "5069-L310ER": false, "1769-L33ERM": false} {
		if safetyCPURe.MatchString(processor) != is {
			t.Errorf("%s: safety %v", processor, !is)
		}
	}
}

// A long list is cut, with the command that has the rest; the edits and the
// forces no other command lists are not.
func TestACDPlanLongLists(t *testing.T) {
	many := make([]string, planListed+5)
	for i := range many {
		many[i] = fmt.Sprintf("item%02d", i)
	}
	a := &ACDPlan{DownloadPlan: &DownloadPlan{}, SHA256: strings.Repeat("0", 64), Lost: many}
	if got := strings.Join(a.Lines(), "\n"); !strings.Contains(got, "… and 5 more") || strings.Contains(got, "item40") {
		t.Errorf("lost:\n%s", got)
	}
	a.Lost, a.Edits, a.Forces, a.FileEdits, a.FileForces = nil, many, many, many, many
	if got := strings.Join(a.Lines(), "\n"); strings.Contains(got, "more") || strings.Count(got, "item44") != 4 {
		t.Errorf("edits and forces:\n%s", got)
	}
}

// Right before the send: a controller that stopped, or was edited, since the
// upload its plan rests on.
func TestACDPlanRecheck(t *testing.T) {
	f, o := acdAgent(t, acdUp)
	_, p := acdConfirmed(t, f, o, ACDDownload{File: "backup.ACD", Raw: []byte(acdFile(t))})
	ctx := context.Background()
	if err := p.Recheck(ctx, "Run"); err != nil {
		t.Fatal(err)
	}
	if err := p.Recheck(ctx, "Program"); !errors.As(err, new(*ModeChangedError)) {
		t.Errorf("stopped since: %v", err)
	}
	f.modeFails = true
	_, unread := acdConfirmed(t, f, o, ACDDownload{File: "backup.ACD", Raw: []byte(acdFile(t))})
	if got := strings.Join(unread.Lines(), "\n"); !strings.Contains(got, "TAKE IT THAT THE CONTROLLER RUNS, AND IT STOPS") {
		t.Errorf("no mode read:\n%s", got)
	}
	if err := unread.Recheck(ctx, "Run"); !errors.As(err, new(*ModeChangedError)) || !strings.Contains(err.Error(), "the plan could not read") {
		t.Errorf("a controller whose plan never said it stops: %v", err)
	}
	if err := unread.Recheck(ctx, "Program"); err != nil {
		t.Errorf("a stopped one: %v", err)
	}
	f.edits += 2
	if err := p.Recheck(ctx, "Run"); !errors.As(err, new(*ControllerChangedError)) {
		t.Errorf("edited since: %v", err)
	}
}

// Counters read at target.logix.host are another controller's when the comm
// path reaches another unit: not used, and the plan says so.
func TestACDPlanLeavesAnotherControllersCounters(t *testing.T) {
	f, o := acdAgent(t, acdUp)
	f.identity.Serial = 7
	_, p := acdConfirmed(t, f, o, ACDDownload{File: "backup.ACD", Raw: []byte(acdFile(t))})
	if got := strings.Join(p.Lines(), "\n"); !strings.Contains(got, "NOT CHECKED for edits after this plan's upload") {
		t.Errorf("the plan:\n%s", got)
	}
}

// Forced values are found wherever the export holds them.
func TestForcedTags(t *testing.T) {
	doc := swapped(t, acdUp, `<Tag Name="Old" TagType="Base" DataType="DINT">`, `<Tag Name="Old" TagType="Base" DataType="DINT"><ForceData Format="L5K"/>`,
		`MajorFault="false"/>`, `MajorFault="false"><Communications><Connections><Connection Name="In"><InputTag><ForceData Format="L5K"/></InputTag></Connection></Connections></Communications></Module>`)
	got, err := forcedTags([]byte(doc))
	if err != nil || !slices.Equal(got, []string{"Old", "1 module I/O tag(s)"}) {
		t.Errorf("got %q, %v", got, err)
	}
}

// Every state of a pending edit, its text included, is another plan.
func TestACDPlanTokenHoldsPendingEdits(t *testing.T) {
	was := downloadClock
	t.Cleanup(func() { downloadClock = was })
	downloadClock = func() time.Time { return time.Unix(1_800_000_000, 0) }
	up := swapped(t, acdUp, `<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[Old := 2;]]>
</Line>
</STContent>`, `<Routine Name="Main" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(a)OTE(b);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[XIC(c)OTE(d);]]></Text></Rung>
</RLLContent>`)
	for _, file := range []string{up, acdFile(t)} { // the routine in both, and lost
		of := map[string]string{}
		for name, edit := range map[string][]string{
			"none":                       nil,
			"inserted":                   {`"0" Type="N"`, `"0" Type="IR"`},
			"replaced":                   {`"0" Type="N"`, `"0" Type="R"`},
			"the other rung":             {`"1" Type="N"`, `"1" Type="IR"`},
			"inserted, another text":     {`"0" Type="N"`, `"0" Type="IR"`, "XIC(a)", "XIO(a)"},
			"inserted, another rung too": {`"0" Type="N"`, `"0" Type="IR"`, "XIC(c)", "XIO(c)"},
		} {
			_, o := acdAgent(t, swapped(t, up, edit...))
			_, p := acdConfirmed(t, nil, o, ACDDownload{File: "backup.ACD", Raw: []byte(file), DiscardEdits: true})
			if same := of[p.Token]; same != "" {
				t.Errorf("%q and %q have one token", name, same)
			}
			of[p.Token] = name
		}
	}
}
