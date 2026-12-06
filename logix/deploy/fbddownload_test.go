package deploy

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// An FBD program's download (fbddownload.go): built on a copy of the
// controller's own project, every value kept as of the upload except the
// settings the source states, read back before anything is sent.

// fbdOverwriteDoc is Studio's overwrite import of a routine partial into
// a project, as measured on Echo (2026-12-06): the routine is replaced
// (or added), and every tag the partial names as context is replaced by
// the partial's, its data included; a tag without data in the partial
// starts at zero.
func fbdOverwriteDoc(t *testing.T, doc, partial []byte) []byte {
	t.Helper()
	p, d := string(partial), string(doc)
	strip := func(s string) string {
		return strings.NewReplacer(` Use="Context"`, "", ` Use="Target"`, "").Replace(s)
	}
	progAt := strings.Index(p, "<Programs")
	if progAt < 0 {
		t.Fatal("fake overwrite: the partial has no program")
	}
	block := regexp.MustCompile(`(?s)<Tags[^>]*>(.*?)</Tags>`)
	tagRe := regexp.MustCompile(`(?s)<Tag Name="([^"]+)"[^>]*?(?:/>|>.*?</Tag>)`)
	prog := regexp.MustCompile(`<Program\b[^>]*\sName="([^"]+)"`).FindStringSubmatch(p[progAt:])[1]
	routine := regexp.MustCompile(`(?s)<Routine Use="Target" Name="([^"]+)".*?</Routine>`).FindStringSubmatch(p)
	var ctlTags, progTags []string
	if m := block.FindStringSubmatch(p[:progAt]); m != nil {
		ctlTags = tagRe.FindAllString(m[1], -1)
	}
	if m := block.FindStringSubmatch(p[progAt:]); m != nil {
		progTags = tagRe.FindAllString(m[1], -1)
	}
	upsert := func(region string, tags []string) string {
		loc := block.FindStringSubmatchIndex(region)
		if loc == nil {
			if len(tags) > 0 {
				t.Fatal("fake overwrite: the project has no tag list there")
			}
			return region
		}
		inner := region[loc[2]:loc[3]]
		for _, tg := range tags {
			name := tagRe.FindStringSubmatch(tg)[1]
			one := regexp.MustCompile(`(?s)<Tag Name="(?i:` + regexp.QuoteMeta(name) + `)"[^>]*?(?:/>|>.*?</Tag>)`)
			if one.MatchString(inner) {
				inner = one.ReplaceAllLiteralString(inner, tg)
			} else {
				inner += tg + "\n"
			}
		}
		return region[:loc[2]] + inner + region[loc[3]:]
	}
	dp := strings.Index(d, "<Programs")
	d = upsert(d[:dp], ctlTags) + d[dp:]
	dp = strings.Index(d, "<Programs")
	pm := regexp.MustCompile(`(?s)<Program\b[^>]*\sName="(?i:` + regexp.QuoteMeta(prog) + `)"[^>]*>.*?</Program>`).FindStringIndex(d[dp:])
	if pm == nil {
		t.Fatalf("fake overwrite: no program %s", prog)
	}
	pr := d[dp+pm[0] : dp+pm[1]]
	rsAt := strings.Index(pr, "<Routines")
	pr = upsert(pr[:rsAt], progTags) + pr[rsAt:]
	rt := strip(routine[0])
	one := regexp.MustCompile(`(?s)<Routine\b[^>]*\sName="(?i:` + regexp.QuoteMeta(routine[1]) + `)".*?</Routine>`)
	if one.MatchString(pr) {
		pr = one.ReplaceAllLiteralString(pr, rt)
	} else {
		pr = strings.Replace(pr, "</Routines>", rt+"\n</Routines>", 1)
	}
	return []byte(d[:dp+pm[0]] + pr + d[dp+pm[1]:])
}

// fbdLive is the running project as an upload reads it, every tag with
// its data, with values the plant has moved: Start on, Dly timing (ACC
// 1234 in both of its forms).
func fbdLive(t *testing.T, src string) []byte {
	t.Helper()
	raw := string(fbdRunning(t, src))
	for _, b := range []struct{ name, v string }{{"Start", "1"}, {"Stop", "0"}, {"Run", "1"}} {
		re := regexp.MustCompile(`<Tag Name="` + b.name + `"([^>]*?)/>`)
		if !re.MatchString(raw) {
			t.Fatalf("no data-less tag %s", b.name)
		}
		raw = re.ReplaceAllString(raw, `<Tag Name="`+b.name+`"$1>
<Data Format="L5K">
<![CDATA[`+b.v+`]]>
</Data>
<Data Format="Decorated">
<DataValue DataType="BOOL" Radix="Decimal" Value="`+b.v+`"/>
</Data>
</Tag>`)
	}
	raw = setTagValue(t, raw, "Dly", `Name="ACC" DataType="DINT" Radix="Decimal" Value="0"`, `Name="ACC" DataType="DINT" Radix="Decimal" Value="1234"`)
	raw = setTagValue(t, raw, "Dly", `,2000,0,`, `,2000,1234,`)
	return []byte(raw)
}

