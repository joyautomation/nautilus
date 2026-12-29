//go:build !js

package stproject

// Composing for a Logix target, native only: the playground writes to no
// Logix controller (composelogix_js.go), so it does not carry this.

import (
	"errors"
	"fmt"
	"io/fs"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
)

// ComposeLibraries is Libraries for `naut compose` alone. On a project whose
// deploy target is Logix, a ladder library that keeps a rung as Logix text
// (@logix verbatim) joins as its ladder text, as written, instead of being
// refused: the Logix writer sends that rung back unchanged, so the project
// composes. A nautilus controller refuses the composed source, naming the
// rung (runtime.Compile finds the ladder text), so what this returns is
// never run (naut compose checks that of the joined source: KeptHidden).
// The library's other errors are still errors, and with any
// other target, or none, it is Libraries.
func ComposeLibraries(fsys fs.FS, override map[string]string) ([]Library, error) {
	if !logixTarget(fsys) {
		return Libraries(fsys, override)
	}
	asWritten := map[string]bool{}
	out, err := libraries(fsys, override, func(name, src string, libs ...string) (string, error) {
		stSrc, err := LibraryST(name, src, libs...)
		var kept *ld.VerbatimError
		if !errors.As(err, &kept) || kept.Vendor != "logix" {
			return stSrc, err
		}
		// The kept rung hid whatever comes after it: compile the rest for its
		// error only. The ST it gives has a hole where the rung is and goes
		// nowhere.
		fbdSrc, _, err := ld.TranspileWithOptions(src, ld.TranspileOptions{AllowVerbatim: true}, libs...)
		if err == nil {
			_, err = fbd.TranspileLadder(fbdSrc)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		asWritten[name] = true
		return src, nil
	})
	for i := range out {
		out[i].Kept = asWritten[out[i].Path]
	}
	return out, err
}

// KeptHidden is an error when libs hold a Kept library that a nautilus
// controller would not refuse, composed with one of progs: a comment left
// open in another file can swallow it, and the controller would then run
// the program without it.
func KeptHidden(libs []Library, progs []ProgramFile) error {
	kept := ""
	var sts []string
	for _, l := range libs {
		sts = append(sts, l.ST)
		if l.Kept && kept == "" {
			kept = l.Path
		}
	}
	if kept == "" {
		return nil
	}
	for _, p := range progs {
		if !refused(Join(sts, p.Body)) {
			return fmt.Errorf("%s keeps a rung as Logix text, and composed with %s the file is lost inside a comment another file leaves open: close it (naut check says where)", kept, p.File)
		}
	}
	return nil
}

// refused reports whether a nautilus controller refuses source at its
// ladder: it reads source as ladder, and the ladder does not transpile.
func refused(source string) bool {
	if !ld.HasBlock(source) {
		return false
	}
	_, err := ld.Transpile(source)
	return err != nil
}

// logixTarget reports whether the project's manifest declares a Logix deploy
// target (target: logix:). It reads that key alone: a manifest with an
// error elsewhere is `naut check`'s, and the Logix write's, to refuse.
func logixTarget(fsys fs.FS) bool {
	raw, err := fs.ReadFile(fsys, "nautilus.yaml")
	if err != nil {
		return false
	}
	var m struct {
		Target struct {
			Logix *struct{} `yaml:"logix"`
		} `yaml:"target"`
	}
	return yaml.Unmarshal(raw, &m) == nil && m.Target.Logix != nil
}
