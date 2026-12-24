//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/retain"
)

const (
	retainST = "PROGRAM P\nVAR_EXTERNAL Level : REAL; Pump : BOOL; Out : REAL; END_VAR\nVAR RETAIN Kept : REAL := 1.0; END_VAR\nPump := Level > 1.0;\nOut := Kept;\nEND_PROGRAM\n"

	retainYAML = simYAML + "  - {name: Set, role: state, type: REAL, init: 1.0, retain: true}\n  - {name: Now, role: state, type: REAL, init: 1.0}\n  - {name: Out, role: output, type: REAL, init: 0.0}\n"
)

// retainFull is a retain file with something in every field of the state, one
// that is added later included.
func retainFull(t *testing.T) string {
	t.Helper()
	var st retain.State
	fillValue(reflect.ValueOf(&st).Elem())
	st.Tags = map[string]any{"Set": 7.5, "Now": 7.5}
	st.Members = map[string]map[string]retain.Member{"Gone": {"SP": {Type: "REAL", Value: 2.0}}}
	st.Locals = map[string]map[string]any{"main": {"Kept": 8.5}}
	st.Programs = map[string]string{"main": strings.Replace(retainST, "Out := Kept", "Out := 99.0", 1)}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func fillValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillValue(v.Elem())
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fillValue(v.Field(i))
			}
		}
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fillValue(k)
		fillValue(e)
		v.SetMapIndex(k, e)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillValue(v.Index(0))
	case reflect.Interface:
		v.Set(reflect.ValueOf(simMarker))
	case reflect.String:
		v.SetString(simMarker)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(3)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(3)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(3)
	}
}

// The three kinds of value are taken, and every other field of the state, also
// one that nobody has thought of here, is dropped and named.
func TestTakeRetained(t *testing.T) {
	var all retain.State
	fillValue(reflect.ValueOf(&all).Elem())
	take, dropped := takeRetained(all)
	if want := (retain.State{Tags: all.Tags, Members: all.Members, Locals: all.Locals}); !reflect.DeepEqual(take, want) {
		t.Errorf("taken: %+v", take)
	}
	names := map[string]bool{}
	for _, d := range dropped {
		names[d.Name] = true
		if simDropWhy[d.Name] == "" {
			t.Errorf("%s: say in simDropWhy why it is dropped", d.Name)
		}
	}
	typ := reflect.TypeFor[retain.State]()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if taken := slices.Contains([]string{"tags", "members", "locals"}, name); names[name] == taken {
			t.Errorf("%s: dropped %t, taken %t", name, names[name], taken)
		}
	}
	if _, dropped := takeRetained(retain.State{Programs: map[string]string{}}); len(dropped) > 0 {
		t.Errorf("nothing in it, and dropped: %v", dropped)
	}
}

// tagValue is a tag as GET /api/state has it.
func tagValue(t *testing.T, state, name string) float64 {
	t.Helper()
	var all map[string]any
	if err := json.Unmarshal([]byte(state), &all); err != nil {
		t.Fatal(err)
	}
	tags, _ := all["tags"].(map[string]any)
	v := tags[name]
	if m, ok := v.(map[string]any); ok {
		v = m["value"]
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("%s is %v in:\n%.800s", name, v, state)
	}
	return f
}

func retainedOf(t *testing.T, state string) *simRetainedState {
	t.Helper()
	var a struct {
		SimOnly struct{ Retained *simRetainedState }
	}
	if err := json.Unmarshal([]byte(state), &a); err != nil {
		t.Fatal(err)
	}
	return a.SimOnly.Retained
}

