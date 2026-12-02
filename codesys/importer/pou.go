package importer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/plcopen"
	"github.com/joyautomation/nautilus/lang/st"
)

// pous writes each ST POU of the export as a nautilus file: a program at the
// project root, a function or function block in lib/. A POU that cannot be
// carried whole is left out and a note names why; nothing is half-written.
func (im *importer) pous(f *plcopen.File) {
	im.fbs = map[string]bool{}
	im.refusedFB = map[string]bool{}
	for _, p := range f.POUs {
		if p.Kind == "functionBlock" {
			im.fbs[strings.ToUpper(p.Name)] = true
		}
	}
	// A function block that cannot be imported takes every POU that uses it
	// with it, and that can chain: convert silently until no new function
	// block drops, then once more for the files and the notes.
	base, retain := len(im.p.Notes), im.localRetain
	for changed := true; changed; {
		changed = false
		for _, p := range f.POUs {
			if p.Kind != "functionBlock" || im.refusedFB[strings.ToUpper(p.Name)] {
				continue
			}
			if _, ok := im.convert(p); !ok {
				im.refusedFB[strings.ToUpper(p.Name)] = true
				changed = true
			}
		}
	}
	im.p.Notes, im.localRetain = im.p.Notes[:base], retain
	used := map[string]string{
		"lib/codesys_types.st": "the generated types file", "lib/codesys_constants.st": "the generated constants file",
		"nautilus.yaml": "the manifest",
	}
	im.programFile = map[string]string{}
	for _, p := range f.POUs {
		im.p.POUs++
		text, ok := im.convert(p)
		if !ok {
			continue
		}
		dir, ext := "lib/", map[string]string{"LD": ".ld", "FBD": ".fbd", "SFC": ".sfc"}[p.Body.Lang]
		if ext == "" {
			ext = ".st"
		}
		if p.Kind == "program" {
			dir = ""
		}
		path := dir + p.Name + ext
		if prev, clash := used[strings.ToLower(path)]; clash || reservedFileName(p.Name) {
			alt := path
			for n := 2; ; n++ {
				alt = fmt.Sprintf("%s%s_%d%s", dir, p.Name, n, ext)
				if _, taken := used[strings.ToLower(alt)]; !taken {
					break
				}
			}
			im.p.note(p.Name, "rename", "its file %s would collide with %s (or is a reserved file name); written as %s", path, orSomething(prev), alt)
			path = alt
		}
		used[strings.ToLower(path)] = "the file for " + p.Name
		if p.Kind == "program" {
			im.programFile[strings.ToUpper(p.Name)] = path
		}
		im.p.Files[path] = []byte(text)
		im.p.Imported++
	}
}

func orSomething(s string) string {
	if s == "" {
		return "another file"
	}
	return s
}

