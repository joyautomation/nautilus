package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
	"github.com/joyautomation/nautilus/omron/cxp"
	"github.com/joyautomation/nautilus/omron/il"
)

func omronGraph(args []string) error {
	flags := flag.NewFlagSet("omron graph", flag.ContinueOnError)
	resource := flags.String("resource", "Resource[0]", "CXP/CXT resource path")
	encoding := flags.String("encoding", "auto", "CXT text encoding")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("expected one CXP/CXT filename or -")
	}
	var data []byte
	var err error
	if flags.Arg(0) == "-" {
		data, err = io.ReadAll(io.LimitReader(os.Stdin, cxp.MaxSize+1))
	} else {
		data, err = readOmronFile(flags.Arg(0))
	}
	if err != nil {
		return err
	}
	doc, err := cxp.ReadEncoding(data, *encoding)
	if err != nil {
		return err
	}
	model, err := omronLadderModel(doc, *resource)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(model)
}

type omronLadderGraph struct {
	*ld.Model
	Omron omronWatchModel      `json:"omron"`
	CXT   map[int]omronCXTRung `json:"cxt,omitempty"`
	FBs   *omronFBInventory    `json:"omronFBs,omitempty"`
}

func omronLadderModel(doc *cxp.Document, resource string) (*omronLadderGraph, error) {
	tasks, err := doc.SourceForTasks(resource)
	if err != nil {
		return nil, err
	}
	model := &omronLadderGraph{Model: &ld.Model{Rungs: []ld.Rung{}}, FBs: omronLadderFBInventory(doc, resource)}
	// Only textual UTF-8 projects can be edited by a VS Code text buffer.
	editable := doc.Format == "cxt" && doc.Encoding == "utf-8"
	if editable {
		model.CXT = make(map[int]omronCXTRung)
	}
	watch := newOmronWatchBindings(&model.Omron)
	for _, task := range tasks {
		program, err := doc.SourceForProgram(task.Path)
		if err != nil {
			return nil, err
		}
		scope := fmt.Sprintf("TK%d", task.Number-256)
		watch.readSymbols(doc, task.Path, scope)
		for _, section := range program.Sections {
			heading := fmt.Sprintf("TK%d · %s · %s", task.Number-256, task.Name, section.Name)
			model.Comments = append(model.Comments, ld.Comment{Line: section.Line, EndLine: section.Line, Text: heading})
			for i, source := range section.Rungs {
				name := fmt.Sprintf("TK%d · %s · R%d", task.Number-256, section.Name, i)
				rows, err := omronLadderRung(doc, program.Path, source)
				if err != nil {
					if editable {
						model.CXT[source.Line] = omronRungEditor(source, nil)
					}
					lines := []string{name + " — diagram unavailable: " + err.Error()}
					if source.Comment != "" {
						lines = append(lines, source.Comment)
					}
					for _, instruction := range source.Instructions {
						lines = append(lines, instruction.Text)
					}
					model.Comments = append(model.Comments, ld.Comment{Line: source.Line, EndLine: source.Line, Text: strings.Join(lines, "\n")})
					continue
				}
				for i := range rows {
					rows[i].Name = name
					rows[i].Scope = scope
					if len(rows) > 1 {
						rows[i].Name += fmt.Sprintf(".%d", i+1)
					}
					watch.readOperands(scope, rows[i].Elements)
					watch.readOperands(scope, rows[i].Coils)
				}
				if editable {
					entry := omronRungEditor(source, rows)
					if len(source.Graphic) != 0 {
						call, err := doc.PlanFBCall(program.Path, source.Path)
						if err == nil {
							entry.FB = omronFBValues(call)
						}
					}
					model.CXT[rows[0].Line] = entry
				}
				model.Rungs = append(model.Rungs, rows...)
			}
		}
	}
	return model, nil
}

