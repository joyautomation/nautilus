package writer

// The definitions a project carries as its controller has them: the
// Add-On Instructions and user-defined types no program of the project
// uses. The writer emits a definition from its nautilus source only when
// something it writes uses it, so without these a download would drop the
// others from the controller. `naut logix import` keeps them, element for
// element, in an L5X of the project's own (target.logix.definitions,
// definitions.L5X), and the writer puts them back unchanged.
//
// Which of them go, and what stands in the way of one, is decided once for
// the whole project by the caller (cmd/naut, which can compare two
// definitions: this package cannot import logix/diff). The writer places
// what it is given and never decides on its own: Carried.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/st"
)

// DefinitionsRule is logix/definitions: the file of carried definitions
// (target.logix.definitions) is not the one the import wrote, or a
// definition in it cannot go back as it is.
const DefinitionsRule = ruleDefinitions

// Definition is one user-defined type or Add-On Instruction of a
// definitions file.
type Definition struct {
	Name string
	// AOI: an Add-On Instruction, else a data type.
	AOI bool
	// Uses are the types its members, parameters and local tags name, as
	// the export spells them, atomic and firmware types included.
	Uses []string
	// XML is the element as the file has it.
	XML string
}

// Carried is what a whole-project write sends as the controller had it.
type Carried struct {
	// File names the L5X they came from, for diagnostics.
	File string
	// Definitions go out unchanged, types and Add-On Instructions each
	// after the ones the writer writes itself, in this order: the upload's.
	// Logix refuses an Add-On Instruction that stands before one it uses,
	// and this order never has one: what a written one is built on is
	// written with it, ahead of it, and an export has its own in order.
	Definitions []Definition
	// Written are the definitions of the file the decision counted as
	// written from the project's source. A write that has no use for one
	// is of another text than the decision was made on, and would leave it
	// out: refused by name.
	Written []string
	// Withheld are the refused ones the project does not write from source
	// either: a write that sends none of this leaves the controller's own.
	Withheld []Definition
	// Refused are the reasons a whole-project write is refused, each
	// naming its definition: one that cannot go back as it was is never
	// left out without a word.
	Refused []string
	// Undecided is why it is not known which definitions go, "" when it
	// is: part of the project does not render. A whole-project write that
	// nothing else stops is refused with it.
	Undecided string
	// Tags are the tags whose data goes back as the import's upload had
	// it (keptdata.go), where a write writes their data at all.
	Tags []KeptTag
	// TagsFrom is the moment of the upload the tags' data is from, as its
	// export dated it; "" when it did not.
	TagsFrom string
	// Instead are definitions a program uses, written from source, that go
	// as the controller had them in the place of the writer's own: the two
	// differ only in default data the controller's packed L5K form alone
	// holds, and the source was not edited.
	Instead []Definition
	// Unsent are the tags the import kept whose data does not go, with why:
	// they start at the project's value where a write writes one.
	Unsent []UnsentTag
}

// UnsentTag is a tag of Carried.Unsent.
type UnsentTag struct {
	Label, Why string
}

// Settled is c without what refuses a write: the definitions that can go
// back, for a comparison, which names the others itself.
func (c *Carried) Settled() *Carried {
	if c == nil {
		return nil
	}
	return &Carried{File: c.File, Definitions: c.Definitions, Instead: c.Instead, Tags: c.Tags, TagsFrom: c.TagsFrom, Unsent: c.Unsent}
}

// insteadOf is the definition that goes in the place of the writer's own
// of that name (Instead).
func (c *Carried) insteadOf(name string) (Definition, bool) {
	if c == nil {
		return Definition{}, false
	}
	for _, d := range c.Instead {
		if strings.EqualFold(d.Name, name) {
			return d, true
		}
	}
	return Definition{}, false
}

// TagsOnly is the tags' data of c alone, nil for none: for a write of one
// part of a project whose definitions another part speaks for.
func (c *Carried) TagsOnly() *Carried {
	if c == nil || len(c.Tags)+len(c.Unsent) == 0 {
		return nil
	}
	return &Carried{File: c.File, Tags: c.Tags, TagsFrom: c.TagsFrom, Unsent: c.Unsent}
}

// AsTheControllerHas is every definition that only the controller's copy
// speaks for, the withheld ones too: what an edit that sends none of them is
// compared with. For a comparison only; its order is no order to write.
func (c *Carried) AsTheControllerHas() *Carried {
	if c == nil || len(c.Definitions)+len(c.Withheld) == 0 {
		return nil
	}
	return &Carried{File: c.File, Definitions: append(append([]Definition{}, c.Definitions...), c.Withheld...)}
}

