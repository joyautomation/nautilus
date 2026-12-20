package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// program is a second program, Other, with the tags and rungs given.
func program(tags string, rungs ...string) string {
	var b strings.Builder
	b.WriteString(`<Program Name="Other" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false"><Tags>` + tags + `</Tags><Routines><Routine Name="MainRoutine" Type="RLL"><RLLContent>`)
	for i, r := range rungs {
		fmt.Fprintf(&b, `<Rung Number="%d" Type="N"><Text><![CDATA[%s]]></Text></Rung>`, i, r)
	}
	b.WriteString("</RLLContent></Routine></Routines></Program>")
	return b.String()
}

func boolTag(name string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="BOOL" ExternalAccess="Read/Write"/>`
}

func aliasTag(name, target string) string {
	return `<Tag Name="` + name + `" TagType="Alias" AliasFor="` + target + `" ExternalAccess="Read/Write"/>`
}

// onsDoc is a Main program whose rung 0 is ons, and what else names its
// storage bit.
type onsDoc struct {
	ons      string
	rungs    []string // after it, in the same routine
	ctrl     string   // more controller tags
	own      string   // Main's own tags
	routines string   // Main's other routines
	programs string
}

func (d onsDoc) String() string {
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "x:BOOL", "y:BOOL", "i:DINT", "n:DINT", "st:BOOL", "flags:DINT", "words:DINT[4]", "bits:BOOL[32]"}
	doc := string(miniL5X(tags, append([]string{d.ons}, d.rungs...)...))
	doc = strings.Replace(doc, "</Tags>", d.ctrl+"</Tags>", 1)
	doc = strings.Replace(doc, "<Tags/>\n<Routines>", "<Tags>"+d.own+"</Tags>\n<Routines>", 1)
	doc = strings.Replace(doc, "</Routines>", d.routines+"</Routines>", 1)
	return strings.Replace(doc, "</Programs>", d.programs+"</Programs>", 1)
}

// keptONS is the note of rung 0 of Main kept as its Logix text for its
// one-shot, or "" when the rung was lowered.
func keptONS(t *testing.T, doc string) string {
	t.Helper()
	for _, n := range mustImport(t, []byte(doc)).Notes {
		if n.Rung == 0 && strings.HasPrefix(n.Owner, "Main/MainRoutine") && n.Reason == "ONS" {
			if !n.Kept {
				t.Errorf("rung 0 is a comment, not kept: %s", n)
			}
			return n.Why
		}
	}
	return ""
}

// encRoutine and encProgram are the export's source-protected routine of
// Main and program, as an export is assumed to have them.
const (
	encRoutine = `<EncodedData EncodedType="Routine" Name="Hid" Type="RLL" EncryptionConfig="1">AAAA</EncodedData>`
	encProgram = `<EncodedData EncodedType="Program" Name="Prot" EncryptionConfig="1">AAAA</EncodedData>`
)

func rllOther(rung string) string { return strings.Replace(otherRLL, "%s", rung, 1) }

// An ONS whose storage bit anything else names keeps its Logix text, and
// the reason says what names it: every nautilus form of an ONS drops the
// bit, so a reader would follow a tag nothing writes and a writer would no
// longer hold the one-shot off.
func TestONSSharedStorageKeepsItsText(t *testing.T) {
	const ons = "XIC(a)ONS(st)OTE(x);"
	st := `<Routine Name="Other" Type="ST"><STContent><Line Number="0"><![CDATA[b := st;]]></Line></STContent></Routine>`
	message := `<Tag Name="Msg" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write"><Data Format="Message"><MessageParameters MessageType="CIP Data Table Read" RemoteElement="Far" RequestedLength="1" ConnectedFlag="2" ConnectionPath="1, 0" CommTypeCode="0" LocalIndex="0" LocalElement="flags"/></Data></Tag>`
	for _, c := range []struct {
		name string
		doc  onsDoc
		why  string
	}{
		{"a contact in this routine", onsDoc{ons: ons, rungs: []string{"XIC(st)OTE(y);"}}, "XIC on rung 1"},
		{"a contact on its own rung", onsDoc{ons: "XIC(a)ONS(st)XIO(st)OTE(x);"}, "XIO on rung 0"},
		{"a coil", onsDoc{ons: ons, rungs: []string{"XIC(b)OTU(st);"}}, "OTU on rung 1"},
		{"a second one-shot", onsDoc{ons: ons, rungs: []string{"XIC(b)ONS(st)OTE(y);"}}, "ONS on rung 1"},
		{"another spelling", onsDoc{ons: ons, rungs: []string{"XIC(ST)OTE(y);"}}, "XIC on rung 1"},
		{"another routine's contact", onsDoc{ons: ons, routines: rllOther("XIC(st)OTE(y);")}, "XIC on rung 0 of routine Other"},
		{"an ST routine", onsDoc{ons: ons, routines: st}, "routine Other (ST)"},
		{"another program", onsDoc{ons: ons, programs: program("", "XIC(st)OTE(y);")}, "routine MainRoutine in program Other"},
		{"another program, as a parameter", onsDoc{ons: "XIC(a)ONS(own)OTE(x);", own: boolTag("own"), programs: program("", `XIC(\Main.own)OTE(y);`)}, "in program Other"},
		{"an alias of the bit", onsDoc{ons: ons, ctrl: aliasTag("stA", "st"), rungs: []string{"XIC(stA)OTE(y);"}}, "XIC on rung 1"},
		{"the bit is an alias", onsDoc{ons: "XIC(a)ONS(stA)OTE(x);", ctrl: aliasTag("stA", "st"), rungs: []string{"XIC(st)OTE(y);"}}, "XIC on rung 1"},
		{"another program's own alias", onsDoc{ons: ons, programs: program(aliasTag("far", "st"), "XIC(far)OTE(y);")}, "in program Other"},
		{"a MOVE to its word", onsDoc{ons: "XIC(a)ONS(flags.3)OTE(x);", rungs: []string{"MOVE(0,flags);"}}, "MOVE on rung 1"},
		{"a CLR of its word", onsDoc{ons: "XIC(a)ONS(words[1].3)OTE(x);", rungs: []string{"XIC(b)CLR(words[1]);"}}, "CLR on rung 1"},
		{"a COP from another element", onsDoc{ons: "XIC(a)ONS(words[1].3)OTE(x);", rungs: []string{"COP(n,words[0],4);"}}, "COP on rung 1"},
		{"a variable index into its array", onsDoc{ons: "XIC(a)ONS(words[1].3)OTE(x);", rungs: []string{"XIC(b)CLR(words[i]);"}}, "CLR on rung 1"},
		{"a variable index into its bits", onsDoc{ons: "XIC(a)ONS(bits[1])OTE(x);", rungs: []string{"XIC(bits[i])OTE(y);"}}, "XIC on rung 1"},
		{"an indirect bit of its word", onsDoc{ons: "XIC(a)ONS(flags.3)OTE(x);", rungs: []string{"XIC(flags.[i])OTE(y);"}}, "XIC on rung 1"},
		{"an index that reads its word", onsDoc{ons: "XIC(a)ONS(words[1].3)OTE(x);", rungs: []string{"CLR(words[words[1]]);"}}, "CLR on rung 1"},
		{"its own index", onsDoc{ons: "XIC(a)ONS(words[i].3)OTE(x);"}, "variable index"},
		{"an expression", onsDoc{ons: "XIC(a)ONS(flags.3)OTE(x);", rungs: []string{"CPT(n,flags+1);"}}, "CPT on rung 1"},
		{"a message", onsDoc{ons: "XIC(a)ONS(flags.3)OTE(x);", ctrl: message}, "the message Msg"},
		// nothing but Logix reads a source-protected routine: it may name it
		{"a source-protected routine of the program", onsDoc{ons: ons, routines: encRoutine}, "source-protected routine Main/Hid, which may name it"},
		{"a source-protected routine of the program, its own tag", onsDoc{ons: ons, own: boolTag("st"), routines: encRoutine}, "source-protected routine Main/Hid, which may name it"},
		{"a source-protected program, a controller tag", onsDoc{ons: ons, programs: encProgram}, "source-protected program Prot, which may name it"},
		{"an alias of an output point", onsDoc{ons: "XIC(a)ONS(lampOut)OTE(x);", ctrl: aliasTag("lampOut", "Local:1:O.Data.0")}, "an I/O point"},
	} {
		t.Run(c.name, func(t *testing.T) {
			why := keptONS(t, c.doc.String())
			if !strings.Contains(why, c.why) {
				t.Errorf("kept for %q, want %q:\n%s", why, c.why, importAll(t, c.doc.String()))
			}
		})
	}
}

