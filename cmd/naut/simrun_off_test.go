//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/project"
)

// What is off is listed as off, and no answer has an address, a broker or a
// credential of it: every route is asked, with the ids that the project has.
func TestSimRunListsWhatIsOff(t *testing.T) {
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"p.st": simST,
		"plant.yaml": "equipment:\n  - {id: A1}\n",
		"nautilus.yaml": simYAML + `plant: plant.yaml
sparkplug: {broker: "tcp://OFFVAL1:1883", client-id: OFFVAL2, username: OFFVAL3, store-forward-file: OFFVAL4, group-id: OFFVAL5, edge-node: OFFVAL6}
cameras:
  - {id: dock, label: The dock, asset: A1, kind: mjpeg, url: "http://u:OFFVAL11@OFFVAL7/live?token=OFFVAL12", snapshot-url: "http://OFFVAL8/still", credentials: true, snapshot-on-alarm: true}
  - {id: gate, asset: A1, kind: onvif, url: "http://OFFVAL9", profile: OFFVAL10, ptz: true}
camera-snapshots: {keep-days: 3}
`})
	p := nautRun(t, proj, nil, "--sim-only", ".")
	p.scanned()
	const leak = "OFFVAL"
	all := routes(t)
	for _, r := range all {
		method, path, _ := strings.Cut(r, " ")
		if strings.HasSuffix(r, "/api/stream") {
			continue // below
		}
		for _, id := range []string{"dock", "gate", "sparkplug"} {
			at := strings.TrimSuffix(regexp.MustCompile(`\{[^}]*\}`).ReplaceAllString(path, id), "$")
			body := ""
			if method != "GET" {
				body = "{}"
			}
			if code, h, got := p.do(method, at, "", body); strings.Contains(got, leak) || strings.Contains(strings.Join(slices.Concat(h["Location"], h["Link"]), " "), leak) {
				t.Errorf("%s %s: %d shows a value of what is off:\n%s", method, at, code, got)
			}
			if at == path {
				break
			}
		}
	}

	// The live frames, whose first one has all that /api/drivers has.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", p.url+"/api/stream", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(nil, 1<<20)
	frame := ""
	for !strings.Contains(frame, `"drivers"`) && sc.Scan() {
		frame += sc.Text()
	}
	res.Body.Close()
	const row = `"kind":"sparkplug","name":"sparkplug","detail":"","state":"offline","message":"switched off in sim-only"`
	_, _, drivers := p.do("GET", "/api/drivers", "", "")
	if !strings.Contains(frame, row) || !strings.Contains(drivers, row) || strings.Contains(frame, leak) {
		t.Errorf("no row, or more than the row:\n%.2000s\n%s", frame, drivers)
	}

	code, _, cams := p.do("GET", "/api/cameras", "", "")
	const off = `"view":true,"off":true,"reason":"switched off in sim-only"}`
	if want := `{"cameras":[{"id":"dock","label":"The dock","asset":"A1",` + off + `,{"id":"gate","label":"","asset":"A1",` + off + `]}`; code != 200 || strings.TrimSpace(cams) != want {
		t.Errorf("the cameras: %d %s\nwant %s", code, cams, want)
	}
	for _, what := range []string{"snapshot", "stream", "hls/index.m3u8"} {
		if code, _, got := p.do("GET", "/api/cameras/dock/"+what, "", ""); code != 503 || !strings.Contains(got, "this camera is switched off in sim-only") {
			t.Errorf("%s: %d %s", what, code, got)
		}
	}

	// The state lists what naut check does.
	_, _, state := p.do("GET", "/api/state", "", "")
	var st struct {
		SimOnly struct{ Replaced []project.SimReplaced }
	}
	if err := json.Unmarshal([]byte(state), &st); err != nil {
		t.Fatal(err)
	}
	r := nautIn(t, proj, nil, "check", "--json", "--sim-only", ".")
	if r.report.SimOnly == nil {
		t.Fatalf("no sim_only: %s%s", r.out, r.errOut)
	}
	var got, want []string
	for _, x := range st.SimOnly.Replaced {
		got = append(got, x.Key+" "+x.Name+" "+x.Type+"="+x.Action)
	}
	for _, x := range r.report.SimOnly.Replaced {
		want = append(want, x.Key+" "+x.Name+" "+x.Type+"="+x.Action)
	}
	if !slices.Equal(got, want) || !slices.Contains(got, "cameras  =off") || !slices.Contains(got, "sparkplug  =off") {
		t.Errorf("the state: %q\nthe check: %q", got, want)
	}
	p.stop()
	if strings.Contains(p.stderr()+p.banner, leak) {
		t.Errorf("the output shows a value of what is off:\n%s\n%s", p.banner, p.stderr())
	}
}

