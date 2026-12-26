package facade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/eip/logixserver"
	"github.com/joyautomation/nautilus/runtime"
)

// keywordSpec is a controller whose names are IEC keywords, which Logix
// allows: a tag, a program, a program's tag and a structure's member.
func keywordSpec() *logixserver.TagSurfaceSpec {
	return &logixserver.TagSurfaceSpec{
		ControllerName: "Line1",
		Templates: []logixserver.TemplateSpec{{Name: "Mail", Members: []logixserver.MemberSpec{
			{Name: "retain", Datatype: "DINT"},
			{Name: "Id", Datatype: "DINT"},
		}}},
		Symbols: []logixserver.SymbolSpec{
			{Name: "retain", Datatype: "DINT"},
			{Name: "Foo", Datatype: "DINT"},
			{Name: "_Foo", Datatype: "DINT"},
			{Name: "m1", Datatype: "Mail"},
			{Name: "Program:Line", Program: true},
			{Name: "retain", Scope: "Program:Line", Datatype: "DINT"},
			{Name: "m1", Scope: "Program:Line", Datatype: "Mail"},
			{Name: "Program:Retain", Program: true},
			{Name: "Speed", Scope: "Program:Retain", Datatype: "DINT"},
		},
		Tags: []logixserver.TagSpec{
			{Path: "retain", Datatype: "DINT"},
			{Path: "Foo", Datatype: "DINT"},
			{Path: "_Foo", Datatype: "DINT"},
			{Path: "m1.retain", Datatype: "DINT"},
			{Path: "m1.Id", Datatype: "DINT"},
			{Path: "Program:Line.retain", Datatype: "DINT"},
			{Path: "Program:Line.m1.retain", Datatype: "DINT"},
			{Path: "Program:Line.m1.Id", Datatype: "DINT"},
			{Path: "Program:Retain.Speed", Datatype: "DINT"},
		},
	}
}

// A write reaches its tag or member by any name it goes by, and only that
// one. The hooks see one name for it, and what it held.
func TestWritesByAnyNameReachTheTag(t *testing.T) {
	s := keywordSpec()
	base, store, f := startFacadeOn(t, s, 30*time.Millisecond, nil)
	waitFor(t, "first poll", func() bool { return state(t, base)["m1"] != nil })
	var seen []TagWrite
	f.w.o.TagWritten = func(w TagWrite) error { seen = append(seen, w); return nil }

	next := 100
	for _, c := range []struct {
		device, served string
		names          []string
	}{
		{"m1.retain", "m1.retain_", []string{"m1.retain_", "m1.retain", "M1.Retain"}},
		{"Program:Line.m1.retain", "Line_m1.retain_", []string{"Line_m1.retain_", "Line_m1.retain"}},
		{"retain", "retain", []string{"retain", "retain_", "RETAIN_"}},
		{"Program:Line.retain", "Line_retain", []string{"Line_retain", "Line_retain_"}},
		{"Program:Retain.Speed", "Retain_Speed", []string{"Retain_Speed", "Retain__Speed"}},
		{"_Foo", "Foo_2", []string{"Foo_2", "_Foo"}},
		{"Foo", "Foo", []string{"Foo", "foo"}},
	} {
		for _, name := range c.names {
			held := map[string]string{}
			for _, tag := range s.Tags {
				_, v, _ := store.Resolve(tag.Path)
				held[tag.Path] = fmt.Sprint(v)
			}
			waitFor(t, "the last write polled", func() bool {
				v, ok := f.Runtime().Tags().ReadPath(c.served)
				return ok && fmt.Sprint(v) == held[c.device]
			})
			next++
			seen = nil
			if code, body := post(t, base, fmt.Sprintf(`{"name": %q, "value": %d}`, name, next)); code != http.StatusNoContent {
				t.Errorf("%s = %d %s", name, code, body)
				continue
			}
			if len(seen) != 1 || seen[0].Name != c.served || fmt.Sprint(seen[0].Before) != held[c.device] {
				t.Errorf("%s: the hook saw %+v, want %s, which held %s", name, seen, c.served, held[c.device])
			}
			held[c.device] = fmt.Sprint(next)
			for _, tag := range s.Tags {
				if _, v, _ := store.Resolve(tag.Path); fmt.Sprint(v) != held[tag.Path] {
					t.Errorf("%s: %s holds %v, want %s", name, tag.Path, v, held[tag.Path])
				}
			}
		}
	}
	for name, want := range map[string]string{
		"retain__":    "no tag named retain__",
		"Speed":       "no tag named Speed",
		"m1.retain__": "Mail has no member retain__",
		"m1_.Id":      "no tag named m1_",
	} {
		if code, body := post(t, base, fmt.Sprintf(`{"name": %q, "value": 1}`, name)); code != http.StatusBadRequest || !strings.Contains(body, want) {
			t.Errorf("%s = %d %q, want 400 %q", name, code, body, want)
		}
	}
}

