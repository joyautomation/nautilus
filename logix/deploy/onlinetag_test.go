package deploy

import (
	"errors"
	"strings"
	"testing"
)

const madePartial = `<RSLogix5000Content><Controller Name="C">
<Tags Use="Context">
<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs Use="Context"><Program Use="Context" Name="Line">
<Tags Use="Context">
<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Old" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
</Program></Programs></Controller></RSLogix5000Content>`

const madeExtra = `<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="500"/>
</Data>
</Tag>`

// The tag the plan makes goes into the partial whole, in its program and
// nowhere else; a tag the plan makes and the partial lacks, or data on any
// other tag, sends nothing.
func TestSpliceMade(t *testing.T) {
	got, err := spliceMade([]byte(madePartial), map[string][]byte{"line/extra": []byte(madeExtra)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `<Program Use="Context" Name="Line">
<Tags Use="Context">
`+madeExtra+"\n<Tag Name=\"Old\"") || strings.Count(string(got), "<Data ") != 1 {
		t.Errorf("the program's Extra is not the plan's element:\n%s", got)
	}
	if _, err := spliceMade([]byte(madePartial), map[string][]byte{"line/other": []byte(madeExtra)}); err == nil || !strings.Contains(err.Error(), "the plan makes tag line.other, and the online edit does not name it") {
		t.Errorf("a made tag the partial lacks: %v", err)
	}
	// An element that carries another tag along is refused by that tag's name.
	two := madeExtra + "\n" + strings.Replace(madeExtra, `Name="Extra"`, `Name="Old"`, 1)
	var de *OnlineDataError
	if _, err := spliceMade([]byte(madePartial), map[string][]byte{"line/extra": []byte(two)}); !errors.As(err, &de) || strings.Join(de.Tags, ",") != "Old" {
		t.Errorf("data on a tag the plan does not make: %v", err)
	}
}

// madeDoc is ontoUp with program P holding tag el and running routine body
// (an ST line, or a rung when it ends in ";" and starts with an instruction
// of ladder).
func madeDoc(el, rung, st string) []byte {
	routine := `<Routine Name="Main" Type="ST">` + "\n<STContent>\n<Line Number=\"0\">\n<![CDATA[" + st + "]]>\n</Line>\n</STContent>\n</Routine>"
	if rung != "" {
		routine = `<Routine Name="Main" Type="RLL">` + "\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[" + rung + "]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>"
	}
	return []byte(strings.NewReplacer("<Tags/>\n<Routines>", "<Tags>\n"+el+"\n</Tags>\n<Routines>",
		ontoUp[strings.Index(ontoUp, `<Routine Name`):strings.Index(ontoUp, "</Routines>")], routine+"\n").Replace(ontoUp))
}

func dintTag(name, v string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">` + "\n" +
		`<Data Format="Decorated">` + "\n" + `<DataValue DataType="DINT" Radix="Decimal" Value="` + v + `"/>` + "\n</Data>\n</Tag>"
}

func madeTimer(name, pre, acc string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">` + "\n" +
		`<Data Format="Decorated">` + "\n" + `<Structure DataType="TIMER">` + "\n" +
		`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="` + pre + `"/>` + "\n" +
		`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="` + acc + `"/>` + "\n" +
		`<DataValueMember Name="DN" DataType="BOOL" Value="0"/>` + "\n</Structure>\n</Data>\n</Tag>"
}

// What the controller reads of a tag the edit made, after it: one no logic
// writes holds what was sent, or the edit is in doubt; one a routine writes
// is said and not compared, but for a preset no logic writes.
func TestMadeValues(t *testing.T) {
	for name, c := range map[string]struct {
		tag, sent, read, rung, st string
		said, bad                 string
	}{
		"held":                {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("NewD", "500"), st: "B := NewD;", said: "tag P.NewD, made by this edit, holds 500, as sent"},
		"moved":               {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("NewD", "0"), st: "B := NewD;", bad: "tag P.NewD, made by this edit, does not hold what was sent, and no routine writes it: 500 → 0"},
		"written":             {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("NewD", "3"), st: "NewD := 3;", said: "tag P.NewD, made by this edit: sent 500, reads 3; not compared, routine P/Main writes it"},
		"a timer that runs":   {tag: "P.NewT", sent: madeTimer("NewT", "60000", "0"), read: madeTimer("NewT", "60000", "77"), rung: "TON(NewT,?,?);", said: "tag P.NewT, made by this edit: sent PRE 60000, reads ACC 77, PRE 60000; not compared, routine P/Main writes it"},
		"a preset dropped":    {tag: "P.NewT", sent: madeTimer("NewT", "60000", "0"), read: madeTimer("NewT", "0", "77"), rung: "TON(NewT,?,?);", said: "tag P.NewT, made by this edit: sent PRE 60000, reads ACC 77; not compared, routine P/Main writes it", bad: "tag P.NewT, made by this edit: PRE 60000 → 0 (sent → read), and no logic writes its preset"},
		"a preset written":    {tag: "P.NewT", sent: madeTimer("NewT", "60000", "0"), read: madeTimer("NewT", "5", "0"), st: "NewT.PRE := 5; TONR(NewT);", said: "tag P.NewT, made by this edit: sent PRE 60000, reads PRE 5; not compared, routine P/Main writes it"},
		"gone after the edit": {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("Other", "500"), st: "B := NewD;", bad: "tag P.NewD, made by this edit: naut reads no value of it in what was sent or in what the controller holds"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &OntoPlan{Tags: []OntoItem{{Name: c.tag}}}
			said, bad, err := p.madeValues(madeDoc(c.sent, c.rung, c.st), madeDoc(c.read, c.rung, c.st))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(said, "|") != c.said || strings.Join(bad, "|") != c.bad {
				t.Errorf("said %q, bad %q\nwant %q, %q", said, bad, c.said, c.bad)
			}
		})
	}
}