// A storage bit that is the one-shot's alone is still folded into the edge,
// though other bits, members or elements of its tag are in use, or another
// program has a tag of its own by that name.
func TestONSOwnStorageStillFolds(t *testing.T) {
	for _, c := range []struct {
		name string
		doc  onsDoc
	}{
		{"nothing else", onsDoc{ons: "XIC(a)ONS(st)OTE(x);"}},
		{"another bit of its word", onsDoc{ons: "XIC(a)ONS(flags.0)OTE(x);", rungs: []string{"XIC(b)ONS(flags.1)OTE(y);"}}},
		{"another element", onsDoc{ons: "XIC(a)ONS(bits[0])OTE(x);", rungs: []string{"XIC(b)ONS(bits[1])OTE(y);"}}},
		{"another element's bit", onsDoc{ons: "XIC(a)ONS(words[0].3)OTE(x);", rungs: []string{"XIC(b)ONS(words[1].3)OTE(y);", "MOVE(1,words[2]);"}}},
		{"a longer name", onsDoc{ons: "XIC(a)ONS(st)OTE(x);", ctrl: boolTag("st2"), rungs: []string{"XIC(st2)OTE(y);"}}},
		{"another program's own tag", onsDoc{ons: "XIC(a)ONS(st)OTE(x);", programs: program(boolTag("st"), "XIC(st)OTE(y);")}},
		{"a program tag, another program's controller tag", onsDoc{ons: "XIC(a)ONS(st)OTE(x);", own: boolTag("st"), programs: program("", "XIC(st)OTE(y);")}},
		// a protected routine names what its own program and the controller
		// have: not another program's tag, and not a program tag a protected
		// program has no way to name
		{"a program tag, another program's protected routine", onsDoc{ons: "XIC(a)ONS(st)OTE(x);", own: boolTag("st"), programs: strings.Replace(program("", "XIC(b)OTE(y);"), "</Routines>", encRoutine+"</Routines>", 1)}},
		{"a program tag, a protected program", onsDoc{ons: "XIC(a)ONS(st)OTE(x);", own: boolTag("st"), programs: encProgram}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if why := keptONS(t, c.doc.String()); why != "" {
				t.Errorf("kept: %s", why)
			}
			if src := importAll(t, c.doc.String()); !strings.Contains(src, "+a ( x )") {
				t.Errorf("want the edge +a:\n%s", src)
			}
		})
	}
}

