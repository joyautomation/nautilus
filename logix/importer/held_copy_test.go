package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// heldTrip imports the export with rungs (Logix text) as its main routine,
// and gives the imported program and the rungs the writer makes of it.
func heldTrip(t *testing.T, rungs ...string) (p *Project, program string, back []string) {
	t.Helper()
	var b strings.Builder
	for i, r := range rungs {
		comment := ""
		if c, text, ok := strings.Cut(r, "//"); ok {
			comment, r = "<Comment><![CDATA["+c+"]]></Comment>", text
		}
		b.WriteString(`<Rung Number="` + string(rune('0'+i)) + `" Type="N">` + comment + `<Text><![CDATA[` + r + `]]></Text></Rung>`)
	}
	timerPRE := "1000"
	if strings.Contains(strings.Join(rungs, ""), "T1.PRE") {
		timerPRE = "0" // a timer with its own PRE keeps the MOVE a rung: the fold is what these rows are about
	}
	doc := strings.Replace(enoDoc, "@LOGIC@", enoRLL, 1)
	doc = strings.Replace(doc, "@MAIN@", `<Routine Name="Main" Type="RLL"><RLLContent>`+b.String()+`</RLLContent></Routine>`, 1)
	doc = strings.Replace(doc, `<Tag Name="Inst" `, `<Tag Name="Two" TagType="Base" DataType="Tally" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="T1" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="`+timerPRE+`"/></Structure></Data></Tag>
<Tag Name="i" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Arr" TagType="Base" DataType="DINT" Dimensions="4" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Inst" `, 1)
	if strings.Contains(doc, "rt_r1_X") {
		doc = strings.Replace(doc, `<Tag Name="A" `, `<Tag Name="rt_r1_X" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="rt_r1_X_Q" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="A" `, 1)
	}
	if strings.Contains(doc, "CntA") {
		doc = strings.Replace(doc, `<Tag Name="A" `, `<Tag Name="CntA" TagType="Alias" Radix="Decimal" AliasFor="Cnt" ExternalAccess="Read/Write"/>
<Tag Name="A" `, 1)
	}
	if strings.Contains(doc, "MSG(Rd)") {
		doc = strings.Replace(doc, `<Tag Name="A" `, `<Tag Name="Rd" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write"><Data Format="Message">
<MessageParameters MessageType="CIP Data Table Read" RemoteElement="Remote" RequestedLength="1" ConnectedFlag="2" ConnectionPath="2, 192.0.2.12" CommTypeCode="0" LocalIndex="0" LocalElement="Far"/></Data></Tag>
<Tag Name="Far" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="A" `, 1)
	}
	p = mustImport(t, []byte(doc))
	program = string(p.Files["Fill.ld"])
	out, diags, err := writer.Write(program, writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)",
		Channels: []writer.Channel{{Name: "cip_192_0_2_12", Type: "cip", Host: "192.0.2.12"}}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v\n%s", err, diags, program)
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		back = append(back, strings.TrimSpace(rg.Text))
	}
	return p, program, back
}

const (
	heldCnt = "XIC(Inst.EnableIn)MOVE(Inst.N,Cnt);"
	heldX   = "[XIC(Inst.EnableIn) XIC(Inst.Pass) ,XIO(Inst.EnableIn) XIC(X) ]OTE(X);"
)

