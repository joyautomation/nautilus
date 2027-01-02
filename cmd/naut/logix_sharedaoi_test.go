package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A controller-scoped Add-On Instruction instance that one program's
// routine calls and another program's reads is one global instance: both
// declare it VAR_EXTERNAL, the tag file holds it with its settings, and
// the untouched import writes back as the upload.
func TestLogixSharedAOIInstanceRoundTrip(t *testing.T) {
	src := t.TempDir()
	put := func(name, body string) string {
		p := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put("lib/Pulse.ld", `FUNCTION_BLOCK Pulse
VAR_INPUT
    In : BOOL;
    Limit : DINT := 5;
END_VAR
VAR_OUTPUT
    Q : BOOL;
END_VAR
LD
    RUNG r1
        In ( Q )
END_LD
END_FUNCTION_BLOCK
`)
	write := func(program, routine, body string) string {
		out := filepath.Join(src, routine+".L5X")
		file := put(routine+map[bool]string{true: ".ld", false: ".st"}[strings.Contains(body, "END_LD")], "PROGRAM "+routine+"\n"+body+"END_PROGRAM\n")
		if _, code := capture(t, func() int {
			return runLogixWrite([]string{"--controller", "Mini", "--program", program, "--routine", routine, "-o", out, file})
		}); code != 0 {
			t.Fatalf("write %s: %d", program, code)
		}
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, c := range []struct{ name, tag, caller string }{
		{"ladder caller", "Beat", "VAR_EXTERNAL\n    Beat : Pulse;\n    Go : BOOL;\nEND_VAR\nLD\n    RUNG r1\n        Beat:Pulse(In := Go)\nEND_LD\n"},
		{"ST caller", "Beat", "VAR_EXTERNAL\n    Beat : Pulse;\n    Go : BOOL;\nEND_VAR\nBeat(In := Go);\n"},
		// A Logix tag whose name is an ST keyword is Type_ in nautilus.
		{"keyword-named instance", "Type", "VAR_EXTERNAL\n    Beat : Pulse;\n    Go : BOOL;\nEND_VAR\nBeat(In := Go);\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Two Logix programs, each a main routine calling one other.
			main := func(doc, program, routine string) string {
				m := "<Routine Name=\"Main\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[JSR(" +
					routine + ",0);]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>\n"
				doc = strings.Replace(doc, "</Routines>\n</Program>", m+"</Routines>\n</Program>", 1)
				return strings.Replace(doc, `MainRoutineName="`+routine+`"`, `MainRoutineName="Main"`, 1)
			}
			doc := main(write("Fill", "Caller", c.caller), "Fill", "Caller")
			other := main(write("Show", "Reader", "VAR_EXTERNAL\n    Beat : Pulse;\n    Lamp : BOOL;\nEND_VAR\nLD\n    RUNG r1\n        Beat.Q ( Lamp )\nEND_LD\n"), "Show", "Reader")

			// The second program and its own tag go into the first document.
			cut := func(s, re string) string {
				m := regexp.MustCompile(re).FindString(s)
				if m == "" {
					t.Fatalf("no %s in:\n%s", re, s)
				}
				return m
			}
			lamp := cut(other, `(?s)<Tag Name="Lamp".*?</Tag>\n`)
			show := cut(other, `(?s)<Program Name="Show".*?</Program>\n`)
			doc = strings.Replace(doc, "</Tags>\n<Programs>", lamp+"</Tags>\n<Programs>", 1)
			doc = strings.Replace(doc, "</Programs>", show+"</Programs>", 1)
			doc = strings.Replace(doc, `<ScheduledProgram Name="Fill"/>`, `<ScheduledProgram Name="Fill"/>`+"\n"+`<ScheduledProgram Name="Show"/>`, 1)
			// The tag's own description and access come back with it.
			const beat = `<Tag Name="Beat" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write">`
			if !strings.Contains(doc, beat) {
				t.Fatalf("no %s in:\n%s", beat, doc)
			}
			doc = strings.Replace(doc, beat, strings.Replace(beat, "Read/Write", "Read Only", 1)+"\n<Description>\n<![CDATA[Shared beat]]>\n</Description>", 1)
			// A setting the call passes the instance's own parameter for.
			const limit = `Name="Limit" DataType="DINT" Radix="Decimal" Value="5"`
			if !strings.Contains(doc, limit) {
				t.Fatalf("no %s in:\n%s", limit, doc)
			}
			doc = strings.Replace(doc, limit, strings.Replace(limit, `"5"`, `"9"`, 1), 1)
			// The writer refuses Type_ in source, so the upload is renamed.
			doc = strings.ReplaceAll(doc, "Beat", c.tag)
			name := c.tag // in nautilus
			if c.tag == "Type" {
				name = "Type_"
			}
			up := put("up.L5X", doc)

			proj := importOf(t, up)
			read := func(name string) string {
				b, err := os.ReadFile(filepath.Join(proj, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			ext := "ld"
			if c.name != "ladder caller" {
				ext = "st"
			}
			external := regexp.MustCompile(`VAR_EXTERNAL\n(    [^\n]*\n)*?    ` + name + ` : Pulse;`)
			for _, f := range []string{"Fill_Caller." + ext, "Show_Reader.ld"} {
				text := read(f)
				if !external.MatchString(text) || strings.Contains(text, "not imported") {
					t.Errorf("%s should declare the instance VAR_EXTERNAL and carry every rung:\n%s", f, text)
				}
			}
			if tags := read("tags/logix.yaml"); !regexp.MustCompile(`name: ` + name + `, role: state, type: Pulse, init: \{[^}]*Limit: 9`).MatchString(tags) {
				t.Errorf("the tag file should hold the instance and its Limit:\n%s", tags)
			}
			if out, code := capture(t, func() int { return runCheck([]string{proj}) }); code != 0 {
				t.Fatalf("check: exit %d\n%s", code, out)
			}
			out, code := diffAll(t, proj, up)
			if code != 0 || !strings.Contains(out, "SAME            tag "+c.tag) {
				t.Errorf("exit %d, want every item SAME:\n%s", code, out)
			}
		})
	}
}