// Every place an ONS is lowered, folded or dropped asks first, and the
// rung goes back to Logix as it came, with the one that reads its bit.
func TestONSSharedStorageInEveryShape(t *testing.T) {
	for _, c := range []struct{ name, ons string }{
		{"one contact", "XIC(a)ONS(st)OTE(x);"},
		{"a falling edge", "XIO(a)ONS(st)OTE(x);"},
		{"a condition and one coil", "XIC(a)XIC(b)ONS(st)OTE(x);"},
		{"a condition and more", "XIC(a)XIC(b)ONS(st)MOVE(1,n);"},
		{"after a coil", "XIC(a)OTE(x)XIC(b)ONS(st)OTE(c);"},
		{"a branch leg", "[XIC(a)ONS(st) ,XIC(b) ]OTE(x);"},
		{"a later branch leg", "XIC(c)[XIC(a)ONS(st) ,XIC(b) ]OTE(x);"},
		{"a nested branch", "XIC(c)[XIC(a)[XIC(b)ONS(st) ,XIC(x) ] ,XIC(b) ]OTE(x);"},
		{"a leg that drives nothing", "XIC(a)[XIC(b) OTE(x) ,XIC(b) ONS(st) ];"},
	} {
		t.Run(c.name, func(t *testing.T) {
			reader := "XIC(st)OTE(y);"
			doc := onsDoc{ons: c.ons, rungs: []string{reader}}.String()
			if why := keptONS(t, doc); !strings.Contains(why, "also named by XIC on rung 1") {
				t.Fatalf("kept for %q:\n%s", why, importAll(t, doc))
			}
			p := mustImport(t, []byte(doc))
			out, diags, err := writer.Write(string(p.Files["Main.ld"]), writer.Options{Controller: "Mini", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v", err, diags)
			}
			for _, r := range []string{c.ons, reader} {
				if !strings.Contains(string(out), "<![CDATA["+r+"]]>") {
					t.Errorf("written back without %s:\n%s", r, writtenRungs(string(out)))
				}
			}
		})
	}
}

// A shared ONS on a rung the pre-pass would fold away keeps the rung whole:
// an Add-On Instruction call's enable helper.
func TestONSSharedStorageInAnEnableHelper(t *testing.T) {
	doc := strings.Replace(strings.Replace(pulserAOI, "@OSR@", "XIC(Go)OTE(Q);", 1), "@PRESCAN@", "", 1)
	rung := `<Rung Number="0" Type="N"><Text><![CDATA[Pulser(P1,0,0,0,0);]]></Text></Rung>`
	tags := boolTag("a") + boolTag("y") + boolTag("os1") + boolTag("en_r1_P1")
	for _, c := range []struct {
		name, reader string
		kept         bool
	}{{"alone", "XIC(a)OTE(y);", false}, {"shared", "XIC(os1)OTE(y);", true}} {
		t.Run(c.name, func(t *testing.T) {
			d := strings.Replace(doc, rung, `<Rung Number="0" Type="N"><Text><![CDATA[XIC(a)ONS(os1)OTE(en_r1_P1);]]></Text></Rung>`+
				`<Rung Number="1" Type="N"><Text><![CDATA[Pulser(P1,en_r1_P1,0,0,0);]]></Text></Rung>`+
				`<Rung Number="2" Type="N"><Text><![CDATA[`+c.reader+`]]></Text></Rung>`, 1)
			d = strings.Replace(d, `<Tag Name="P1"`, tags+`<Tag Name="P1"`, 1)
			why := keptONS(t, d)
			if (why != "") != c.kept {
				t.Errorf("kept for %q, want kept %v:\n%s", why, c.kept, importAll(t, d))
			}
		})
	}
}

// In an Add-On Instruction the storage bit is a local: a parameter every
// caller can write, one an Alias parameter shows, and one another of its
// routines names keep the rung's text.
func TestONSStorageInAnAOI(t *testing.T) {
	prescan := `<Routine Name="Prescan" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(st)OTE(Q);]]></Text></Rung></RLLContent></Routine>`
	for _, c := range []struct {
		name, ons, prescan, why string
	}{
		{"a local", "XIC(Go)ONS(st)OTE(Q);", "", ""},
		{"an input parameter", "XIC(Go)ONS(StP)OTE(Q);", "", "the parameter StP"},
		{"a local an alias parameter names", "XIC(Go)ONS(stA)OTE(Q);", "", "the parameter StOut"},
		{"a local the Prescan routine reads", "XIC(Go)ONS(st)OTE(Q);", prescan, "routine Prescan"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := importAll(t, strings.Replace(strings.Replace(pulserAOI, "@OSR@", c.ons, 1), "@PRESCAN@", c.prescan, 1))
			verbatim := strings.Contains(src, "@logix verbatim text: '"+c.ons+"'")
			if verbatim != (c.why != "") || !strings.Contains(src, c.why) {
				t.Errorf("kept %v, want reason %q:\n%s", verbatim, c.why, src)
			}
		})
	}
}