// reservedFileName reports a name Windows will not use for a file.
func reservedFileName(name string) bool {
	switch strings.ToUpper(name) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

// convert is refusal then pou: the file text, or ok false with a note.
func (im *importer) convert(p plcopen.POU) (string, bool) {
	if why := im.refusal(p); why != "" {
		im.p.note(p.Name, "pou", "not imported: %s", why)
		return "", false
	}
	return im.pou(p)
}

// refusal says why a POU cannot be imported yet, or "" when it can.
func (im *importer) refusal(p plcopen.POU) string {
	for _, a := range append(append([]plcopen.AddData{}, p.AddData...), p.Interface.AddData...) {
		lower := strings.ToLower(a.Name)
		for _, w := range []string{"method", "property", "interface", "inherit", "extend", "implement"} {
			if strings.Contains(lower, w) {
				return fmt.Sprintf("it carries vendor content (%s) that looks like object-oriented ST (methods, properties, interfaces or inheritance), which nautilus does not support yet (#713)", a.Name)
			}
		}
	}
	switch {
	case p.Body == nil:
		return "it has no body"
	case p.Body.Lang == "ST":
		return ""
	case (p.Body.Lang == "LD" || p.Body.Lang == "FBD" || p.Body.Lang == "SFC") && p.Kind != "function":
		return ""
	case p.Body.Lang == "LD" || p.Body.Lang == "FBD" || p.Body.Lang == "SFC":
		return "a function with a " + p.Body.Lang + " body is not supported: nautilus writes " + p.Body.Lang + " as a program or a function block"
	case p.Body.Lang == "IL":
		return "Instruction List is not supported"
	}
	return "its body language is not one nautilus reads"
}

var varBlockKind = map[string]string{
	"inputVars": "VAR_INPUT", "outputVars": "VAR_OUTPUT", "inOutVars": "VAR_IN_OUT",
	"localVars": "VAR", "tempVars": "VAR_TEMP", "externalVars": "VAR_EXTERNAL",
}

// pou renders one ST POU, parsing it before it is kept.
func (im *importer) pou(p plcopen.POU) (string, bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "(* Imported from %s by `naut codesys import`. *)\n", im.src)
	if doc := strings.TrimSpace(strings.ReplaceAll(p.Doc, "*)", "* )")); doc != "" {
		fmt.Fprintf(&b, "(* %s *)\n", doc)
	}
	if len(p.Actions) > 0 && p.Body.Lang != "SFC" {
		im.p.note(p.Name, "pou", "its %d action(s) are not imported: nautilus POUs have no actions outside an SFC", len(p.Actions))
	}
	if len(p.Transitions) > 0 && p.Body.Lang != "SFC" {
		im.p.note(p.Name, "pou", "its %d named transition(s) are not imported", len(p.Transitions))
	}
	locals := map[string]bool{}
	switch p.Kind {
	case "program":
		fmt.Fprintf(&b, "PROGRAM %s\n", p.Name)
	case "function":
		ret := "BOOL"
		if p.Interface.ReturnType == nil {
			im.p.note(p.Name, "type", "the function has no return type in the export; it returns BOOL")
		} else {
			t, ok := im.varType(p.Name, *p.Interface.ReturnType)
			if !ok {
				return "", false
			}
			ret = t
		}
		fmt.Fprintf(&b, "FUNCTION %s : %s\n", p.Name, ret)
	case "functionBlock":
		fmt.Fprintf(&b, "FUNCTION_BLOCK %s\n", p.Name)
	default:
		im.p.note(p.Name, "pou", "not imported: pouType %q", p.Kind)
		return "", false
	}
	varData := 0
	for _, l := range p.Interface.Lists {
		varData += len(l.AddData)
		for _, v := range l.Variables {
			locals[strings.ToLower(v.Name)] = true
			varData += len(v.AddData)
		}
		kw, ok := varBlockKind[l.Kind]
		if !ok {
			im.p.note(p.Name, "pou", "not imported: a %s block has no nautilus form", l.Kind)
			return "", false
		}
		text, ok := im.varBlock(p.Name, kw, l)
		if !ok {
			return "", false
		}
		b.WriteString(text)
	}
	if varData > 0 {
		im.p.note(p.Name, "addData", "%d vendor addData blocks on its variables are kept in the export and not read", varData)
	}
	var body string
	if p.Body.Lang == "LD" || p.Body.Lang == "FBD" || p.Body.Lang == "SFC" {
		g, err := im.graphBody(p, locals)
		if err != nil {
			im.p.note(p.Name, "pou", "not imported: %v", err)
			return "", false
		}
		body = g
	} else {
		body = rewriteQualified(p.Body.Text, im.qual, im.enumNames(), locals)
	}
	if body != p.Body.Text && p.Body.Lang == "ST" {
		im.p.note(p.Name, "rename", "qualified names in the body were rewritten: GVL.x to the plain tag name, Enum.Member to Enum#Member")
	}
	b.WriteString(strings.TrimRight(body, "\n\t "))
	b.WriteString("\n")
	switch p.Kind {
	case "program":
		b.WriteString("END_PROGRAM\n")
	case "function":
		b.WriteString("END_FUNCTION\n")
	default:
		b.WriteString("END_FUNCTION_BLOCK\n")
	}
	text := b.String()
	var err error
	if p.Body.Lang == "ST" {
		_, err = st.Parse(text)
	} else {
		err = validateGraphical(p.Body.Lang, text, im.globalNames())
	}
	if err != nil {
		im.p.note(p.Name, "pou", "not imported: the converted source does not parse: %v", err)
		return "", false
	}
	return text, true
}

