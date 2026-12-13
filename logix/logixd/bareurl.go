package logixd

import (
	"errors"
	"net/url"
	"strings"
)

// BareURL is a logixd URL as an error, a log line or an audit entry may
// print it: no credentials, query or fragment. A URL with no scheme or
// no host ("u:tok@h:8090" reads as scheme "u", the rest opaque) is cut
// by hand: everything up to its last '@' goes, then any query or
// fragment.
func BareURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
		u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
		return u.String()
	}
	s := raw
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if strings.TrimSpace(s) == "" {
		return "(unparsable)"
	}
	return s
}

// bareErr is err with the URL a *url.Error carries made bare: net/http
// prints a request's user name (a token put there) and its query.
func bareErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		ue.URL = BareURL(ue.URL)
	}
	return err
}