// An instance given the bit, or the word it sits in, may write it.
func TestONSStorageAnAOIArgument(t *testing.T) {
	doc := strings.Replace(strings.Replace(pulserAOI, "@OSR@", "XIC(Go)OTE(Q);", 1), "@PRESCAN@", "", 1)
	doc = strings.Replace(doc, `<Rung Number="0" Type="N"><Text><![CDATA[Pulser(P1,0,0,0,0);]]></Text></Rung>`,
		`<Rung Number="0" Type="N"><Text><![CDATA[XIC(a)ONS(os1)OTE(y);]]></Text></Rung><Rung Number="1" Type="N"><Text><![CDATA[Pulser(P1,0,0,os1,0);]]></Text></Rung>`, 1)
	doc = strings.Replace(doc, `<Tag Name="P1"`, boolTag("a")+boolTag("y")+boolTag("os1")+`<Tag Name="P1"`, 1)
	if why := keptONS(t, doc); !strings.Contains(why, "PULSER on rung 1") {
		t.Errorf("kept for %q:\n%s", why, importAll(t, doc))
	}
}

// The bit is this program's own alias of a controller tag another program
// reads. nautilus has no program-scoped alias, so the rung is a comment.
func TestONSStorageAProgramAliasOfASharedTag(t *testing.T) {
	doc := onsDoc{ons: "XIC(a)ONS(mine)OTE(x);", own: aliasTag("mine", "st"), programs: program("", "XIC(st)OTE(y);")}.String()
	if s := fmt.Sprint(mustImport(t, []byte(doc)).Notes); !strings.Contains(s, "its storage bit mine is also named by XIC on rung 0 of routine MainRoutine in program Other") {
		t.Errorf("notes: %s", s)
	}
}

