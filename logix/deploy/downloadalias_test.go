package deploy

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

var (
	aliasForRe  = regexp.MustCompile(`TagType="Alias"[^>]*? AliasFor="([^"]+)"|AliasFor="([^"]+)"[^>]*? TagType="Alias"`)
	commentsRe  = regexp.MustCompile(`(?s)\s*<Comments>.*?</Comments>`)
	tagInDocRe  = regexp.MustCompile(`(?s)<Tag Name="([^"]+)"[^>]*?(?:/>|>.*?</Tag>)`)
	programInRe = regexp.MustCompile(`(?s)<Program\b[^>]*\sName="([^"]+)"[^>]*>.*?</Program>`)
)

// reachesIn says the alias element el, of scope in doc, reaches tag name of
// nameScope, through other aliases too.
func reachesIn(doc, scope, el, nameScope, name string) bool {
	tags := map[string]string{}
	at := strings.Index(doc, "<Programs")
	for _, m := range tagInDocRe.FindAllStringSubmatch(doc[:at], -1) {
		tags[tagKey("", m[1])] = m[0]
	}
	for _, p := range programInRe.FindAllStringSubmatch(doc[at:], -1) {
		for _, m := range tagInDocRe.FindAllStringSubmatch(p[0], -1) {
			tags[tagKey(p[1], m[1])] = m[0]
		}
	}
	for range 9 {
		m := aliasForRe.FindStringSubmatch(el)
		if m == nil {
			return false
		}
		to := regexp.MustCompile(`^[^.\[]+`).FindString(m[1] + m[2])
		k := tagKey(scope, to)
		if tags[k] == "" {
			k = tagKey("", to)
			scope = ""
		}
		if k == tagKey(nameScope, name) {
			return true
		}
		el = tags[k]
	}
	return false
}

func loseOwnComments(doc, scope, el, nameScope, name string) string {
	if reachesIn(doc, scope, el, nameScope, name) {
		return commentsRe.ReplaceAllString(el, "")
	}
	return el
}

// loseAliasComments is what an overwrite import of tag name does to every
// alias that reaches it.
func loseAliasComments(doc, scope, name string) string {
	at := strings.Index(doc, "<Programs")
	lose := func(part, of string) string {
		return tagInDocRe.ReplaceAllStringFunc(part, func(el string) string { return loseOwnComments(doc, of, el, scope, name) })
	}
	return lose(doc[:at], "") + programInRe.ReplaceAllStringFunc(doc[at:], func(p string) string {
		return lose(p, programInRe.FindStringSubmatch(p)[1])
	})
}

// logixOwn is a tag the project did not have before, as Logix makes it: it
// writes OPC UA access off, and gives an alias an id.
func logixOwn(el, name string) string {
	own := ""
	if !strings.Contains(el, "OpcUaAccess=") {
		own += ` OpcUaAccess="None"`
	}
	if strings.Contains(el, `TagType="Alias"`) && !strings.Contains(el, "DataExchangeId=") {
		own += ` DataExchangeId="{` + name + `}"`
	}
	i := strings.Index(el, ">")
	if el[i-1] == '/' {
		i--
	}
	return el[:i] + own + el[i:]
}

