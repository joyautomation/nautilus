package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A type's BOOLs are bits of SINTs Studio adds and hides. An import states
// which (@logix bit), and the writer puts the same type back.

// panelMembers are Panel's: members before, between and after two hosts,
// the second with a bit it does not use, and a BOOL array, which has none.
const panelMembers = `<Member Name="Speed" DataType="REAL" Dimension="0" Radix="Float" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="ZZZZZZZZZZPanel1" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="true" ExternalAccess="Read/Write"/>
<Member Name="Auto" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZPanel1" BitNumber="0" ExternalAccess="Read/Write"/>
<Member Name="Fault" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZPanel1" BitNumber="1" ExternalAccess="Read Only">
<Description>
<![CDATA[Any fault]]>
</Description>
</Member>
<Member Name="Count" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="Spare" DataType="BOOL" Dimension="32" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="ZZZZZZZZZZPanel6" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="true" ExternalAccess="Read/Write"/>
<Member Name="Ready" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZPanel6" BitNumber="0" ExternalAccess="Read/Write"/>
<Member Name="Held" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZPanel6" BitNumber="2" ExternalAccess="Read/Write"/>
<Member Name="Late" DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZPanel6" BitNumber="3" ExternalAccess="Read/Write"/>
<Member Name="Level" DataType="REAL" Dimension="0" Radix="Float" Hidden="false" ExternalAccess="Read/Write"/>`

const panelType = "<DataType Name=\"Panel\" Family=\"NoFamily\" Class=\"User\">\n<Members>\n" + panelMembers + "\n</Members>\n</DataType>"

// panelL5K is p1's data as the controller packs it: Fault set in the first
// host (bit 1: 2), Ready and Late in the second (bits 0 and 3: 9).
const panelL5K = `[1.50000000e+000,2,7,0,9,2.50000000e+000]`

// panelUpload is the definitions fixture with members as Panel's, and a
// controller tag p1 of it that the routine names.
func panelUpload(t *testing.T, members string) string {
	t.Helper()
	bools := `<ArrayMember Name="Spare" DataType="BOOL" Dimensions="32" Radix="Decimal">` + "\n"
	for i := range 32 {
		bools += `<Element Index="[` + strconv.Itoa(i) + `]" Value="0"/>` + "\n"
	}
	bools += "</ArrayMember>\n"
	tag := `<Tag Name="p1" TagType="Base" DataType="Panel" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[` + panelL5K + `]]>
</Data>
<Data Format="Decorated">
<Structure DataType="Panel">
<DataValueMember Name="Speed" DataType="REAL" Radix="Float" Value="1.5"/>
<DataValueMember Name="Auto" DataType="BOOL" Value="0"/>
<DataValueMember Name="Fault" DataType="BOOL" Value="1"/>
<DataValueMember Name="Count" DataType="DINT" Radix="Decimal" Value="7"/>
` + bools + `<DataValueMember Name="Ready" DataType="BOOL" Value="1"/>
<DataValueMember Name="Held" DataType="BOOL" Value="0"/>
<DataValueMember Name="Late" DataType="BOOL" Value="1"/>
<DataValueMember Name="Level" DataType="REAL" Radix="Float" Value="2.5"/>
</Structure>
</Data>
</Tag>
`
	doc := readText(t, defsUpload)
	for _, r := range [][2]string{
		{`<DataType Name="BatchPlan"`, strings.Replace(panelType, panelMembers, members, 1) + "\n" + `<DataType Name="BatchPlan"`},
		{"\n<Tags/>\n", "\n<Tags>\n" + tag + "</Tags>\n"},
		{"GT(s1.Out,10.0)OTE(Lamp);", "GT(s1.Out,10.0)XIC(p1.Fault)OTE(Lamp);"},
	} {
		if strings.Count(doc, r[0]) != 1 {
			t.Fatalf("the fixture does not have %s once", r[0])
		}
		doc = strings.Replace(doc, r[0], r[1], 1)
	}
	up := filepath.Join(t.TempDir(), "panel.L5X")
	if err := os.WriteFile(up, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return up
}

// pack is a Panel tag's data as the controller packs it by the definition
// in doc: an element per stored member, each host the bits that lie over
// it, taken from the tag's Decorated data. It reads doc's own text, and
// nothing of the writer's.
func pack(t *testing.T, doc, tag string) string {
	t.Helper()
	body := regexp.MustCompile(`(?s)<Tag Name="` + tag + `".*?</Tag>`).FindString(doc)
	vals := map[string]string{}
	for _, m := range regexp.MustCompile(`<DataValueMember Name="(\w+)"[^>]* Value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		vals[m[1]] = m[2]
	}
	attr := func(el, name string) string {
		m := regexp.MustCompile(` ` + name + `="([^"]*)"`).FindStringSubmatch(el)
		if m == nil {
			return ""
		}
		return m[1]
	}
	var out []string
	at := map[string]int{} // a host's place in out
	for _, el := range regexp.MustCompile(`<Member [^>]*>`).FindAllString(element(t, doc, "Panel"), -1) {
		name, host := attr(el, "Name"), attr(el, "Target")
		switch {
		case host != "":
			i, ok := at[host]
			if !ok {
				t.Fatalf("%s lies over %s, which is not ahead of it", name, host)
			}
			if vals[name] == "1" {
				n, _ := strconv.Atoi(out[i])
				bit, _ := strconv.Atoi(attr(el, "BitNumber"))
				out[i] = strconv.Itoa(n | 1<<bit)
			}
		case attr(el, "DataType") == "REAL":
			f, err := strconv.ParseFloat(vals[name], 64)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			out = append(out, strings.NewReplacer("e+00", "e+000").Replace(strconv.FormatFloat(f, 'e', 8, 64)))
		case vals[name] != "":
			out = append(out, vals[name])
		default: // a host, or the BOOL array (all clear here)
			at[name] = len(out)
			out = append(out, "0")
		}
	}
	return "[" + strings.Join(out, ",") + "]"
}