// setTagValue replaces old by new once, within tag name's element.
func setTagValue(t *testing.T, raw, name, old, new string) string {
	t.Helper()
	i := strings.Index(raw, `<Tag Name="`+name+`"`)
	if i < 0 {
		t.Fatalf("no tag %s", name)
	}
	j := strings.Index(raw[i:], "</Tag>")
	if j < 0 || !strings.Contains(raw[i:i+j], old) {
		t.Fatalf("tag %s has no %q", name, old)
	}
	return raw[:i] + strings.Replace(raw[i:i+j], old, new, 1) + raw[i+j:]
}

func tagOf(t *testing.T, doc []byte, scope, name string) *l5x.Tag {
	t.Helper()
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range scopedTags(f) {
		if st.key == tagKey(scope, name) {
			return st.tag
		}
	}
	t.Fatalf("no tag %s/%s", scope, name)
	return nil
}

func calledFBD(f *fakeAgent, suffix string) bool {
	for _, c := range f.calls {
		if strings.HasSuffix(c, suffix) {
			return true
		}
	}
	return false
}

// fbdPT2to5 is fbdSrc with the timer's preset changed, Stop wired in.
var fbdPT2to5 = strings.NewReplacer("T#2S", "T#5S", "Line_Run := Dly.Q", "Line_Run := AND(Dly.Q, Stop)").Replace(fbdSrc)

func TestFBDDownloadKeepsValuesAndChangesTheStatedSetting(t *testing.T) {
	f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
	f.fbdOverwrite = true
	var lines []string
	rep, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ProgramMode: true, Confirm: "Plant",
		Log: func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }})
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(lines, "\n"))
	}
	if rep.Applied != Download || !rep.Verified {
		t.Fatalf("report %+v", rep)
	}
	if got := tagOf(t, f.running, "", "Start").Value; scalarText(got) != "1" {
		t.Errorf("Start = %v after the download, want the plant's 1 kept", got)
	}
	dly := tagOf(t, f.running, "Line", "Dly")
	if pre, _ := memberValue(dly.Value, "PRE"); pre != "5000" {
		t.Errorf("Dly.PRE = %s, want the source's 5000", pre)
	}
	if acc, _ := memberValue(dly.Value, "ACC"); acc != "1234" {
		t.Errorf("Dly.ACC = %s, want the plant's 1234 kept", acc)
	}
	if p := l5kOfTag(t, f.running, "Line", "Dly"); !strings.HasPrefix(p, "[1,0,5000,1234,") {
		t.Errorf("Dly's packed data = %s, want PRE 5000 and ACC 1234", p)
	}
	if v := rep.Values; v == nil || len(v.Kept) != 3 || len(v.Reset) != 1 || !strings.Contains(v.Reset[0], "Line.Dly.PRE") {
		t.Errorf("values %+v, want Start, Stop and Line.Run kept and Dly's preset the project's", v)
	}
	if rep.Plan == nil || !rep.Plan.FBD || len(rep.Plan.Settings) != 1 || !strings.Contains(rep.Plan.Settings[0], "Line.Dly.PRE: 2000 on the controller → 5000") {
		t.Errorf("plan settings %+v", rep.Plan)
	}
	plan := strings.Join(rep.Plan.Lines(), "\n")
	for _, want := range []string{"tag values: all kept as of the controller's upload, except these settings", "    Line.Dly.PRE: 2000 on the controller → 5000", "an FBD download never changes them"} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan lacks %q:\n%s", want, plan)
		}
	}
}

func l5kOfTag(t *testing.T, doc []byte, scope, name string) string {
	t.Helper()
	m, err := l5kOf(doc)
	if err != nil {
		t.Fatal(err)
	}
	return m[tagKey(scope, name)]
}

