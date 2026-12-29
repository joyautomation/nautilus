package scl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// notRead are archived blocks the reader refuses, with what it says.
var notRead = map[string]string{
	"hand/naut_HandOdd.scl": "Text in StructuredText", // a REGION
}

// mangled are blocks whose comment TIA changed on import: it reads a source
// without a byte order mark as Windows-1252, and ±0 becomes Â±0.
var mangled = map[string]bool{"b2/naut_ATAN2.scl": true, "partial/naut_ATAN2.scl": true}

// notCaptured are writer goldens that are not the source TIA was given for
// the archive. testdata/README.md says how to add an export.
var notCaptured = map[string]string{
	"arrays/naut_Main.scl": "does not compile since #1440: TIA sees that i is 5 when it indexes b[-2..2]. Captured with i := 1",
}

// archive returns the files of testdata/tia-v21.tar.gz by name.
func archive(t testing.TB) map[string][]byte {
	t.Helper()
	f, err := os.Open("testdata/tia-v21.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		if files[h.Name], err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
	}
}

func isSource(name string) bool { return path.Ext(name) != ".xml" }

func exportOf(name string) string { return strings.TrimSuffix(name, path.Ext(name)) + ".xml" }

// TestExportsReadBackEqual reads what TIA V21 exported for every block the
// writer's goldens hold, and the source TIA was given: they are the same.
func TestExportsReadBackEqual(t *testing.T) {
	files := archive(t)
	pairs := 0
	for name, src := range files {
		if !isSource(name) {
			if !bytes.Contains(src, []byte("<SW.")) {
				t.Errorf("%s is not an export", name)
			}
			continue
		}
		got, err := ReadXML(files[exportOf(name)])
		want, err2 := ReadSource(src)
		if says := notRead[name]; says != "" {
			if err == nil || got != nil || !strings.Contains(err.Error(), says) || err2 == nil || want != nil {
				t.Errorf("%s: %v, %v; want not read: %s", name, err, err2, says)
			}
			continue
		}
		if err != nil || err2 != nil {
			t.Errorf("%s: export: %v; source: %v", name, err, err2)
			continue
		}
		pairs++
		d := Diff(got, want)
		if mangled[name] {
			if len(d) != 1 || d[0].Got != "// Â±0, Y's sign" || d[0].Want != "// ±0, Y's sign" {
				t.Errorf("%s: %v; want only the mangled comment", name, d)
			}
			continue
		}
		for _, d := range d {
			t.Errorf("%s: %v", name, d)
		}
		whole(t, name, got)
		whole(t, name, want)
	}
	if pairs < 159 {
		t.Errorf("%d pairs", pairs)
	}
}

// TestGoldensAreCaptured holds the archive to the writer's goldens: a golden
// that is new or changed needs an export of its own.
func TestGoldensAreCaptured(t *testing.T) {
	files := archive(t)
	const root = "../writer/testdata/"
	var goldens []string
	for _, g := range []string{"*/golden/*", "*/*/golden/*"} {
		m, _ := filepath.Glob(root + g)
		goldens = append(goldens, m...)
	}
	if len(goldens) < 150 {
		t.Fatalf("%d goldens", len(goldens))
	}
	for _, g := range goldens {
		name := strings.Replace(strings.TrimPrefix(filepath.ToSlash(g), root), "/golden/", "/", 1)
		data, err := os.ReadFile(g)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ReadSource(data); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if same := bytes.Equal(data, files[name]); same == (notCaptured[name] != "") {
			t.Errorf("%s: same as the archive: %v, listed in notCaptured: %q (testdata/README.md)", name, same, notCaptured[name])
		}
	}
}

