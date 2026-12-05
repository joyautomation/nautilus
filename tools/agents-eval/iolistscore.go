package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/lang/ir"
)

// IOListScore is how the I/O list an agent wrote compares with the task's
// hidden one (#1707 task 3b: the customer gave a drawing, not a list). The
// rows are matched by the channel they sit on (`at:`), since the agent
// names the signals; a row is right when its effective kind, range and tag
// all equal the hidden row's. Recall is Full over Hidden, precision Full
// over Agent.
type IOListScore struct {
	// Found: the project's manifest names an io-list: file that decodes.
	Found bool   `json:"found"`
	Error string `json:"error,omitempty"`
	// Hidden and Agent count the non-spare rows of each list.
	Hidden int `json:"hidden"`
	Agent  int `json:"agent"`
	// At counts hidden rows whose channel the agent lists; Kind, Range and
	// Tag the ones among them with that field right. Full has all three.
	At    int `json:"at"`
	Kind  int `json:"kind"`
	Range int `json:"range"`
	Tag   int `json:"tag"`
	Full  int `json:"full"`
}

// agentIOListFile is the io-list: file the project's nautilus.yaml names,
// "" when it names none.
func agentIOListFile(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if err != nil {
		return "", err
	}
	var m struct {
		IOList yaml.Node `yaml:"io-list"`
	}
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	n := &m.IOList
	switch n.Kind {
	case yaml.ScalarNode:
		return strings.TrimSpace(n.Value), nil
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "file" {
				return strings.TrimSpace(n.Content[i+1].Value), nil
			}
		}
	}
	return "", nil
}

type ioRow struct {
	kind, tag string
	rng       string
}

// ioRows reads a list into its rows by channel (upper case). A row with no
// channel (a networked device's) is keyed by its at: as written.
func ioRows(name string, raw []byte) (map[string]ioRow, int, error) {
	f, err := iolist.Decode(name, raw, iobind.Vocab())
	if err != nil {
		return nil, 0, err
	}
	_ = f.Check() // resolves each row's module and channel; problems are not this score's
	rows := map[string]ioRow{}
	n := 0
	for i := range f.Signals {
		s := &f.Signals[i]
		if s.Spare || s.At == "" {
			continue
		}
		n++
		tag := s.Tag
		if tag == "" {
			tag = strings.ReplaceAll(s.Signal, ".", "_")
		}
		r := ioRow{kind: f.EffectiveKind(s), tag: ir.NameKey(tag)}
		if s.Range != nil {
			r.rng = fmt.Sprintf("%g..%g", s.Range.Lo, s.Range.Hi)
		}
		rows[strings.ToUpper(strings.TrimSpace(s.At))] = r
	}
	return rows, n, nil
}

// ScoreIOList compares the project's I/O list with the hidden one.
func ScoreIOList(dir string, hidden []byte) *IOListScore {
	sc := &IOListScore{}
	want, nWant, err := ioRows("hidden io list", hidden)
	if err != nil {
		sc.Error = "hidden list: " + err.Error()
		return sc
	}
	sc.Hidden = nWant
	file, err := agentIOListFile(dir)
	if err != nil {
		sc.Error = err.Error()
		return sc
	}
	if file == "" {
		sc.Error = "the manifest names no io-list:"
		return sc
	}
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(file)))
	if err != nil {
		sc.Error = err.Error()
		return sc
	}
	got, nGot, err := ioRows(file, raw)
	if err != nil {
		sc.Error = err.Error()
		return sc
	}
	sc.Found, sc.Agent = true, nGot
	for at, w := range want {
		g, ok := got[at]
		if !ok {
			continue
		}
		sc.At++
		k, r, t := g.kind == w.kind, g.rng == w.rng, g.tag == w.tag
		if k {
			sc.Kind++
		}
		if r {
			sc.Range++
		}
		if t {
			sc.Tag++
		}
		if k && r && t {
			sc.Full++
		}
	}
	return sc
}