func (im *importer) varBlock(owner, kw string, l plcopen.VarList) (string, bool) {
	vars := l.Variables
	if kw == "VAR_EXTERNAL" {
		// A global constant is in scope in every program: declaring it
		// again is a duplicate.
		vars = nil
		for _, v := range l.Variables {
			if !im.consts[strings.ToLower(v.Name)] {
				vars = append(vars, v)
			}
		}
		if len(vars) == 0 {
			return "", true
		}
	}
	var b strings.Builder
	b.WriteString(kw)
	if l.Retain || l.Persistent {
		b.WriteString(" RETAIN")
		im.localRetain = true
		if l.Persistent {
			im.p.note(owner, "retain", "PERSISTENT also survives a program download in CODESYS; nautilus keeps it across a restart (retain), not across a deploy")
		}
	}
	if l.Constant {
		b.WriteString(" CONSTANT")
	}
	b.WriteString("\n")
	for _, v := range vars {
		t, ok := im.varType(owner+"."+v.Name, v.Type)
		if !ok {
			return "", false
		}
		fmt.Fprintf(&b, "  %s : %s", v.Name, t)
		if v.Init != nil {
			if init, ok := im.initText(v.Init, v.Type); ok {
				b.WriteString(" := " + init)
			} else {
				im.p.note(owner+"."+v.Name, "init", "its initial value is not a single literal; it starts at zero")
			}
		}
		b.WriteString(";\n")
		if v.Address != "" {
			im.p.note(owner+"."+v.Name, "address", "the direct address %s is not carried: bind the tag to a driver in the manifest", v.Address)
		}
	}
	b.WriteString("END_VAR\n")
	return b.String(), true
}

// varType is typeExpr for a POU's variable: besides the export's own types
// it accepts the function blocks the export declares and the standard ones.
func (im *importer) varType(owner string, t plcopen.Type) (string, bool) {
	if t.Kind == "derived" {
		up := strings.ToUpper(t.Name)
		if im.refusedFB[up] {
			im.p.note(owner, "type", "%s is a function block that is not imported, so this cannot be", t.Name)
			return "", false
		}
		if im.fbs[up] || fbcatalog.IsStandard(t.Name) {
			return t.Name, true
		}
	}
	return im.typeExpr(owner, t, 1)
}

// rewriteQualified rewrites GVL-qualified names (Gvl.Name) to their nautilus
// name, outside strings and comments.
func rewriteQualified(src string, qual map[string]string, enums, locals map[string]bool) string {
	if len(qual) == 0 && len(enums) == 0 {
		return src
	}
	var out strings.Builder
	isIdent := func(c byte) bool {
		return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for i := 0; i < len(src); {
		switch {
		case src[i] == '\'':
			j := i + 1
			for j < len(src) && src[j] != '\'' {
				if src[j] == '$' {
					j++
				}
				j++
			}
			j = min(j+1, len(src))
			out.WriteString(src[i:j])
			i = j
		case src[i] == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' {
				if src[j] == '$' {
					j++
				}
				j++
			}
			j = min(j+1, len(src))
			out.WriteString(src[i:j])
			i = j
		case strings.HasPrefix(src[i:], "(*"):
			// Block comments nest, as the lexer reads them.
			depth, j := 0, i
			for j < len(src) {
				switch {
				case strings.HasPrefix(src[j:], "(*"):
					depth++
					j += 2
				case strings.HasPrefix(src[j:], "*)"):
					depth--
					j += 2
				default:
					j++
				}
				if depth == 0 {
					break
				}
			}
			out.WriteString(src[i:j])
			i = j
		case strings.HasPrefix(src[i:], "//"):
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				j = len(src) - i
			}
			out.WriteString(src[i : i+j])
			i += j
		case isIdent(src[i]) && (i == 0 || !isIdent(src[i-1]) && src[i-1] != '.'):
			j := i
			for j < len(src) && isIdent(src[j]) {
				j++
			}
			if j < len(src)-1 && src[j] == '.' && isIdent(src[j+1]) {
				k := j + 1
				for k < len(src) && isIdent(src[k]) {
					k++
				}
				if to, ok := qual[strings.ToLower(src[i:k])]; ok && !locals[strings.ToLower(src[i:j])] {
					out.WriteString(to)
					i = k
					continue
				}
				// Enum.Member is how CODESYS writes a member; nautilus writes Enum#Member.
				if enums[strings.ToLower(src[i:j])] && !locals[strings.ToLower(src[i:j])] {
					out.WriteString(src[i:j] + "#" + src[j+1:k])
					i = k
					continue
				}
			}
			out.WriteString(src[i:j])
			i = j
		default:
			out.WriteByte(src[i])
			i++
		}
	}
	return out.String()
}

