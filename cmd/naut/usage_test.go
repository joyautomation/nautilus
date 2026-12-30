package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// naut check compiles every program language, not only Structured Text. A
// help line that said ".st" only (blackbox 020 F-01) told a ladder programmer
// the command ignored their rungs.
func TestUsageSaysCheckCompilesEveryLanguage(t *testing.T) {
	_, rest, ok := strings.Cut(usage, "naut check [path]")
	if !ok {
		t.Fatal("usage has no naut check entry")
	}
	entry, _, _ := strings.Cut(rest, "naut new [name]")
	for _, ext := range []string{".st", ".ld", ".fbd", ".sfc"} {
		if !strings.Contains(entry, ext) {
			t.Errorf("the naut check entry in the usage does not mention %s:\n%s", ext, entry)
		}
	}
}

// The top-level help names every subcommand siemens and modbus take, read
// from their switches, so a new one cannot be left out.
func TestUsageNamesEverySubcommand(t *testing.T) {
	for _, c := range []struct{ group, file, fn, next string }{
		{"siemens", "siemens.go", "func runSiemens(", "naut sparkplug <cmd>"},
		{"modbus", "modbus.go", "func runModbus(", "naut opcua <cmd>"},
	} {
		src, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		_, body, ok := strings.Cut(string(src), c.fn)
		if !ok {
			t.Fatalf("%s has no %s", c.file, c.fn)
		}
		body, _, _ = strings.Cut(body, "\n}\n")
		cases := regexp.MustCompile(`case "([a-z]+)":`).FindAllStringSubmatch(body, -1)
		if len(cases) < 4 {
			t.Fatalf("found only %d subcommands in %s", len(cases), c.file)
		}
		_, rest, ok := strings.Cut(usage, "naut "+c.group+" <cmd>")
		if !ok {
			t.Fatalf("usage has no naut %s entry", c.group)
		}
		entry, _, _ := strings.Cut(rest, c.next)
		for _, m := range cases {
			if !regexp.MustCompile(`\b` + m[1] + `\b`).MatchString(entry) {
				t.Errorf("the naut %s entry in the usage does not name %s:\n%s", c.group, m[1], entry)
			}
		}
	}
}
