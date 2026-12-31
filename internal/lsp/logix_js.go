//go:build js

package lsp

// logixDiagnostics is none in the browser playground: the Logix target's
// rules live in the L5X writer (logix/writer), which only the native naut
// links (logix.go). `naut check` and the editor on a machine with naut
// installed show them.
func logixDiagnostics(path, text string, libs []string, names map[string]string) []Diagnostic {
	return nil
}
