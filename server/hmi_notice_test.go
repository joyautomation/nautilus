package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
)

// The dashboard says why the project's screens are not there, as text, and
// only when there is something to say.
func TestDashboardSaysTheHMINotice(t *testing.T) {
	page := func(o Options) string {
		rt, err := runtime.New(runtime.Options{})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		New(rt, o).Handler().ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/", nil))
		return w.Body.String()
	}
	if p := page(Options{HMINotice: "not <b>shown</b>"}); !strings.Contains(p, `<div id="hmi-warn" role="alert">not &lt;b&gt;shown&lt;/b&gt;</div>`) {
		t.Error("the notice is not on the page as text")
	}
	if p := page(Options{}); !strings.Contains(p, hmiNoticeAt) {
		t.Error("with nothing to say the notice's place is not there, hidden")
	}
}