func TestLogixTypeGoesBackWithItsBitHosts(t *testing.T) {
	up := panelUpload(t, panelMembers)
	if got := pack(t, readText(t, up), "p1"); got != panelL5K {
		t.Fatalf("the upload's own data packs to %s, and its L5K is %s", got, panelL5K)
	}
	proj := importOf(t, up)
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	// Element for element and attribute for attribute, in the same order.
	if got := element(t, doc, "Panel"); got != panelType {
		t.Errorf("Panel is written as\n%s\nwant\n%s", got, panelType)
	}
	out, _ := diffAll(t, proj, up)
	for _, want := range []string{`udt Panel`, `udt-member Panel\.ZZZZZZZZZZPanel1`, `udt-member Panel\.Fault`, `udt-member Panel\.ZZZZZZZZZZPanel6`, `udt-member Panel\.Late`, `tag p1`} {
		if !regexp.MustCompile(`SAME\s+` + want + `\n`).MatchString(out) {
			t.Errorf("the diff does not have %s SAME:\n%s", want, out)
		}
	}
	// The value of every BOOL is the bit it was.
	if got := pack(t, doc, "p1"); got != panelL5K {
		t.Errorf("the tag written packs to %s, want the controller's %s", got, panelL5K)
	}
	// Each value the project sets, in the tag file or as the type's start
	// value, goes to its own bit: Held is bit 2 of the second host.
	for _, c := range []struct{ name, file, old, new, want string }{
		{"a start value in the tag file", "tags/logix.yaml", "Fault: true, Held: false", "Fault: false, Held: true", "[1.50000000e+000,0,7,0,13,2.50000000e+000]"},
		{"a start value of the type", "lib/logix_types.st", "Held : BOOL;", "Held : BOOL := TRUE;", "[1.50000000e+000,2,7,0,13,2.50000000e+000]"},
	} {
		proj := importOf(t, up)
		if c.file != "tags/logix.yaml" { // the tag file's value would win
			editOnce(t, filepath.Join(proj, "tags", "logix.yaml"), " Held: false,", "")
		}
		editOnce(t, filepath.Join(proj, c.file), c.old, c.new)
		doc, said, code := writeLine(t, proj)
		if code != 0 {
			t.Fatalf("%s: exit %d:\n%s", c.name, code, said)
		}
		if got := pack(t, doc, "p1"); got != c.want {
			t.Errorf("%s: the tag written packs to %s, want %s", c.name, got, c.want)
		}
	}
}

