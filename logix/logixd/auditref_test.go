package logixd

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// #1832: the audit headers go only when there is an entry to name.
func TestAuditHeaders(t *testing.T) {
	ask := func(id, user string) context.Context {
		return WithAudit(context.Background(), func() (string, string) { return id, user })
	}
	if h := AuditHeaders(context.Background()); h != nil {
		t.Errorf("no WithAudit: %v", h)
	}
	if h := AuditHeaders(WithAudit(context.Background(), nil)); h != nil {
		t.Errorf("nil ref: %v", h)
	}
	if h := AuditHeaders(ask("", "os:bob")); h != nil {
		t.Errorf("no entry yet must send nothing, got %v", h)
	}
	h := AuditHeaders(ask("01ABC", "os:bob"))
	if h.Get(HeaderAuditID) != "01ABC" || h.Get(HeaderAuditUser) != "os:bob" {
		t.Errorf("headers = %v", h)
	}
	if h := AuditHeaders(ask("01ABC", "")); len(h.Values(HeaderAuditUser)) != 0 || h.Get(HeaderAuditID) != "01ABC" {
		t.Errorf("an id with no user: %v", h)
	}
	// Asked when the request is made: the entry is written after the context.
	id := ""
	ctx := WithAudit(context.Background(), func() (string, string) { return id, "u" })
	if AuditHeaders(ctx) != nil {
		t.Error("headers before the entry exists")
	}
	id = "LATER"
	if AuditHeaders(ctx).Get(HeaderAuditID) != "LATER" {
		t.Error("the ref was not asked at request time")
	}
}

// A user name or pipeline variable can hold anything: whatever it holds, the
// header is plain printable ASCII and capped, so it can never fail the write.
func TestAuditHeaderValuesAreSafeOnTheWire(t *testing.T) {
	for _, user := range []string{"os:jöse\x01", "os:a\r\nX-Evil: 1", "os:100%", "os:‮", string([]byte{0xff, 0xfe}), strings.Repeat("é", 500)} {
		ctx := WithAudit(context.Background(), func() (string, string) { return "01ABC", user })
		h := AuditHeaders(ctx)
		v := h.Get(HeaderAuditUser)
		if v == "" || len(v) > maxAuditUser {
			t.Errorf("%q: sent %q (%d bytes)", user, v, len(v))
		}
		for i := 0; i < len(v); i++ {
			if v[i] < 0x20 || v[i] > 0x7e {
				t.Errorf("%q: byte %#x in %q", user, v[i], v)
			}
		}
		// And the request really goes: net/http refuses an invalid value.
		req, _ := http.NewRequest("POST", "http://127.0.0.1:1/", nil)
		req.Header = h
		if err := req.Write(io.Discard); err != nil {
			t.Errorf("%q: %v", user, err)
		}
	}
	ctx := WithAudit(context.Background(), func() (string, string) { return "01ABC", "os:jöse\x01" })
	if got := AuditHeaders(ctx).Get(HeaderAuditUser); got != "os:j%C3%B6se%01" {
		t.Errorf("encoding = %q", got)
	}
}