// Studio doing anything the plan did not say is refused before the
// download, each difference by name.
func TestFBDDownloadReadBackRefusesWhatThePlanDidNotSay(t *testing.T) {
	f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
	f.fbdOverwrite = true
	f.fbdTamper = func(doc []byte) []byte {
		s := setTagValue(t, string(doc), "Start", `Value="1"`, `Value="0"`)
		return []byte(setTagValue(t, s, "Start", `<![CDATA[1]]>`, `<![CDATA[0]]>`))
	}
	_, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ProgramMode: true, Confirm: "Plant"})
	var rb *ReadBackError
	if !errors.As(err, &rb) {
		t.Fatalf("%v, want ReadBackError", err)
	}
	if len(rb.Diffs) != 1 || !strings.Contains(rb.Diffs[0], "tag Start: its data changed") {
		t.Errorf("diffs %q, want Start's data named", rb.Diffs)
	}
	if calledFBD(f, "/download") || len(f.modeSets) > 0 {
		t.Errorf("sent after a refused read-back: %v", f.calls)
	}

	// A build says it as the plan's refusal.
	f2, c2 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f2.fbdOverwrite, f2.fbdTamper = true, f.fbdTamper
	rep, err := Run(context.Background(), fbdPT2to5, Options{Client: c2, Target: fbdTarget(), Mode: BuildOnly})
	if err != nil || rep.Plan == nil || !strings.Contains(rep.Plan.Refused, "tag Start: its data changed") {
		t.Errorf("build: err=%v plan=%+v", err, rep.Plan)
	}
}

// An import that did not carry the upload's data would reset the tags it
// names (the fake does what Studio does): the read-back catches it.
func TestFBDDownloadReadBackCatchesAResetTag(t *testing.T) {
	f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
	f.fbdOverwrite = true
	f.fbdTamper = func(doc []byte) []byte {
		return []byte(setTagValue(t, string(doc), "Dly", `,1234,`, `,0,`))
	}
	_, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ProgramMode: true, Confirm: "Plant"})
	var rb *ReadBackError
	if !errors.As(err, &rb) || !strings.Contains(err.Error(), "tag Line.Dly: its packed data changed") {
		t.Fatalf("%v, want Dly's packed data named", err)
	}
}

func TestFBDDownloadRefusalsByName(t *testing.T) {
	cases := []struct {
		name string
		src  string
		run  []byte
		opts func(*Options)
		want string
	}{
		{"reset values", fbdSrc, nil, func(o *Options) { o.ResetValues = true }, "--reset-values"},
		{"no comm path", fbdSrc, nil, func(o *Options) { o.Target.CommPath = "" }, "needs target.logix.comm-path"},
		{"empty controller", fbdSrc, []byte{}, nil, "holds no project"},
		{"unmeasured new tag", strings.Replace(fbdSrc, "Dly : TON := (PT := T#2S);", "Dly : TON := (PT := T#2S);\n    Cnt : DINT := 5;", 1) + "", nil, nil, "new tag Line.Cnt (DINT)"},
		{"a bit setting", strings.Replace(fbdSrc, "Line_Run := Dly.Q", "Line_Run := AND(Dly.Q, TRUE)", 1), fbdLive(t, strings.Replace(fbdSrc, "Line_Run := Dly.Q", "Line_Run := AND(Dly.Q, FALSE)", 1)), nil, "where FBD_BOOLEAN_AND's In2 sits"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := tc.run
			if run == nil {
				run = fbdLive(t, fbdSrc)
			} else if len(run) == 0 {
				run = nil
			}
			f, c := newFakeAgent(t, run)
			f.fbdOverwrite = true
			o := Options{Client: c, Target: fbdTarget(), Mode: Download, ProgramMode: true, Confirm: "Plant"}
			if tc.opts != nil {
				tc.opts(&o)
			}
			_, err := Run(context.Background(), tc.src, o)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if calledFBD(f, "/partial-import") || calledFBD(f, "/download") {
				t.Errorf("imported or sent: %v", f.calls)
			}
		})
	}
}

// The plan's token covers no value: a controller whose values moved
// between a build and a download still matches the plan confirmed.
func TestFBDDownloadTokenIgnoresValues(t *testing.T) {
	still := strings.NewReplacer(`Value="1234"`, `Value="0"`, `,2000,1234,`, `,2000,0,`).Replace(string(fbdLive(t, fbdSrc)))
	_, c1 := newFakeAgent(t, []byte(still))
	r1, err := Run(context.Background(), fbdPT2to5, Options{Client: c1, Target: fbdTarget(), Mode: BuildOnly})
	if err != nil {
		t.Fatal(err)
	}
	f2, c2 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f2.fbdOverwrite = true
	r2, err := Run(context.Background(), fbdPT2to5, Options{Client: c2, Target: fbdTarget(), Mode: Download, ProgramMode: true, Confirm: "Plant", Plan: r1.Plan.Token})
	if err != nil || r2.Applied != Download {
		t.Fatalf("download with the build's plan: %v", err)
	}
}

