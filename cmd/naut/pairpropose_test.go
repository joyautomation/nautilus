package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/quorum/node"
)

// A forwarded proposal is bound to the controller its peer certificate
// names (auth batch, #1568): the standby proposing as the leader, or as
// the witness, is refused 403 and nothing is sequenced; its own forwarded
// write (an operator's on the standby) still commits.
func TestPairProposalIsBoundToItsSender(t *testing.T) {
	r := newPairRig(t)
	lead := r.leader()
	stand := other(lead)
	propose := func(origin string) (int, string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"kind": "ack", "ids": []string{"x"}, "by": "op", "principal": "user:op", "origin": origin})
		req, _ := http.NewRequest("POST", r.peerScheme()+r.peer[lead]+"/api/oplog/propose", bytes.NewReader(b))
		req.Header.Set(node.TokenHeader, testPeerToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := r.peerHTTPAs(stand, lead).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	before := r.nodes[lead].m.log.LastSeq()
	for _, c := range []struct{ what, origin string }{
		{"as the leader", peerURL(r.peer[lead])},
		{"as the witness", witnessLogURL(r.wit, r.cluster())},
	} {
		if code, body := propose(c.origin); code != http.StatusForbidden || !strings.Contains(body, "takes no operator writes") {
			t.Errorf("the standby proposing %s: %d %s, want 403", c.what, code, body)
		}
	}
	if last := r.nodes[lead].m.log.LastSeq(); last != before {
		t.Fatalf("a refused proposal was sequenced: last seq %d, was %d", last, before)
	}
	// The standby's own forwarded write: an operator's start on it.
	r.startedID(stand)
}