// The same holes in OSR's check: an indirect bit, a file instruction on
// another element, another program's alias and \Program.Tag may each write
// the storage bit.
func TestOSRStorageReachedSidewaysKeepsItsText(t *testing.T) {
	for _, c := range []struct {
		name string
		doc  onsDoc
	}{
		{"an indirect bit", onsDoc{ons: "XIC(a)OSR(flags.3,x);", rungs: []string{"XIC(b)OTE(flags.[i]);"}}},
		{"a COP from another element", onsDoc{ons: "XIC(a)OSR(words[1].3,x);", rungs: []string{"COP(n,words[0],4);"}}},
		{"another program's own alias", onsDoc{ons: "XIC(a)OSR(st,x);", programs: program(aliasTag("far", "st"), "XIC(b)OTU(far);")}},
		{"another program's parameter write", onsDoc{ons: "XIC(a)OSR(own,x);", own: boolTag("own"), programs: program("", `XIC(b)OTU(\Main.own);`)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := importAll(t, c.doc.String())
			if !strings.Contains(src, "reason: 'OSR: its storage bit") {
				t.Errorf("want the one-shot kept as its Logix text:\n%s", src)
			}
		})
	}
}

// The four ways a storage bit is named that no other test reaches: an
// index that reads the one-shot's own tag where the element is settled
// apart, pending FBD test edits, another program's parameter as the
// storage itself, and a MESSAGE tag of another program.
func TestONSSharedStorageLessTravelledNames(t *testing.T) {
	fbd := func(orig, edit string) string {
		sheet := func(kind, op string) string {
			return `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape" OnlineEditType="` + kind + `"><Sheet Number="1"><IRef ID="0" X="40" Y="40" Operand="` + op + `" HideDesc="false"/><ORef ID="1" X="140" Y="40" Operand="Lamp" HideDesc="false"/><Wire FromID="0" ToID="1"/></Sheet></FBDContent>`
		}
		return `<Routine Name="Pending" Type="FBD">` + sheet("Original", orig) + sheet("TestEdits", edit) + `</Routine>`
	}
	// Other's MESSAGE tag reads the bit's word, a program-scoped tag.
	message := `<Tag Name="Msg" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write"><Data Format="Message"><MessageParameters MessageType="CIP Data Table Read" RemoteElement="Far" RequestedLength="1" ConnectedFlag="2" ConnectionPath="1, 0" CommTypeCode="0" LocalIndex="0" LocalElement="flags"/></Data></Tag>`
	for _, c := range []struct {
		name string
		doc  onsDoc
		why  string
	}{
		{"an index that reads an alias of its tag", onsDoc{ons: "XIC(a)ONS(grid[1,1].3)OTE(x);", ctrl: `<Tag Name="grid" TagType="Base" DataType="DINT" Dimensions="4,4" ExternalAccess="Read/Write"/>` + aliasTag("g11", "grid[1,1]"), rungs: []string{"XIC(b)OTE(grid[2,g11].0);"}}, "OTE on rung 1"},
		{"pending FBD test edits", onsDoc{ons: "XIC(a)ONS(st)OTE(x);", routines: fbd("Other", "st")}, "the pending edits of routine Pending (FBD)"},
		{"a message of another program", onsDoc{ons: "XIC(a)ONS(flags.3)OTE(x);", programs: program(message, "XIC(b)OTE(y);")}, "the message Msg"},
	} {
		t.Run(c.name, func(t *testing.T) {
			why := keptONS(t, c.doc.String())
			if !strings.Contains(why, c.why) {
				t.Errorf("kept for %q, want %q:\n%s", why, c.why, importAll(t, c.doc.String()))
			}
		})
	}
}

// A storage bit written as another program's parameter is refused for
// what it is, whether or not the Logix text can then be kept.
func TestONSStorageIsAnotherProgramsParameter(t *testing.T) {
	doc := onsDoc{ons: `XIC(a)ONS(\Main.own)OTE(x);`, own: boolTag("own")}.String()
	if s := fmt.Sprint(mustImport(t, []byte(doc)).Notes); !strings.Contains(s, `\Main.own is another program's parameter`) {
		t.Errorf("notes: %s", s)
	}
}