func TestPatchL5K(t *testing.T) {
	got, err := patchL5K([]byte("<![CDATA[[3,2.36900000e+003,7.00000000e+000,2.37600000e+003]]]>"), 2, "7.25")
	if err != nil || string(got) != "<![CDATA[[3,2.36900000e+003,7.25000000e+000,2.37600000e+003]]]>" {
		t.Errorf("REAL: %s %v", got, err)
	}
	got, err = patchL5K([]byte("<![CDATA[[3,11,600000,350954773,0]]]>"), 2, "5000")
	if err != nil || string(got) != "<![CDATA[[3,11,5000,350954773,0]]]>" {
		t.Errorf("DINT: %s %v", got, err)
	}
	if l5kReal(1e-45) != "1.00000000e-045" || l5kReal(0) != "0.00000000e+000" {
		t.Errorf("l5kReal: %s %s", l5kReal(1e-45), l5kReal(0))
	}
}

// Fail closed on a new tag's data: a type not measured, an array, or a
// timer without its packed form is refused by name; no data is fine.
func TestNewTagDataFailsClosed(t *testing.T) {
	dec := []dataElem{{format: "Decorated"}}
	both := []dataElem{{format: "L5K"}, {format: "Decorated"}}
	for _, c := range []struct {
		tag  *l5x.Tag
		data []dataElem
		ok   bool
	}{
		{&l5x.Tag{Name: "a", DataType: "FBD_MATH"}, dec, true},
		{&l5x.Tag{Name: "t", DataType: "FBD_TIMER"}, both, true},
		{&l5x.Tag{Name: "t", DataType: "FBD_TIMER"}, dec, false},
		{&l5x.Tag{Name: "n", DataType: "DINT"}, dec, false},
		{&l5x.Tag{Name: "r", DataType: "REAL", Dimensions: "4"}, dec, false},
		{&l5x.Tag{Name: "n", DataType: "DINT"}, nil, true},
	} {
		if got := newTagData(c.tag, c.data); (got == "") != c.ok || (!c.ok && !strings.Contains(got, c.tag.Name)) {
			t.Errorf("%s %s %d form(s): %q", c.tag.DataType, c.tag.Dimensions, len(c.data), got)
		}
	}
}

// The change counters (Options.ChangeSignal): read before the upload and
// again just before the download, on both download paths. Moved, or
// unreadable the second time, refuses with nothing sent; unread the first
// time, the plan says the download is not checked.
func TestChangeSignalGuardsTheDownload(t *testing.T) {
	type step struct {
		name    string
		reads   []string // answers in order; "ERR" fails the read
		refused bool
		plan    string
	}
	for _, sc := range []step{
		{"still", []string{"a", "a"}, false, "change counters are read again just before the download"},
		{"edited since", []string{"a", "b"}, true, "change counters are read again"},
		{"second read fails", []string{"a", "ERR"}, true, "change counters are read again"},
		{"first read fails", []string{"ERR"}, false, "NOT CHECKED for edits since the upload: the change counters could not be read (no answer)"},
	} {
		for _, fbd := range []bool{false, true} {
			name := sc.name + map[bool]string{false: "/ladder", true: "/fbd"}[fbd]
			t.Run(name, func(t *testing.T) {
				var f *fakeAgent
				var c *logixd.Client
				src, o := "", Options{}
				if fbd {
					f, c = newFakeAgent(t, fbdLive(t, fbdSrc))
					f.fbdOverwrite = true
					src, o = fbdPT2to5, Options{Target: fbdTarget(), Confirm: "Plant"}
				} else {
					f, c = newFakeAgent(t, running(t))
					src, o = keepSource(t), Options{Target: keepTarget(t), Confirm: "DemoLine"}
				}
				i := 0
				o.Client, o.Mode, o.ProgramMode = c, Download, true
				o.ChangeSignal = func(context.Context) (string, error) {
					if i >= len(sc.reads) {
						t.Fatalf("read %d times", i+1)
					}
					if i == 0 && calledFBD(f, "/upload-to-new") {
						t.Error("the first read came after the upload: an edit in between would go unseen")
					}
					r := sc.reads[i]
					i++
					if r == "ERR" {
						return "", errors.New("no answer")
					}
					return r, nil
				}
				rep, err := Run(context.Background(), src, o)
				var ce *ControllerChangedError
				if sc.refused != errors.As(err, &ce) {
					t.Fatalf("err = %v, refused want %v", err, sc.refused)
				}
				if sc.refused && (calledFBD(f, "/download") || len(f.modeSets) > 0) {
					t.Errorf("sent after the counters moved: %v", f.calls)
				}
				if !sc.refused && err != nil {
					t.Fatal(err)
				}
				if rep.Plan == nil || !strings.Contains(strings.Join(rep.Plan.Lines(), "\n"), sc.plan) {
					t.Errorf("plan lacks %q", sc.plan)
				}
			})
		}
	}
}