// The copy rungs the writer gives a call the controller can skip come back as
// `Out => tag`, and are written again as they were.
func TestAOIHeldCopyRoundTrip(t *testing.T) {
	for _, c := range []struct {
		name  string
		rungs []string
		want  string
	}{
		{"both types", []string{"XIC(A)Tally(Inst,2)OTE(Y);", heldCnt, heldX}, "A Inst:Tally(Limit := 2, N => Cnt, Pass => X) ( Y )"},
		{"the other order", []string{"XIC(A)Tally(Inst,2);", heldX, heldCnt}, "A Inst:Tally(Limit := 2, Pass => X, N => Cnt)"},
		{"its output read on the rung", []string{"XIC(A)Tally(Inst,2)GT(Inst.N,1)OTE(Y);", heldCnt}, "A Inst:Tally(Limit := 2, N => Cnt) GT(Inst.N, 1) ( Y )"},
		{"two calls", []string{"Tally(Inst,2)Tally(Two,3)OTE(Y);", "MOVE(Inst.N,Cnt);", "XIC(Two.EnableIn)MOVE(Two.N,i);"}, "Inst:Tally(Limit := 2, N => Cnt) Two:Tally(Limit := 3, N => i) ( Y )"},
		{"after a timer", []string{"XIC(A)TOF(T1,?,?);", "XIC(T1.DN)Tally(Inst,2)OTE(Y);", heldCnt}, "Inst:Tally(Limit := 2, N => Cnt) ( Y )"},
		{"the last of two calls of it", []string{"XIC(A)Tally(Inst,2)Tally(Inst,3)OTE(Y);", heldCnt}, "A Inst:Tally(Limit := 2) Inst:Tally(Limit := 3, N => Cnt) ( Y )"},
		{"behind a contact and a message", []string{"XIC(A)MSG(Rd)Tally(Inst,2)OTE(Y);", heldCnt}, "Inst:Tally(Limit := 2, N => Cnt) ( Y )"},
		{"a branch that can stop power in every leg", []string{"[XIC(A) ,MOVE(2,i) XIC(X) ]Tally(Inst,2)OTE(Y);", heldCnt}, "Inst:Tally(Limit := 2, N => Cnt) ( Y )"},
		// ahead of the call both read the target before the copy, and a
		// later rung that writes it again runs after the copy on both
		{"its target read ahead of the call", []string{"XIC(A)GT(Cnt,1)Tally(Inst,2)OTE(Y);", heldCnt}, "A GT(Cnt, 1) Inst:Tally(Limit := 2, N => Cnt) ( Y )"},
		{"another literal element of its target's array read", []string{"XIC(A)Tally(Inst,2)GT(Arr[2],1)OTE(Y);", "XIC(Inst.EnableIn)MOVE(Inst.N,Arr[1]);"}, "A Inst:Tally(Limit := 2, N => Arr[1]) GT(Arr[2], 1) ( Y )"},
		{"another member of the instance stored into", []string{"XIC(A)Tally(Inst,2)MOVE(0,Inst.Limit)OTE(Y);", heldCnt}, "A Inst:Tally(Limit := 2, N => Cnt) { Inst.Limit := 0 } ( Y )"},
		{"its target written again on the next rung", []string{"XIC(A)Tally(Inst,2)OTE(Y);", heldCnt, "MOVE(5,Cnt);"}, "A Inst:Tally(Limit := 2, N => Cnt) ( Y )"},
		// a call's input is read, not written: a preset it names ahead of
		// the timer folds
		{"a later timer's preset the call's input", []string{"MOVE(i,T1.PRE);", "XIC(A)Tally(Inst,i)TON(T1,?,?);"}, "A Inst:Tally(Limit := i) T1:TON(PT := TO_TIME(i))"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, program, back := heldTrip(t, c.rungs...)
			if !strings.Contains(program, c.want+"\n") || strings.Contains(program, "EnableIn") {
				t.Errorf("want %s in\n%s", c.want, program)
			}
			if strings.Join(back, "\n") != strings.Join(c.rungs, "\n") {
				t.Errorf("written back as\n%s\nwant\n%s", strings.Join(back, "\n"), strings.Join(c.rungs, "\n"))
			}
			for _, n := range p.Notes {
				if n.Kept || n.Reason == "AOI" {
					t.Errorf("a rung was kept as Logix text: %+v", n)
				}
			}
		})
	}
}