func baseTag(name, dt, l5k string) string {
	return fmt.Sprintf(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[%s]]>
</Data>
</Tag>
`, name, dt, l5k)
}

// aliasTag is an alias with a description; with a comment of its own on
// operand, when that is not "".
func aliasTag(name, to, operand string) string {
	c := ""
	if operand != "" {
		c = fmt.Sprintf("<Comments>\n<Comment Operand=\"%s\">\n<![CDATA[by %s]]>\n</Comment>\n</Comments>\n", operand, name)
	}
	return fmt.Sprintf("<Tag Name=\"%s\" TagType=\"Alias\" Radix=\"Decimal\" AliasFor=\"%s\" ExternalAccess=\"Read/Write\">\n<Description>\n<![CDATA[the %s]]>\n</Description>\n%s</Tag>\n", name, to, name, c)
}

const aliasSource = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="C" TargetType="Controller" ContainsContext="false">
<Controller Use="Target" Name="C">
<DataTypes>
<DataType Name="Panel" Family="NoFamily" Class="User">
<Members>
<Member Name="A" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
<DataType Name="Rack" Family="NoFamily" Class="User">
<Members>
<Member Name="V" DataType="Valve" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>
<Modules>
<Module Name="Local" CatalogNumber="1756-L85E" ParentModule="Local" ParentModPortId="1">
<Ports>
<Port Id="1" Address="0" Type="ICP" Upstream="false"/>
</Ports>
</Module>
<Module Name="DI1" CatalogNumber="1756-IB16" ParentModule="Local" ParentModPortId="1">
<Ports>
<Port Id="1" Address="1" Type="ICP" Upstream="true"/>
</Ports>
</Module>
</Modules>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Valve" Revision="1.0">
<Parameters>
<Parameter Name="Cmd" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/>
</Parameters>
<LocalTags/>
<Routines/>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
CTLTAGS</Tags>
<Programs>
<Program Name="P" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
PTAGS</Tags>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[BODY]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
<Program Name="Q" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
QTAGS</Tags>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[;]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`

type aliasCase struct {
	ctl, prog, other string // the controller's tags, program P's and Q's
	newCtl, newProg  string // the tags only the project has
	body             string // what routine P/Main becomes
	carries          string // the partial's tags in order; "" when it is refused
	says             string // a refusal, or a line of the plan
}

func (c aliasCase) doc(project bool) string {
	ctl, prog, body := c.ctl, c.prog, ";"
	if project {
		ctl, prog, body = ctl+c.newCtl, prog+c.newProg, c.body
	}
	return strings.NewReplacer("CTLTAGS", ctl, "QTAGS", c.other, "PTAGS", prog, "BODY", body).Replace(aliasSource)
}

// run plans the download and, unless the plan is refused, sends it. tamper
// changes the copy after the import, as a Studio that did something else.
func (c aliasCase) run(t *testing.T, tamper func([]byte) []byte) (*fakeAgent, *Report, *OntoPlan, string, error) {
	t.Helper()
	f, cl := newFakeAgent(t, []byte(c.doc(false)))
	f.fbdOverwrite, f.fbdTamper = true, tamper
	base := ontoBase(t, c.doc(false), c.doc(false))
	base.Had = &BaseNames{}
	var plan *OntoPlan
	var lines []string
	o := f.checked(Options{Client: cl, Target: Target{Controller: "C", Revision: "38.11"}, Mode: BuildOnly, ProgramMode: true, Confirm: "C", ByFlags: ByFlagsAllowed})
	o.Log = func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
	e := ProjectDownload{Plan: func(up []byte, _ *l5x.File) (*OntoPlan, error) {
		in := ontoIn(c.doc(true), base)
		in.Upload, in.Online = up, true
		p, err := PlanOnto(in)
		plan = p
		return p, err
	}}
	rep, err := RunProjectDownload(context.Background(), o, e)
	if err == nil && rep.Plan != nil && rep.Plan.Refused == "" {
		o.Mode, o.Plan = Download, rep.Plan.Token
		rep, err = RunProjectDownload(context.Background(), o, e)
	} else if err == nil && rep.Plan != nil {
		err = errors.New(rep.Plan.Refused)
	}
	return f, rep, plan, strings.Join(lines, "\n"), err
}

// partialTags are the tags of the one routine partial sent, in its order.
func partialTags(f *fakeAgent) string {
	var out []string
	for name, raw := range f.files {
		if strings.HasSuffix(name, ".routine.L5X") {
			spans, _ := tagSpans(raw)
			out = out[:0]
			for _, s := range spans {
				out = append(out, s.label)
			}
		}
	}
	return strings.Join(out, " ")
}

var (
	ctlAB  = baseTag("A", "DINT", "42") + baseTag("B", "DINT", "7")
	timerT = baseTag("T", "TIMER", "[0,100000,1234]")
)

// Every kind of alias, named by the routine, or only reaching what it names:
// each goes whole and behind its target, so the copy reads back as the
// controller's own.
func TestDownloadCarriesAliases(t *testing.T) {
	for name, c := range map[string]aliasCase{
		"of a tag, its target not named": {ctl: ctlAB + aliasTag("a1", "A", ".5"), body: "B := a1;", carries: "B a1", says: "1 alias tag(s) go along and stay as the controller has them: a1"},
		// a1 sorts ahead of its target: the order is not the name's.
		"of a tag, named too":           {ctl: aliasTag("a1", "Z", ".5") + baseTag("Z", "DINT", "1"), body: "Z := a1;", carries: "Z a1", says: "1 alias tag(s) go along"},
		"of a bit":                      {ctl: ctlAB + aliasTag("a1", "A.3", ""), body: "A := a1;", carries: "A a1"},
		"of a member":                   {ctl: baseTag("S", "Panel", "[7]") + aliasTag("a1", "S.A", ".2"), body: "S.A := a1;", carries: "S a1"},
		"of a structure":                {ctl: baseTag("S", "Panel", "[7]") + aliasTag("a1", "S", ".A"), body: "S.A := a1.A;", carries: "S a1"},
		"of an element":                 {ctl: baseTag("E", "REAL", "[1.0]") + aliasTag("a1", "E[2]", ""), body: "E[0] := a1;", carries: "E a1"},
		"of a timer":                    {ctl: timerT + aliasTag("a1", "T", ".ACC"), body: "T.PRE := a1.ACC;", carries: "T a1"},
		"of an I/O point":               {ctl: ctlAB + aliasTag("a1", "Local:1:I.Data.0", ""), body: "B := a1;", carries: "B a1"},
		"of an alias":                   {ctl: ctlAB + aliasTag("a1", "a2", ".1") + aliasTag("a2", "a3", ".2") + aliasTag("a3", "A", ".3"), body: "A := a1;", carries: "A a3 a2 a1", says: "3 alias tag(s) go along and stay as the controller has them: a1, a2, a3"},
		"of a carried alias, not named": {ctl: ctlAB + aliasTag("a1", "a2.4", ".1") + aliasTag("a2", "A", ".2"), body: "B := a2;", carries: "B a2 a1"},
		"only reaching the target":      {ctl: ctlAB + aliasTag("a1", "A", ".5"), body: "B := A;", carries: "A B a1", says: "1 alias tag(s) go along"},
		"of the program":                {ctl: ctlAB, prog: aliasTag("p1", "p2.1", "") + aliasTag("p2", "R", ".4") + baseTag("R", "DINT", "5") + aliasTag("p3", "A", ".6"), body: "R := A;", carries: "A P.R P.p2 P.p3 P.p1"},
		// P's own tag A hides the controller's: an alias of the first is not one of the second.
		"a name both scopes have":               {ctl: ctlAB + aliasTag("a1", "A", ".5"), prog: baseTag("A", "DINT", "5") + aliasTag("p1", "A", ".6"), body: "B := A;", carries: "B P.A P.p1"},
		"nothing it names":                      {ctl: ctlAB + aliasTag("a1", "A", ".5"), body: "B := 1;", carries: "B"},
		"another program's, by this one's name": {prog: baseTag("R", "DINT", "5"), other: aliasTag("q1", `\P.R[0].1`, ""), body: "R := 1;", carries: "P.R"},
		"another program's, no comments":        {ctl: ctlAB, other: aliasTag("q1", "A", ""), body: "A := 1;", carries: "A"},
		// Without comments it stays as it is when it is left out.
		"of a block, not named":       {ctl: ctlAB + baseTag("V", "Valve", "[0]") + aliasTag("v1", "V.Cmd", ""), body: "V.Cmd := A;", carries: "A V"},
		"new":                         {ctl: ctlAB, newCtl: aliasTag("n1", "A", ""), body: "B := n1;", carries: "B n1", says: "new tag n1: alias for A"},
		"new, of the routine's":       {ctl: ctlAB, newProg: aliasTag("n1", "A.2", ""), body: "A := n1;", carries: "A P.n1"},
		"new, of a new tag":           {ctl: ctlAB, newCtl: aliasTag("m1", "n2", "") + aliasTag("n2", "N", "") + baseTag("N", "DINT", "3"), body: "B := m1;", carries: "B N n2 m1"},
		"new, of an I/O point":        {ctl: ctlAB, newCtl: aliasTag("n1", "Local:1:I.Data.9", ""), body: "B := n1;", carries: "B n1"},
		"new, beside one with others": {ctl: ctlAB + aliasTag("a1", "A", ".5"), newCtl: aliasTag("n1", "a1", ""), body: "A := n1;", carries: "A a1 n1", says: "1 alias tag(s) go along and stay as the controller has them: a1"},
	} {
		t.Run(name, func(t *testing.T) {
			f, rep, plan, log, err := c.run(t, nil)
			if err != nil || !rep.Verified || called(f, "/download") != 1 {
				t.Fatalf("err %v\nrefusals %q", err, plan.Refusals)
			}
			if got := partialTags(f); got != c.carries {
				t.Errorf("the partial carries %q, want %q", got, c.carries)
			}
			if !strings.Contains(log, c.says) {
				t.Errorf("the plan does not say %q:\n%s", c.says, log)
			}
			if c.says == "" && c.newCtl+c.newProg == "" && !strings.Contains(c.carries, "1") && strings.Contains(log, "go along") {
				t.Errorf("the plan speaks of aliases and carries none:\n%s", log)
			}
		})
	}
}

// What cannot go, or was not measured, is refused by name before anything is
// imported.
func TestDownloadRefusesAliases(t *testing.T) {
	produced := strings.Replace(baseTag("A", "DINT", "42"), `"Base"`, `"Produced"`, 1)
	consumed := strings.Replace(baseTag("A", "DINT", "42"), `"Base"`, `"Consumed"`, 1)
	param := strings.Replace(baseTag("R", "DINT", "5"), `TagType`, `Usage="InOut" TagType`, 1)
	const instead = "change the routine in Studio, or write the whole project onto an upload"
	for name, c := range map[string]aliasCase{
		"another program's, with comments":      {ctl: ctlAB, other: aliasTag("q1", "A", ".5"), body: "A := 1;", says: "alias tag Q.q1 (for A) of another program has comments of its own, and an import of routine P/Main, which names A, loses them; " + instead},
		"another program's, through an alias":   {ctl: ctlAB + aliasTag("a1", "A", ""), other: aliasTag("q1", "a1", ".5"), body: "A := 1;", says: "alias tag Q.q1 (for a1) of another program"},
		"of a produced tag":                     {ctl: produced + aliasTag("a1", "A", ""), body: "a1 := 1;", says: "alias tag a1 (for A): routine P/Main names it, and what an import does to an alias of a produced tag (A) is not measured; " + instead},
		"of a consumed tag, through another":    {ctl: consumed + aliasTag("a1", "a2", "") + aliasTag("a2", "A.1", ""), body: "a1 := 1;", says: "alias of a consumed tag (A) is not measured"},
		"of a block":                            {ctl: baseTag("V", "Valve", "[0]") + aliasTag("a1", "V.Cmd", ""), body: "a1 := 1;", says: "alias of an instance of Valve (V) is not measured"},
		"of a structure with a block":           {ctl: baseTag("V", "Rack", "[0]") + aliasTag("a1", "V", ""), body: "a1 := 1;", says: "alias of an instance of Valve (V) is not measured"},
		"of a message":                          {ctl: baseTag("M", "MESSAGE", "[0]") + aliasTag("a1", "M.DN", ""), body: "a1 := 1;", says: "alias of a MESSAGE tag (M) is not measured"},
		"of a program parameter":                {prog: param + aliasTag("p1", "R", ""), body: "p1 := 1;", says: "alias of a program parameter (P.R) is not measured"},
		"of an I/O point, with comments":        {ctl: aliasTag("a1", "Local:1:I.Data", ".5"), body: "a1 := 1;", says: "alias of an I/O point, with comments of its own, is not measured"},
		"of a block, with comments, not named":  {ctl: baseTag("V", "Valve", "[0]") + aliasTag("a1", "V", ".Cmd"), body: "V.Cmd := 1;", says: "alias tag a1 (for V) has comments of its own and goes with routine P/Main, which names V; what an import does to an alias of an instance of Valve (V) is not measured"},
		"of another program's tag":              {prog: aliasTag("p1", `\Q.X`, ""), body: "p1 := 1;", says: `something that is not in the controller's export (\Q.X)`},
		"of another program's tag, there":       {prog: aliasTag("p1", `\Q.X`, ""), other: baseTag("X", "DINT", "1"), body: "p1 := 1;", says: `alias of a tag named with its program (\Q.X) is not measured`},
		"another program's, by this one's name": {prog: baseTag("R", "DINT", "5"), other: aliasTag("q1", `\P.R`, ".5"), body: "R := 1;", says: `alias tag Q.q1 (for \P.R) of another program has comments of its own, and an import of routine P/Main, which names P.R, loses them; ` + instead},
		"a program parameter itself":            {ctl: ctlAB, prog: strings.Replace(aliasTag("p1", "A", ""), `TagType`, `Usage="Input" TagType`, 1), body: "p1 := 1;", says: "alias of a program parameter (P.p1) is not measured"},
		"of a tag a new one hides":              {ctl: ctlAB, prog: aliasTag("p1", "A", ".5"), newProg: baseTag("A", "DINT", "9") + baseTag("K", "DINT", "9"), body: "K := p1;", says: "new tag P.A has the name of the controller's tag A, and in program P these mean the controller's: alias tag P.p1 (for A). Logix looks in the program first"},
		"new, of nothing":                       {ctl: ctlAB, newCtl: aliasTag("n1", "Gone.3", ""), body: "B := n1;", says: "new alias tag n1 (for Gone.3): the controller has no Gone.3, and this download does not add it"},
		"new, of another program's tag":         {ctl: ctlAB, other: baseTag("X", "DINT", "1"), newCtl: aliasTag("n1", "X", ""), body: "B := n1;", says: "new alias tag n1 (for X): the controller has no X"},
		"new, of a module that is not there":    {ctl: ctlAB, newCtl: aliasTag("n1", "Local:7:I.Data.3", ""), body: "B := n1;", says: "new alias tag n1 (for Local:7:I.Data.3): the controller has no module for Local:7:I.Data.3"},
		"new, and nothing names it":             {ctl: ctlAB, newCtl: aliasTag("n1", "A", ""), body: "A := 1;", says: "new tag n1: no routine this download sends names it"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, _, _, err := c.run(t, nil)
			var re *ProjectDownloadRefusedError
			if !errors.As(err, &re) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("err %v\nwant %q", err, c.says)
			}
			if n := called(f, "/partial-import") + called(f, "/download"); n != 0 {
				t.Errorf("%d call(s) after the refusal", n)
			}
		})
	}
}