func omronLadderRung(doc *cxp.Document, program string, source cxp.Rung) ([]ld.Rung, error) {
	rung := ld.Rung{Line: source.Line, EndLine: source.Line, Comment: source.Comment}
	if len(source.Graphic) > 0 {
		if len(source.Instructions) > 0 {
			return nil, errors.New("mixed graphic and mnemonic source")
		}
		call, err := doc.PlanFBCall(program, source.Path)
		if err != nil {
			return nil, err
		}
		var args []string
		for _, pin := range call.Inputs {
			args = append(args, pin.Declaration.Name+" := "+pin.Value.Source)
		}
		for _, pin := range call.Outputs {
			args = append(args, pin.Declaration.Name+" => "+pin.Value.Source)
		}
		rung.Elements = []ld.Element{
			{Kind: "contact", Ref: call.Enable.Source},
			{Kind: "fb", Inst: call.Instance, Type: call.Definition, Args: strings.Join(args, ", "), PowerIn: "EN"},
		}
		rung.EndLine = call.CallLine
		return []ld.Rung{rung}, nil
	}
	if len(source.Instructions) == 0 {
		return []ld.Rung{rung}, nil
	}
	var rows []ld.Rung
	var stack [][]ld.Element
	var relaySaves uint16
	afterOutput := false
	endLine := source.Line

	// A new LD after an output begins a new display row. OUT TR and LD TR
	// stay explicit so a restore never re-evaluates the contacts it saved.
	flush := func() {
		series := stack[0]
		last := len(series)
		for last > 0 && series[last-1].Kind == "coil" && series[last-1].Mode != "TR" {
			last--
		}
		// Keep structural insertions into Elements from overwriting Coils.
		rung.Elements, rung.Coils = series[:last:last], series[last:]
		rung.EndLine = endLine
		rows = append(rows, rung)
	}
	top := func() *[]ld.Element { return &stack[len(stack)-1] }
	for i, sourceInstruction := range source.Instructions {
		words := strings.Fields(sourceInstruction.Text)
		mnemonic := strings.ToUpper(words[0])
		fail := func() ([]ld.Rung, error) {
			return nil, fmt.Errorf("line %d: %s", sourceInstruction.Line, sourceInstruction.Text)
		}
		switch mnemonic {
		case "LD", "LD(000)", "LDNOT":
			if len(words) != 2 {
				return fail()
			}
			relay, relayErr := codec.ParseTemporaryRelay(words[1])
			if afterOutput {
				flush()
				rung = ld.Rung{Line: sourceInstruction.Line}
				stack = nil
				if relayErr != nil {
					relaySaves = 0
				}
			}
			if len(stack) == compiler.MaxLogicDepth || (relayErr == nil && (mnemonic == "LDNOT" || relaySaves&(1<<relay) == 0)) {
				return fail()
			}
			stack = append(stack, []ld.Element{{Kind: "contact", Ref: words[1], Neg: mnemonic == "LDNOT"}})
			afterOutput = false
		case "AND", "ANDNOT", "OR", "ORNOT":
			if len(stack) == 0 || len(words) != 2 {
				return fail()
			}
			contact := ld.Element{Kind: "contact", Ref: words[1], Neg: strings.HasSuffix(mnemonic, "NOT")}
			if strings.HasPrefix(mnemonic, "OR") {
				*top() = omronParallel(*top(), []ld.Element{contact})
			} else {
				*top() = append(*top(), contact)
			}
			afterOutput = false
		case "ANDLD", "ORLD":
			if len(stack) < 2 || len(words) != 1 {
				return fail()
			}
			right := *top()
			stack = stack[:len(stack)-1]
			if mnemonic == "ORLD" {
				*top() = omronParallel(*top(), right)
			} else {
				*top() = append(*top(), right...)
			}
			afterOutput = false
		case "OUT", "SET", "RSET":
			if len(stack) == 0 || len(words) != 2 {
				return fail()
			}
			mode := map[string]string{"SET": "S", "RSET": "R"}[mnemonic]
			if relay, err := codec.ParseTemporaryRelay(words[1]); mnemonic == "OUT" && err == nil {
				if relaySaves&(1<<relay) != 0 {
					return fail()
				}
				relaySaves |= 1 << relay
				mode = "TR"
			} else {
				if len(stack) != 1 {
					return fail()
				}
				afterOutput = true
			}
			*top() = append(*top(), ld.Element{Kind: "coil", Ref: words[1], Mode: mode})
		case "UP", "UP(521)", "DOWN", "DOWN(522)":
			if len(stack) == 0 || len(words) != 1 {
				return fail()
			}
			*top() = append(*top(), ld.Element{Kind: "fn", Fn: mnemonic, Text: sourceInstruction.Text})
			afterOutput = false
		case "TIM", "TIMH", "TIMH(015)", "MOV", "MOV(021)":
			if len(stack) != 1 || len(words) != 3 {
				return fail()
			}
			element := ld.Element{Kind: "fn", Fn: mnemonic, Text: sourceInstruction.Text}
			if strings.HasPrefix(mnemonic, "TIM") {
				element.Ref = "T" + words[1]
			}
			*top() = append(*top(), element)
			afterOutput = true
		case "END", "END(001)":
			if len(words) != 1 || i != len(source.Instructions)-1 || (i > 0 && (!afterOutput || len(stack) != 1)) {
				return fail()
			}
			if i > 0 {
				flush()
				rung = ld.Rung{Line: sourceInstruction.Line}
			}
			stack = [][]ld.Element{{{Kind: "fn", Fn: mnemonic, Text: sourceInstruction.Text}}}
			afterOutput = true
		default:
			return fail()
		}
		endLine = sourceInstruction.Line
	}
	if len(stack) != 1 || !afterOutput {
		return nil, errors.New("incomplete or unjoined execution condition")
	}
	flush()
	return rows, nil
}