// A twin starts from the project's values: as a plain run of the same file
// does, without the online edit and the rest, and without writing the file.
func TestSimRunRetainFromProject(t *testing.T) {
	box := t.TempDir()
	proj, plain, state := filepath.Join(box, "proj"), filepath.Join(box, "plain"), filepath.Join(box, "state")
	full := retainFull(t)
	files := map[string]string{"p.st": retainST, "data/r.json": full, "nautilus.yaml": retainYAML + "retain: {file: data/r.json}\n"}
	simTree(t, proj, files)
	files["data/r.json"] = `{"tags": {"Set": 7.5, "Now": 7.5}, "locals": {"main": {"Kept": 8.5}}}`
	simTree(t, plain, files) // a copy: a plain run saves into the file
	before := treeState(t, proj)

	read := func(p *simProc) string {
		p.scanned()
		_, _, got := p.do("GET", "/api/state", "", "")
		return got
	}
	values := func(state string) string {
		return fmt.Sprint(tagValue(t, state, "Set"), tagValue(t, state, "Now"), tagValue(t, state, "Out"))
	}
	run := nautRun(t, plain, nil, ".")
	want := values(read(run))
	run.stop()
	if want != "7.5 1 8.5" {
		t.Fatalf("the plain run: %s", want)
	}

	p := nautRun(t, proj, nil, "--sim-only", "--retain-from-project", "--state-dir", state, ".")
	got := read(p)
	if v := values(got); v != want {
		t.Errorf("Set, Now, Out: %s, and in a plain run %s", v, want)
	}
	r := retainedOf(t, got)
	if r == nil || !r.Used || r.File != "data/r.json" || r.Reason != "" || r.Copied == nil || *r.Copied != (simCopied{2, 1, 1}) || len(r.Dropped) != len(simDropWhy) {
		t.Errorf("the state: %+v", r)
	}
	if said := p.stderr(); !strings.Contains(said, "started from the project's data/r.json: 2 tags, 1 instance with retained members, 1 task with retained locals") || !strings.Contains(said, "data/r.json: programs is not taken: ") {
		t.Errorf("stderr:\n%s", said)
	}
	if !strings.Contains(p.banner, "retained values: the project's") {
		t.Errorf("banner: %s", p.banner)
	}
	if _, _, page := p.do("GET", "/", "", ""); strings.Contains(page, `role="alert">In sim-only`) {
		t.Error("the page has a notice, with nothing wrong")
	}
	if code, _, got := p.do("POST", "/api/tags", "", `{"name":"Set","value":9.5}`); code != 204 {
		t.Errorf("write: %d %s", code, got)
	}
	if code := p.stop(); code != 0 {
		t.Errorf("exit %d", code)
	}
	if strings.Contains(p.stderr()+p.banner+got, simMarker) {
		t.Errorf("a value of what is dropped is shown:\n%s\n%s", p.stderr(), got)
	}

	// The next start goes on from its own values.
	p = nautRun(t, proj, nil, "--sim-only", "--retain-from-project", "--state-dir", state, ".")
	got = read(p)
	if v := tagValue(t, got, "Set"); v != 9.5 {
		t.Errorf("Set is %v at the second start: the project's file came again", v)
	}
	if r := retainedOf(t, got); r == nil || r.Used || !strings.Contains(r.Reason, "has some already") || !strings.Contains(p.stderr(), "; those count") {
		t.Errorf("the second start: %+v\n%s", r, p.stderr())
	}
	if !strings.Contains(p.banner, "retained values: not the project's") {
		t.Errorf("the second start's banner: %s", p.banner)
	}
	if code, _, page := p.do("GET", "/", "", ""); code != 200 || !strings.Contains(page, `id="hmi-warn" role="alert" hidden>`) {
		t.Errorf("the second start's page has an alert, or is none: %d\n%.400s", code, page)
	}
	p.stop()

	// Without the flag nothing is read, and nothing said.
	p = nautRun(t, proj, nil, "--sim-only", ".")
	got = read(p)
	if v := tagValue(t, got, "Set"); v != 1 || retainedOf(t, got) != nil || strings.Contains(p.banner, "retained values") {
		t.Errorf("without the flag: Set %v\n%s", v, p.banner)
	}
	p.stop()

	if after := treeState(t, proj); after != before {
		t.Errorf("the project was written\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if raw, err := os.ReadFile(filepath.Join(proj, "data", "r.json")); err != nil || string(raw) != full {
		t.Errorf("the retain file changed: %v", err)
	}
}

// A file that cannot be used stops nothing: init: counts, and naut says why on
// stderr, on the dashboard and in the state, with no word of what is in it.
func TestSimRunRetainNotUsed(t *testing.T) {
	const rest = "; retained values start at their init:"
	for name, c := range map[string]struct{ section, file, text, says string }{
		"no section":    {"", "retain.json", `{"tags": {"Set": 7}}`, "it has no retain: section"},
		"not there":     {"retain: {}\n", "", "", "the project has no retain.json"},
		"absolute":      {"retain: {file: BOX/OUTNAME/r.json}\n", "", "", "the file that retain.file names is outside the project"},
		"up":            {"retain: {file: ../OUTNAME/r.json}\n", "", "", "the file that retain.file names is outside the project"},
		"up from below": {"retain: {file: a/../../OUTNAME/r.json}\n", "", "", "the file that retain.file names is outside the project"},
		"in .git":       {"retain: {file: .git/r.json}\n", ".git/r.json", `{"tags": {"Set": 7}}`, ".git/r.json is in node_modules or .git, which sim-only does not read"},
		"a directory":   {"retain: {file: d}\n", "d/x", "", "d cannot be read as a file of the project"},
		"not JSON":      {"retain: {}\n", "retain.json", "{\n\"tags\": {\"Set\": 7},\n\"" + simMarker + "\": PLANTED}\n", "retain.json:3: not valid JSON"},
		"cut off":       {"retain: {}\n", "retain.json", "{\n\"tags\": {\"" + simMarker + "\": 7", "retain.json:2: not valid JSON"},
		"empty":         {"retain: {}\n", "retain.json", "", "retain.json:1: not valid JSON"},
		"wrong form":    {"retain: {}\n", "retain.json", "{\n\n\"locals\": {\"" + simMarker + "\":\n\"PLANTED\"}}", "retain.json:4: an entry does not have the form of a retained value"},
		"a wrong time":  {"retain: {}\n", "retain.json", "{\"tags\": {\"Set\": 7},\n\"stream\": {\"term\": 1, \"at\": \"" + simMarker + "\"}}", "retain.json:2: an entry does not have the form of a retained value"},
		"no values":     {"retain: {}\n", "retain.json", `{"programs": {"P": "` + simMarker + `"}}`, "retain.json has none"},
		"hostile name":  {"retain: {file: \"</script>\\\"\\u202e.json\"}\n", "</script>\"\u202e.json", "{", `:1: not valid JSON`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			box := t.TempDir()
			proj := filepath.Join(box, "proj")
			simTree(t, box, map[string]string{"OUTNAME/r.json": `{"tags": {"Set": 7}}`})
			simTree(t, proj, map[string]string{"p.st": retainST, "nautilus.yaml": retainYAML + strings.ReplaceAll(c.section, "BOX", box)})
			if c.file != "" {
				simTree(t, proj, map[string]string{c.file: c.text})
			}
			before := treeState(t, box)
			p := nautRun(t, proj, nil, "--sim-only", "--retain-from-project", ".")
			p.scanned()
			_, _, state := p.do("GET", "/api/state", "", "")
			if v := tagValue(t, state, "Set"); v != 1 {
				t.Errorf("Set is %v", v)
			}
			r := retainedOf(t, state)
			if r == nil || r.Used || r.Copied != nil || r.Dropped == nil || !strings.HasSuffix(r.Reason, c.says) {
				t.Errorf("the state: %+v, want %q", r, c.says)
			}
			if strings.Contains(state, "</script>") {
				t.Errorf("the state is not safe in a page:\n%.600s", state)
			}
			if said := p.stderr(); !strings.Contains(said, c.says+rest) {
				t.Errorf("want %q:\n%s", c.says, said)
			}
			if !strings.Contains(p.banner, "retained values: not the project's") {
				t.Errorf("banner: %s", p.banner)
			}
			_, _, page := p.do("GET", "/", "", "")
			if !strings.Contains(page, `role="alert">In sim-only, the project&#39;s retained values are not used: `) || !strings.Contains(page, c.says+rest) {
				t.Errorf("the page, want %q:\n%.400s", c.says, page)
			}
			p.stop()
			for where, text := range map[string]string{"stderr": p.stderr(), "banner": p.banner, "state": state, "page": page} {
				for _, no := range []string{simMarker, "PLANTED", "OUTNAME"} {
					if strings.Contains(text, no) {
						t.Errorf("%s shows %s:\n%.800s", where, no, text)
					}
				}
			}
			if strings.Contains(p.stderr()+p.banner+page, "\u202e") {
				t.Error("a mark that turns the text around is printed")
			}
			if after := treeState(t, box); after != before {
				t.Errorf("before:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// The notice goes with the one about the screens, and the project's own
// screens have none.
func TestSimRetainNotice(t *testing.T) {
	defer simState.Store(simState.Load())
	simState.Store(&simOnlyState{Retained: &simRetainedState{Reason: "x"}})
	if got := simRetainNotice("No screens."); got != "No screens. In sim-only, the project's retained values are not used: x; retained values start at their init:." {
		t.Error(got)
	}
	simState.Store(&simOnlyState{Retained: &simRetainedState{Reason: "x", kept: true}})
	if got := simRetainNotice("No screens."); got != "No screens." {
		t.Errorf("a later start: %s", got)
	}
	simState.Store(&simOnlyState{Retained: &simRetainedState{Used: true}})
	if got := simRetainNotice("No screens."); got != "No screens." {
		t.Error(got)
	}
	simState.Store(nil)
	if got := simRetainNotice(""); got != "" {
		t.Error(got)
	}
}

// simRetainChild does what naut run does with the flag before the runtime is
// made, and is done. args: the project, the state directory and, when it is not
// the first, the directory to read the file from.
func simRetainChild(args []string) int {
	if problems, err := project.EnterSimOnly(args[0]); err != nil || len(problems) > 0 {
		fmt.Println(err, problems)
		return 1
	}
	proj, err := project.Load(project.DirFS(args[0]), project.ManifestName)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	simRetainWanted, simStateDir = true, args[1]
	dir := args[0]
	if len(args) > 2 {
		dir = args[2]
	}
	simRetain(proj, dir, os.Stdout)
	return 0
}

// What cannot be read is said to be that, and not to be in .git or there already.
func TestSimRetainCannotBeRead(t *testing.T) {
	box := t.TempDir()
	proj, state := filepath.Join(box, "proj"), filepath.Join(box, "state")
	simTree(t, box, map[string]string{"state/keep": "", "other/retain.json": "{}"})
	simTree(t, proj, map[string]string{"p.st": retainST, "retain.json": `{"tags": {"Set": 7}}`, "nautilus.yaml": retainYAML + "retain: {}\n"})
	const rest = "; retained values start at their init:"
	for want, args := range map[string][]string{
		"retain.json cannot be read as a file of the project":   {proj, state, filepath.Join(box, "other")},
		"the retain.json of the state directory cannot be read": {proj, filepath.Join(state, "keep"), proj},
	} {
		if r := nautIn(t, box, nil, append([]string{"retain"}, args...)...); r.code != 0 || !strings.Contains(r.out, "are not used: "+want+rest) {
			t.Errorf("want %q: exit %d\n%s%s", want, r.code, r.out, r.errOut)
		}
	}
}

// A file outside is not even looked at: no call of any kind has its path. The
// one inside shows that such a call would be seen.
func TestSimRetainNeverLooksOutside(t *testing.T) {
	if _, err := exec.LookPath("strace"); err != nil {
		if os.Getenv("NAUT_NEED_STRACE") != "" {
			t.Fatal(err)
		}
		t.Skip("needs strace")
	}
	for name, c := range map[string]struct {
		file string
		seen bool
	}{"inside": {"OUTNAME.json", true}, "absolute": {"BOX/OUTNAME.json", false}, "up": {"../OUTNAME.json", false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			box := t.TempDir()
			proj, trace := filepath.Join(box, "proj"), filepath.Join(box, "trace")
			simTree(t, box, map[string]string{"OUTNAME.json": "{}", "state/keep": ""})
			simTree(t, proj, map[string]string{"p.st": retainST, "OUTNAME.json": `{"tags": {"Set": 7}}`, "nautilus.yaml": retainYAML + "retain: {file: \"" + strings.ReplaceAll(c.file, "BOX", box) + "\"}\n"})
			if !c.seen {
				if err := os.Remove(filepath.Join(proj, "OUTNAME.json")); err != nil { // the walk looks at it
					t.Fatal(err)
				}
			}
			raw, _ := json.Marshal([]string{"retain", proj, filepath.Join(box, "state")})
			cmd := exec.Command("strace", "-f", "-qq", "-s", "4096", "-e", "trace=%file", "-o", trace, os.Args[0], "-test.run=^TestSimOnlyChild$")
			cmd.Env = append(os.Environ(), simArgsEnv+"="+string(raw))
			stop := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
			defer stop.Stop()
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			want := "started from the project's"
			if !c.seen {
				want = "names is outside the project"
			}
			log, err := os.ReadFile(trace)
			if err != nil || !strings.Contains(string(out), want) || !strings.Contains(string(log), "nautilus.yaml") {
				t.Fatalf("%v: want %q:\n%s", err, want, out)
			}
			var calls []string
			for _, l := range strings.Split(string(log), "\n") {
				if strings.Contains(l, "OUTNAME") && !strings.Contains(l, "execve(") {
					calls = append(calls, l)
				}
			}
			if (len(calls) > 0) != c.seen {
				t.Errorf("calls with its path, want %t:\n%s", c.seen, strings.Join(calls, "\n"))
			}
		})
	}
}

// What the file has under a name can be of another kind than the project
// declares. The twin then does what a plain run of the same file does, and runs.
func TestSimRunRetainOfAnotherKind(t *testing.T) {
	for name, set := range map[string]string{"text": `"x"`, "a truth value": `true`, "a mapping": `{"a": 1}`, "a list": `[1]`, "null": `null`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			box := t.TempDir()
			files := map[string]string{"nautilus.yaml": strings.Replace(retainYAML, "p.st", "p.st, name: main", 1) + "retain: {}\n",
				"p.st":        strings.NewReplacer("Out : REAL;", "Out : REAL; Set : REAL;", "Out := Kept", "Out := Kept + Set").Replace(retainST),
				"retain.json": `{"tags": {"Set": ` + set + `}, "locals": {"main": {"Kept": ` + set + `}, "gone": {"x": ` + set + `}}, "members": {"gone": {"x": {"type": "REAL", "value": ` + set + `}}}}`}
			var got []string
			for i, args := range [][]string{{"."}, {"--sim-only", "--retain-from-project", "."}} {
				dir := filepath.Join(box, fmt.Sprint(i))
				simTree(t, dir, files)
				p := nautRun(t, dir, nil, args...)
				p.scanned()
				_, _, state := p.do("GET", "/api/state", "", "")
				if i == 1 {
					if r := retainedOf(t, state); r == nil || !r.Used {
						t.Errorf("not used: %+v", r)
					}
				}
				var all struct {
					Tags map[string]any `json:"tags"`
					Scan map[string]any `json:"scan"`
				}
				if err := json.Unmarshal([]byte(state), &all); err != nil {
					t.Fatal(err)
				}
				tags, _ := json.Marshal(all.Tags)
				got = append(got, string(tags)+fmt.Sprint(" errors: ", all.Scan["retainErrors"], all.Scan["logicErrors"], all.Scan["ioHealthy"]))
				if code := p.stop(); code != 0 {
					t.Errorf("%v: exit %d", args, code)
				}
			}
			if got[0] != got[1] || !strings.HasSuffix(got[1], " 0 true") { // the logic runs
				t.Errorf("a plain run: %s\nthe twin:    %s", got[0], got[1])
			}
		})
	}
}

// The state directory gets the three kinds of value and nothing else.
func TestSimRetainSavesOnlyValues(t *testing.T) {
	box := t.TempDir()
	proj, state := filepath.Join(box, "proj"), filepath.Join(box, "state")
	simTree(t, box, map[string]string{"state/keep": ""})
	simTree(t, proj, map[string]string{"p.st": retainST, "retain.json": retainFull(t), "nautilus.yaml": retainYAML + "retain: {}\n"})
	if r := nautIn(t, box, nil, "retain", proj, state); r.code != 0 {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.errOut)
	}
	raw, err := os.ReadFile(filepath.Join(state, "retain.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["tags"] == nil || got["members"] == nil || got["locals"] == nil {
		t.Errorf("saved:\n%s", raw)
	}
}

// A link that leads out, or a named pipe, in place of the file ends the run
// before anything is read, as it does anywhere in the project.
func TestSimRunRetainFileThatLeadsOut(t *testing.T) {
	box := t.TempDir()
	read := tripwire(t, filepath.Join(box, "out", "pipe"))
	simTree(t, box, map[string]string{"link/retain.json": "-> ../out/pipe"})
	inside := tripwire(t, filepath.Join(box, "pipe", "retain.json"))
	for _, dir := range []string{"link", "pipe"} {
		simTree(t, filepath.Join(box, dir), map[string]string{"p.st": retainST, "nautilus.yaml": retainYAML + "retain: {}\n"})
		r := nautIn(t, box, []string{"NAUTILUS_ADDR=127.0.0.1:0"}, "run", "--sim-only", "--retain-from-project", dir)
		if r.code != 1 || !strings.Contains(r.errOut, "nothing was started") || !strings.Contains(r.errOut, "retain.json") {
			t.Errorf("%s: exit %d\n%s", dir, r.code, r.errOut)
		}
	}
	if read() || inside() {
		t.Error("the pipe was opened")
	}
}