// A download keeps the controller's values and --reset-values sends the
// project's: each lands on its own bit either way.
func TestLogixDownloadValuesOfATypeWithBitHosts(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	up := panelUpload(t, panelMembers)
	running := readText(t, up)
	for _, v := range [][2]string{
		{`Name="Fault" DataType="BOOL" Value="1"`, `Name="Fault" DataType="BOOL" Value="0"`},
		{`Name="Held" DataType="BOOL" Value="0"`, `Name="Held" DataType="BOOL" Value="1"`},
		{`<![CDATA[` + panelL5K + `]]>`, `<![CDATA[[1.50000000e+000,0,7,0,13,2.50000000e+000]]]>`},
	} {
		if strings.Count(running, v[0]) != 1 {
			t.Fatalf("the upload does not have %s once", v[0])
		}
		running = strings.Replace(running, v[0], v[1], 1)
	}
	for _, c := range []struct {
		name, want string
		args       []string
		late       string // the bit the project puts Late on
	}{
		{"keeping the controller's", "[1.50000000e+000,0,7,0,13,2.50000000e+000]", nil, "3"},
		{"--reset-values", panelL5K, []string{"--reset-values"}, "3"},
		// Ready, Held and Late are set; the controller's packed 13 has Late
		// on bit 3, where the project now has nothing.
		{"keeping them with a bit moved by hand", "[1.50000000e+000,0,7,0,21,2.50000000e+000]", nil, "4"},
	} {
		f, url, stop := newFakeLogixd(t)
		f.controllerL5X, f.mode = running, "Program"
		proj := importOf(t, up)
		if c.late != "3" {
			editOnce(t, filepath.Join(proj, "lib", "logix_types.st"), "ZZZZZZZZZZPanel6.3", "ZZZZZZZZZZPanel6."+c.late)
		}
		editOnce(t, filepath.Join(proj, "nautilus.yaml"), "    controller: Mini\n", "    controller: Mini\n    agent: "+url+"\n    comm-path: "+flagPath+"\n    downloads: allowed\n    writes: allowed\n")
		editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + "\naudit:\n  path: " + t.TempDir() + "\n" })
		run := func(args ...string) string {
			out := ""
			said, _ := captureStderr(t, func() int {
				code := 0
				out = captureStdout(t, func() int {
					code = runLogixDeploy(append(append(append([]string{"--download"}, c.args...), args...), proj))
					return code
				})
				return code
			})
			return out + said
		}
		said := run()
		m := planTokenRe.FindStringSubmatch(said)
		if m == nil {
			t.Fatalf("%s: no plan:\n%s", c.name, said)
		}
		for _, line := range []string{"kept by name: Panel is packed otherwise than on the controller (p1)", "data type Panel: packed otherwise than on the controller, and the download writes the project's layout over it"} {
			if strings.Contains(said, line) != (c.late != "3") {
				t.Errorf("%s: the plan says %q when it should not, or does not when it should:\n%s", c.name, line, said)
			}
		}
		f.files, f.seen = map[string][]byte{}, nil
		said = run("--yes", "--program-mode", "--confirm", m[1], "--plan", m[2])
		// The stand-in's controller does not take the project, so the end is
		// the verify's; what was sent is what counts.
		if !slices.ContainsFunc(f.seen, func(s string) bool { return strings.HasSuffix(s, "/download") }) {
			t.Fatalf("%s: nothing was downloaded:\n%s", c.name, said)
		}
		got := ""
		for name, raw := range f.files {
			if strings.HasSuffix(name, "/Mini.skeleton.L5X") {
				got = pack(t, string(raw), "p1")
				tag := regexp.MustCompile(`(?s)<Tag Name="p1".*?</Tag>`).FindString(string(raw))
				if strings.Contains(tag, `Format="L5K"`) && c.late != "3" {
					t.Errorf("%s: the controller's packed data is sent under another packing:\n%s", c.name, tag)
				}
				if element(t, string(raw), "Panel") != strings.Replace(panelType, `BitNumber="3"`, `BitNumber="`+c.late+`"`, 1) {
					t.Errorf("%s: Panel is sent as\n%s", c.name, element(t, string(raw), "Panel"))
				}
			}
		}
		if got != c.want {
			t.Errorf("%s: p1 is sent as %s, want %s\n%s", c.name, got, c.want, said)
		}
		stop()
	}
}

