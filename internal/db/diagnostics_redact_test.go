package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiagnosticFilesScrubSecrets(t *testing.T) {
	const secret = "ghp_0123456789abcdefghijklmnopqrstuv012345"
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".todos"), 0700); err != nil {
		t.Fatal(err)
	}
	flags := map[string]string{"done": secret, "remaining": "normal work", "allow-secrets": "true", "decision": `{ "PASSWORD": "hunter22" }`}
	if err := LogCommandUsage(dir, CommandUsageEvent{Command: "handoff", Flags: flags, Error: "failure " + secret}); err != nil {
		t.Fatal(err)
	}
	args := []string{"log", "td-123456", "API_KEY=" + secret, "--allow-secrets", `["PASSWORD=\"hunter22\""]`}
	if err := LogAgentError(dir, args, "failure "+secret, "ses_123456"); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{commandUsageFile, agentErrorsFile} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), secret) || strings.Contains(string(data), "hunter22") || !strings.Contains(string(data), "[REDACTED:") {
			t.Fatalf("diagnostic file %s was not scrubbed", file)
		}
	}
	// Sanitizing diagnostics must not mutate the inputs still used by a
	// primary command's explicit fixture escape hatch.
	if flags["done"] != secret || args[2] != "API_KEY="+secret {
		t.Fatal("diagnostic scrubbing mutated caller input")
	}
	usage, err := ReadCommandUsage(dir)
	if err != nil || len(usage) != 1 || usage[0].Flags["remaining"] != "normal work" {
		t.Fatal("normal diagnostic metadata changed")
	}
	errors, err := ReadAgentErrors(dir)
	if err != nil || len(errors) != 1 || errors[0].SessionID != "ses_123456" {
		t.Fatal("session metadata changed")
	}
}
