package cmd

import (
	"strings"
	"testing"
)

func TestHelpHighlightsCanonicalCommandsAndKeepsAliases(t *testing.T) {
	stdout, _ := runTD(t, t.TempDir(), "--help")
	for _, name := range []string{"start", "review", "approve", "reject", "close", "list", "create"} {
		if !strings.Contains(stdout, "\n  "+name+" ") {
			t.Fatalf("canonical %s missing from help", name)
		}
		if strings.Contains(stdout, "\n  "+name+",") {
			t.Fatalf("alias noise for %s", name)
		}
	}
	for _, command := range rootCmd.Commands() {
		for _, alias := range command.Aliases {
			got, _, err := rootCmd.Find([]string{alias})
			if err != nil || got != command {
				t.Fatalf("alias %s no longer resolves to %s", alias, command.Name())
			}
		}
	}
	stdout, _ = runTD(t, t.TempDir(), "start", "--help")
	if !strings.Contains(stdout, "Aliases:") || !strings.Contains(stdout, "begin") {
		t.Fatal("command help must retain alias documentation")
	}
}