// A rung that only looks like the writer's, or sits where the writer would
// not put it, is not folded: it keeps its text, as Logix text where it reads
// EnableIn (no nautilus block has one), and the copy on the rail, or the one
// an earlier version wrote, stays the every-scan rung it is.
func TestAOICopyThatIsNotTheWritersStays(t *testing.T) {
	const call = "XIC(A)Tally(Inst,2)OTE(Y);"
	for _, c := range []struct {
		name  string
		rungs []string
		kept  int // rungs kept as Logix text
	}{
		{"what an earlier version wrote", []string{call, "MOVE(Inst.N,Cnt);", "XIC(Inst.Pass)OTE(X);"}, 0},
		{"a call on the rail", []string{"Tally(Inst,2)OTE(Y);", "MOVE(Inst.N,Cnt);"}, 0},
		{"a held copy of a call on the rail", []string{"Tally(Inst,2)OTE(Y);", heldCnt}, 1},
		{"a rung between", []string{call, "XIC(A)OTE(X);", heldCnt}, 1},
		{"its own comment", []string{call, "why//" + heldCnt}, 1},
		{"another output coil", []string{call, strings.Replace(heldX, "OTE", "OTL", 1)}, 1},
		{"a seal on another tag", []string{call, strings.Replace(heldX, "XIC(X)", "XIC(Y)", 1)}, 1},
		{"legs the other way", []string{call, "[XIO(Inst.EnableIn) XIC(X) ,XIC(Inst.EnableIn) XIC(Inst.Pass) ]OTE(X);"}, 1},
		{"one condition more", []string{call, "XIC(A)" + heldCnt}, 1},
		{"the target read on the rung", []string{"XIC(A)Tally(Inst,2)GT(Cnt,1)OTE(Y);", heldCnt}, 1},
		{"the target's index written on the rung", []string{"XIC(A)Tally(Inst,2)MOVE(1,i);", "XIC(Inst.EnableIn)MOVE(Inst.N,Arr[i]);"}, 1},
		// the target by any road (l5x.NamesTag)
		{"the target read through an alias", []string{"XIC(A)Tally(Inst,2)GT(CntA,1)OTE(Y);", heldCnt}, 1},
		{"an element of the target's array at an index a tag gives read", []string{"XIC(A)Tally(Inst,2)GT(Arr[i],1)OTE(Y);", "XIC(Inst.EnableIn)MOVE(Inst.N,Arr[1]);"}, 1},
		{"the target's element read at an index with a leading zero", []string{"XIC(A)Tally(Inst,2)GT(Arr[01],1)OTE(Y);", "XIC(Inst.EnableIn)MOVE(Inst.N,Arr[1]);"}, 1},
		{"the copied output stored into on the rung", []string{"XIC(A)Tally(Inst,2)MOVE(0,Inst.N)OTE(Y);", heldCnt}, 1},
		{"the target indexes an array read on the rung", []string{"XIC(A)Tally(Inst,2)GT(Arr[i],1)OTE(Y);", "XIC(Inst.EnableIn)MOVE(Inst.N,i);"}, 1},
		{"the target an edge later on the rung reads", []string{"XIC(X)OSR(rt_r1_X,rt_r1_X_Q);", "XIC(A)Tally(Inst,2)XIC(rt_r1_X_Q)OTE(Y);", heldX}, 1},
		{"the target set ahead as a later timer's preset", []string{"MOVE(i,T1.PRE);", "XIC(A)Tally(Inst,2)TON(T1,?,?);", "XIC(Inst.EnableIn)MOVE(Inst.N,i);"}, 1},
		{"the instance called again", []string{"XIC(A)Tally(Inst,2)Tally(Inst,3)OTE(Y);", heldCnt, "MOVE(Inst.N,i);", heldX}, 1},
		{"the instance called again, both copied", []string{"Tally(Inst,2)Tally(Inst,3);", "MOVE(Inst.N,Cnt);", "XIC(Inst.EnableIn)MOVE(Inst.N,i);"}, 1},
		{"the second call's copy first", []string{"XIC(A)Tally(Inst,2)Tally(Two,3)OTE(Y);", "XIC(Two.EnableIn)MOVE(Two.N,i);", heldCnt}, 1},
		{"a TND on the rung", []string{"XIC(A)Tally(Inst,2)TND();", heldCnt}, 1},
		{"a TND on the rung that carries on from a timer", []string{"XIC(A)TOF(T1,?,?);", "XIC(T1.DN)Tally(Inst,2)TND();", heldCnt}, 1},
		{"a jump on the rung", []string{"XIC(A)Tally(Inst,2)JMP(Done);", heldCnt, "LBL(Done)XIC(A)OTE(X);"}, 3},
		{"a held copy behind a message", []string{"MSG(Rd)Tally(Inst,2)OTE(Y);", heldCnt}, 1},
		{"a held copy behind a branch that always passes power", []string{"[XIC(A) ,MOVE(2,i) ]Tally(Inst,2)OTE(Y);", heldCnt}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, program, back := heldTrip(t, c.rungs...)
			want := make([]string, len(c.rungs))
			for i, r := range c.rungs {
				_, text, ok := strings.Cut(r, "//")
				if want[i] = r; ok {
					want[i] = text
				}
			}
			if strings.Join(back, "\n") != strings.Join(want, "\n") {
				t.Errorf("written back as\n%s\nwant\n%s\n%s", strings.Join(back, "\n"), strings.Join(want, "\n"), program)
			}
			kept := 0
			for _, n := range p.Notes {
				if n.Kept {
					kept++
				}
			}
			if kept != c.kept {
				t.Errorf("%d rungs kept as Logix text, want %d\n%s", kept, c.kept, program)
			}
		})
	}
}