// ParseDefinitions reads a definitions file: every user-defined type and
// Add-On Instruction in it, types first, in the file's order.
func ParseDefinitions(file string, raw []byte) ([]Definition, error) {
	f, err := l5x.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if f.Controller == nil {
		return nil, fmt.Errorf("%s: no controller in it; it holds the definitions `naut logix import` found", file)
	}
	return DefinitionsOf(f.Controller), nil
}

// DefinitionsOf are a controller's user-defined types and Add-On
// Instructions, source-protected ones too, types first, each kind in the
// export's order.
func DefinitionsOf(c *l5x.Controller) []Definition {
	var out []Definition
	for _, d := range c.DataTypes {
		if !d.User() {
			continue
		}
		def := Definition{Name: d.Name, XML: d.XML}
		for _, m := range d.Members {
			def.Uses = append(def.Uses, m.DataType)
		}
		out = append(out, def)
	}
	encoded := c.EncodedAOIs
	upTo := func(aois int) { // the source-protected ones ahead of the next
		for ; len(encoded) > 0 && encoded[0].After <= aois; encoded = encoded[1:] {
			e := encoded[0]
			out = append(out, Definition{Name: e.Name, AOI: true, Uses: e.Uses, XML: e.XML})
		}
	}
	for i, a := range c.AOIs {
		upTo(i)
		def := Definition{Name: a.Name, AOI: true, XML: a.XML}
		for _, p := range a.Parameters {
			def.Uses = append(def.Uses, p.DataType)
		}
		for _, t := range a.LocalTags {
			def.Uses = append(def.Uses, t.DataType)
		}
		out = append(out, def)
	}
	upTo(len(c.AOIs))
	return out
}

// DefinitionsSum is the hash a project records of its definitions file
// (target.logix.definitions.sha256). Line ends are read as LF, so a
// checkout that turns them into CRLF is still the same file.
func DefinitionsSum(raw []byte) string {
	return sum(strings.ReplaceAll(string(raw), "\r\n", "\n"))
}

// DefinitionSources are a project's libraries, read once for the hash of
// each definition's nautilus source.
type DefinitionSources struct {
	blocks, types map[string]string // lower-cased name → source
}

// NewDefinitionSources reads the libraries. The first one that declares a
// name is its source, as for the writer.
func NewDefinitionSources(libs []string) *DefinitionSources {
	s := &DefinitionSources{blocks: map[string]string{}, types: map[string]string{}}
	for _, lib := range libs {
		for _, b := range fbcatalog.ScanSigs(lib) {
			if k := strings.ToLower(b.Name); s.blocks[k] == "" {
				s.blocks[k] = lib
			}
		}
		prog, err := st.Parse(lib)
		if err != nil {
			continue
		}
		lines := strings.Split(lib, "\n")
		for _, td := range prog.TypeDecls {
			if k := strings.ToLower(td.Name); s.types[k] == "" {
				s.types[k] = typeSource(lines, td)
			}
		}
	}
	return s
}

// Sum is the hash of one definition's nautilus source, "" when no library
// declares it: the library that declares an Add-On Instruction's
// FUNCTION_BLOCK (the import gives each its own file), and a type's own
// declaration alone, since the import puts every type in one file and an
// edit of another type is not an edit of this one. Line ends and spaces at a
// line's end do not count.
func (s *DefinitionSources) Sum(d Definition) string {
	from := s.types
	if d.AOI {
		from = s.blocks
	}
	text := from[strings.ToLower(l5x.Ident(d.Name))]
	if text == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return sum(strings.TrimSpace(strings.Join(lines, "\n")))
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// typeSource is the lines of a type's declaration, "" for one that is not
// in them: to its END_STRUCT, or its one line for an alias (a string type).
func typeSource(lines []string, td st.TypeDecl) string {
	at := td.Pos.Line - 1
	if at < 0 || at >= len(lines) {
		return ""
	}
	end := at
	if _, ok := td.Type.(*st.StructType); ok {
		for end < len(lines)-1 && !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(lines[end])), "END_STRUCT") {
			end++
		}
	}
	return strings.Join(lines[at:end+1], "\n")
}

