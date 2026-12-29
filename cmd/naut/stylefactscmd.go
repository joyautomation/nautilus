package main

// naut hmi style: what an editor needs beside the text of style.yaml to draw
// with it. It is the screen build's StyleData (stylecmd.go) without the
// values, which the editor reads from its own unsaved buffer.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"

	"github.com/joyautomation/nautilus/internal/hmistyle"
	"github.com/joyautomation/nautilus/internal/project"
)

const hmiStyleUsage = `Usage: naut hmi style [--json] [dir]

Print what an editor needs to draw with the project's style, as JSON: the
style file's name, each plant id's asset type, the project's own option
lists, the fonts the style file names and what naut check says about the
file. The values are not in it.
`

type styleFacts struct {
	// Style is the manifest's style: path, "" when it names none.
	Style      string                       `json:"style"`
	Plant      map[string]string            `json:"plant"`
	Components map[string][]hmistyle.Option `json:"components"`
	Fonts      map[string]string            `json:"fonts"`
	// Check is what naut check says about the values in the saved file.
	Check []string `json:"check,omitempty"`
	// Problems are what was left out, and why.
	Problems []string `json:"problems,omitempty"`
}

func runHMIStyle(args []string) int {
	fl := flag.NewFlagSet("naut hmi style", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	fl.Usage = func() { fmt.Fprint(os.Stderr, hmiStyleUsage) }
	fl.Bool("json", true, "print JSON (the only form)")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	dir := "."
	if fl.NArg() > 0 {
		dir = fl.Arg(0)
	}
	proj, err := project.Load(os.DirFS(dir), project.ManifestName)
	if err != nil {
		fprintln(os.Stderr, "naut hmi style:", err)
		return 1
	}
	out, err := json.Marshal(readStyleFacts(proj, dir))
	if err != nil {
		fprintln(os.Stderr, "naut hmi style:", err)
		return 1
	}
	fmt.Println(string(out))
	return 0
}

// readStyleFacts answers whatever state the style file is in: an editor
// shows its rows while the file is being mended.
func readStyleFacts(proj *project.Project, dir string) styleFacts {
	facts := styleFacts{Style: proj.Style, Plant: plantTypes(proj),
		Components: map[string][]hmistyle.Option{}, Fonts: map[string]string{}}
	ps, err := readStyle(proj, dir)
	if err != nil {
		facts.Problems = append(facts.Problems, err.Error())
		// an editor writes to this name: never one that leaves the project
		if !fs.ValidPath(path.Clean(proj.Style)) {
			facts.Style = ""
		}
		bare := *proj
		bare.Style = ""
		if ps, err = readStyle(&bare, dir); err != nil {
			facts.Problems = append(facts.Problems, err.Error())
			return facts
		}
	}
	facts.Components = ps.own
	errs, warns := hmistyle.Check(ps.style, ps.env)
	for _, p := range append(errs, warns...) {
		facts.Check = append(facts.Check, p.Msg)
	}
	facts.Problems = append(facts.Problems, ps.bad...)
	for _, f := range ps.style.FontFiles() {
		url, err := fontURL(dir, f)
		if err != nil {
			facts.Problems = append(facts.Problems, fmt.Sprintf("font %s: %v", f, err))
			continue
		}
		facts.Fonts[f] = url
	}
	return facts
}