// The project with the folded copies runs in nautilus as the controller runs
// the rungs: a target holds while the call is skipped, and is written on the
// run that clears EnableOut too.
func TestAOIHeldCopyRuns(t *testing.T) {
	p, _, _ := heldTrip(t, "XIC(A)Tally(Inst,1)OTE(Y);", heldCnt, heldX)
	if y := string(p.Files["tags/logix.yaml"]); !strings.Contains(y, "name: Cnt, role: output") || !strings.Contains(y, "name: X, role: output") {
		t.Errorf("the targets are written by the call, so their role is output:\n%s", y)
	}
	h, scan := simulate(t, p, "Fill")
	for i, s := range []struct {
		a, before, x, y bool
		cnt             int64
	}{{false, true, true, false, 99}, {true, false, true, true, 1}, {false, false, false, false, 99}, {true, true, false, false, 2}} {
		h["A"], h["X"], h["Cnt"] = ir.BoolVal(s.a), ir.BoolVal(s.before), ir.IntVal(99)
		scan()
		if h["X"].B != s.x || h["Y"].B != s.y || h["Cnt"].I != s.cnt {
			t.Fatalf("scan %d (A=%v): X=%v Y=%v Cnt=%d, want %v %v %d", i, s.a, h["X"].B, h["Y"].B, h["Cnt"].I, s.x, s.y, s.cnt)
		}
	}
}

// The writer and the importer agree on which copies hold: what nautilus
// writes is imported and written again as the same rungs, in a program and in
// a block's body, and the held copies are the call's `=>` again.
func TestAOIHeldCopyWriterAndImporterAgree(t *testing.T) {
	const libs = `FUNCTION_BLOCK Tally
VAR_INPUT Limit : DINT; END_VAR
VAR_OUTPUT
  N : DINT;
  ENO : BOOL; (* @logix enable-out: true *)
END_VAR
LD
  RUNG eno ( ENO )
  RUNG a { N := N + 1 }
END_LD
END_FUNCTION_BLOCK

FUNCTION_BLOCK Outer
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT
  Sum : DINT;
  ENO : BOOL; (* @logix enable-out: true *)
END_VAR
VAR in1 : Tally; END_VAR
LD
  RUNG eno ( ENO )
  RUNG a Go in1:Tally(Limit := 2, N => Sum)
END_LD
END_FUNCTION_BLOCK
`
	opts := writer.Options{Controller: "Tank", ExportDate: "(pinned)", Channels: []writer.Channel{{Name: "cip_192_0_2_12", Type: "cip", Host: "192.0.2.12"}}}
	write := func(t *testing.T, src string, libs ...string) (*l5x.File, string) {
		o := opts
		o.Libs = libs
		out, diags, err := writer.Write(src, o)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%v %v\n%s", err, diags, src)
		}
		f, err := l5x.Parse(out)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, a := range f.Controller.AOIs {
			for _, rg := range a.Routines[0].Rungs {
				b.WriteString(a.Name + ": " + strings.TrimSpace(rg.Text) + "\n")
			}
		}
		for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
			b.WriteString(strings.TrimSpace(rg.Text) + "\n")
		}
		return f, b.String()
	}
	const read = "rd:READ(ID := 'cip_192_0_2_12', VAR_1 := 'Remote', RD_1 := D) "
	for _, c := range []struct {
		ahead string
		held  bool
	}{
		{"", false}, {"{ D := 1 } ", false}, {read, false}, {"[ A | { D := 1 } ] ", false}, {"( Y ) ", false},
		{"A ", true}, {"GT(D, 1) ", true}, {"A " + read, true}, {"[ A | { D := 1 } B ] ", true}, {"[ A | B ] { D := 1 } ", true},
		{"t:TON(PT := T#1S) ", true}, {"o:Outer(Go := B, Sum => D) ", true},
	} {
		t.Run(c.ahead, func(t *testing.T) {
			vars := "q : Tally; o : Outer; t : TON;"
			if strings.Contains(c.ahead, "rd:") {
				vars += " rd : READ;"
			}
			f, first := write(t, "PROGRAM Fill\nVAR A : BOOL; B : BOOL; Y : BOOL; C : DINT; D : DINT; "+vars+" END_VAR\nLD\n  RUNG r\n    "+
				c.ahead+"q:Tally(Limit := 2, N => C)\n  RUNG r2 o:Outer(Go := B)\nEND_LD\nEND_PROGRAM\n", libs)
			if got := strings.Contains(first, "XIC(q.EnableIn)MOVE(q.N,C);"); got != c.held {
				t.Errorf("held %v, want %v:\n%s", got, c.held, first)
			}
			p, err := Import(f, Options{})
			if err != nil {
				t.Fatal(err)
			}
			program := string(p.Files["Fill.ld"])
			if strings.Contains(program, "N => C") != c.held || strings.Contains(program, "verbatim") {
				t.Errorf("want N => C on the call only where the copy is held, and no Logix text:\n%s", program)
			}
			if outer := string(p.Files["lib/Outer.ld"]); !strings.Contains(outer, "Go in1:Tally(Limit := 2, N => Sum)") {
				t.Errorf("want the call in the block's body with its =>:\n%s", outer)
			}
			if _, second := write(t, program, libsOf(p)...); second != first {
				t.Errorf("written again as\n%s\nwant\n%s", second, first)
			}
		})
	}
}
