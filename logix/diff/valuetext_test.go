package diff

import "testing"

// A string's value is quoted in a detail line, so a difference in spaces
// shows; other values are as before.
func TestValueTextQuotesStrings(t *testing.T) {
	for v, want := range map[any]string{"a": `"a"`, "a ": `"a "`, "a\r\n": `"a\r\n"`, int64(3): "3", true: "true"} {
		if got := valueText(v); got != want {
			t.Errorf("valueText(%#v) = %s, want %s", v, got, want)
		}
	}
}
