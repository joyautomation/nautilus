//go:build js && wasm

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The playground runs a bench whose I/O is named by an I/O list with
// bindings off (#1706 §3.5): the tag half derives the tags under js, the
// inputs as state, so a simulation program can write them.
func TestThePlaygroundDeclaresAnIOListsTags(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml": "name: b\ntasks:\n  - program: main.st\n    scan: 50ms\nplant: plant.yaml\nio-list: { file: io.yaml, bind: false }\n",
		"plant.yaml":    "equipment:\n  - { id: WetWell }\n",
		"io.yaml": `modules:
  - id: RIO
    driver: modbus
    endpoint: 192.0.2.20
    groups:
      AI: { channels: 1, table: input, format: int16, raw: [0, 10000] }
      DO: { channels: 1, table: coil }
signals:
  - { signal: WetWell.Level, at: RIO.AI0, range: [0, 100] }
  - { signal: WetWell.Horn, at: RIO.DO0 }
`,
		"main.st": "PROGRAM Main\nWetWell_Level := 42.0;\nWetWell_Horn := WetWell_Level > 40.0;\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := load(dir); err != nil {
		t.Fatal(err)
	}
	defer stop()
	r := current()
	if r == nil {
		t.Fatal("nothing is running")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !r.rt.Tags().Bool("WetWell_Horn") {
		time.Sleep(20 * time.Millisecond)
	}
	if !r.rt.Tags().Bool("WetWell_Horn") {
		t.Error("the program wrote the list's input (as state) and its output did not follow")
	}
}

// The playground's lift-station is the real example: its bench names the
// station's io.yaml with bindings off and its plant.yaml, and runs under js
// with the sim writing the list's inputs (#1706 slice 1b).
func TestThePlaygroundRunsLiftStation(t *testing.T) {
	if _, err := load("../../examples/lift-station"); err != nil {
		t.Fatal(err)
	}
	defer stop()
	r := current()
	if r == nil {
		t.Fatal("nothing is running")
	}
	deadline := time.Now().Add(5 * time.Second)
	level := func() float64 {
		v, _ := r.rt.Tags().ReadPath("LIT101_Level")
		f, _ := v.(float64)
		return f
	}
	for time.Now().Before(deadline) && level() < 10 {
		time.Sleep(20 * time.Millisecond)
	}
	if l := level(); l < 10 || l > 30 {
		t.Errorf("LIT101_Level = %v: the sim starts the well near 20 %%", l)
	}
}
