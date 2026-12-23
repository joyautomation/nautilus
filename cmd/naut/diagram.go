package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/joyautomation/nautilus/internal/diagram"
)

const diagramUsage = `naut diagram — the diagram model of a unit, for other tools

Usage:
  naut diagram model <file> [--at <path>]
                          Print the diagram model of one .ld, .fbd or .sfc
                              file as ONE JSON object on stdout:
                              {"schema":1,"file":...,"lang":"ld|fbd|sfc",
                              "model":{...}}, or {"schema":1,"file":...,
                              "error":{"code":...,"message":...}} with exit 1
                              when the file has no usable diagram (a parse
                              error, no body, a body the language does not
                              recognise, two diagram languages). "-" reads
                              the source from stdin; --at names the file it
                              belongs to, so its project's library blocks
                              are in scope for a user block's pins (a file
                              argument is its own --at). Exit 2: the file
                              cannot be read. See "Machine-readable output"
                              in the guides for the contract.
  naut diagram diff <base> <head> [--at-base <path>] [--at-head <path>]
                          What changed between two sources of a diagram
                              file, as ONE JSON object on stdout:
                              {"schema":1,"lang":...,"changed":true,
                              "items":[{"kind":...,"key":...,"change":
                              "added|removed|changed|moved",...}]}.
                              Variables, the pins of the file's blocks and
                              of blocks a diagram draws, the order of rungs,
                              transitions and statements, free comments,
                              @logix pragmas and undrawn units are
                              reported; line numbers and pinned positions
                              are not. "-" reads one
                              side from stdin. An empty side with no .ld,
                              .fbd or .sfc name (/dev/null) is a file that
                              does not exist there. Exit 0: compared (read
                              "changed"), 1: a side has no usable diagram
                              ("side", "error"), 2: a file cannot be read.
`

func runDiagram(args []string) int {
	if len(args) < 1 {
		fmt.Fprint(os.Stderr, diagramUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(diagramUsage)
		return 0
	case "model":
		return runDiagramModel(args[1:])
	case "diff":
		return runDiagramDiff(args[1:])
	}
	fmt.Fprintf(os.Stderr, "naut diagram: unknown subcommand %q\n\n%s", args[0], diagramUsage)
	return 2
}

func runDiagramModel(args []string) int {
	var file, at string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--at" && i+1 < len(args):
			at = args[i+1]
			i++
		case file == "":
			file = args[i]
		default:
			fmt.Fprint(os.Stderr, diagramUsage)
			return 2
		}
	}
	if file == "" {
		fmt.Fprint(os.Stderr, diagramUsage)
		return 2
	}
	var src []byte
	var err error
	name := file
	if file == "-" {
		name = ""
		src, err = io.ReadAll(os.Stdin)
	} else {
		src, err = os.ReadFile(file)
		if at == "" {
			at = file
		}
	}
	enc := json.NewEncoder(os.Stdout)
	if err != nil {
		_ = enc.Encode(diagram.Envelope{Schema: diagram.ModelSchema, File: name,
			Error: &diagram.ModelError{Code: "read", Message: err.Error()}})
		return 2
	}
	env, code := diagram.ModelOf(name, string(src), at)
	if err := enc.Encode(env); err != nil {
		fmt.Fprintln(os.Stderr, "naut diagram model:", err)
		return 2
	}
	return code
}

func runDiagramDiff(args []string) int {
	var files []string
	var at [2]string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--at-base" && i+1 < len(args):
			at[0] = args[i+1]
			i++
		case args[i] == "--at-head" && i+1 < len(args):
			at[1] = args[i+1]
			i++
		default:
			files = append(files, args[i])
		}
	}
	if len(files) != 2 || (files[0] == "-" && files[1] == "-") {
		fmt.Fprint(os.Stderr, diagramUsage)
		return 2
	}
	enc := json.NewEncoder(os.Stdout)
	var sides [2]diagram.DiffSource
	for i, file := range files {
		var src []byte
		var err error
		name := file
		if file == "-" {
			name = ""
			src, err = io.ReadAll(os.Stdin)
		} else {
			src, err = os.ReadFile(file)
			// Only a diagram file's path says which project it is in.
			if at[i] == "" && file != os.DevNull {
				at[i] = file
			}
		}
		if err != nil {
			_ = enc.Encode(diagram.DiffResult{Schema: diagram.ModelSchema, Items: []diagram.DiffItem{},
				Side: [2]string{"base", "head"}[i], Error: &diagram.ModelError{Code: "read", Message: err.Error()}})
			return 2
		}
		sides[i] = diagram.DiffSource{File: name, Src: string(src), At: at[i]}
	}
	res, code := diagram.Diff(sides[0], sides[1])
	if err := enc.Encode(res); err != nil {
		fmt.Fprintln(os.Stderr, "naut diagram diff:", err)
		return 2
	}
	return code
}
