package webapi_test

import (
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