func omronParallel(left, right []ld.Element) []ld.Element {
	if len(left) == 1 && left[0].Kind == "branch" {
		left[0].Legs = append(left[0].Legs, right)
		return left
	}
	return []ld.Element{{Kind: "branch", Legs: [][]ld.Element{left, right}}}
}

type omronCXTRung struct {
	Path      string       `json:"path"`
	Editable  bool         `json:"editable"`
	Deletable bool         `json:"deletable"`
	FB        *omronFBEdit `json:"fb,omitempty"`
}

func omronRungEditor(source cxp.Rung, rows []ld.Rung) omronCXTRung {
	result := omronCXTRung{Path: source.Path, Deletable: !omronRungContainsEnd(source.Instructions)}
	if len(rows) != 0 && omronRungHasEnd(source.Instructions) {
		rows = rows[:len(rows)-1]
	}
	// A single display row can be translated back into the source rung.
	// Deleting the complete source rung does not require that translation.
	if len(source.Graphic) == 0 && len(rows) == 1 {
		_, err := omronRungMnemonics(rows[0])
		result.Editable = err == nil
	}
	return result
}

func omronOperand(ref string) bool {
	if strings.ContainsAny(ref, " \t\r\n") {
		return false
	}
	instruction, err := il.Parse("LD " + ref)
	_, relayErr := codec.ParseTemporaryRelay(ref)
	return err == nil && len(instruction.Operands) == 1 && relayErr != nil
}