// An existing alias goes as the controller has it: a project that names
// another target is refused, both named; one that only says something else
// about it is told that it is not sent.
func TestDownloadKeepsTheControllersAlias(t *testing.T) {
	c := aliasCase{ctl: ctlAB + aliasTag("a1", "A", ".5"), body: "B := a1;"}
	project := func(old, new string) func([]byte, *l5x.File) (*OntoPlan, error) {
		return func(up []byte, _ *l5x.File) (*OntoPlan, error) {
			doc := strings.Replace(c.doc(true), old, new, 1)
			if doc == c.doc(true) {
				t.Fatalf("no %q", old)
			}
			in := ontoIn(doc, ontoBase(t, c.doc(false), c.doc(false)))
			in.Upload, in.Online = up, true
			return PlanOnto(in)
		}
	}
	for name, tc := range map[string]struct {
		old, new string
		want     []string
		refused  bool
	}{
		"another target":      {`AliasFor="A"`, `AliasFor="B"`, []string{"tag a1", `alias target: upload "A", project "B"`, "import again, or put the project back; for the project's target, change the alias in Studio and import the controller again"}, true},
		"another description": {"the a1", "another text", []string{"NOT sent, the controller's stays: tag a1: only its text differs, and that is changed in Studio"}, false},
		"other comments":      {"by a1", "another text", []string{"NOT sent, the controller's stays: tag a1: only its text differs, and that is changed in Studio"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, cl := newFakeAgent(t, []byte(c.doc(false)))
			f.fbdOverwrite = true
			var out []string
			o := f.checked(Options{Client: cl, Target: Target{Controller: "C", Revision: "38.11"}, Mode: BuildOnly, ProgramMode: true,
				Log: func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }})
			rep, err := RunProjectDownload(context.Background(), o, ProjectDownload{Plan: project(tc.old, tc.new)})
			if err != nil {
				out = append(out, err.Error())
			}
			if rep.Plan != nil {
				out = append(out, rep.Plan.Lines()...)
			}
			all := strings.Join(out, "\n")
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Errorf("no %q in:\n%s", w, all)
				}
			}
			if refused := err != nil; refused != tc.refused || refused && called(f, "/partial-import") != 0 {
				t.Errorf("refused %v (%v), %d import(s)", refused, err, called(f, "/partial-import"))
			}
			for name, raw := range f.files {
				if strings.HasSuffix(name, ".routine.L5X") && strings.Contains(string(raw), "another text") {
					t.Error("the partial carries the project's text")
				}
			}
		})
	}
}