// whole checks that the statements hold every token of the body once, and
// that the arms of each statement lie inside it.
func whole(t *testing.T, name string, b *Block) {
	t.Helper()
	var flat []Token
	for _, s := range b.Stmts {
		flat = append(flat, s.Tokens...)
	}
	if len(flat) != len(b.Body) || len(flat) > 0 && !reflect.DeepEqual(flat, b.Body) {
		t.Errorf("%s: the statements hold %d of %d tokens", name, len(flat), len(b.Body))
	}
	var walk func([]Stmt)
	walk = func(list []Stmt) {
		for _, s := range list {
			inside := len(s.Head)
			for _, c := range s.Pre {
				inside += len(c.Tokens)
			}
			for _, a := range s.Arms {
				inside += len(a.Head)
				for _, c := range a.Body {
					inside += len(c.Tokens)
				}
				walk(a.Body)
			}
			// What is left are the statement's own keywords, colons and ;.
			own := map[StmtKind]int{If: 2 + 2*len(s.Arms), Case: 4 + len(s.Arms), For: 4, While: 4, Repeat: 4}[s.Kind]
			if len(s.Arms) > 0 && len(s.Arms[len(s.Arms)-1].Head) == 0 && s.Kind == If {
				own--
			}
			if own > 0 && len(s.Tokens)-inside != own {
				t.Errorf("%s line %d: %d tokens, %d of them in its parts and %d its own", name, s.Line, len(s.Tokens), inside, own)
			}
		}
	}
	walk(b.Stmts)
}

func mustXML(t *testing.T, data []byte) *Block {
	t.Helper()
	b, err := ReadXML(data)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// dropped are the parts of an export that may change unnoticed.
var dropped = regexp.MustCompile(strings.Join([]string{
	`^\s*<(Engineering|DocumentInfo|Created|ExportSetting|InstalledProducts|Product|OptionPackage|DisplayName|DisplayVersion)\b`, // who exported it, and when
	`^\s*<Blank `,   // layout
	`^\s*<Culture>`, // the language of an empty title
	`^\s*<(Number|AutoNumber|CyclicTime|PhaseOffset|SecondaryType)>`,                                   // Block.Info
	`^\s*<CallInfo .*BlockType="FB" Name=`,                                                             // the FB of the instance called: its declaration says it
	`Informative="true"`, `<MultiLanguageText Lang="en-US">(Initial call of this OB|Events discarded)`, // TIA's OB inputs
}, "|"))

// TestNothingIsDroppedInSilence changes an export one line at a time: a name,
// a value or an attribute made another, an attribute added, or the line taken
// away. Each change
// is not read, or is a difference.
func TestNothingIsDroppedInSilence(t *testing.T) {
	files := archive(t)
	value := regexp.MustCompile(`(="|>)([^"<>]+)("|<)`)
	element := regexp.MustCompile(`^\s*<[\w.]+`)
	uid := regexp.MustCompile(` (UId|ID)="\d+"`)
	for _, name := range []string{"hand/naut_HandForms", "arrays/naut_Pick", "arrays/naut_Tags", "arrays/naut_R",
		"structs/naut_Tags", "tasks/naut_OB_fast", "coverage/naut_Main", "instances/naut_main_DB"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			data := uid.ReplaceAllString(string(files[name+".xml"]), "")
			want := mustXML(t, []byte(data))
			lines := strings.SplitAfter(data, "\n")
			// The members of a type or a block, repeated below its use: TIA
			// derives them. Below a member, Sections opens and closes them.
			derived := make([]bool, len(lines))
			depth := 0
			for i, l := range lines {
				if strings.Contains(l, "</Sections>") {
					depth--
				}
				derived[i] = depth > 0
				if strings.Contains(l, "<Sections>") {
					depth++
					derived[i] = true
				}
			}
			tried := 0
			seen := map[string]bool{}
			try := func(i int, what, line string) {
				tried++
				changed := strings.Join(lines[:i], "") + line + strings.Join(lines[i+1:], "")
				got, err := ReadXML([]byte(changed))
				if err != nil {
					var e *NotReadError
					if !errors.As(err, &e) || got != nil {
						t.Errorf("%s: line %d %s: %v with a block: %v", name, i+1, what, err, got != nil)
					}
					return
				}
				if len(Diff(got, want)) == 0 {
					t.Errorf("%s: line %d %s unnoticed: %s", name, i+1, what, strings.TrimSpace(lines[i]))
				}
			}
			for i, l := range lines {
				if i < 2 { // <?xml and <Document>
					continue
				}
				if derived[i] && !strings.Contains(l, "<StartValue>") || dropped.MatchString(l) {
					continue
				}
				// Once for each line below the same line: the code repeats itself.
				key := strings.TrimSpace(lines[i-1]) + strings.TrimSpace(l)
				if seen[key] || strings.Contains(lines[i-2], "<Instance ") { // TIA leaves the quotes mark off some
					continue
				}
				seen[key] = true
				if m := element.FindStringIndex(l); m != nil {
					try(i, "given one more attribute", l[:m[1]]+` Extra="1"`+l[m[1]:])
				}
				for _, m := range value.FindAllStringSubmatchIndex(l, -1) {
					if strings.HasSuffix(l[:m[2]], " Lang") { // the language of a comment
						continue
					}
					if strings.TrimSpace(l[m[4]:m[5]]) == "" || strings.HasSuffix(l[:m[2]], " xmlns") && strings.Contains(l, "xmlns:") {
						continue
					}
					try(i, "changed", l[:m[4]]+"9z"+l[m[4]:m[5]]+l[m[5]:])
				}
				// A line that is an element of its own can go.
				trim := strings.TrimSpace(l)
				if strings.HasPrefix(trim, "<NewLine ") {
					continue // layout; its number is checked above
				}
				if strings.HasSuffix(trim, "/>") || strings.Count(trim, "<") == 2 && strings.Contains(trim, "</") {
					if !usualLine(trim) {
						try(i, "removed", "")
					}
				}
			}
			if tried < 25 {
				t.Errorf("%s: %d changes tried", name, tried)
			}
		})
	}
}

