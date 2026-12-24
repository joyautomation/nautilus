package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/retain"
)

// naut run --sim-only --retain-from-project: the values that the project's own
// retain file has, copied into the state directory before the runtime loads
// that. The project's file is read once and never opened by a retain store,
// whose Load moves a broken file aside.

// simRetainWanted is --retain-from-project.
var simRetainWanted bool

// simRetainedState is the simOnly.retained block of GET /api/state.
type simRetainedState struct {
	Used   bool   `json:"used"`
	File   string `json:"file,omitempty"`   // as the project names it; not said of one outside
	Reason string `json:"reason,omitempty"` // why it is not used
	// Copied counts what the file has. As at any start, the runtime then takes
	// only what the project still declares retained.
	Copied *simCopied `json:"copied,omitempty"`
	// Dropped is what else the file has, by name, without a value of it.
	Dropped []simDropped `json:"dropped"`
	kept    bool         // the state directory has values, so these are not init:
}

type simCopied struct {
	Tags      int `json:"tags"`
	Instances int `json:"instances"` // wired instances with retained members
	Programs  int `json:"programs"`  // tasks with VAR RETAIN locals
}

type simDropped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// simRetain puts the project's retained values where the runtime will look for
// its own, once, and says what it did. A file that cannot be used stops
// nothing: the values start at their init:, as in a plain run.
func simRetain(proj *project.Project, dir string, stderr io.Writer) {
	if !project.SimOnly() || !simRetainWanted {
		return
	}
	s := copyRetained(proj, dir)
	if s.Used {
		fprintf(stderr, "sim-only: started from the project's %s: %s, %s with retained members, %s with retained locals\n", s.File,
			plural(s.Copied.Tags, "tag"), plural(s.Copied.Instances, "instance"), plural(s.Copied.Programs, "task"))
	} else {
		fprintln(stderr, "sim-only: "+s.notUsed())
	}
	for _, d := range s.Dropped {
		fprintf(stderr, "sim-only: %s: %s is not taken: %s\n", s.File, d.Name, d.Reason)
	}
	st := simOnlyState{}
	if was := simState.Load(); was != nil {
		st = *was
	}
	st.Retained = &s
	simState.Store(&st)
}

// notUsed says why the project's values are not there, and which are.
func (s *simRetainedState) notUsed() string {
	then := "retained values start at their init:"
	if s.kept {
		then = "those count"
	}
	return "the project's retained values are not used: " + s.Reason + "; " + then
}

// simRetainNotice adds that to what the built-in dashboard says at its top, an
// alert: not for a later start, which goes on from its own values as it should.
func simRetainNotice(notice string) string {
	st := simState.Load()
	if st == nil || st.Retained == nil || st.Retained.Used || st.Retained.kept {
		return notice
	}
	return strings.TrimSpace(notice + " In sim-only, " + escaped(st.Retained.notUsed()) + ".")
}

func copyRetained(proj *project.Project, dir string) simRetainedState {
	s := simRetainedState{Dropped: []simDropped{}}
	not := func(format string, a ...any) simRetainedState {
		s.Reason = fmt.Sprintf(format, a...)
		return s
	}
	name, ok := proj.SimRetainFile()
	if !ok {
		return not("it has no retain: section")
	}
	to := filepath.Join(simStateDir, "retain.json")
	switch _, err := os.Lstat(to); {
	case err == nil:
		s.kept = true
		return not("the state directory has some already")
	case !errors.Is(err, fs.ErrNotExist):
		return not("the retain.json of the state directory cannot be read")
	}
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return not("the file that retain.file names is outside the project")
	}
	s.File = name
	if project.SimSkips(name) {
		return not("%s is in node_modules or .git, which sim-only does not read", name)
	}
	raw, err := readNamed(dir, name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return not("the project has no %s", name)
	case err != nil: // its text may say where a link leads
		return not("%s cannot be read as a file of the project", name)
	}
	var all retain.State
	if err := json.Unmarshal(raw, &all); err != nil {
		rule := "an entry does not have the form of a retained value"
		if se := (*json.SyntaxError)(nil); errors.As(err, &se) {
			rule = "not valid JSON"
		}
		return not("%s:%d: %s", name, retainedLine(raw, err), rule)
	}
	take, dropped := takeRetained(all)
	s.Dropped = dropped
	c := &simCopied{Tags: len(take.Tags), Instances: len(take.Members), Programs: len(take.Locals)}
	if *c == (simCopied{}) {
		return not("%s has none", name)
	}
	if err := retain.NewFile(to).Save(take); err != nil {
		return not("they cannot be written to the state directory")
	}
	s.Used, s.Copied = true, c
	return s
}

// takeRetained is what a twin takes of a retained state: values. Everything
// else is dropped, also a field that State gets later, and named if it is set.
func takeRetained(all retain.State) (take retain.State, dropped []simDropped) {
	take = retain.State{Tags: all.Tags, Members: all.Members, Locals: all.Locals}
	all.Tags, all.Members, all.Locals = nil, nil, nil
	dropped = []simDropped{}
	v := reflect.ValueOf(all)
	for i := range v.NumField() {
		f := v.Field(i)
		if f.IsZero() || f.Kind() == reflect.Map && f.Len() == 0 {
			continue
		}
		name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		why := simDropWhy[name]
		if why == "" {
			why = "only tags, instance members and program locals are"
		}
		dropped = append(dropped, simDropped{name, why})
	}
	return take, dropped
}

// simDropWhy says why a field of retain.State, by its JSON name, is dropped.
var simDropWhy = map[string]string{
	"programs":          "the program that runs is the project's file, not an online edit of it",
	"programBases":      "it belongs to the online edits",
	"discardedPrograms": "it belongs to the online edits",
	"io":                "the I/O is simulated",
	"alarms":            "acknowledging and shelving start afresh",
	"alarmFlood":        "acknowledging and shelving start afresh",
	"substitutes":       "the I/O is simulated",
	"push":              "nothing is sent",
	"paramBases":        "it belongs to the write-back of parameters",
	"paramEdits":        "it belongs to the write-back of parameters",
	"paramCommitted":    "it belongs to the write-back of parameters",
	"failback":          "there is no redundant pair",
	"stream":            "there is no redundant pair",
}

// retainedLine is the line of raw that err, from decoding it, is about.
func retainedLine(raw []byte, err error) int {
	at := 0
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		at = int(syntax.Offset) - 1 // the byte that is wrong is read already
	case errors.As(err, &typ):
		at = int(typ.Offset) - 1
	default: // a value that decodes itself, a time, does not say where it is
		dec := json.NewDecoder(bytes.NewReader(raw))
		_, _ = dec.Token()
		for dec.More() {
			key, _ := dec.Token()
			at = int(dec.InputOffset())
			var v json.RawMessage
			if dec.Decode(&v) != nil {
				break
			}
			one, _ := json.Marshal(map[string]json.RawMessage{fmt.Sprint(key): v})
			if json.Unmarshal(one, &retain.State{}) != nil {
				break
			}
		}
	}
	return 1 + bytes.Count(raw[:min(max(at, 0), len(raw))], []byte("\n"))
}