func (im *importer) enumNames() map[string]bool {
	out := map[string]bool{}
	for up := range im.enums {
		out[strings.ToLower(up)] = true
	}
	return out
}

// manifest writes nautilus.yaml: the project name, the tasks that schedule
// the imported programs, the tag file and the retain section when anything
// is retained.
func (im *importer) manifest(f *plcopen.File, opts Options) {
	name := identName(opts.Name)
	if opts.Name == "" {
		name = identName(f.Content.Name)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Imported from %s by `naut codesys import`. The programs are nautilus\n", im.src)
	b.WriteString("# source now: edit them and `naut check`. What the import could not carry is\n")
	b.WriteString("# in its report.\n")
	fmt.Fprintf(&b, "name: %s\n", name)
	b.WriteString("tasks:")
	scheduled := map[string]bool{}
	n := 0
	for _, t := range im.p.Tasks {
		for _, inst := range t.Instances {
			file, ok := im.programFile[strings.ToUpper(inst.TypeName)]
			switch {
			case !ok:
				im.p.note(t.Resource+"/"+t.Name, "task", "the program %s is not imported, so it is not scheduled", inst.TypeName)
			case scheduled[strings.ToUpper(inst.TypeName)]:
				im.p.note(t.Resource+"/"+t.Name, "task", "a second instance of the program %s is not carried: a program runs once", inst.TypeName)
			default:
				scheduled[strings.ToUpper(inst.TypeName)] = true
				if n == 0 {
					b.WriteString("\n")
				}
				fmt.Fprintf(&b, "  - program: %s\n    scan: %s\n", file, t.Scan)
				n++
			}
		}
	}
	exportTasks := 0
	vendorData := len(f.AddData)
	for _, c := range f.Configurations {
		vendorData += len(c.AddData)
		for _, r := range c.Resources {
			exportTasks += len(r.Tasks)
			vendorData += len(r.AddData)
		}
	}
	if n == 0 && exportTasks == 0 && vendorData > 0 && len(im.programFile) > 0 {
		// CODESYS keeps its task configuration in vendor data this import
		// does not read yet, so the tasks are unknown, not absent: nothing is
		// scheduled, rather than running logic the original never ran.
		im.p.note("", "task", "the export's task configuration is in vendor data this import does not read yet; add tasks by hand (see #713)")
	}
	if n == 0 && exportTasks == 0 && vendorData == 0 && len(im.programFile) > 0 {
		// The export carries no task information at all, and a project with
		// no task does not load: the programs run on a default scan, and the
		// report says that is a guess. (An export WITH tasks that leaves a
		// program out of them keeps it unscheduled, as CODESYS did.)
		names := make([]string, 0, len(im.programFile))
		for _, file := range im.programFile {
			names = append(names, file)
		}
		sort.Strings(names)
		b.WriteString("\n")
		for _, file := range names {
			fmt.Fprintf(&b, "  - program: %s\n    scan: 100ms\n", file)
		}
		im.p.note("", "task", "no tasks found in the export; all programs scheduled at 100 ms: check before running")
		for up := range im.programFile {
			scheduled[up] = true
		}
	} else if n == 0 {
		b.WriteString(" []\n")
	}
	for up, file := range im.programFile {
		if !scheduled[up] {
			im.p.note(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(file, ".st"), ".ld"), ".fbd"), ".sfc"), "task", "no task runs this program in the export; it is written but not scheduled")
		}
	}
	if _, ok := im.p.Files["tags/codesys.yaml"]; ok {
		b.WriteString("tag-files: [tags/codesys.yaml]\n")
	}
	if len(im.p.Retained) > 0 || im.localRetain {
		b.WriteString("retain: {}\n")
	}
	im.p.Files["nautilus.yaml"] = []byte(b.String())
}

// identName turns a project title into a manifest name.
func identName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		case r == ' ', r == '_':
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "codesys-import"
	}
	return b.String()
}

// globalNames are the tags and constants every program has in scope.
func (im *importer) globalNames() []string {
	out := make([]string, 0, len(im.qualTags))
	for n := range im.qualTags {
		out = append(out, n)
	}
	for n := range im.consts {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