// Lower a pure bit ladder to native mnemonics. Instructions with side
// effects, graphical FBs and temporary relays never enter this adapter.
func omronRungMnemonics(rung ld.Rung) (string, error) {
	var lines []string
	var series func([]ld.Element) error
	series = func(elements []ld.Element) error {
		if len(elements) == 0 {
			lines = append(lines, "LD _")
			return nil
		}
		for i, element := range elements {
			switch element.Kind {
			case "contact":
				if !omronOperand(element.Ref) {
					return fmt.Errorf("unsupported Omron contact %q", element.Ref)
				}
				mnemonic := "AND"
				if i == 0 {
					mnemonic = "LD"
				}
				if element.Neg {
					mnemonic += "NOT"
				}
				lines = append(lines, mnemonic+" "+element.Ref)
			case "branch":
				if len(element.Legs) < 2 {
					return errors.New("an Omron branch needs at least two legs")
				}
				for n, leg := range element.Legs {
					if err := series(leg); err != nil {
						return err
					}
					if n > 0 {
						lines = append(lines, "ORLD")
					}
				}
				if i > 0 {
					lines = append(lines, "ANDLD")
				}
			default:
				return fmt.Errorf("%s uses Omron instructions outside contact-and-coil editing", element.Kind)
			}
		}
		return nil
	}
	if err := series(rung.Elements); err != nil {
		return "", err
	}
	if len(rung.Coils) == 0 {
		lines = append(lines, "OUT _")
	}
	for _, coil := range rung.Coils {
		mnemonic := map[string]string{"": "OUT", "S": "SET", "R": "RSET"}[coil.Mode]
		if coil.Kind != "coil" || mnemonic == "" || !omronOperand(coil.Ref) {
			return "", fmt.Errorf("unsupported Omron coil %q", coil.Ref)
		}
		lines = append(lines, mnemonic+" "+coil.Ref)
	}
	return strings.Join(lines, "\n"), nil
}

type omronLadderEditRequest struct {
	Source     string       `json:"source"`
	Path       string       `json:"path"`
	Text       string       `json:"-"`
	Op         *ld.EditOp   `json:"op"`
	FB         *omronFBEdit `json:"fb,omitempty"`
	ProjectDir string       `json:"projectDir,omitempty"`
}

func omronEditLadder(args []string) error {
	if len(args) != 0 {
		return errors.New("edit-ladder takes a JSON request on stdin")
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 2*cxp.MaxSize+1))
	if err != nil {
		return err
	}
	if len(raw) > 2*cxp.MaxSize {
		return errors.New("ladder edit exceeds size limit")
	}
	var request omronLadderEditRequest
	if err = json.Unmarshal(raw, &request); err != nil {
		return err
	}
	if request.Op == nil {
		return errors.New("expected a ladder operation")
	}
	edit, err := omronLadderTextEdit(request)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(edit)
}

