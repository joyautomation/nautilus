package sparkplug

import "strings"

// ShownBrokerURL is a broker URL as logs, errors and status pages may print
// it: without user:pass@, which the MQTT client takes as the login. It cuts
// at the last @ rather than parsing, so a password that does not parse as
// part of a URL is dropped too.
func ShownBrokerURL(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		scheme, rest = "", raw
	} else {
		scheme += "://"
	}
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		rest = rest[at+1:]
	}
	return scheme + rest
}
