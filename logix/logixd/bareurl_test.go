package logixd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestBareURL: a logixd URL printed in an error, a log line or the
// journal keeps no credentials, query or fragment, whether or not it has
// a scheme (url.Parse reads "u:tok@h:8090" as scheme "u").
func TestBareURL(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"http://127.0.0.1:8188", "http://127.0.0.1:8188"},
		{"https://me:secretpw@agent.example:9000/x?token=q1#frag", "https://agent.example:9000/x"},
		{"http://secrettok@agent.example:9000", "http://agent.example:9000"},
		{"http://agent.example:9000/?token=secretq", "http://agent.example:9000/"},
		{"u:secrettok@agent.example:8090", "agent.example:8090"},
		{"u:secrettok@agent.example:8090/?token=secretq#f", "agent.example:8090/"},
		{"//me:secretpw@agent.example:8090", "agent.example:8090"},
		{"agent.example:8090", "agent.example:8090"},
		{"http://me:secret%zz@agent.example:1/?token=secretq", "agent.example:1/"},
		{"me:secretpw@", "(unparsable)"},
		{"", "(unparsable)"},
	} {
		if got := BareURL(c.in); got != c.want {
			t.Errorf("BareURL(%q) = %q, want %q", c.in, got, c.want)
		}
		if strings.Contains(BareURL(c.in), "secret") {
			t.Errorf("BareURL(%q) = %q keeps a credential", c.in, BareURL(c.in))
		}
	}
}

// TestClientErrorsPrintNoCredentials: the client's own error texts (an
// agent it cannot reach, one that refuses the token, a URL that does not
// parse) name the agent by its bare URL, never a token put in the URL.
func TestClientErrorsPrintNoCredentials(t *testing.T) {
	unauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauth.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere?token=secretq", http.StatusFound)
	}))
	defer redirect.Close()
	withUser := func(base string) string { return strings.Replace(base, "http://", "http://secrettok@", 1) }
	withCreds := func(base string) string {
		return strings.Replace(base, "http://", "http://me:secretpw@", 1) + "/?token=secretq"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cases []struct {
		name string
		run  func() error
	}
	for _, c := range []struct {
		name string
		run  func() error
	}{
		{"unreachable", func() error { _, err := New(withCreds("http://127.0.0.1:1"), "t").Health(ctx); return err }},
		{"scheme-less", func() error { _, err := New("u:secrettok@127.0.0.1:1/?token=secretq", "t").Health(ctx); return err }},
		{"unauthorized", func() error { _, err := New(withCreds(unauth.URL), "t").Health(ctx); return err }},
		{"no token", func() error { _, err := New(withCreds(unauth.URL), "").Health(ctx); return err }},
		{"unparsable", func() error { _, err := New("http://me:secret%zz@127.0.0.1:1", "t").Health(ctx); return err }},
		{"put file", func() error { return New(withCreds("http://127.0.0.1:1"), "t").PutFile(ctx, "a.L5X", []byte("x")) }},
		{"get file", func() error { _, err := New(withCreds("http://127.0.0.1:1"), "t").GetFile(ctx, "a.L5X"); return err }},
		{"put file, unparsable", func() error { return New("http://me:secret%zz@127.0.0.1:1", "t").PutFile(ctx, "a.L5X", nil) }},
		{"get file, unparsable", func() error { _, err := New("http://me:secret%zz@127.0.0.1:1", "t").GetFile(ctx, "a.L5X"); return err }},
		{"redirect", func() error { _, err := New(withUser(redirect.URL), "t").Health(ctx); return err }},
		{"put file, redirect", func() error { return New(withUser(redirect.URL), "t").PutFile(ctx, "a.L5X", nil) }},
	} {
		cases = append(cases, c)
	}
	for _, sep := range []string{"/", "?", "#"} {
		base := "http://me:secret" + sep + "x@127.0.0.1:1"
		cases = append(cases,
			struct {
				name string
				run  func() error
			}{"password with " + sep, func() error { _, err := New(base, "t").Health(ctx); return err }},
			struct {
				name string
				run  func() error
			}{"put file, password with " + sep, func() error { return New(base, "t").PutFile(ctx, "a.L5X", nil) }},
			struct {
				name string
				run  func() error
			}{"get file, password with " + sep, func() error { _, err := New(base, "t").GetFile(ctx, "a.L5X"); return err }})
	}
	for _, c := range cases {
		err := c.run()
		if err == nil {
			t.Fatalf("%s: no error", c.name)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: error prints a credential: %v", c.name, err)
		}
	}
}