// Data the import keeps in the controller's packed form (an instance whose
// block has a local Panel) goes back beside the same definition of Panel,
// so each bit of it means what it did.
func TestLogixKeptDataOfATypeWithBitHosts(t *testing.T) {
	const packed = "[1,0.00000000e+000,0.00000000e+000,2.00000000e+000," + panelL5K + "]"
	up := panelUpload(t, panelMembers)
	zero := regexp.MustCompile(`(?s)<Structure DataType="Panel">.*?</Structure>`).FindString(readText(t, up))
	zero = regexp.MustCompile(`Value="[\d.]+"/>`).ReplaceAllStringFunc(zero, func(v string) string {
		if strings.Contains(v, ".") {
			return `Value="0.0"/>`
		}
		return `Value="0"/>`
	})
	editOnce(t, up, "</DefaultData>\n</LocalTag>\n</LocalTags>\n<Routines>\n<Routine Name=\"Logic\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[MUL(Raw,Gain,Out);",
		"</DefaultData>\n</LocalTag>\n<LocalTag Name=\"St\" DataType=\"Panel\" ExternalAccess=\"None\">\n<DefaultData Format=\"Decorated\">\n"+zero+"\n</DefaultData>\n</LocalTag>\n</LocalTags>\n<Routines>\n<Routine Name=\"Logic\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[MUL(Raw,Gain,Out);")
	editOnce(t, up, "<Tag Name=\"s1\" TagType=\"Base\" DataType=\"Scaler\" Constant=\"false\" ExternalAccess=\"Read/Write\">\n",
		"<Tag Name=\"s1\" TagType=\"Base\" DataType=\"Scaler\" Constant=\"false\" ExternalAccess=\"Read/Write\">\n<Data Format=\"L5K\">\n<![CDATA["+packed+"]]>\n</Data>\n")
	proj := importOf(t, up)
	dropSource(t, proj, "LevelWatch") // built on Scaler, and not what this is about
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	if got := regexp.MustCompile(`(?s)<Tag Name="s1".*?</Tag>`).FindString(doc); !strings.Contains(got, packed) {
		t.Errorf("the instance's packed data is not the controller's:\n%s", got)
	}
	if got := element(t, doc, "Panel"); got != panelType {
		t.Errorf("and Panel is written as\n%s\nwant\n%s", got, panelType)
	}
}

// What an edit leaves is written with the hosts while it still is the shape
// Studio makes; else as BOOLs, as a type nobody imported.
func TestLogixTypeWithBitHostsEdited(t *testing.T) {
	up := panelUpload(t, panelMembers)
	const late = "    (* @logix bit: ZZZZZZZZZZPanel6.3 *)\n    Late : BOOL;\n"
	for _, c := range []struct {
		name, old, new string
		hosts          bool
	}{
		{"a member taken out", late, "", true},
		{"a member renamed", "Late : BOOL;", "Tardy : BOOL;", true},
		{"a member on a free bit", late, "    (* @logix bit: ZZZZZZZZZZPanel6.3 *)\n    Late : BOOL;\n    (* @logix bit: ZZZZZZZZZZPanel6.4 *)\n    More : BOOL;\n", true},
		{"a DINT added", late, late + "    More : DINT;\n", true},
		{"a BOOL added", late, late + "    More : BOOL;\n", false},
		{"a bit used twice", "Panel6.3", "Panel6.2", false},
		{"bits out of order", "Panel6.3", "Panel6.1", false},
		{"a member between two bits of one host", late, "    More : DINT;\n" + late, false},
		{"a host with a member's name", "ZZZZZZZZZZPanel6.3", "Count.3", false},
		{"a host spelled another way", "ZZZZZZZZZZPanel6.2", "zzzzzzzzzzPANEL6.2", true},
		{"a host spelled another way and not next to it", late, "    More : DINT;\n    (* @logix bit: zzzzzzzzzzpanel6.3 *)\n    Late : BOOL;\n", false},
		{"a mark deleted", "    (* @logix bit: ZZZZZZZZZZPanel6.3 *)\n", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := importOf(t, up)
			editOnce(t, filepath.Join(proj, "lib", "logix_types.st"), c.old, c.new)
			doc, said, code := writeLine(t, proj)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, said)
			}
			got := element(t, doc, "Panel")
			hosts, bits := strings.Count(got, `DataType="SINT"`), strings.Count(got, `DataType="BIT"`)
			if c.hosts && (hosts != 2 || bits == 0 || strings.Contains(got, `DataType="BOOL" Dimension="0"`)) {
				t.Errorf("its hosts are gone:\n%s", got)
			}
			if !c.hosts && (hosts != 0 || bits != 0) {
				t.Errorf("it is no longer the shape Studio makes, and was written with hosts:\n%s", got)
			}
			if c.name == "a host spelled another way" && got != panelType {
				t.Errorf("one host, by its first spelling, is the controller's type; written:\n%s", got)
			}
		})
	}
}

