package deploy

import (
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

// hidingDoc is a controller's project, or the render of one program file of
// it, with tag FlowAlm at the controller: program P with its own tags and the
// routines given ("" leaves one out).
func hidingDoc(ptags, main, side string) string {
	var routines string
	for _, r := range [][2]string{{"Main", main}, {"Side", side}} {
		if r[1] != "" {
			routines += `<Routine Name="` + r[0] + `" Type="ST">` + "\n<STContent>\n" + `<Line Number="0">` + "\n<![CDATA[" + r[1] + "]]>\n</Line>\n</STContent>\n</Routine>\n"
		}
	}
	return strings.NewReplacer("<Tags/>\n<Programs>", "<Tags>\n"+baseTag("FlowAlm", "DINT", "1")+baseTag("B", "DINT", "1")+"</Tags>\n<Programs>",
		"<Tags/>\n<Routines>", "<Tags>\n"+ptags+"</Tags>\n<Routines>",
		ontoUp[strings.Index(ontoUp, `<Routine Name`):strings.Index(ontoUp, "</Routines>")], routines).Replace(ontoUp)
}

// A program's tag hides the controller's of its name, in Logix. So a new one
// goes only when nothing else of the program means the controller's: not an
// alias of it, and not a routine, sent or left as it is, whose file does not
// declare the name itself.
func TestPlanOntoRefusesATagThatHidesTheControllers(t *testing.T) {
	flow := baseTag("FlowAlm", "DINT", "0")
	const says = "new tag P.FlowAlm has the name of the controller's tag FlowAlm, and in program P these mean the controller's: "
	for name, c := range map[string]struct {
		ptags, upMain, upSide string // the controller's program
		mainTags, main        string // the file of Main: its own tags, its text
		sideTags, side        string
		had                   bool   // Side is as it was at the import, and the controller's moved since
		noCtl                 bool   // the controller has no FlowAlm, and the project's files have one
		who                   string // "" when the plan adds the tag
	}{
		"nobody else names it":                {upMain: "B := 1;", upSide: "B := 2;", mainTags: flow, main: "FlowAlm := 1;", side: "B := 2;"},
		"both files declare it":               {upMain: "B := 1;", upSide: "FlowAlm := 2;", mainTags: flow, main: "FlowAlm := 1;", sideTags: flow, side: "FlowAlm := 2;"},
		"in a comment":                        {upMain: "B := 1;", upSide: "B := 2; // FlowAlm", mainTags: flow, main: "FlowAlm := 1;", side: "B := 2; // FlowAlm"},
		"a routine that stays":                {upMain: "B := 1;", upSide: "FlowAlm := 2;", mainTags: flow, main: "FlowAlm := 1;", side: "FlowAlm := 2;", who: "routine P/Side"},
		"a routine that goes too":             {upMain: "B := 1;", upSide: "B := 2;", mainTags: flow, main: "FlowAlm := 1;", side: "B := FlowAlm;", who: "routine P/Side"},
		"a routine that stops naming it":      {upMain: "B := 1;", upSide: "FlowAlm := 2;", mainTags: flow, main: "FlowAlm := 1;", side: "B := 2;"},
		"in another case":                     {upMain: "B := 1;", upSide: "FLOWALM := 2;", mainTags: strings.Replace(flow, "FlowAlm", "flowalm", 1), main: "flowalm := 1;", side: "FLOWALM := 2;", who: "routine P/Side"},
		"declared, and no routine goes":       {upMain: "B := 1;", upSide: "FlowAlm := 2;", mainTags: flow, main: "B := 1;", side: "FlowAlm := 2;", who: "routine P/Side"},
		"a routine the project does not have": {upMain: "B := 1;", upSide: "FlowAlm := 2;", mainTags: flow, main: "FlowAlm := 1;", who: "routine P/Side"},
		"one the controller changed since":    {upMain: "B := 1;", upSide: "FlowAlm := 3;", mainTags: flow, main: "FlowAlm := 1;", sideTags: flow, side: "FlowAlm := 2;", had: true, who: "routine P/Side"},
		"a new routine":                       {upMain: "B := 1;", mainTags: flow, main: "FlowAlm := 1;", side: "B := FlowAlm;", who: "routine P/Side"},
		"a new tag of the controller's too":   {noCtl: true, upMain: "B := 1;", upSide: "B := 2;", mainTags: flow, main: "FlowAlm := 1;", side: "B := FlowAlm;", who: "routine P/Side"},
		"an alias":                            {ptags: aliasTag("p1", "flowalm.3", ""), upMain: "B := 1;", upSide: "B := 2;", mainTags: flow, main: "FlowAlm := 1;", side: "B := 2;", who: "alias tag P.p1 (for flowalm.3)"},
		"an alias and a routine": {ptags: aliasTag("p1", "FlowAlm", ".5"), upMain: "B := 1;", upSide: "FlowAlm := 2;", mainTags: flow, main: "FlowAlm := p1;", side: "FlowAlm := 2;",
			who: "alias tag P.p1 (for FlowAlm), routine P/Side"},
	} {
		t.Run(name, func(t *testing.T) {
			up := hidingDoc(c.ptags, c.upMain, c.upSide)
			if c.noCtl {
				up = strings.Replace(up, baseTag("FlowAlm", "DINT", "1"), "", 1)
			}
			in := OntoInput{Upload: []byte(up), Base: NewBase()}
			in.Pieces = append(in.Pieces, diff.Piece{XML: []byte(hidingDoc(c.mainTags, c.main, ""))})
			if c.side != "" {
				in.Pieces = append(in.Pieces, diff.Piece{XML: []byte(hidingDoc(c.sideTags, "", c.side))})
			}
			// At the import both sides held the controller's text.
			then := up
			if c.had {
				then = hidingDoc(c.ptags, c.upMain, c.side)
			}
			sums, err := diff.Fingerprints([]byte(then))
			if err != nil {
				t.Fatal(err)
			}
			in.Base.Had = &BaseNames{}
			for _, r := range []string{"P/Main", "P/Side"} {
				s := sums[strings.ToLower(r)].Sum
				if s == "" {
					continue
				}
				in.Base.Routines[r] = BaseRoutine{Controller: s, Project: s}
			}
			p, err := PlanOnto(in)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(p.Tags, func(it OntoItem) bool { return strings.EqualFold(it.Name, "P.FlowAlm") }) {
				t.Fatalf("the plan adds no FlowAlm: %v", p.Tags)
			}
			var want []string
			if c.who != "" {
				want = []string{says + c.who + ". Logix looks in the program first, so they could come to mean the new tag; give the new tag another name"}
				if name == "in another case" {
					want[0] = strings.Replace(want[0], "P.FlowAlm", "P.flowalm", 1)
				}
			}
			if !slices.Equal(p.Refusals, want) {
				t.Errorf("refusals\n%q\nwant\n%q", p.Refusals, want)
			}
		})
	}
}

// An online edit that makes a program tag of a controller tag's name says no
// also to what checkHiding cannot read in the program, and to the routine it
// sends having read the controller's tag until now.
func TestPlanOntoOnlineRefusesATagThatHides(t *testing.T) {
	flow := baseTag("FlowAlm", "DINT", "0")
	const says = "new tag P.FlowAlm has the name of the controller's tag FlowAlm, and in program P these mean the controller's: "
	const sent = "routine P/Main reads the controller's tag FlowAlm on the controller now, and this edit makes program tag P.FlowAlm: once it goes, the routine reads the new tag instead. Give the new tag another name, or download"
	msg := `<Tag Name="M1" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write">` + "\n" +
		`<Data Format="Message"><MessageParameters MessageType="CIP Data Table Read" RemoteElement="Src" LocalElement="flowalm[0]"/></Data>` + "\n</Tag>\n"
	for name, c := range map[string]struct {
		ptags, upMain, extra string // the controller's program
		side                 string // routine Side, alike on both sides, its file declaring FlowAlm
		want                 string
	}{
		"one not sent, declares it": {upMain: "B := 1;", side: "B := FlowAlm;", want: says + "routine P/Side"},
		"nobody else names it":      {upMain: "B := 1;"},
		"the routine read it":       {upMain: "B := FlowAlm;", want: sent},
		"the routine read it, ci":   {upMain: "B := FLOWALM;", want: sent},
		"in a comment":              {upMain: "B := 1; (* FlowAlm *)"},
		"a source-protected one":    {upMain: "B := 1;", extra: `<EncodedData EncodedType="Routine" Name="Enc" Type="RLL">AAAA</EncodedData>` + "\n", want: says + "routine P/Enc (source-protected: naut cannot read what it names)"},
		"an SFC":                    {upMain: "B := 1;", extra: `<Routine Name="Seq" Type="SFC">` + "\n<SFCContent/>\n</Routine>\n", want: says + "routine P/Seq (SFC: naut cannot read what it names)"},
		"a MESSAGE":                 {ptags: msg, upMain: "B := 1;", want: says + "MESSAGE tag P.M1 (its LocalElement)"},
		"a MESSAGE of another tag":  {ptags: strings.Replace(msg, "flowalm[0]", "B", 1), upMain: "B := 1;"},
	} {
		t.Run(name, func(t *testing.T) {
			up := strings.Replace(hidingDoc(c.ptags, c.upMain, c.side), "</Routines>", c.extra+"</Routines>", 1)
			in := OntoInput{Upload: []byte(up), Base: NewBase(), Only: "P/Main", Online: true, OnlineNew: map[string]bool{"DINT/ST": true}}
			in.Pieces = []diff.Piece{{XML: []byte(hidingDoc(c.ptags+flow, "FlowAlm := 5;", ""))}}
			if c.side != "" {
				in.Pieces = append(in.Pieces, diff.Piece{XML: []byte(hidingDoc(flow, "", c.side))})
			}
			sums, err := diff.Fingerprints([]byte(up))
			if err != nil {
				t.Fatal(err)
			}
			in.Base.Had = &BaseNames{}
			for _, r := range []string{"P/Main", "P/Side"} {
				if s := sums[strings.ToLower(r)].Sum; s != "" {
					in.Base.Routines[r] = BaseRoutine{Controller: s, Project: s}
				}
			}
			p, err := PlanOnto(in)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Replace) != 1 || !slices.ContainsFunc(p.Tags, func(it OntoItem) bool { return strings.EqualFold(it.Name, "P.FlowAlm") }) {
				t.Fatalf("the plan sends %v and makes %v; not sent: %v; refused: %q", p.Replace, p.Tags, p.NotSent, p.Refusals)
			}
			var want []string
			if c.want == sent {
				want = []string{sent}
			} else if c.want != "" {
				want = []string{c.want + ". Logix looks in the program first, so they could come to mean the new tag; give the new tag another name, or download"}
			}
			if !slices.Equal(p.Refusals, want) {
				t.Errorf("refusals\n%q\nwant\n%q", p.Refusals, want)
			}
		})
	}
}