// A MOVE of a timer's preset ahead of a block rung that is kept as text
// (here: its one-shot's bit is read elsewhere) is not folded away: it
// comes back as its own rung, and the count is of what was carried.
func TestPresetMoveAheadOfAKeptBlockRung(t *testing.T) {
	doc := string(miniL5X([]string{"a:BOOL", "y:BOOL", "st:BOOL", "t1:TIMER"},
		"MOVE(500,t1.PRE);", "XIC(a)ONS(st)TON(t1,?,?);", "XIC(st)OTE(y);"))
	src := importAll(t, doc)
	if !strings.Contains(src, "RUNG r0") || !strings.Contains(src, "t1_PRE := 500") {
		t.Errorf("the MOVE rung is not in the import:\n%s", src)
	}
	if !strings.Contains(src, "2 of 3 rungs carried") {
		t.Errorf("the count is not honest:\n%s", src)
	}
}

// A MESSAGE that is an array or a UDT member has parameters the import does
// not read, so such a tag fails closed; a readable MESSAGE counts by its
// LocalElement only (RemoteElement is the far device's tag).
func TestONSSharedStorageAndMessages(t *testing.T) {
	msg := func(local, remote string) string {
		return `<Tag Name="Msg" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write"><Data Format="Message"><MessageParameters MessageType="CIP Data Table Read" RemoteElement="` + remote + `" RequestedLength="1" ConnectedFlag="2" ConnectionPath="1, 0" CommTypeCode="0" LocalIndex="0" LocalElement="` + local + `"/></Data></Tag>`
	}
	udt := `<DataType Name="Holder" Family="NoFamily" Class="User"><Members><Member Name="M" DataType="MESSAGE" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType>`
	for _, c := range []struct {
		name string
		ctrl string
		udt  bool
		kept bool
	}{
		{"an array of MESSAGE", `<Tag Name="Arr" TagType="Base" DataType="MESSAGE" Dimensions="2" ExternalAccess="Read/Write"/>`, false, true},
		{"a UDT with a MESSAGE member", `<Tag Name="H" TagType="Base" DataType="Holder" ExternalAccess="Read/Write"/>`, true, true},
		{"the far device's tag", msg("buf", "flags"), false, false},
		{"the local tag", msg("flags", "far"), false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := onsDoc{ons: "XIC(a)ONS(flags.3)OTE(x);", ctrl: c.ctrl}.String()
			if c.udt {
				doc = strings.Replace(doc, "<DataTypes/>", "<DataTypes>"+udt+"</DataTypes>", 1)
			}
			if why := keptONS(t, doc); (why != "") != c.kept {
				t.Errorf("kept for %q, want kept %v:\n%s", why, c.kept, importAll(t, doc))
			}
		})
	}
}

// Whatever the reason a block rung is not carried, the MOVE of its preset
// is given back as its own rung, not lost: on a plain timer it was never
// folded, and is the rung that sets t1_PRE; on an element at a computed
// index, folded into the call, it comes back as a comment ahead of it.
func TestPresetMoveAheadOfASkippedBlockRung(t *testing.T) {
	doc := string(miniL5X([]string{"a:BOOL", "y:BOOL", "t1:TIMER"}, "MOVE(500,t1.PRE);", "XIC(a)TON(t1,?,?)FOO(y);"))
	src := importAll(t, doc)
	if !strings.Contains(src, "    { t1_PRE := 500 }") || !strings.Contains(src, "1 of 2 rungs carried") {
		t.Errorf("the MOVE rung is lost or the count is off:\n%s", src)
	}
	doc = string(miniL5X([]string{"a:BOOL", "y:BOOL", "i:DINT", "ts:TIMER[4]"}, "MOVE(500,ts[i].PRE);", "XIC(a)TON(ts[i],?,?)FOO(y);"))
	src = importAll(t, doc)
	move, call := strings.Index(src, "// not imported (preset-move: the block rung it was folded into, rung 1, is kept as Logix text or skipped"), strings.Index(src, "// not imported (FOO:")
	if move < 0 || call < move || !strings.Contains(src, "0 of 2 rungs carried") {
		t.Errorf("the MOVE rung is lost, out of place, or the count is off:\n%s", src)
	}
}