// refuseUnsendable is what a document of the whole project cannot be sent
// with: the definitions the caller refuses (refuseCarried), and a block that
// is here without a local tag the controller's has (@logix not-carried),
// since sending it takes the tag out of the controller's Add-On Instruction.
// A partial of one routine sends no block and does not ask.
func (lw *lowered) refuseUnsendable() {
	lw.refuseCarried()
	if lw.opts.NeverSentWhole {
		return
	}
	for _, a := range lw.aoiOrder {
		if a.header.NotCarried != "" {
			lw.diag(ruleDefinitions, 0, "", "%s is here without its local tag(s) %s: nautilus has no declaration for their type (it is source-protected, or one nautilus cannot declare), so the import left them out, and sending the block would take them out of the controller's. If you have declared them yourself, delete the `@logix not-carried` line. %s", a.Name, a.header.NotCarried, onlyRoutines(a.Name))
		}
	}
	for _, u := range lw.writtenTypes() {
		if u.NotCarried != "" {
			lw.diag(ruleDefinitions, u.Line, "", "type %s is here without its member(s) %s: nautilus has no declaration for their type (an Add-On Instruction, or one that is source-protected), so the import left them out, and sending the type would take them out of the controller's. If you have declared them yourself, delete the `@logix not-carried` line. %s", u.Name, u.NotCarried, onlyRoutines(u.Name))
		}
	}
}

// onlyRoutines is what still goes where a block or a type cannot be sent.
func onlyRoutines(name string) string {
	return "A project that records its Logix programs (target.logix.programs) still sends its routines, online, with `naut logix write --onto` or by a download, and leaves the controller's " + name + " as it is; for any other, make the change in Studio"
}

// refuseCarried is the project's refusals (Carried.Refused) as
// diagnostics, and a definition both written and carried, or neither, as
// one: the caller decided on another project than this one, such as the
// saved file of a program whose text an editor sent.
func (lw *lowered) refuseCarried() {
	c := lw.opts.Definitions
	if c == nil {
		return
	}
	for _, why := range c.Refused {
		lw.diag(ruleDefinitions, 0, "", "%s", why)
	}
	if c.Undecided != "" && len(lw.diags) == 0 {
		lw.diag(ruleDefinitions, 0, "", "which definitions of %s go back cannot be decided, so nothing is written: %s", c.File, c.Undecided)
	}
	lowered := len(lw.diags) == 0 // else what the program uses is not all known
	written := map[string]bool{}
	for _, n := range lw.writtenDefinitions() {
		written[strings.ToLower(n)] = true
	}
	for _, n := range c.Written {
		if lowered && !written[strings.ToLower(n)] {
			lw.diag(ruleDefinitions, 0, "", "%s would be left out: the project as saved uses it, and the program text to write does not. Save the program first, so that what goes back from %s is decided on the same text", n, c.File)
		}
	}
	for _, d := range c.Definitions {
		if written[strings.ToLower(d.Name)] {
			lw.diag(ruleDefinitions, 0, "", "%s: %s would be written twice, from the project's source and as the controller had it", c.File, d.Name)
		}
	}
}

// writtenDefinitions are the user-defined types and Add-On Instructions
// the lowering writes from source.
func (lw *lowered) writtenDefinitions() []string {
	var out []string
	for _, t := range lw.usedStr {
		out = append(out, t.Name)
	}
	for _, u := range lw.writtenTypes() {
		out = append(out, u.Name)
	}
	for _, a := range lw.aoiOrder {
		out = append(out, a.Name)
	}
	return out
}

// section is the carried elements of one kind, each on lines of its own;
// "" for none. Their line ends are made the writer's (XML reads CRLF as LF).
func (c *Carried) section(aoi bool) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	for _, d := range c.Definitions {
		if d.AOI == aoi {
			b.WriteString(strings.ReplaceAll(strings.TrimSpace(d.XML), "\r\n", "\n"))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// WriteDefinitions is the carried definitions as a document of their own:
// the part of a project of several Logix routines (target.logix.programs)
// that no routine's write speaks for, as WriteSchedule is its schedule.
func WriteDefinitions(controller string, c *Carried) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
	fmt.Fprintf(&b, `<RSLogix5000Content SchemaRevision="1.0" TargetName="%s" TargetType="Controller" ContainsContext="false">`+"\n", attr(controller))
	fmt.Fprintf(&b, `<Controller Use="Target" Name="%s">`+"\n", attr(controller))
	b.WriteString("<DataTypes>\n" + c.section(false) + "</DataTypes>\n")
	b.WriteString("<AddOnInstructionDefinitions>\n" + c.section(true) + "</AddOnInstructionDefinitions>\n")
	b.WriteString("</Controller>\n</RSLogix5000Content>\n")
	return []byte(b.String())
}
