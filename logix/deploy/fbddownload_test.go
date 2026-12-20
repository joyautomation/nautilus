package deploy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An FBD program's download (fbddownload.go): built on a copy of the
// controller's own project, every value kept as of the upload except the
// settings the source states, read back before anything is sent.

// fbdOverwriteDoc is Studio's overwrite import of a routine partial into
// a project, as measured on Echo (2026-12-06): the routine is replaced
// (or added), and every tag the partial names as context is replaced by
// the partial's, its data included; a tag without data in the partial
// starts at zero. An alias that reaches such a tag, in any program, loses the
// comments it has of its own, unless it comes behind it in the partial
// (measured 2026-12-20, loseAliasComments).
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
	for _, tg := range ctlTags {
		d = loseAliasComments(d, "", tagRe.FindStringSubmatch(tg)[1])
	}
	for _, tg := range progTags {
		d = loseAliasComments(d, prog, tagRe.FindStringSubmatch(tg)[1])
	}
	for i, tg := range ctlTags { // ahead of what it names: lost all the same
		for _, later := range ctlTags[i+1:] {
			ctlTags[i] = loseOwnComments(d, "", tg, "", tagRe.FindStringSubmatch(later)[1])
			tg = ctlTags[i]
		}
	}
	for i, tg := range progTags {
		for _, later := range progTags[i+1:] {
			progTags[i] = loseOwnComments(d, prog, tg, prog, tagRe.FindStringSubmatch(later)[1])
			tg = progTags[i]
		}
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
				inner += logixOwn(tg, name) + "\n"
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
	rep, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant",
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

// An FBD download confirmed by flags passes the same gate as a ladder
// one (#1758): refused, nothing written, unless target.logix.downloads
// allows it; allowed, the loud line goes out just before the download.
func TestFBDDownloadConfirmedByFlags(t *testing.T) {
	_, pc := newFakeAgent(t, fbdLive(t, fbdSrc))
	token := plannedToken(t, fbdPT2to5, Options{Client: pc, Target: fbdTarget()})
	for _, tc := range []struct {
		by    FlagDownloads
		token string
	}{{ByFlagsRefused, token}, {ByFlagsAllowed, ""}, {ByFlagsAllowed, token}} {
		by := tc.by
		f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
		f.fbdOverwrite = true
		var lines []string
		rep, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ProgramMode: true, Confirm: "Plant", ByFlags: by, Plan: tc.token,
			Log: func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }})
		all := strings.Join(lines, "\n")
		loud := strings.Contains(all, "DOWNLOAD CONFIRMED BY FLAGS of Plant at ")
		var fr *FlagDownloadsRefusedError
		switch by {
		case ByFlagsRefused:
			if !errors.As(err, &fr) || loud || len(writes(f)) > 0 {
				t.Errorf("refused: err %v, loud %v, writes %v", err, loud, writes(f))
			}
		case ByFlagsAllowed:
			if tc.token == "" {
				if !errors.As(err, new(*PlanFirstError)) || loud || len(writes(f)) > 0 {
					t.Errorf("no plan: err %v, loud %v, writes %v", err, loud, writes(f))
				}
				continue
			}
			if err != nil || !rep.Verified || !loud {
				t.Errorf("allowed: err %v, loud %v\n%s", err, loud, all)
			}
		}
		if !strings.Contains(all, "downloads confirmed by flags: ") {
			t.Errorf("%v: the plan does not say which way the setting is:\n%s", by, all)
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
	_, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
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
	_, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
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
		{"an alias on the controller", fbdSrc, regexp.MustCompile(`(?s)<Tag Name="Start".*?</Tag>`).ReplaceAll(fbdLive(t, fbdSrc), []byte(`<Tag Name="Start" TagType="Alias" Radix="Decimal" AliasFor="Stop" ExternalAccess="Read/Write"/>`)), nil, "tag Start is an alias (alias of Stop) on the controller; an FBD routine names only base tags"},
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
			o := Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"}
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

// The plan's token covers no value but the settings the source states:
// a controller whose values moved between a build and a download still
// matches the plan confirmed, and one whose planned setting was written
// in between (an HMI) does not.
func TestFBDDownloadTokenCoversOnlyThePlannedSettings(t *testing.T) {
	still := strings.NewReplacer(`Value="1234"`, `Value="0"`, `,2000,1234,`, `,2000,0,`).Replace(string(fbdLive(t, fbdSrc)))
	_, c1 := newFakeAgent(t, []byte(still))
	r1, err := Run(context.Background(), fbdPT2to5, Options{Client: c1, Target: fbdTarget(), Mode: BuildOnly})
	if err != nil {
		t.Fatal(err)
	}
	f2, c2 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f2.fbdOverwrite = true
	r2, err := Run(context.Background(), fbdPT2to5, Options{Client: c2, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant", Plan: r1.Plan.Token})
	if err != nil || r2.Applied != Download {
		t.Fatalf("download with the build's plan: %v", err)
	}

	// The plan: the controller's preset is already the source's 5000, all
	// kept. Then an HMI writes 2000: the plan no longer says what the
	// download does (2000 → 5000), so it is stale.
	src := strings.Replace(fbdSrc, "T#2S", "T#5S", 1)
	at5000 := liveWithPRE(t, string(fbdLive(t, fbdSrc)), "5000")
	_, c3 := newFakeAgent(t, []byte(at5000))
	r3, err := Run(context.Background(), src, Options{Client: c3, Target: fbdTarget(), Mode: BuildOnly})
	if err != nil || r3.Plan == nil || len(r3.Plan.Settings) != 0 {
		t.Fatalf("plan at 5000: %v %+v", err, r3.Plan)
	}
	f4, c4 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f4.fbdOverwrite = true
	_, err = Run(context.Background(), src, Options{Client: c4, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant", Plan: r3.Plan.Token})
	var pc *PlanChangedError
	if !errors.As(err, &pc) {
		t.Fatalf("err = %v, want the plan stale after the preset was written", err)
	}
	if calledFBD(f4, "/download") || len(f4.modeSets) > 0 {
		t.Errorf("sent on a stale plan: %v", f4.calls)
	}
}

// liveWithPRE sets Dly's preset in both forms of fbdLive's data.
func liveWithPRE(t *testing.T, raw, pre string) string {
	t.Helper()
	raw = setTagValue(t, raw, "Dly", `Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`+pre+`"`)
	return setTagValue(t, raw, "Dly", `,2000,1234,`, `,`+pre+`,1234,`)
}

// echoSignal is a change signal from the comm path's controller, and the
// fake agent set up so the plan reads that controller's serial.
func echoSignal(f *fakeAgent, o *Options, fail bool) {
	f.identity = &logixd.Identity{Vendor: 1, DeviceType: 14, ProductCode: 1, Serial: 0xC0FFEE, ProductName: "1756-L85E"}
	o.Target.CommPath = `EmulateEthernet\10.0.0.9`
	o.ChangeSignal = func(context.Context) (Signal, error) {
		if fail {
			return Signal{}, errors.New("no answer")
		}
		return Signal{Vendor: 1, Serial: 0xC0FFEE, Counters: "a"}, nil
	}
}

// A plan made with the change counters read says they are read again
// before the download; a confirmation run that cannot read them is
// refused, never downloaded unchecked on that plan.
func TestFBDDownloadCheckedPlanNeverConfirmsAnUncheckedRun(t *testing.T) {
	f1, c1 := newFakeAgent(t, fbdLive(t, fbdSrc))
	o1 := Options{Client: c1, Target: fbdTarget(), Mode: BuildOnly}
	echoSignal(f1, &o1, false)
	r1, err := Run(context.Background(), fbdPT2to5, o1)
	if err != nil || r1.Plan == nil || r1.Plan.Unchecked != "" {
		t.Fatalf("checked plan: %v %+v", err, r1.Plan)
	}
	f2, c2 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f2.fbdOverwrite = true
	o2 := Options{Client: c2, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant", Plan: r1.Plan.Token}
	echoSignal(f2, &o2, true)
	_, err = Run(context.Background(), fbdPT2to5, o2)
	var ce *ControllerChangedError
	if !errors.As(err, &ce) || ce.Unchecked == "" || !strings.Contains(err.Error(), "could not be read (no answer)") {
		t.Fatalf("err = %v, want the unchecked run refused", err)
	}
	if calledFBD(f2, "/download") || len(f2.modeSets) > 0 {
		t.Errorf("sent unchecked on a checked plan: %v", f2.calls)
	}

	// The same run checked goes on that plan.
	f3, c3 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f3.fbdOverwrite = true
	o3 := o2
	o3.Client = c3
	echoSignal(f3, &o3, false)
	if r, err := Run(context.Background(), fbdPT2to5, o3); err != nil || r.Applied != Download {
		t.Fatalf("checked run on the checked plan: %v", err)
	}
}

// liveWithAttrs is fbdLive with Dly read-only, described and commented,
// and Start constant: attributes a download must keep.
func liveWithAttrs(t *testing.T) []byte {
	t.Helper()
	raw := setTagValue(t, string(fbdLive(t, fbdSrc)), "Dly", `ExternalAccess="Read/Write">`, `ExternalAccess="Read Only">
<Description>
<![CDATA[Start delay]]>
</Description>`)
	raw = setTagValue(t, raw, "Start", `Constant="false"`, `Constant="true"`)
	return []byte(raw)
}

// Every tag the routine names keeps its attributes, description and
// comments: the partial carries the upload's whole element (Studio's
// overwrite import puts the partial's element in place, attributes and
// all), and the read-back compares them.
func TestFBDDownloadKeepsTagAttributes(t *testing.T) {
	f, c := newFakeAgent(t, liveWithAttrs(t))
	f.fbdOverwrite = true
	rep, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	if err != nil || !rep.Verified {
		t.Fatalf("download: %v", err)
	}
	dly := tagOf(t, f.running, "Line", "Dly")
	if dly.ExternalAccess != "Read Only" || dly.Description != "Start delay" {
		t.Errorf("Dly after the download: access %q, description %q", dly.ExternalAccess, dly.Description)
	}
	if st := tagOf(t, f.running, "", "Start"); !st.Constant {
		t.Error("Start is no longer constant after the download")
	}
	if pre, _ := memberValue(dly.Value, "PRE"); pre != "5000" {
		t.Errorf("Dly.PRE = %s, want 5000", pre)
	}

	// A Studio that dropped them is refused before the download, by name.
	f2, c2 := newFakeAgent(t, liveWithAttrs(t))
	f2.fbdOverwrite = true
	f2.fbdTamper = func(doc []byte) []byte {
		s := setTagValue(t, string(doc), "Dly", `ExternalAccess="Read Only"`, `ExternalAccess="Read/Write"`)
		s = setTagValue(t, s, "Dly", "<![CDATA[Start delay]]>", "<![CDATA[]]>")
		return []byte(setTagValue(t, s, "Start", `Constant="true"`, `Constant="false"`))
	}
	_, err = Run(context.Background(), fbdPT2to5, Options{Client: c2, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	var rb *ReadBackError
	if !errors.As(err, &rb) {
		t.Fatalf("%v, want ReadBackError", err)
	}
	for _, want := range []string{"tag Line.Dly: its ExternalAccess changed (Read Only → Read/Write)", "tag Line.Dly: its Description changed", "tag Start: its Constant changed (true → false)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("read-back lacks %q: %v", want, err)
		}
	}
	if calledFBD(f2, "/download") {
		t.Errorf("sent after a refused read-back: %v", f2.calls)
	}
}

// An integer setting compares exactly: a preset of 3600003 is not the
// 3600000 the plan said.
func TestFBDDownloadReadBackComparesIntegersExactly(t *testing.T) {
	src := strings.Replace(fbdPT2to5, "T#5S", "T#1H", 1)
	f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
	f.fbdOverwrite = true
	f.fbdTamper = func(doc []byte) []byte {
		s := setTagValue(t, string(doc), "Dly", `Value="3600000"`, `Value="3600003"`)
		return []byte(setTagValue(t, s, "Dly", `,3600000,`, `,3600003,`))
	}
	_, err := Run(context.Background(), src, Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	var rb *ReadBackError
	if !errors.As(err, &rb) || !strings.Contains(err.Error(), "tag Line.Dly: its data changed (PRE 3600000 → 3600003)") {
		t.Fatalf("%v, want Dly's preset named", err)
	}
}

func TestSameSettingAndScalar(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"3600000", "3600003", false},
		{"5000", "5000", true},
		{"150", "150.0", true},
		{"0.1", "1.00000001e-001", true},
		{"7.25", "7.25000000e+000", true},
		{"1.5", "1.5000001", false},
		{"TRUE", "1", true},
		{"abc", "ABC", false},
		{"abc", "abc", true},
	} {
		if got := sameSetting(c.a, c.b); got != c.same {
			t.Errorf("sameSetting(%q, %q) = %v", c.a, c.b, got)
		}
	}
	nan := math.NaN()
	for _, c := range []struct {
		a, b any
		same bool
	}{
		{int64(3600000), int64(3600003), false},
		{int64(1), true, true},
		{1.5, 1.5000001, false},
		{0.1, float64(float32(0.1)), true},
		{nan, nan, true},
		{nan, 0.0, false},
		{"Run", "run", false},
		{int64(150), 150.0, true},
		{nil, "", false},
	} {
		if got := sameScalar(c.a, c.b); got != c.same {
			t.Errorf("sameScalar(%v, %v) = %v", c.a, c.b, got)
		}
	}
}

// A new tag starts at the value the project states: a built copy that
// does not hold it is refused.
func TestFBDDownloadReadsBackANewTagsValue(t *testing.T) {
	src := strings.NewReplacer("Dly : TON := (PT := T#2S);", "Dly : TON := (PT := T#2S);\n    Hold : BOOL := TRUE;", "Line_Run := Dly.Q", "Line_Run := AND(Dly.Q, Hold)").Replace(fbdSrc)
	f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
	f.fbdOverwrite = true
	rep, err := Run(context.Background(), src, Options{Client: c, Target: fbdTarget(), Mode: BuildOnly})
	if err != nil || rep.Plan == nil || rep.Plan.Refused != "" {
		t.Fatalf("build with a new tag: %v %+v", err, rep.Plan)
	}
	f2, c2 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f2.fbdOverwrite = true
	f2.fbdTamper = func(doc []byte) []byte {
		return []byte(setTagValue(t, string(doc), "Hold", `Value="1"`, `Value="0"`))
	}
	_, err = Run(context.Background(), src, Options{Client: c2, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	var rb *ReadBackError
	if !errors.As(err, &rb) || !strings.Contains(err.Error(), "new tag Line.Hold: does not read back as the project states it (1 → 0)") {
		t.Fatalf("%v, want Hold's value named", err)
	}
}

// A tag's data in another format (a MESSAGE's parameters) is compared
// raw.
func TestFBDDownloadReadBackComparesMessageDataRaw(t *testing.T) {
	msg := `<Tag Name="Msg" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write">
<Data Format="Message">
<MessageParameters MessageType="CIP Data Table Read" RemoteElement="Src" RequestedLength="1" ConnectedFlag="2" ConnectionPath="1,0" CommTypeCode="0" ServiceCode="16#004c" ObjectType="16#0000" TargetObject="0" AttributeNumber="16#0000" LocalElement="Dst" CacheConnections="TRUE" LargePacketUsage="FALSE"/>
</Data>
</Tag>
`
	live := string(fbdLive(t, fbdSrc))
	i := strings.Index(live, `<Tag Name="Start"`)
	live = live[:i] + msg + live[i:]
	f, c := newFakeAgent(t, []byte(live))
	f.fbdOverwrite = true
	f.fbdTamper = func(doc []byte) []byte {
		return []byte(setTagValue(t, string(doc), "Msg", `RemoteElement="Src"`, `RemoteElement="Other"`))
	}
	_, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	var rb *ReadBackError
	if !errors.As(err, &rb) || !strings.Contains(err.Error(), "tag Msg: its Data changed") {
		t.Fatalf("%v, want Msg's data named", err)
	}
}

// The verify checks the settings too: a controller that does not hold
// the preset the download sent is in doubt, by name.
func TestFBDDownloadVerifiesTheSettings(t *testing.T) {
	f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
	f.fbdOverwrite = true
	f.fbdAfter = func(doc []byte) []byte {
		s := setTagValue(t, string(doc), "Dly", `Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"`)
		return []byte(s)
	}
	_, err := Run(context.Background(), fbdPT2to5, Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"})
	var ou *OutcomeUnknownError
	var ve *VerifyError
	if !errors.As(err, &ou) || ou.Step != "verify" || !errors.As(err, &ve) || strings.Join(ve.Diffs, "; ") != `Line.Dly.PRE: the controller holds "2000", the download sent 5000` {
		t.Fatalf("%v (%+v), want the verify to name Dly's preset", err, ve)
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
	if diff.L5KReal(1e-45) != "1.00000000e-045" || diff.L5KReal(0) != "0.00000000e+000" {
		t.Errorf("l5kReal: %s %s", diff.L5KReal(1e-45), diff.L5KReal(0))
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
		// serial is the controller the counters come from (0: the comm
		// path's); bridge sends the comm path through a bridge.
		serial uint32
		bridge bool
	}
	for _, sc := range []step{
		{"still", []string{"a", "a"}, false, "change counters are read again just before the download", 0, false},
		{"edited since", []string{"a", "b"}, true, "change counters are read again", 0, false},
		{"second read fails", []string{"a", "ERR"}, true, "change counters are read again", 0, false},
		{"first read fails", []string{"ERR"}, false, "NOT CHECKED for edits since the upload: the change counters could not be read (no answer)", 0, false},
		// Counters from another controller check nothing: the plan says so,
		// and the moved counters do not refuse.
		{"another controller", []string{"a", "b"}, false, "NOT CHECKED for edits since the upload: the change counters at target.logix.host are controller 16#0000_0BAD's, and the comm path reaches 16#00C0_FFEE", 0xBAD, false},
		{"behind a bridge", []string{"a", "b"}, false, "NOT CHECKED for edits since the upload: the controller's serial could not be read over its comm path", 0, true},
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
				o.Client, o.Mode, o.ProgramMode, o.ByFlags = c, Download, true, Typed
				f.identity = &logixd.Identity{Vendor: 1, DeviceType: 14, ProductCode: 1, Serial: 0xC0FFEE, ProductName: "1756-L85E"}
				if !sc.bridge {
					o.Target.CommPath = `EmulateEthernet\10.0.0.9`
				}
				serial := sc.serial
				if serial == 0 {
					serial = 0xC0FFEE
				}
				o.ChangeSignal = func(context.Context) (Signal, error) {
					if i >= len(sc.reads) {
						t.Fatalf("read %d times", i+1)
					}
					if i == 0 && calledFBD(f, "/upload-to-new") {
						t.Error("the first read came after the upload: an edit in between would go unseen")
					}
					r := sc.reads[i]
					i++
					if r == "ERR" {
						return Signal{}, errors.New("no answer")
					}
					return Signal{Vendor: 1, Serial: serial, Counters: r}, nil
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

// A plan made NOT CHECKED, confirmed on a run that reads the change
// counters, is refused with its own message, not the generic "the
// controller changed".
func TestFBDDownloadUncheckedPlanNeverConfirmsACheckedRun(t *testing.T) {
	f1, c1 := newFakeAgent(t, fbdLive(t, fbdSrc))
	o1 := Options{Client: c1, Target: fbdTarget(), Mode: BuildOnly}
	echoSignal(f1, &o1, true)
	r1, err := Run(context.Background(), fbdPT2to5, o1)
	if err != nil || r1.Plan == nil || r1.Plan.Unchecked == "" {
		t.Fatalf("unchecked plan: %v %+v", err, r1.Plan)
	}
	f2, c2 := newFakeAgent(t, fbdLive(t, fbdSrc))
	f2.fbdOverwrite = true
	o2 := Options{Client: c2, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant", Plan: r1.Plan.Token}
	echoSignal(f2, &o2, false)
	_, err = Run(context.Background(), fbdPT2to5, o2)
	var ue *PlanUncheckedError
	var pe *PlanChangedError
	if !errors.As(err, &ue) || errors.As(err, &pe) || !strings.Contains(err.Error(), "confirmed as NOT CHECKED") {
		t.Fatalf("err = %v, want the unchecked plan refused by its own message", err)
	}
	if calledFBD(f2, "/download") || len(f2.modeSets) > 0 {
		t.Errorf("sent on an unchecked plan: %v", f2.calls)
	}
}

// An LREAL compares as the 64-bit float it is: a value that differs only
// beyond float32 precision is a change. A REAL still compares as float32.
func TestSameValueComparesAnLREALAsFloat64(t *testing.T) {
	r := newTypeRes(&l5x.File{Controller: &l5x.Controller{DataTypes: []*l5x.DataType{
		{Name: "Pair", Members: []l5x.Member{{Name: "D", DataType: "LREAL"}, {Name: "F", DataType: "REAL"}}},
	}}})
	a, b := 1.0, 1.0+1e-12
	if !sameValueT(a, b, "REAL", r) {
		t.Error("REAL: a difference beyond float32 must still match")
	}
	if sameValueT(a, b, "LREAL", r) {
		t.Error("LREAL: a difference beyond float32 must be a mismatch")
	}
	if !sameValueT(a, a, "LREAL", r) || !sameValueT(math.NaN(), math.NaN(), "LREAL", r) {
		t.Error("LREAL: equal values (and two NaNs) match")
	}
	// A structure member and an array element take the declared type.
	x := map[string]any{"D": a, "F": a}
	if sameValueT(x, map[string]any{"D": b, "F": a}, "Pair", r) {
		t.Error("Pair.D (LREAL) differs beyond float32: mismatch")
	}
	if !sameValueT(x, map[string]any{"D": a, "F": b}, "Pair", r) {
		t.Error("Pair.F (REAL) differs only beyond float32: match")
	}
	if sameValueT([]any{a}, []any{b}, "LREAL", r) {
		t.Error("an LREAL array element compares as float64")
	}
}

// A new tag's read-back (valueCovers, coverDiff) compares by the
// declared type too: an LREAL member differing beyond float32 is not
// covered, a REAL one is (#1762).
func TestValueCoversComparesAnLREALAsFloat64(t *testing.T) {
	r := newTypeRes(&l5x.File{Controller: &l5x.Controller{DataTypes: []*l5x.DataType{
		{Name: "Pair", Members: []l5x.Member{{Name: "D", DataType: "LREAL"}, {Name: "F", DataType: "REAL"}}},
	}}})
	a, b := 1.0, 1.0+1e-12
	if valueCovers(a, b, "LREAL", r) {
		t.Error("LREAL: a difference beyond float32 is not covered")
	}
	if !valueCovers(a, b, "REAL", r) {
		t.Error("REAL: a difference only beyond float32 is covered")
	}
	// A structure member (named in any case, the got holding more) and an
	// array element take the declared type.
	want := map[string]any{"d": a, "F": a}
	if valueCovers(want, map[string]any{"D": b, "F": a, "X": int64(1)}, "Pair", r) {
		t.Error("Pair.D (LREAL) differs beyond float32: not covered")
	}
	if !valueCovers(want, map[string]any{"D": a, "F": b, "X": int64(1)}, "Pair", r) {
		t.Error("Pair.F (REAL) differs only beyond float32: covered")
	}
	if valueCovers([]any{a}, []any{b}, "LREAL", r) {
		t.Error("an LREAL array element compares as float64")
	}
	if d := coverDiff(want, map[string]any{"D": b, "F": a}, "Pair", r); !strings.Contains(d, "d ") || strings.Contains(d, "F ") {
		t.Errorf("coverDiff = %q, want D named and F not", d)
	}
}

// The post-download settings check reads a member's type from the
// declared data type: an LREAL setting differing beyond float32 is
// reported, a REAL one is not.
func TestSettingDiffComparesAnLREALMemberAsFloat64(t *testing.T) {
	r := newTypeRes(&l5x.File{Controller: &l5x.Controller{DataTypes: []*l5x.DataType{
		{Name: "Dbl", Members: []l5x.Member{{Name: "SP", DataType: "LREAL"}}},
		{Name: "Sgl", Members: []l5x.Member{{Name: "SP", DataType: "REAL"}}},
	}}})
	v := writer.CodeValue{Member: "SP", Value: "1.0", Pin: "SP"}
	for _, c := range []struct {
		typ  string
		want bool // a difference is reported
	}{{"Dbl", true}, {"Sgl", false}} {
		t1 := &l5x.Tag{Name: "T", DataType: c.typ, Value: map[string]any{"SP": 1.0 + 1e-12}}
		if got := settingDiff("T", v, t1, r) != ""; got != c.want {
			t.Errorf("%s: difference reported = %v, want %v", c.typ, got, c.want)
		}
	}
}
