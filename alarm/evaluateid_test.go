package alarm

import "testing"

// EvaluateID runs one alarm and no other (#2098): the rest wait for the
// scan's own pass, their conditions unread.
func TestEvaluateIDRunsOneAlarm(t *testing.T) {
	hung := Def{ID: "HUNG", Tag: "hung", Name: "HUNG", Priority: Critical, AutoClear: true}
	r := newRig(t, hung, def("HI", "hi"))
	r.tags["hung"], r.tags["hi"] = false, false
	r.Evaluate()
	r.tags["hung"], r.tags["hi"] = true, true
	rev := r.Rev()
	if err := r.EvaluateID("HUNG"); err != nil {
		t.Fatal(err)
	}
	if s := r.state(t, "HUNG"); s != AckActive {
		t.Errorf("HUNG is %v, want active", s)
	}
	if s := r.state(t, "HI"); s != Normal {
		t.Errorf("HI is %v: evaluated off the scan", s)
	}
	if r.Rev() == rev {
		t.Error("the revision did not move, so no HMI refetches the list")
	}
	if err := r.EvaluateID("HUNG"); err != nil || len(r.kinds(t)) != 1 {
		t.Errorf("a second look: %v, journal %v; want one active row", err, r.kinds(t))
	}
	r.tags["hung"] = false
	if err := r.EvaluateID("HUNG"); err != nil || r.state(t, "HUNG") != Normal {
		t.Errorf("it did not end: %v, %v", err, r.state(t, "HUNG"))
	}
}

// What only the whole pass can judge is refused, not misjudged.
func TestEvaluateIDRefuses(t *testing.T) {
	en, sw := def("EN", "x"), def("SW", "x")
	en.Enable, sw.SuppressWhen = "y", "y"
	dl := def("DL", "x")
	dl.OnDelay = 1
	r := newRig(t, en, sw, dl, def("GONE", "nothere"))
	r.tags["x"], r.tags["y"] = true, true
	for _, id := range []string{"EN", "SW", "DL", "GONE", "nosuch"} {
		if r.EvaluateID(id) == nil {
			t.Errorf("%s was evaluated alone", id)
		}
	}
}