// A bit on a member that is no BOOL is refused by name.
func TestLogixBitOnAMemberThatIsNoBOOL(t *testing.T) {
	proj := importOf(t, panelUpload(t, panelMembers))
	editOnce(t, filepath.Join(proj, "lib", "logix_types.st"), "Late : BOOL;", "Late : DINT;")
	doc, said, code := writeLine(t, proj)
	if code == 0 || doc != "" || !strings.Contains(said, "type Panel member Late: @logix bit is for a BOOL member, and this one is not") {
		t.Errorf("exit %d:\n%s", code, said)
	}
}

// A host's name is a Logix name, and one Logix would refuse is refused here.
func TestLogixBitOfAHostWithABadName(t *testing.T) {
	proj := importOf(t, panelUpload(t, panelMembers))
	editFile(t, filepath.Join(proj, "lib", "logix_types.st"), func(s string) string {
		return strings.ReplaceAll(s, "ZZZZZZZZZZPanel6.", "ZZZ__Panel6.")
	})
	doc, said, code := writeLine(t, proj)
	if code == 0 || doc != "" || !strings.Contains(said, "ZZZ__Panel6: a Logix tag name cannot have consecutive or trailing underscores") {
		t.Errorf("exit %d:\n%s", code, said)
	}
}

// A project imported before its types stated their bits writes what it did.
func TestLogixTypeImportedWithoutBits(t *testing.T) {
	up := panelUpload(t, panelMembers)
	proj := importOf(t, up)
	types := filepath.Join(proj, "lib", "logix_types.st")
	editFile(t, types, func(s string) string {
		s = regexp.MustCompile(`, bit: \w+\.\d`).ReplaceAllString(s, "")
		return regexp.MustCompile(`(?m)^\s*\(\* @logix bit: \w+\.\d \*\)\n`).ReplaceAllString(s, "")
	})
	if strings.Contains(readText(t, types), "bit:") {
		t.Fatal("a bit is left in the types")
	}
	dropDefinitions(t, proj) // such a project is older than these too
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	got := element(t, doc, "Panel")
	for _, want := range []string{"Auto", "Fault", "Ready", "Held", "Late"} {
		if !strings.Contains(got, `<Member Name="`+want+`" DataType="BOOL" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess=`) {
			t.Errorf("%s is not the BOOL it was written as:\n%s", want, got)
		}
	}
	if strings.Contains(got, "BIT") || strings.Contains(got, "ZZZZ") {
		t.Errorf("a host nobody stated:\n%s", got)
	}
}

