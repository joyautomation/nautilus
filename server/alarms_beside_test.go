package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/alarm"
)

// Options.AlarmsBeside: alarms that are shown and nothing more (a pair's
// own, judged and paged elsewhere).

const besideID = "nautilus.pair-leaderless"

func newBeside(t *testing.T, up *atomic.Bool) *alarm.Engine {
	t.Helper()
	eng, err := alarm.New(alarm.Options{
		Defs: []alarm.Def{{ID: besideID, Tag: "__" + besideID, Name: "no leader", Priority: alarm.Critical, Class: "system", AutoClear: true}},
		Read: func(string) (any, bool) { return up.Load(), true },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	eng.Evaluate()
	return eng
}

func getAlarms(t *testing.T, s *Server, query string) alarmsResponse {
	t.Helper()
	rec := do(t, s, "GET", "/api/alarms"+query, "")
	var a alarmsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &a) != nil {
		t.Fatalf("GET /api/alarms%s: %d %s", query, rec.Code, rec.Body)
	}
	return a
}

// Its rows are in the list, worst first, once, and in the summary. An ack
// naming one is answered 200 with nothing acknowledged and shelving it is
// refused, on a controller alone and through a pair's log, which hears of
// neither. An ack naming only such alarms must not become an ack of every
// alarm, and Ack All leaves the row alone. The mutant
// beside_ack_unfiltered turns it red.
func TestAlarmsBesideAreOnlyShown(t *testing.T) {
	for _, logged := range []bool{false, true} {
		var lead, up atomic.Bool
		lead.Store(true)
		cond := map[string]any{"HiTempAlm": true, "LoFlowAlm": false}
		s, eng, _, got := loggedAlarms(t, cond, &lead)
		if !logged {
			eng = newTestAlarms(t, cond)
			s = New(newTestRuntime(t), Options{Alarms: eng})
		}
		s.beside = newBeside(t, &up)
		eng.Evaluate()
		alone := getAlarms(t, s, "")
		if len(alone.Alarms) != 1 || alone.Summary.Worst != alarm.High {
			t.Fatalf("with the pair's alarm down: %+v", alone)
		}
		up.Store(true)
		s.beside.Evaluate()
		for _, q := range []string{"", "?suppressed=1"} {
			a := getAlarms(t, s, q)
			if len(a.Alarms) != 2 || a.Alarms[0].ID != besideID || a.Alarms[1].ID != "HiTemp" {
				t.Fatalf("%q lists %+v; want the critical one first, each once", q, a.Alarms)
			}
			sum := a.Summary
			if sum.Active != 2 || sum.Unacked != 1 || sum.Worst != alarm.Critical || sum.ByPriority["critical"] != 1 || sum.ByPriority["high"] != 1 {
				t.Fatalf("summary %+v", sum)
			}
			if sum.Newest == nil || sum.Newest.ID != "HiTemp" {
				t.Fatalf("the banner names %+v; want the one not acknowledged", sum.Newest)
			}
			if sum.Rev <= alone.Summary.Rev {
				t.Fatalf("rev %d after %d: an HMI would not fetch the list", sum.Rev, alone.Summary.Rev)
			}
		}

		// By id, alone: nothing is acknowledged, above all not the others.
		rec := do(t, s, "POST", "/api/alarms/ack", `{"ids":["`+besideID+`"],"by":"op"}`)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"acked":0`) {
			t.Fatalf("logged %v: ack of the shown alarm: %d %s", logged, rec.Code, rec.Body)
		}
		if state(eng, "HiTemp") != alarm.UnackActive || len(*got) != 0 {
			t.Fatalf("logged %v: it acknowledged HiTemp (%s) or reached the log: %+v", logged, state(eng, "HiTemp"), *got)
		}
		// "*" in a list is the name of no alarm.
		if rec := do(t, s, "POST", "/api/alarms/ack", `{"ids":["*","`+besideID+`"],"by":"op"}`); rec.Code != http.StatusNotFound || state(eng, "HiTemp") != alarm.UnackActive {
			t.Fatalf("logged %v: ack of [*, shown]: %d, HiTemp %s", logged, rec.Code, state(eng, "HiTemp"))
		}
		for path, body := range map[string]string{
			"/api/alarms/shelve":   `{"id":"` + besideID + `","seconds":60,"by":"op"}`,
			"/api/alarms/unshelve": `{"id":"` + besideID + `","by":"op"}`,
		} {
			if rec := do(t, s, "POST", path, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "shelv") {
				t.Fatalf("logged %v: %s: %d %s", logged, path, rec.Code, rec.Body)
			}
		}
		// Beside another id, the other is acknowledged.
		if rec := do(t, s, "POST", "/api/alarms/ack", `{"ids":["`+besideID+`","HiTemp"],"by":"op"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ids":["HiTemp"]`) {
			t.Fatalf("logged %v: ack of both: %d %s", logged, rec.Code, rec.Body)
		}
		cond["LoFlowAlm"] = true
		eng.Evaluate()
		if rec := do(t, s, "POST", "/api/alarms/ack", `{"all":true,"by":"op"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ids":["LoFlow"]`) {
			t.Fatalf("logged %v: Ack All: %d %s", logged, rec.Code, rec.Body)
		}
		for _, e := range *got {
			for _, id := range e.IDs {
				if id == besideID {
					t.Fatalf("the pair's log names the shown alarm: %+v", e)
				}
			}
		}
		if a := getAlarms(t, s, ""); len(a.Alarms) != 3 || a.Summary.Unacked != 0 {
			t.Fatalf("logged %v: after the acks: %+v", logged, a)
		}
	}
}

// A delta stream sends the summary when only an alarm beside the engine's
// moves, up and down (beside_rev_unseen turns it red).
func TestAlarmsBesideMoveTheDeltaStream(t *testing.T) {
	var up atomic.Bool
	beside := newBeside(t, &up)
	f := openBlockStream(t, Options{AlarmsBeside: beside, DiagnosticsInterval: time.Hour, ResyncInterval: -1})
	f.next()
	f.tick()
	f.next()
	f.tick()
	wantBlocks(t, "a quiet frame", f.next(), false, false, false)
	for _, on := range []bool{true, false} {
		up.Store(on)
		beside.Evaluate()
		f.tick()
		fr := f.next()
		wantBlocks(t, "a frame after it moved", fr, false, false, true)
		if (fr.Alarms.Active == 1) != on {
			t.Fatalf("up %v: summary %+v", on, fr.Alarms)
		}
	}
}

// Summary.With: the unacknowledged alarm is the one the banner names, from
// either side; between two alike, the later.
func TestSummaryWithNamesTheNewestUnacknowledged(t *testing.T) {
	b := func(id string, ms int64) *alarm.Brief { return &alarm.Brief{ID: id, Ms: ms} }
	for _, c := range []struct {
		name string
		a, b alarm.Summary
		want string
	}{
		{"the second unacknowledged", alarm.Summary{Newest: b("a", 9)}, alarm.Summary{Unacked: 1, Newest: b("b", 1)}, "b"},
		{"the first unacknowledged", alarm.Summary{Unacked: 1, Newest: b("a", 1)}, alarm.Summary{Newest: b("b", 9)}, "a"},
		{"both, the later", alarm.Summary{Unacked: 1, Newest: b("a", 1)}, alarm.Summary{Unacked: 1, Newest: b("b", 9)}, "b"},
		{"neither, the later", alarm.Summary{Newest: b("a", 9)}, alarm.Summary{Newest: b("b", 1)}, "a"},
		{"only the second", alarm.Summary{}, alarm.Summary{Newest: b("b", 1)}, "b"},
	} {
		if got := c.a.With(c.b); got.Newest == nil || got.Newest.ID != c.want {
			t.Errorf("%s: %+v, want %s", c.name, got.Newest, c.want)
		}
	}
}
