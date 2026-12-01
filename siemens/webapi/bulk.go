package webapi

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Bulk sends calls in as few bulk requests as the body and batch limits
// allow, logging in first if needed, and returns one Reply per call, in
// order. A failing call fails only its own Reply. If a bulk request itself
// fails, Bulk still returns every Reply (ErrUnknown for that request's
// calls, ErrNotSent for later ones) along with the error. ReadMany is
// Bulk over PlcProgram.Read; Bulk lets a caller add other calls (the
// operating mode) to the same requests.
func (c *Client) Bulk(ctx context.Context, calls []Call) ([]Reply, error) {
	return c.chunked(ctx, calls)
}

// CloseIdleConnections closes the client's idle keep-alive connections, so
// the next request opens a fresh one. A caller whose request went
// unanswered calls it rather than reuse a connection the CPU may have
// stopped serving. The token is kept.
func (c *Client) CloseIdleConnections() { c.http.CloseIdleConnections() }

// ParseSymbol checks a variable's symbol offline, the way the Web API
// spells one: a quoted root (a DB or a PLC tag), then members, each a
// plain identifier or quoted, each optionally indexed: `"Tags".Level`,
// `"Main_DB".dwell.ET`, `"Data".arr[3]`, `"Data".m[1,-2]."odd name"`,
// `"Motor_Run"`. It refuses what the CPU could never resolve, not what it
// may lack: whether the symbol exists is the CPU's to say.
func ParseSymbol(s string) error {
	bad := func(why string) error { return fmt.Errorf("symbol %s: %s", strconv.Quote(s), why) }
	if !strings.HasPrefix(s, `"`) {
		return bad(`it must start with a quoted DB or tag name, like "Tags".Level`)
	}
	i := 1
	quoted := func() (string, bool) { // at i, just past an opening quote
		j := strings.IndexByte(s[i:], '"')
		if j < 0 {
			return "", false
		}
		name := s[i : i+j]
		i += j + 1
		return name, true
	}
	root, ok := quoted()
	if !ok {
		return bad("the quoted name is not closed")
	}
	if strings.TrimSpace(root) == "" {
		return bad("the quoted name is empty")
	}
	for i < len(s) {
		switch s[i] {
		case '[':
			end := strings.IndexByte(s[i:], ']')
			if end < 0 {
				return bad("an index is not closed with ]")
			}
			for _, ix := range strings.Split(s[i+1:i+end], ",") {
				if _, err := strconv.Atoi(strings.TrimSpace(ix)); err != nil {
					return bad(fmt.Sprintf("index %q is not a whole number", strings.TrimSpace(ix)))
				}
			}
			i += end + 1
		case '.':
			i++
			if i < len(s) && s[i] == '"' {
				i++
				m, ok := quoted()
				if !ok {
					return bad("a quoted member is not closed")
				}
				if m == "" {
					return bad("a quoted member is empty")
				}
				continue
			}
			j := i
			for j < len(s) && s[j] != '.' && s[j] != '[' {
				j++
			}
			if m := s[i:j]; !plainIdent(m) || m == "" {
				return bad(fmt.Sprintf("member %q is neither a plain name nor quoted", m))
			}
			i = j
		default:
			return bad(fmt.Sprintf("unexpected %q after %s", s[i:i+1], s[:i]))
		}
	}
	return nil
}

// PasswordEnv is the variable that holds web user u's password:
// NAUTILUS_SIEMENS_WEB_PASSWORD_<USER>, the user upper-cased with every
// character but a letter or digit made "_". naut siemens deploy reads it
// for the station's web users, and the siemens field driver for its own.
func PasswordEnv(u string) string {
	return "NAUTILUS_SIEMENS_WEB_PASSWORD_" + strings.ToUpper(nonAlnum.ReplaceAllString(u, "_"))
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// Secret reads the variable name, or else the file the variable
// name_FILE names (trailing line ends dropped). Neither set is "", nil.
func Secret(getenv func(string) string, name string) (string, error) {
	if v := getenv(name); v != "" {
		return v, nil
	}
	f := getenv(name + "_FILE")
	if f == "" {
		return "", nil
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %w", name, err)
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}