// With nothing replaced the list is there and empty.
func TestSimRunReplacedNothing(t *testing.T) {
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML, "p.st": simST})
	p := nautRun(t, proj, nil, "--sim-only", ".")
	if _, _, got := p.do("GET", "/api/state", "", ""); !strings.Contains(got, `"replaced":[]`) {
		t.Errorf("%.600s", got)
	}
	if code, _, got := p.do("GET", "/api/cameras", "", ""); code != 404 {
		t.Errorf("the cameras of a project without any: %d %s", code, got)
	}
}

// The kit's panel says that a camera is off and asks for no picture, its text
// as text. A server that does not say off gets the panel it always did.
func TestSimRunCameraPanel(t *testing.T) {
	browser := hmicheck.FindBrowser()
	if browser == "" {
		if os.Getenv("NAUT_NEED_BROWSER") != "" {
			t.Fatal("no browser")
		}
		t.Skip("needs a browser")
	}
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + `server: {hmi: hmi}
plant: plant.yaml
cameras: [{id: dock, label: The dock, asset: A1, kind: virtual}]
`, "p.st": simST, "plant.yaml": "equipment:\n  - {id: A1}\n",
		"hmi/src/routes/+page.svelte": `<script>
	import { onMount } from 'svelte';
	import { CameraClient, CameraPanel } from '@joyautomation/nautilus-hmi';
	const says = (row) => new CameraClient({ fetch: async () => new Response(JSON.stringify({ cameras: [{ id: 'c', label: 'C', asset: 'A1', ...row }] })) });
	const markup = says({ off: true, reason: '<i>so</i>' });
	const blind = says({ off: true, reason: 'x', view: false });
	const older = says({ kind: 'rtsp', live: true });
	onMount(async () => {
		const at = (id) => document.getElementById(id);
		while (['real', 'markup', 'blind', 'older'].some((id) => !at(id).querySelector('.feed'))) await new Promise((r) => setTimeout(r, 20));
		await new Promise((r) => setTimeout(r, 200));
		const seen = (id) => id + '=' + at(id).textContent.replace(/\s+/g, ' ').trim() + '|' + at(id).querySelectorAll('img, video, button, i').length + ';';
		throw new Error('SEEN ' + seen('real') + seen('markup') + seen('blind') + seen('older'));
	});
</script>
<div id="real"><CameraPanel asset="A1" /></div>
<div id="markup"><CameraPanel asset="A1" client={markup} /></div>
<div id="blind"><CameraPanel asset="A1" client={blind} /></div>
<div id="older"><CameraPanel asset="A1" client={older} /></div>
`})
	p := nautRun(t, proj, nil, "--sim-only", ".")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rr, err := hmicheck.Render(ctx, browser, p.url, []hmicheck.Page{{ID: "/", Path: "/", Built: true}}, false)
	if err != nil {
		t.Fatal(err)
	}
	said := ""
	for _, f := range rr.Findings {
		said += f.String() + "\n"
	}
	for _, want := range []string{
		"real=The dock Off No picture: this camera is switched off in sim-only.|0;",
		"markup=C Off No picture: this camera is <i>so</i>.|0;",
		"blind=C Off No permission to view cameras.|0;",
		"older=C No still image from this camera No still image: click Watch live to see the camera. Watch live|1;",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("not seen: %s\n%s", want, said)
		}
	}
}