// Served keeps an index and what it cannot follow, and a name of two tags
// is neither's.
func TestServedNames(t *testing.T) {
	n := newNames(eip.Manifest{
		Types: []eip.TypeDef{
			{Name: "Mail", Fields: []eip.FieldDef{{Name: "of_", Device: "of", Type: "Sub", ArrayLen: 4}}},
			{Name: "Sub", Fields: []eip.FieldDef{{Name: "to_", Device: "to", Type: "DINT"}}},
			{Name: "Kept", Fields: []eip.FieldDef{{Name: "Kind", Device: "Kind", Type: "DINT"}}},
		},
		Tags: []eip.TagBinding{
			{Name: "Type", Device: "Type", Type: "Mail", ArrayLen: 3},
			{Name: "Keep", Device: "Keep", Type: "Kept"},
			// A controller tag _A_X and tag X of a program _A.
			{Name: "A_X", Device: "_A_X", Type: "DINT"},
			{Name: "A_X_2", Device: "Program:_A.X", Type: "DINT"},
			// Line_X is serve's name for the program's tag, and the
			// project's for the controller's too: it stays the program's.
			{Name: "Line_X", Device: "Program:Line.X", Type: "DINT"},
			{Name: "Line_X_2", Device: "Line_X", Type: "DINT"},
		},
	})
	for _, c := range []struct {
		path, want string
		ok         bool
	}{
		{"Type_[1].of[2].to", "Type[1].of_[2].to_", true},
		{"Type[1].of_[2].to_", "Type[1].of_[2].to_", true},
		{"type_[1].Nope.of", "Type[1].Nope.of", true},
		{"_A_X", "_A_X", false},
		{"A_X", "A_X", true},
		{"Line_X", "Line_X", true},
		{"line_x", "Line_X", true},
		{"Nope.of", "Nope.of", false},
		// Only ASCII letters have a case in a Logix name: a Kelvin sign is
		// no K, in a tag or in a member.
		{"KEEP.KIND", "Keep.Kind", true},
		{"\u212Aeep", "\u212Aeep", false},
		{"Keep.\u212Aind", "Keep.\u212Aind", true},
		{"", "", false},
	} {
		if got, ok := n.of(c.path); got != c.want || ok != c.ok {
			t.Errorf("%q = %q %v, want %q %v", c.path, got, ok, c.want, c.ok)
		}
	}
}

// Descriptions come under the project's names (l5x.Tags) and are served
// under the served ones.
func TestDescriptionsFollowTheServedNames(t *testing.T) {
	port, _ := startControllerOn(t, keywordSpec())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, TagWrites: allowWrites, Meta: map[string]runtime.TagMeta{
		"retain_": {Desc: "kept"}, "Line_retain_": {Desc: "the line's"}, "Retain__Speed": {Desc: "speed"}, "Foo": {Desc: "foo"}, "Gone": {Desc: "gone"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(f.Handler())
	defer api.Close()
	res, err := http.Get(api.URL + "/api/meta")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m struct {
		Tags map[string]struct{ Desc string } `json:"tags"`
	}
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for name, tag := range m.Tags {
		if tag.Desc != "" {
			got[name] = tag.Desc
		}
	}
	if want := map[string]string{"retain": "kept", "Line_retain": "the line's", "Retain_Speed": "speed", "Foo": "foo", "Gone": "gone"}; !reflect.DeepEqual(got, want) {
		t.Errorf("descriptions %v, want %v", got, want)
	}

	// An entry under the served name is the tag's own, whichever is read first.
	n := newNames(f.current().manifest)
	for range 20 {
		if got := n.meta(map[string]runtime.TagMeta{"retain_": {Desc: "a"}, "retain": {Desc: "b"}}); len(got) != 1 || got["retain"].Desc != "b" {
			t.Fatalf("both names: %v", got)
		}
	}
}