// Bits of another shape than Studio's are named by the import and stated
// for no member of the type.
func TestLogixImportNamesBitsItCannotState(t *testing.T) {
	host := `<Member Name="ZZZZZZZZZZPanel1" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="true" ExternalAccess="Read/Write"/>`
	for name, c := range map[string]struct{ old, new, want string }{
		"a wider host":    {host, strings.Replace(host, `"SINT"`, `"DINT"`, 1), "ZZZZZZZZZZPanel1 holds bits of it and is not the hidden SINT Studio adds"},
		"a visible host":  {host, strings.Replace(host, `Hidden="true"`, `Hidden="false"`, 1), "ZZZZZZZZZZPanel1 holds bits of it"},
		"a Hex host":      {host, strings.Replace(host, `"Decimal"`, `"Hex"`, 1), "ZZZZZZZZZZPanel1 holds bits of it"},
		"a closed host":   {host, strings.Replace(host, `"Read/Write"`, `"None"`, 1), "ZZZZZZZZZZPanel1 holds bits of it"},
		"bits reversed":   {`Target="ZZZZZZZZZZPanel1" BitNumber="0"`, `Target="ZZZZZZZZZZPanel1" BitNumber="5"`, "Fault is bit 1 of ZZZZZZZZZZPanel1, and does not follow it in the order of the bits"},
		"a bit above 7":   {`Target="ZZZZZZZZZZPanel6" BitNumber="3"`, `Target="ZZZZZZZZZZPanel6" BitNumber="9"`, "Late is bit 9 of ZZZZZZZZZZPanel6"},
		"a BOOL of none":  {`DataType="BIT" Dimension="0" Radix="Decimal" Hidden="false" Target="ZZZZZZZZZZPanel6" BitNumber="3"`, `DataType="BOOL" Dimension="0" Radix="Decimal" Hidden="false"`, "Late is a BOOL of no host"},
		"a host far away": {`Target="ZZZZZZZZZZPanel6" BitNumber="3"`, `Target="ZZZZZZZZZZPanel1" BitNumber="3"`, "Late is bit 3 of ZZZZZZZZZZPanel1, and does not follow it"},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(panelMembers, c.old) != 1 {
				t.Fatalf("Panel does not have %s once", c.old)
			}
			up := panelUpload(t, strings.Replace(panelMembers, c.old, c.new, 1))
			proj := filepath.Join(t.TempDir(), "p")
			said, code := capture(t, func() int { return runLogix([]string{"import", "--project", proj, up}) })
			if code != 0 || !strings.Contains(said, "bit-host: Panel: "+c.want) || !strings.Contains(said, "a write of the type sends plain BOOLs") {
				t.Errorf("exit %d, and the import does not say %q:\n%s", code, c.want, said)
			}
			if types := readText(t, filepath.Join(proj, "lib", "logix_types.st")); regexp.MustCompile(`bit: ZZZZZZZZZZPanel`).MatchString(types) {
				t.Errorf("it states some of them:\n%s", types)
			}
		})
	}
	// A type with none says nothing.
	proj := filepath.Join(t.TempDir(), "p")
	if said, _ := capture(t, func() int { return runLogix([]string{"import", "--project", proj, panelUpload(t, panelMembers)}) }); strings.Contains(said, "bit-host") {
		t.Errorf("a note for a type whose bits are stated:\n%s", said)
	}
}

// A type's member may be called any word of the language, and and, or, not,
// xor and mod are Logix's for no other name: an upload with members Mod and
// And imports and writes back the same, the rung that names them too.
func TestLogixMembersCalledLikeOperatorsGoBack(t *testing.T) {
	up := panelUpload(t, panelMembers)
	doc := readText(t, up)
	// Panel's Count and Level, and p1's data of them; no other tag or type.
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`(?s)<DataType Name="Panel".*?</DataType>`), regexp.MustCompile(`(?s)<Tag Name="p1".*?</Tag>`)} {
		part := re.FindString(doc)
		if part == "" {
			t.Fatal("the fixture has no Panel or p1")
		}
		doc = strings.Replace(doc, part, strings.NewReplacer(`Name="Count"`, `Name="Mod"`, `Name="Level"`, `Name="And"`).Replace(part), 1)
	}
	if !strings.Contains(doc, "XIC(p1.Fault)") {
		t.Fatal("the fixture has no rung on p1")
	}
	doc = strings.Replace(doc, "XIC(p1.Fault)", "XIC(p1.Fault)GT(p1.And,1.0)GT(p1.Mod,1)", 1)
	if err := os.WriteFile(up, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	out, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	for _, want := range []string{`<Member Name="Mod" `, `<Member Name="And" `, `GT(p1.And,1.0)GT(p1.Mod,1)`} {
		if !strings.Contains(out, want) {
			t.Errorf("what is written lacks %s", want)
		}
	}
	diff, _ := diffAll(t, proj, up)
	for _, want := range []string{`udt-member Panel\.Mod`, `udt-member Panel\.And`, `tag p1`} {
		if !regexp.MustCompile(`SAME\s+` + want + `\n`).MatchString(diff) {
			t.Errorf("the diff does not have %s SAME:\n%s", want, diff)
		}
	}
	if !regexp.MustCompile(`\d+ items: \d+ SAME, 0 EQUIVALENT-TEXT, 0 CHANGED, 0 REFUSED, 0 NOT-CARRIED`).MatchString(diff) {
		t.Errorf("the diff finds a difference:\n%s", diff)
	}
}
