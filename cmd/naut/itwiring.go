//go:build !js

package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/hw"
)

// The importers' -wiring (#1458 slice 15c): `naut snmp|redfish|prometheus
// import -wiring` writes the manifest's struct tags as struct wiring (an
// instance per tag, filling it) instead of the tag file. The manifest is the
// same either way; what the wiring adds to it is only what its writes:
// already declare, because writes stay a reviewed, hand-added thing.

type itWiringFlags struct {
	on     *bool
	out    *string
	driver *string
}

func addITWiringFlags(fs *flag.FlagSet, proto string) itWiringFlags {
	return itWiringFlags{
		on:     fs.Bool("wiring", false, "emit struct wiring (an instance per struct tag) instead of the tag file"),
		out:    fs.String("wiring-out", proto+"_wiring.yaml", "wiring file to emit with -wiring, relative to --out"),
		driver: fs.String("wiring-driver", proto, "the drivers: entry the wiring's source names, with -wiring"),
	}
}

// files are the wiring file and its types, and the lines the import says.
func (f itWiringFlags) files(proto, outDir string, tags []hw.WiringTag, writes []hw.WiringWrite) ([]importFile, []string, error) {
	res, err := hw.Wiring(proto, *f.driver, tags, writes)
	if err != nil {
		return nil, nil, err
	}
	typesName := strings.TrimSuffix(*f.out, filepath.Ext(*f.out)) + "_types.st"
	files := []importFile{
		{path: filepath.Join(outDir, *f.out), body: res.YAML, generated: true},
		{path: filepath.Join(outDir, typesName), body: []byte(res.TypesST), generated: true},
	}
	say := []string{
		fmt.Sprintf("wrote %s (%d instance(s)) — compose it with `wiring-files: [%s]`, and drop the tag file: an instance fills the tag the tag file would have bound", files[0].path, len(tags), *f.out),
		fmt.Sprintf("wrote %s — the types the wiring fills (each hw type extended, with a Cmd group where the manifest declares writes); add it to the project's sources", files[1].path),
	}
	for _, c := range res.Commands {
		say = append(say, fmt.Sprintf("  %s.%s takes over write %s: its scalar command tag %s stops sending once the wiring is used (the member sends it)", c.Instance, c.Member, c.Write, c.Write))
	}
	for _, n := range res.Notes {
		say = append(say, "  note: "+n)
	}
	if len(res.Commands) == 0 && len(res.Notes) == 0 {
		say = append(say, "  no writes: in the manifest, so no command member: writes stay off")
	}
	return files, say, nil
}

// wiredManifest is the manifest body an import -wiring writes: bare is the
// generated manifest with no writes, full the same with the writes it
// carried. When the file there already is the bare manifest with a writes:
// section after it (a person added the writes), it is kept as it is, in the
// person's own format; any other difference stays the refusal writeImport
// gives a hand edit.
func wiredManifest(path string, bare, full []byte) []byte {
	disk, err := os.ReadFile(path)
	if err != nil {
		return full
	}
	i := bytes.LastIndex(disk, []byte("\nwrites:\n"))
	if i >= 0 && bytes.Equal(disk[:i+1], bare) {
		return disk
	}
	return full
}