func omronLadderTextEdit(request omronLadderEditRequest) (ld.TextEdit, error) {
	var edit ld.TextEdit
	doc, err := cxp.ReadEncoding([]byte(request.Source), "utf-8")
	if err != nil {
		return edit, err
	}
	if doc.Format != "cxt" {
		return edit, errors.New("ladder editing requires a UTF-8 CXT file")
	}
	programPath, _, ok := strings.Cut(request.Path, ".Sections.")
	if !ok {
		return edit, errors.New("invalid ladder rung path")
	}
	program, err := doc.SourceForProgram(programPath)
	if err != nil {
		return edit, err
	}
	var source *cxp.Rung
	for _, section := range program.Sections {
		for _, rung := range section.Rungs {
			if rung.Path == request.Path {
				source = &rung
			}
		}
	}
	if source == nil {
		return edit, errors.New("select an Omron ladder rung")
	}
	if request.Op != nil {
		switch request.Op.Type {
		case "addRung", "deleteRung":
			return omronChangeRungCount(doc, request.Source, programPath, *source, request.Op.Type == "addRung", nil)
		case "insertFBCall", "rebindFBCall":
			return omronFBCallEdit(doc, request, programPath, *source)
		}
	}
	if len(source.Graphic) != 0 {
		return edit, errors.New("select a textual ladder rung")
	}
	if request.Op != nil {
		op := *request.Op
		rows, err := omronLadderRung(doc, programPath, *source)
		if err != nil {
			return edit, err
		}
		if !omronRungEditor(*source, rows).Editable {
			return edit, errors.New("this rung uses Omron instructions outside graphical editing")
		}
		switch op.Type {
		case "setRef", "setContactForm", "toggleNeg", "setCoilMode", "move", "insert", "delete", "deleteMany", "addLeg", "deleteLeg", "wrapBranch", "wrapOr":
		default:
			return edit, fmt.Errorf("unsupported Omron ladder operation %q", op.Type)
		}
		rung := rows[0]
		before, err := omronRungMnemonics(rung)
		if err != nil {
			return edit, err
		}
		m := &ld.Model{Rungs: []ld.Rung{rung}}
		ops := []ld.EditOp{op}
		if op.Type == "deleteMany" {
			ops = make([]ld.EditOp, 0, len(op.Paths))
			for _, path := range op.Paths {
				ops = append(ops, ld.EditOp{Type: "delete", Path: path})
			}
		}
		for _, step := range ops {
			if err := ld.ApplyRungOp(m, &rung, step, omronOperand); err != nil {
				return edit, err
			}
		}
		request.Text, err = omronRungMnemonics(rung)
		if err != nil {
			return edit, err
		}
		if before == request.Text && len(source.Instructions) != 0 {
			return edit, nil
		}
		if omronRungHasEnd(source.Instructions) {
			request.Text += "\n" + source.Instructions[len(source.Instructions)-1].Text
		}
	}
	text := strings.ReplaceAll(request.Text, "\r\n", "\n")
	if strings.ContainsAny(text, "\r\x00") {
		return edit, errors.New("invalid rung text")
	}
	updated := *source
	updated.Instructions = nil
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, err := il.Parse(line); err != nil {
			return edit, err
		}
		updated.Instructions = append(updated.Instructions, cxp.Instruction{Line: source.Line + len(updated.Instructions) + 1, Text: line})
	}
	if omronRungHasEnd(source.Instructions) != omronRungHasEnd(updated.Instructions) {
		return edit, errors.New("keep the task's END instruction in its original rung")
	}
	if _, err = omronLadderRung(doc, programPath, updated); err != nil {
		return edit, fmt.Errorf("cannot draw edited rung: %w", err)
	}

	var field cxp.Field
	doc.Walk(func(path string, f cxp.Field) {
		if path == request.Path+".SL" {
			field = f
		}
	})
	if field.Line == 0 {
		return edit, errors.New("rung has no mnemonic source")
	}
	lines := strings.Split(request.Source, "\n")
	eol := "\n"
	if strings.HasSuffix(lines[field.Line-1], "\r") {
		eol = "\r\n"
	}
	line := field.Line
	end := field.EndLine + 1
	prefix, _, _ := strings.Cut(lines[line-1], ":=")
	replacement := prefix + `:="` + strings.ReplaceAll(text, `"`, `""`) + `";` + "\n"
	if field.Kind == "raw" {
		line += 2
		end--
		if err := doc.SetRung(request.Path, text); err != nil {
			return edit, err
		}
		replacement = text
		if replacement != "" {
			replacement += "\n"
		}
	}

	replacement = strings.ReplaceAll(replacement, "\n", eol)
	return omronCheckedSourceEdit(lines, line, end, replacement, programPath)
}

func omronCheckedSourceEdit(lines []string, line, end int, replacement, programPath string) (ld.TextEdit, error) {
	candidate := omronSourceWithEdit(lines, line, end, replacement)
	checked, err := cxp.ReadEncoding([]byte(candidate), "utf-8")
	if err != nil {
		return ld.TextEdit{}, err
	}
	if _, err = checked.SourceForProgram(programPath); err != nil {
		return ld.TextEdit{}, err
	}
	return ld.TextEdit{Line: line, Col: 1, EndLine: end, EndCol: 1, NewText: replacement}, nil
}

