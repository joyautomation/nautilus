package logixd

import (
	"context"
	"net/http"
	"strings"
)

// Request headers that tell the agent which audit entry a controller write
// belongs to, and who ran it (#1832). The agent adds them to its own log
// lines for the write and uses them for nothing else, so a write in its log
// with no matching entry in the project's journal stands out. An agent that
// does not know them ignores them.
const (
	HeaderAuditID   = "X-Nautilus-Audit-Id"
	HeaderAuditUser = "X-Nautilus-Audit-User"
)

// The longest each header goes out, after encoding. logixd cuts at the same
// lengths, so a value that is not cut here is not cut there.
const (
	maxAuditID   = 40
	maxAuditUser = 200
)

// headerSafe is v as a header value that can never fail the write it rides
// on: every byte that is not printable ASCII, and '%', goes as %XX (an OS
// user name or a pipeline variable may hold anything), and the result is cut
// at max characters. logixd logs it as it arrives and never decodes it.
func headerSafe(v string, max int) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		n := 1
		if c < 0x20 || c > 0x7e || c == '%' {
			n = 3
		}
		if b.Len()+n > max {
			break
		}
		if n == 1 {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return strings.TrimSpace(b.String())
}

type auditKey struct{}

// WithAudit returns a context under which a download or a mode change
// carries the audit entry's id and who ran it as request headers. ref is
// asked when the request is made, not now: the entry is written just before
// the write it describes. An empty id sends nothing: with no audit entry
// there is nothing to cross-check.
func WithAudit(ctx context.Context, ref func() (id, user string)) context.Context {
	if ref == nil {
		return ctx
	}
	return context.WithValue(ctx, auditKey{}, ref)
}

// AuditHeaders is the headers WithAudit asked for, nil for none.
func AuditHeaders(ctx context.Context) http.Header {
	ref, ok := ctx.Value(auditKey{}).(func() (string, string))
	if !ok {
		return nil
	}
	id, user := ref()
	if id == "" {
		return nil
	}
	h := http.Header{}
	h.Set(HeaderAuditID, headerSafe(id, maxAuditID))
	if user != "" {
		h.Set(HeaderAuditUser, headerSafe(user, maxAuditUser))
	}
	return h
}