// usualLine reports a line that says what the reader takes for granted: an
// attribute at its usual value, an empty section or text.
func usualLine(l string) bool {
	if strings.HasPrefix(l, "<Section ") || l == "<Text />" || strings.Contains(l, "SystemDefined=") {
		return true
	}
	m := regexp.MustCompile(`^<(\w+)( />|>(.*)</)`).FindStringSubmatch(l)
	if m == nil {
		return false
	}
	usual, ok := blockAttrs[m[1]]
	return ok && usual == m[3] && m[1] != "Name" && m[1] != "HeaderVersion"
}

func TestStatements(t *testing.T) {
	b := mustXML(t, archive(t)["hand/naut_HandForms.xml"])
	var out strings.Builder
	var dump func(list []Stmt, in string)
	text := func(toks []Token) string {
		var w []string
		for _, t := range toks {
			w = append(w, t.String())
		}
		return strings.Join(w, " ")
	}
	names := map[StmtKind]string{Assign: "assign", Call: "call", If: "if", Case: "case", For: "for", While: "while", Repeat: "repeat",
		Exit: "exit", Continue: "continue", Return: "return", Empty: "empty", CommentStmt: "comment"}
	dump = func(list []Stmt, in string) {
		for _, s := range list {
			out.WriteString(in + names[s.Kind])
			switch {
			case len(s.Arms) == 0:
				out.WriteString(" " + strings.ReplaceAll(text(s.Tokens), "\n", "|"))
			case len(s.Head) > 0:
				out.WriteString(" " + text(s.Head))
			}
			out.WriteString("\n")
			for _, a := range s.Arms {
				out.WriteString(in + "- " + text(a.Head) + "\n")
				dump(a.Body, in+"  ")
			}
		}
	}
	dump(b.Stmts, "")
	want := `comment // first line
call #t1 ( IN := #go , PT := T#1S500MS ) ;
comment (* two|    lines *)
if
- #t1 . Q
  assign #n := #n + 1 ;
comment // trailing
for
- #i := 0 TO 3 BY 1
  if
  - #i = 2
    continue CONTINUE ;
  assign #arr [ #i , 1 ] := #arr [ #i , 2 ] * 1.5E3 ;
while
- #n > #LIMITN
  assign #n := #n - 1 ;
  if
  - #n = 5
    exit EXIT ;
repeat
- #n >= 3
  assign #n += 1 ;
case #"my in"
- 1
  empty ;
- 2 , 4 .. 6
  comment // some
  assign #txt := 'a$'b // not a comment' ;
- 
  assign #txt := CONCAT ( IN1 := 'x' , IN2 := #txt ) ;
assign #w := #w AND 16#0F OR SHL ( IN := WORD#16#1 , N := 2 ) ;
assign #w . %X3 := NOT #go XOR #t1 . Q ;
assign #r := - #arr [ 0 , 1 ] ** 2.0 ;
assign #total := #total + #n ;
empty ;
assign #done := ( #n <> 3 ) & #go ;
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	// TIA's own numbers: the comment of two lines counts as two.
	if l := b.Stmts[3].Line; l != 7 {
		t.Errorf("the IF is on line %d, want 7", l)
	}
}

func TestDeclarations(t *testing.T) {
	b := mustXML(t, archive(t)["hand/naut_HandForms.xml"])
	find := func(section, name string) Member {
		for _, s := range b.Sections {
			for _, m := range s.Members {
				if s.Name == section && m.Name == name {
					return m
				}
			}
		}
		t.Fatalf("no %s in %s", name, section)
		return Member{}
	}
	if m := find("Input", "go"); m.Type != "BOOL" || m.Comment != "starts it" || m.Retain {
		t.Errorf("go: %+v", m)
	}
	if m := find("Static", "kept"); !m.Retain {
		t.Errorf("kept: %+v", m)
	}
	if m := find("Static", "t1"); m.Type != "TON_TIME" || m.Version != "1.0" || len(m.Members) != 0 {
		t.Errorf("t1: %+v", m)
	}
	if m := find("Static", "arr"); m.Type != "ARRAY[0..3, 1..2] OF REAL" {
		t.Errorf("arr: %+v", m)
	}
	for _, s := range []Start{{`"my in"`, "3"}, {"txt", "'it$'s'"}, {"w", "16#00FF"}, {"kept", "7"}, {"LIMITN", "10"}} {
		if startMap(b)["start value of "+s.Path] != s.Value {
			t.Errorf("no start value %+v in %+v", s, b.Starts)
		}
	}
	db := mustXML(t, archive(t)["structs/naut_Tags.xml"])
	if want := []Start{{"WL101.Pump.Run", "TRUE"}, {"WL101.Depth", "0.45"}}; !reflect.DeepEqual(db.Starts, want) {
		t.Errorf("starts %+v, want %+v", db.Starts, want)
	}
}

// TestInstanceDB: TIA's export of an instance DB repeats no start value of
// its function block, so one that is there was set in the DB.
func TestInstanceDB(t *testing.T) {
	files := archive(t)
	src, err := ReadSource(files["bench/naut_Main_DB.db"])
	if err != nil {
		t.Fatal(err)
	}
	data := string(files["bench/naut_Main_DB.xml"])
	if b := mustXML(t, []byte(data)); len(b.Starts) != 0 || len(Diff(b, src)) != 0 {
		t.Fatalf("starts %v, differences %v", b.Starts, Diff(b, src))
	}
	at := strings.Index(data, `<Member Name="state"`)
	at += strings.Index(data[at:], "</AttributeList>") + len("</AttributeList>")
	b := mustXML(t, []byte(data[:at]+"<StartValue>3</StartValue>"+data[at:]))
	if d := Diff(b, src); len(d) != 1 || d[0].String() != "start value of state: 3, not nothing" {
		t.Errorf("differences %v", d)
	}
}

// Two exports of an instance DB have their members compared, even if one has
// none.
func TestInstanceDBMembers(t *testing.T) {
	files := archive(t)
	b := mustXML(t, files["bench/naut_Main_DB.xml"])
	none := *b
	none.Sections = nil
	if len(Diff(b, &none)) == 0 {
		t.Error("an instance DB without its members is the same")
	}
}

// TestLargeExport: the memory an export takes grows with its size, not with
// the square of it.
func TestLargeExport(t *testing.T) {
	x := string(archive(t)["hand/naut_HandForms.xml"])
	at := strings.Index(x, "<NewLine")
	data := []byte(x[:at] + strings.Repeat("<NewLine Num=\"1\" />\n              ", 10_000) + x[at:])
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	mustXML(t, data)
	runtime.ReadMemStats(&after)
	if n := (after.TotalAlloc - before.TotalAlloc) / uint64(len(data)); n > 200 {
		t.Errorf("%d bytes for each byte of the export", n)
	}
}

func fb(decl, code string) string {
	return "FUNCTION_BLOCK \"F\"\n{ S7_Optimized_Access := 'TRUE' }\nVERSION : 0.1\n" + decl + "\nBEGIN\n" + code + "\nEND_FUNCTION_BLOCK\n"
}

func TestDiff(t *testing.T) {
	decl := "VAR\n a : Int := 1; // note\n s : Struct\n  x : \"U\";\n END_STRUCT;\nEND_VAR"
	base := fb(decl, "#a := 1;\nIF #a = 2 THEN\n\t#a := 3; // c\nEND_IF;")
	read := func(s string) *Block {
		b, err := ReadSource([]byte(s))
		if err != nil {
			t.Fatalf("%v in\n%s", err, s)
		}
		return b
	}
	for _, c := range []struct{ from, to, want string }{
		{"#a := 3", "#a := 4", "code line 4: 4, not 3"},
		{"IF #a = 2 THEN\n\t", "if #\"a\"=2 then ", ""},
		{"// c", "// C", "code line 4: // C, not // c"},
		{" // c", "", "code line 5: END_IF, not // c"},
		{"#a := 3;", "#A := 3;", "code line 4: #A, not #a"},
		{"END_IF;", "END_IF;\nRETURN;", "code line 6: RETURN, not nothing"},
		{"a : Int", "a : DINT", "type of a: DINT, not INT"},
		{"a : Int", "a : INT", ""},
		{":= 1; // note", "; // note", "start value of a: nothing, not 1"},
		{"// note", "", "comment of a: nothing, not note"},
		{"VAR\n", "VAR RETAIN\n", "retain of a: true, not false|retain of s: true, not false"},
		{"x : \"U\"", "x : \"u\"", "type of s.x: \"u\", not \"U\""},
		{"x : \"U\"", "y : \"U\"", "Static member 1 s: y, not x"},
		{"0.1", "0.2", "version: 0.2, not 0.1"},
		{"{", "TITLE = x\n{", "title: x, not nothing"},
	} {
		if strings.Count(base, c.from) == 0 {
			t.Fatalf("no %q", c.from)
		}
		var got []string
		for _, d := range Diff(read(strings.Replace(base, c.from, c.to, 1)), read(base)) {
			got = append(got, d.String())
		}
		if g := strings.Join(got, "|"); g != c.want {
			t.Errorf("%q for %q: %q, want %q", c.to, c.from, g, c.want)
		}
	}
}

// TestNotRead: what the reader does not know is a NotReadError with the line,
// and no block.
func TestNotRead(t *testing.T) {
	files := archive(t)
	forms := string(files["hand/naut_HandForms.xml"])
	odd := string(files["hand/naut_HandOdd.xml"])
	// The rest of HandOdd without its REGION.
	noRegion := regexp.MustCompile(`(?s)<Token Text="REGION".*?</Text>|<Token Text="END_REGION"[^>]*>`).ReplaceAllString(odd, "")
	noMulti := regexp.MustCompile(`(?s)<Comment Inserted.*?</Comment>`).ReplaceAllString(noRegion, "")
	noAddress := strings.NewReplacer("Tag__639341276309460003", "b", "Tag__639341276312056173", "b", "GlobalVariable", "LocalVariable").Replace(noMulti)
	for _, c := range []struct {
		name, xml, says string
		line            int
	}{
		{"a region", odd, "Text in StructuredText", 1},
		{"a multilingual comment", noRegion, "Comment in StructuredText", 1},
		{"a direct address", noMulti, "without quotes: a direct address", 6},
		{"a jump", noAddress, "Label in Access", 9},
		{"ladder", strings.Replace(forms, "<ProgrammingLanguage>SCL", "<ProgrammingLanguage>LAD", 1), "written in LAD", 0},
		{"another code schema", strings.Replace(forms, "StructuredText/v4", "StructuredText/v5", 1), "StructuredText/v5", 0},
		{"another interface schema", strings.Replace(forms, "Interface/v5", "Interface/v6", 1), "Interface/v6", 0},
		{"a protected block", regexp.MustCompile(`(?s)<SW.Blocks.CompileUnit.*</SW.Blocks.CompileUnit>`).ReplaceAllString(forms, ""), "protected", 0},
		{"another element", strings.Replace(forms, `<Token Text="WHILE"`, `<Token2 Text="WHILE"`, 1), "Token2 in StructuredText", 1},
		{"another scope", strings.Replace(forms, `Scope="LocalConstant"`, `Scope="GlobalConstant"`, 1), "GlobalConstant", 12},
		{"a comment below a type", strings.Replace(string(files["structs/naut_Tags.xml"]), `<Member Name="Speed" Datatype="Real" />`,
			`<Member Name="Speed" Datatype="Real"><Comment><MultiLanguageText Lang="en-US">x</MultiLanguageText></Comment></Member>`, 1), "WL101.Pump.Speed with its own Comment", 0},
		{"retain below a type", strings.Replace(string(files["structs/naut_Tags.xml"]), `<Member Name="Speed" Datatype="Real" />`,
			`<Member Name="Speed" Datatype="Real" Remanence="Retain" />`, 1), "WL101.Pump.Speed with Remanence of its own", 0},
		{"a member TIA calls its own", strings.Replace(string(files["structs/naut_Tags.xml"]), `Accessibility="Public"`, `Accessibility="Public" Informative="true"`, 1), "Informative", 0},
		{"two sources", strings.Replace(forms, `<SW.Blocks.CompileUnit ID="3" CompositionName="CompileUnits">`,
			`<SW.Blocks.CompileUnit ID="3" CompositionName="CompileUnits"><AttributeList/>`, 1), "2 elements AttributeList", 0},
		{"a tag table", "<Document><SW.Tags.PlcTagTable/></Document>", "a Tags.PlcTagTable", 0},
		{"nothing", "", "not a TIA Portal export", 0},
		{"no end", forms[:len(forms)/2], "not XML", 0},
	} {
		check(t, c.name, c.says, c.line, func() (*Block, error) { return ReadXML([]byte(c.xml)) })
	}
	for _, c := range []struct {
		decl, code, says string
		line             int
	}{
		{"", "#a := 1;\nGOTO x;", "GOTO", 3},
		{"", "\n#a := %I0.0;", "a direct address (%I0)", 3},
		{"", "#a := 1\n#b := 2;", "#b where a ; or an operator should be", 3},
		{"", "#t(IN := #x)\n#b := 2;", "#b where a ; or an operator should be", 3},
		{"VAR\n a : Array[-9223372036854775807..9223372036854775807] of Int := [0];\nEND_VAR", "", "with start values for", 0},
		{"", "#a := 1", "the end of the code where ; should be", 2},
		{"", "IF #a THEN\n#b := 1;", "where END_IF should be", 3},
		{"", "END_IF;", "END_IF without its beginning", 2},
		{"", "#a := (1;", "a bracket without its )", 2},
		{"", "#a := 1];", "] without its beginning", 2},
		{"", "#a;", "a statement that starts with #a", 2},
		{"", "CASE #a OF\n#b := 1;\nEND_CASE;", "before the first label", 3},
		{"", "(* open", "a comment without its end", 2},
		{"", "#a := 'x;\n", "a string without its end", 2},
		{"", "#a := 1 ? 2;", `the character '?'`, 2},
		{"VAR\n a AT b : Int;\nEND_VAR", "", "AT where : should be (line 5 of the source)", 0},
		{"VAR\n a : Int := #n;\nEND_VAR", "", "#n where a constant should be (line 5", 0},
		{"VAR\n a { ExternalWritable := 'false' } : Int;\nEND_VAR", "", "ExternalWritable", 0},
		{"VAR\n // alone\n a : Int;\nEND_VAR", "", "// alone where a name should be (line 5", 0},
		{"VAR\n a : Array[0..1] of Int := [3(0)];\nEND_VAR", "", "more start values than elements", 0},
	} {
		check(t, c.decl+c.code, c.says, c.line, func() (*Block, error) { return ReadSource([]byte(fb(c.decl, c.code))) })
	}
	check(t, "not optimized", "S7_Optimized_Access := 'FALSE'", 0, func() (*Block, error) {
		return ReadSource([]byte(strings.Replace(fb("", ""), "TRUE", "FALSE", 1)))
	})
}

func check(t *testing.T, name, says string, line int, f func() (*Block, error)) {
	t.Helper()
	b, err := f()
	var e *NotReadError
	if !errors.As(err, &e) || b != nil {
		t.Errorf("%s: block %v, error %v; want a NotReadError", name, b != nil, err)
		return
	}
	if !strings.Contains(e.Error(), says) || e.Line != line {
		t.Errorf("%s: %v (line %d); want %q, line %d", name, e, e.Line, says, line)
	}
}

func FuzzRead(f *testing.F) {
	files := archive(f)
	for _, n := range []string{"hand/naut_HandForms", "arrays/naut_Pick"} {
		f.Add(files[n+".xml"], files[n+".scl"])
	}
	f.Fuzz(func(t *testing.T, x, s []byte) {
		for _, read := range []func([]byte) (*Block, error){ReadXML, ReadSource} {
			in := x
			if reflect.ValueOf(read).Pointer() == reflect.ValueOf(ReadSource).Pointer() {
				in = s
			}
			b, err := read(in)
			if (b == nil) == (err == nil) {
				t.Fatalf("block %v, error %v", b != nil, err)
			}
			if b != nil && len(Diff(b, b)) != 0 {
				t.Fatal("a block differs from itself")
			}
		}
	})
}
