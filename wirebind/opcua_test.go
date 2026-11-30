package wirebind

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/opcua"
	"github.com/joyautomation/nautilus/wiring"
)

// SameNode: a node is its URI and its identifier, whatever index its id
// was written with (the driver re-targets the index from the URI); a
// binding with no URI is taken as the same node as any with its
// identifier, except in the standard namespace, which never moves; two
// bindings with no URI are one node when their indexes are.
func TestSameNode(t *testing.T) {
	b := func(node, uri string) opcua.TagBinding { return opcua.TagBinding{NodeID: node, Namespace: uri} }
	for _, tc := range []struct {
		a, b opcua.TagBinding
		same bool
	}{
		{b("ns=1;s=P/Start", "urn:x"), b("ns=1;s=P/Start", "urn:x"), true},
		{b("ns=1;s=P/Start", "urn:x"), b("ns=3;s=P/Start", "urn:x"), true}, // an import made before a renumbering
		{b("ns=1;s=P/Start", "urn:x"), b("ns=1;s=P/Start", ""), true},      // no URI: doubtful, so the same
		{b("ns=1;s=P/Start", "urn:x"), b("ns=1;s=P/Start", "urn:y"), false},
		{b("ns=1;s=P/Start", "urn:x"), b("ns=1;s=P/Stop", "urn:x"), false},
		{b("i=2259", ""), b("ns=2;i=2259", ""), false}, // no URI on either: the indexes decide
		{b("ns=2;i=7", ""), b("ns=3;i=7", ""), false},
		{b("ns=2;i=7", ""), b("ns=2;i=7", ""), true},
		{b("i=7", ""), b("ns=2;i=7", "urn:x"), false},                  // the standard namespace never moves
		{b("i=7", ""), b("i=7", "http://opcfoundation.org/UA/"), true}, // its URI is index 0
		{b("i=7", "http://opcfoundation.org/UA/"), b("i=7", ""), true},
		{b("ns=2;i=7", ""), b("i=7", "http://opcfoundation.org/UA/"), false},
	} {
		if got := SameNode(tc.a, tc.b); got != tc.same {
			t.Errorf("SameNode(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.same)
		}
	}
}

// A shared session's command may not write a node the driver's own
// manifest already writes, however its id is spelled.
func TestMergeOPCUARefusesASecondWriter(t *testing.T) {
	own := opcua.Manifest{Tags: []opcua.TagBinding{
		{Name: "Imported", NodeID: "ns=3;s=P101/Start", Namespace: "urn:x:drives", Type: "Boolean", Writable: true},
		{Name: "Reading", NodeID: "ns=3;s=P101/Running", Namespace: "urn:x:drives", Type: "Boolean"},
	}}
	cmd := opcua.TagBinding{Name: "P101.Cmd.Start", NodeID: "ns=1;s=P101/Start", Namespace: "urn:x:drives", Type: "Boolean", Writable: true}
	if _, err := MergeOPCUA(own, []opcua.TagBinding{cmd}); err == nil || !strings.Contains(err.Error(), "Imported and P101.Cmd.Start both write node ns=1;s=P101/Start") {
		t.Errorf("MergeOPCUA = %v, want the second writer refused", err)
	}
	read := opcua.TagBinding{Name: "P101.Running", NodeID: "ns=1;s=P101/Running", Namespace: "urn:x:drives", Type: "Boolean"}
	if m, err := MergeOPCUA(own, []opcua.TagBinding{read}); err != nil || len(m.Tags) != 3 {
		t.Errorf("a second reader of one node is fine: %v %d", err, len(m.Tags))
	}
	if _, err := MergeOPCUA(own, []opcua.TagBinding{{Name: "Imported", NodeID: "i=1", Type: "Boolean"}}); err == nil || !strings.Contains(err.Error(), "already binds Imported") {
		t.Errorf("a name both bind: %v", err)
	}
}

func memberOf(kind wiring.Kind, typ *ir.Type, addr map[string]any) Member {
	return Member{Path: "X", Kind: kind, Type: typ, Addr: addr}
}

// A command addressed by namespace index alone is refused unless the member
// says by-index: true, and then it is allowed with a warning that names the
// risk. A read by index alone is a warning either way. Only the literal true
// opts in.
func TestOPCUACommandByIndex(t *testing.T) {
	udint := &ir.Type{Kind: ir.TypeInt, Name: "UDINT"}
	addr := func(extra map[string]any) map[string]any {
		a := map[string]any{"node": "ns=2;s=Cmd"}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}
	if _, _, err := opcuaBinding("D.Cmd.X", memberOf(wiring.To, udint, addr(nil))); err == nil || !strings.Contains(err.Error(), "namespace index 2 alone") {
		t.Errorf("a command by index with no opt-in: err = %v", err)
	}
	for _, v := range []any{false, "yes", 1} {
		if _, _, err := opcuaBinding("D.Cmd.X", memberOf(wiring.To, udint, addr(map[string]any{"by-index": v}))); err == nil {
			t.Errorf("by-index: %v opted in; only true does", v)
		}
	}
	b, warn, err := opcuaBinding("D.Cmd.X", memberOf(wiring.To, udint, addr(map[string]any{"by-index": true})))
	if err != nil || !b.Writable || !strings.Contains(warn, "by-index") || !strings.Contains(warn, "namespace index 2") {
		t.Errorf("an opted-in command: writable %v warn %q err %v", b.Writable, warn, err)
	}
	if _, w, err := opcuaBinding("D.X", memberOf(wiring.From, udint, addr(nil))); err != nil || !strings.Contains(w, "namespace index 2") {
		t.Errorf("a read by index: warn %q err %v", w, err)
	}
	// With a URI nothing is said.
	if _, w, err := opcuaBinding("D.Cmd.X", memberOf(wiring.To, udint, addr(map[string]any{"namespace": "urn:x"}))); err != nil || w != "" {
		t.Errorf("a command with a URI: warn %q err %v", w, err)
	}
}

// A STRING member reads and writes a ByteString or ByteArray node as hex
// text; any other node type for a STRING is still refused.
func TestOPCUAStringOverByteNodes(t *testing.T) {
	str := &ir.Type{Kind: ir.TypeString, Name: "STRING"}
	for _, wire := range []string{"ByteString", "ByteArray"} {
		for _, kind := range []wiring.Kind{wiring.From, wiring.To} {
			b, _, err := opcuaBinding("D.X", memberOf(kind, str, map[string]any{"node": "ns=0;i=1", "type": wire}))
			if err != nil || b.Type != wire {
				t.Errorf("%s over %s: type %q err %v", kind, wire, b.Type, err)
			}
		}
	}
	if _, _, err := opcuaBinding("D.X", memberOf(wiring.From, str, map[string]any{"node": "ns=0;i=1", "type": "Int32"})); err == nil {
		t.Error("a STRING over an Int32 node was accepted")
	}
	udint := &ir.Type{Kind: ir.TypeInt, Name: "UDINT"}
	if _, _, err := opcuaBinding("D.X", memberOf(wiring.From, udint, map[string]any{"node": "ns=0;i=1", "type": "ByteString"})); err == nil {
		t.Error("an integer over a ByteString node was accepted")
	}
}