// The read-back is the last guard: what an import does to an alias that the
// plan did not say refuses the download, whatever the plan knows.
func TestReadBackRefusesAChangedAlias(t *testing.T) {
	withID := strings.Replace(aliasTag("a2", "B", ""), `AliasFor="B"`, `AliasFor="B" DataExchangeId="{X}"`, 1)
	c := aliasCase{ctl: ctlAB + aliasTag("a1", "A", ".5") + withID, other: aliasTag("q1", "B", ".5"), body: "A := a1 + a2;"}
	for name, tc := range map[string]struct{ old, new, says string }{
		"retargeted":                {`AliasFor="A"`, `AliasFor="B"`, "tag a1: its AliasFor changed (A → B)"},
		"its description":           {"<Description>\n<![CDATA[the a1]]>\n</Description>\n", "", "tag a1: its Description changed"},
		"its comments":              {"<Comments>\n<Comment Operand=\".5\">\n<![CDATA[by a1]]>\n</Comment>\n</Comments>\n", "", "tag a1: its Comments changed"},
		"its access":                {`AliasFor="A" ExternalAccess="Read/Write"`, `AliasFor="A" ExternalAccess="Read Only"`, "tag a1: its ExternalAccess changed"},
		"another program's comment": {"<Comments>\n<Comment Operand=\".5\">\n<![CDATA[by q1]]>\n</Comment>\n</Comments>\n", "", "tag Q.q1: its Comments changed"},
		"its id removed":            {` DataExchangeId="{X}"`, "", "tag a2: its DataExchangeId ({X}) is gone"},
		"its id changed":            {"{X}", "{Y}", "tag a2: its DataExchangeId changed ({X} → {Y})"},
		"an id it had not":          {`AliasFor="A"`, `AliasFor="A" DataExchangeId="{Z}"`, "tag a1: it has a DataExchangeId ({Z}) it did not have"},
		"access for OPC UA":         {`AliasFor="A"`, `AliasFor="A" OpcUaAccess="None"`, "tag a1: it has a OpcUaAccess (None) it did not have"},
		"gone":                      {aliasTag("q1", "B", ".5"), "", "tag Q.q1: gone"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, _, _, err := c.run(t, func(doc []byte) []byte {
				out := strings.Replace(string(doc), tc.old, tc.new, 1)
				if out == string(doc) {
					t.Errorf("no %q to change", tc.old)
				}
				return []byte(out)
			})
			if err == nil || !strings.Contains(err.Error(), tc.says) || called(f, "/download") != 0 {
				t.Errorf("err %v, %d download(s); want %q", err, called(f, "/download"), tc.says)
			}
		})
	}
}