func omronSourceWithEdit(lines []string, line, end int, replacement string) string {
	inserted := strings.Split(replacement, "\n")
	return strings.Join(slices.Concat(lines[:line-1], inserted[:len(inserted)-1], lines[end-1:]), "\n")
}

func omronChangeRungCount(doc *cxp.Document, text, program string, source cxp.Rung, add bool, graphic []string) (ld.TextEdit, error) {
	var edit ld.TextEdit
	containsEnd := omronRungContainsEnd(source.Instructions)
	if !add && containsEnd {
		return edit, errors.New("the Omron rung containing END is protected")
	}
	sectionPath, _, _ := strings.Cut(source.Path, ".ProgramData.")
	sectionPath += ".ProgramData"
	var data cxp.Field
	doc.Walk(func(path string, f cxp.Field) {
		if path == sectionPath {
			data = f
		}
	})
	count, ok := data.Get("RC")
	if !ok {
		return edit, errors.New("Omron section has no rung count")
	}
	var rungs []cxp.Field
	index := -1
	for _, field := range data.Fields {
		if field.Name == "RC" {
			continue
		}
		if sectionPath+"."+field.Name == source.Path {
			index = len(rungs)
		}
		rungs = append(rungs, field)
	}
	if index < 0 {
		return edit, errors.New("Omron rung not found in its section")
	}
	lines := strings.Split(text, "\n")
	first, end := count.Line, data.EndLine
	changed := slices.Clone(lines[first-1 : end-1])
	shift := -1
	if add {
		shift = 1
		if !containsEnd {
			index++
		}
	}
	// The parser permits RC after the rung objects. Include it in the
	// replacement span without assuming its physical position.
	if first > rungs[0].Line {
		first = rungs[0].Line
		changed = slices.Clone(lines[first-1 : end-1])
	}
	changed[count.Line-first] = strings.Replace(changed[count.Line-first], count.Value, strconv.Itoa(len(rungs)+shift), 1)
	for i := index; i < len(rungs); i++ {
		if !add && i == index {
			continue
		}
		at := rungs[i].Line - first
		changed[at] = strings.Replace(changed[at], rungs[i].Name, fmt.Sprintf("R[%d]", i+shift), 1)
	}
	if add {
		anchor := rungs[len(rungs)-1].EndLine + 1
		if index < len(rungs) {
			anchor = rungs[index].Line
		}
		template := lines[source.Line-1]
		margin := template[:len(template)-len(strings.TrimLeft(template, " \t"))]
		cr := ""
		if strings.HasSuffix(template, "\r") {
			cr = "\r"
		}
		seed := []string{
			fmt.Sprintf("%sR[%d]:=%s", margin, index, cr),
			margin + "BEGIN" + cr,
		}
		if len(graphic) != 0 {
			for _, line := range graphic {
				seed = append(seed, margin+"  "+line+cr)
			}
		} else {
			seed = append(seed, margin+"  Flags:=\"1,0\";"+cr, margin+"  SL:=\"LD _"+cr, "OUT _\";"+cr)
		}
		seed = append(seed, margin+"END;"+cr)
		changed = slices.Insert(changed, anchor-first, seed...)
	} else {
		rung := rungs[index]
		changed = slices.Delete(changed, rung.Line-first, rung.EndLine-first+1)
	}
	return omronCheckedSourceEdit(lines, first, end, strings.Join(changed, "\n")+"\n", program)
}

func omronRungHasEnd(instructions []cxp.Instruction) bool {
	if len(instructions) == 0 {
		return false
	}
	last := strings.ToUpper(instructions[len(instructions)-1].Text)
	return last == "END" || last == "END(001)"
}

func omronRungContainsEnd(instructions []cxp.Instruction) bool {
	for _, instruction := range instructions {
		mnemonic, _, _ := strings.Cut(strings.ToUpper(instruction.Text), "(")
		if fields := strings.Fields(mnemonic); len(fields) > 0 && fields[0] == "END" {
			return true
		}
	}
	return false
}
