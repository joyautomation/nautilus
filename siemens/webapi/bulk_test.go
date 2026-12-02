package webapi_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/siemens/webapi"
)

func TestParseSymbol(t *testing.T) {
	for _, ok := range []string{
		`"Tags".Level`, `"Main_DB".dwell.ET`, `"Data".arr[3]`, `"Data".m[1, -2]."odd name".x`, `"Motor_Run"`,
		`"Data"."a.b"[0]`, `"My DB".x_1`,
	} {
		if err := webapi.ParseSymbol(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	// Whatever Symbol builds parses.
	if s, err := webapi.Symbol("Tags", "Pump 1", "Speed"); err != nil || webapi.ParseSymbol(s) != nil {
		t.Errorf("Symbol's own %s does not parse: %v", s, webapi.ParseSymbol(s))
	}
	for bad, why := range map[string]string{
		`Tags.Level`:       "must start with a quoted",
		`"Tags.Level`:      "not closed",
		`""`:               "empty",
		`"Tags".`:          "neither a plain name nor quoted",
		`"Tags".1x`:        "neither a plain name nor quoted",
		`"Tags".a[1`:       "not closed with ]",
		`"Tags".a[x]`:      "not a whole number",
		`"Tags".""`:        "quoted member is empty",
		`"Tags"."open`:     "quoted member is not closed",
		`"Tags" .Level`:    "unexpected",
		`"Tags".a b`:       "neither a plain name nor quoted",
		`%MW10`:            "must start with a quoted",
		`"Tags".Level[2]x`: "unexpected",
	} {
		err := webapi.ParseSymbol(bad)
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v, want %q", bad, err, why)
		}
	}
}

func TestPasswordEnvAndSecret(t *testing.T) {
	if got := webapi.PasswordEnv("naut-reader.1"); got != "NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT_READER_1" {
		t.Fatal(got)
	}
	file := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(file, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"A": "direct", "A_FILE": file, "B_FILE": file, "C_FILE": filepath.Join(file, "missing")}
	get := func(k string) string { return env[k] }
	for name, want := range map[string]string{"A": "direct", "B": "s3cret", "D": ""} {
		if got, err := webapi.Secret(get, name); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", name, got, err, want)
		}
	}
	if _, err := webapi.Secret(get, "C"); err == nil || !strings.Contains(err.Error(), "C_FILE") {
		t.Errorf("unreadable file: %v", err)
	}
}

// Chunks splits as Bulk would, the lead calls at the head of every
// request, so a caller can look at something between requests.
func TestChunks(t *testing.T) {
	c, err := webapi.New("192.0.2.10", webapi.Options{User: "u", CertSHA256: strings.Repeat("ab", 32), MaxBatch: 3, MaxBody: 1000})
	if err != nil {
		t.Fatal(err)
	}
	mode := webapi.Call{Method: "Plc.ReadOperatingMode"}
	w := func(v string) webapi.Call {
		return webapi.Call{Method: "PlcProgram.Write", Params: map[string]any{"var": v, "value": 1}}
	}
	chunks, err := c.Chunks([]webapi.Call{mode}, []webapi.Call{w("a"), w("b"), w("c"), w("d"), w("e")})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ch := range chunks {
		var s []string
		for _, cl := range ch {
			if cl.Method == mode.Method {
				s = append(s, "mode")
			} else {
				s = append(s, cl.Params.(map[string]any)["var"].(string))
			}
		}
		got = append(got, strings.Join(s, ","))
	}
	if strings.Join(got, " | ") != "mode,a,b | mode,c,d | mode,e" {
		t.Fatalf("chunks %v, want the lead in each, at most 3 calls", got)
	}
	if chunks, err := c.Chunks([]webapi.Call{mode}, nil); err != nil || chunks != nil {
		t.Fatalf("no calls: %v %v", chunks, err)
	}
	// The body limit splits too, the lead counted in every request.
	big := w(strings.Repeat("x", 450))
	chunks, err = c.Chunks([]webapi.Call{mode}, []webapi.Call{big, big, big})
	if err != nil || len(chunks) != 3 {
		t.Fatalf("%d chunks (%v), want one ~550-byte write per 1000-byte request", len(chunks), err)
	}
	// A big lead counts in every request, the later ones too.
	lead := webapi.Call{Method: "Plc.ReadOperatingMode", Params: map[string]string{"pad": strings.Repeat("p", 300)}}
	mid := w(strings.Repeat("y", 150))
	wide, err := webapi.New("192.0.2.10", webapi.Options{User: "u", CertSHA256: strings.Repeat("ab", 32), MaxBatch: 100, MaxBody: 1000})
	if err != nil {
		t.Fatal(err)
	}
	chunks, err = wide.Chunks([]webapi.Call{lead}, []webapi.Call{mid, mid, mid, mid, mid})
	var sizes []int
	for _, ch := range chunks {
		sizes = append(sizes, len(ch)-1)
	}
	if err != nil || fmt.Sprint(sizes) != "[2 2 1]" {
		t.Fatalf("writes per request %v (%v), want [2 2 1]", sizes, err)
	}
	if _, err := c.Chunks([]webapi.Call{mode}, []webapi.Call{w(strings.Repeat("x", 1000))}); err == nil {
		t.Fatal("a call over the body limit must be refused")
	}
	if _, err := c.Chunks([]webapi.Call{mode, mode, mode}, []webapi.Call{w("a")}); err == nil {
		t.Fatal("lead calls that fill a request must be refused")
	}
}
