package hmibuild

import "testing"

func TestPatternStart(t *testing.T) {
	t.Parallel()
	for call, want := range map[string]string{
		`import("./a/" + x)`:                        "./a/",
		`import("./a/" + ("../" + x) + "b/")`:       "./a/../",
		`import(("./a/" + "../") + "b/" + x)`:       "./a/../b/",
		`import("./a/" + ("../", x))`:               "./a/", // it is x
		`import("./a/" + "../".concat(x))`:          "./a/",
		`import("./a/" + "../" * x)`:                "./a/",
		"import(`./$a/${\"b/\"}c/${x}d/`)":          "./$a/b/c/",
		"import(`./${`../${x}`}../`)":               "./../",
		"import(`./\\${x}\\`/\\\\/${x}`)":           "./${x}`/\\/",
		"require(\n  /* ( */\n  // (\n  './a' + x)": "./a",
		`import("./a/" + x, { with: {} })`:          "./a/",
		`import(x + "../")`:                         "",
		`import(`:                                   "",
	} {
		if got, ok := patternStart(call); got != want || !ok {
			t.Errorf("%s: %q, %v, want %q", call, got, ok, want)
		}
	}
	if got, ok := patternStart("import(\"./\\0/\" + x)"); ok {
		t.Errorf("read an escape it does not know as %q", got)
	}
}