// What Logix gives a new tag on import is taken as the plan's; anything else
// it does to one is not. The next plan of the project, which states no id, has
// nothing to send.
func TestDownloadTakesWhatLogixGivesANewTag(t *testing.T) {
	c := aliasCase{ctl: ctlAB, newCtl: aliasTag("n1", "A", "") + baseTag("n2", "DINT", "5"), body: "n2 := n1;"}
	f, rep, _, _, err := c.run(t, nil)
	if err != nil || !rep.Verified {
		t.Fatal(err)
	}
	for _, w := range []string{`AliasFor="A" ExternalAccess="Read/Write" OpcUaAccess="None" DataExchangeId="{n1}"`, `<Tag Name="n2" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write" OpcUaAccess="None"`} {
		if !strings.Contains(string(f.running), w) {
			t.Fatalf("the controller holds no %s", w)
		}
	}
	in := ontoIn(c.doc(true), ontoBase(t, string(f.running), c.doc(true)))
	in.Upload, in.Online = f.running, true
	p, err := PlanOnto(in)
	if err != nil || !p.Empty() || len(p.Refusals)+len(p.Differing)+len(p.NotSent) != 0 {
		t.Errorf("the next plan: %v, refusals %q, differing %v, not sent %v", err, p.Refusals, p.Differing, p.NotSent)
	}
	for name, tc := range map[string]struct{ old, new, says string }{
		"access for OPC UA": {`OpcUaAccess="None"`, `OpcUaAccess="Read Only"`, "tag n2: it has a OpcUaAccess (Read Only) it did not have"},
		"another attribute": {` DataExchangeId="{n1}"`, ` DataExchangeId="{n1}" CanForce="true"`, "tag n1: it has a CanForce (true) it did not have"},
		"an id on no alias": {`ExternalAccess="Read/Write" OpcUaAccess="None">` + "\n<Data", `ExternalAccess="Read/Write" OpcUaAccess="None" DataExchangeId="{x}">` + "\n<Data", "tag n2: it has a DataExchangeId ({x}) it did not have"},
		"an existing tag":   {`<Tag Name="A" TagType="Base"`, `<Tag Name="A" OpcUaAccess="None" TagType="Base"`, "tag A: it has a OpcUaAccess (None) it did not have"},
		"its target":        {`AliasFor="A"`, `AliasFor="B"`, "tag n1: its AliasFor changed (A → B)"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, _, _, err := c.run(t, func(doc []byte) []byte {
				out := strings.Replace(string(doc), tc.old, tc.new, 1)
				if out == string(doc) {
					t.Errorf("no %q to change", tc.old)
				}
				return []byte(out)
			})
			if err == nil || !strings.Contains(err.Error(), tc.says) || called(f, "/download") != 0 {
				t.Errorf("err %v; want %q", err, tc.says)
			}
		})
	}
	// An id the plan states is the project's to keep.
	c.newCtl = strings.Replace(c.newCtl, `AliasFor="A"`, `AliasFor="A" DataExchangeId="{mine}"`, 1)
	if f, _, _, _, err := c.run(t, func(doc []byte) []byte { return []byte(strings.Replace(string(doc), "{mine}", "{other}", 1)) }); err == nil || !strings.Contains(err.Error(), "its DataExchangeId changed ({mine} → {other})") || called(f, "/download") != 0 {
		t.Errorf("another id than the plan's: %v", err)
	}
}

// An alias of itself ends.
func TestAliasMapOfACycle(t *testing.T) {
	m := &aliasMap{tags: map[string]*l5x.Tag{"/a": {Name: "a", TagType: "Alias", AliasFor: "b"}, "/b": {Name: "b", TagType: "Alias", AliasFor: "a.1"}}, names: []string{"/a", "/b"}, types: newTypeRes()}
	if keys, _ := m.chain("/a"); !slices.Equal(keys, []string{"/b", "/a"}) {
		t.Errorf("chain %v", keys)
	}
	if _, why := m.context("P/R", "P", []string{"/a"}); len(why) != 1 || !strings.Contains(why[0], "alias of itself") {
		t.Errorf("%q", why)
	}
}
