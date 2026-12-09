package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const ingressTestSecret = "ghp_0123456789abcdefghijklmnopqrstuv012345"

func TestAgentTextIngressScrubsBeforeStorageAndOutput(t *testing.T) {
	cases := []struct {
		name, table, column string
		command             *cobra.Command
		prepare             func(*testing.T, string) []string
	}{
		{"log", "logs", "message", logCmd, func(t *testing.T, id string) []string {
			resetLogCommandFlags(t)
			return []string{id, "progress " + ingressTestSecret}
		}},
		{"comment", "comments", "text", commentCmd, func(t *testing.T, id string) []string {
			return []string{id, "comment " + ingressTestSecret}
		}},
		{"comments-add", "comments", "text", commentsAddCmd, func(t *testing.T, id string) []string {
			return []string{id, "comment " + ingressTestSecret}
		}},
		{"handoff", "handoffs", "done || remaining || decisions || uncertain", handoffCmd, func(t *testing.T, id string) []string {
			for _, name := range []string{"done", "remaining", "decision", "uncertain"} {
				flag := handoffCmd.Flags().Lookup(name)
				value := flag.Value.(pflag.SliceValue)
				original := append([]string(nil), value.GetSlice()...)
				if err := value.Replace([]string{name + " " + ingressTestSecret}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = value.Replace(original) })
			}
			return []string{id}
		}},
	}
	for _, tc := range cases {
		for _, jsonOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/json=%t", tc.name, jsonOutput), func(t *testing.T) {
				dir := t.TempDir()
				setTestBaseDir(t, dir)
				t.Setenv("TD_SESSION_ID", "ingress-test-agent")
				database, err := db.Initialize(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = database.Close() }()
				issue := &models.Issue{Title: "Ingress test"}
				if err := database.CreateIssue(issue); err != nil {
					t.Fatal(err)
				}
				setJSONFlag(t, jsonOutput)
				if err := tc.command.Flags().Set("allow-secrets", "false"); err != nil {
					t.Fatal(err)
				}
				args := tc.prepare(t, issue.ID)
				var runErr error
				stdout, stderr := captureStdoutStderr(t, func() { runErr = tc.command.RunE(tc.command, args) })
				if runErr != nil {
					t.Fatalf("command failed: %v", runErr)
				}
				if strings.Contains(stdout+stderr, ingressTestSecret) {
					t.Fatal("secret appeared in stdout/stderr")
				}
				if !strings.Contains(stderr, "warning: scrubbed") {
					t.Fatal("expected stderr scrubbing warning")
				}
				var stored string
				if err := database.Conn().QueryRow("SELECT "+tc.column+" FROM "+tc.table+" WHERE issue_id=?", issue.ID).Scan(&stored); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(stored, ingressTestSecret) || !strings.Contains(stored, "[REDACTED:github-token]") {
					t.Fatal("materialized row was not scrubbed")
				}
				var copies int
				if err := database.Conn().QueryRow(`SELECT count(*) FROM action_log WHERE instr(new_data, ?) > 0 OR instr(previous_data, ?) > 0`, ingressTestSecret, ingressTestSecret).Scan(&copies); err != nil {
					t.Fatal(err)
				}
				if copies != 0 {
					t.Fatal("undo/action log retained secret")
				}
				if jsonOutput && (tc.command == logCmd || tc.command == handoffCmd) && !json.Valid([]byte(stdout)) {
					t.Fatal("stderr warning corrupted JSON result")
				}
			})
		}
	}
}

func TestAgentTextIngressExpandsInputBeforeScrubbing(t *testing.T) {
	dir := t.TempDir()
	setTestBaseDir(t, dir)
	t.Setenv("TD_SESSION_ID", "ingress-input-test-agent")
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "Expanded ingress test"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	setJSONFlag(t, true)
	resetLogCommandFlags(t)

	// Log stdin is scanned after reading, just like positional messages.
	inputPath := filepath.Join(dir, "input.txt")
	if err := os.WriteFile(inputPath, []byte("TOKEN="+ingressTestSecret), 0600); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(inputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close() }()
	oldStdin := os.Stdin
	os.Stdin = input
	defer func() { os.Stdin = oldStdin }()
	var runErr error
	stdout, stderr := captureStdoutStderr(t, func() { runErr = logCmd.RunE(logCmd, []string{issue.ID}) })
	if runErr != nil || strings.Contains(stdout+stderr, ingressTestSecret) {
		t.Fatal("stdin log was not scrubbed safely")
	}
	logs, err := database.GetLogs(issue.ID, 0)
	if err != nil || len(logs) != 1 || logs[0].Message != "TOKEN=[REDACTED:env]" {
		t.Fatal("stdin secret reached storage")
	}
}

func TestAgentTextIngressAllowSecrets(t *testing.T) {
	for _, command := range []*cobra.Command{logCmd, handoffCmd, commentCmd, commentsAddCmd} {
		t.Run(command.Name(), func(t *testing.T) {
			if command.Flags().Lookup("allow-secrets") == nil {
				t.Fatal("escape hatch is missing")
			}
			if err := command.Flags().Set("allow-secrets", "true"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = command.Flags().Set("allow-secrets", "false") })
			var warnings bytes.Buffer
			command.SetErr(&warnings)
			t.Cleanup(func() { command.SetErr(nil) })
			if clean := scrubAgentText(command, ingressTestSecret); clean != ingressTestSecret {
				t.Fatal("explicit fixture escape hatch did not preserve input")
			}
			if warnings.Len() != 0 {
				t.Fatal("escape hatch emitted a scrub warning")
			}
		})
	}
}

func TestWorkSessionTextIngressAndHandoffFile(t *testing.T) {
	dir := t.TempDir()
	setTestBaseDir(t, dir)
	t.Setenv("TD_SESSION_ID", "ingress-worksession-agent")
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "Work session ingress"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	sess, scope, err := getCurrentStateSession(database, dir)
	if err != nil {
		t.Fatal(err)
	}
	ws := &models.WorkSession{Name: "Ingress work", SessionID: sess.ID}
	if err := database.CreateWorkSession(ws); err != nil {
		t.Fatal(err)
	}
	if err := database.SetActiveWorkSession(scope, ws.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.TagIssueToWorkSession(ws.ID, issue.ID, sess.ID); err != nil {
		t.Fatal(err)
	}
	var runErr error
	out := captureOutput(t, func() { runErr = wsLogCmd.RunE(wsLogCmd, []string{ingressTestSecret}) })
	if runErr != nil || strings.Contains(out, ingressTestSecret) {
		t.Fatal("work session log leaked")
	}
	logs, err := database.GetLogsByWorkSession(ws.ID)
	if err != nil || len(logs) != 1 || logs[0].Message != "[REDACTED:github-token]" {
		t.Fatal("work session log was not scrubbed before storage")
	}

	inputPath := filepath.Join(dir, "handoff.txt")
	if err := os.WriteFile(inputPath, []byte("API_KEY="+ingressTestSecret), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"done", "remaining", "decision", "uncertain"} {
		value := wsHandoffCmd.Flags().Lookup(name).Value.(pflag.SliceValue)
		original := append([]string(nil), value.GetSlice()...)
		items := []string{}
		if name == "done" {
			items = []string{"@" + inputPath}
		}
		if err := value.Replace(items); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = value.Replace(original) })
	}
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close() }()
	oldStdin := os.Stdin
	os.Stdin = input
	defer func() { os.Stdin = oldStdin }()
	out = captureOutput(t, func() { runErr = wsHandoffCmd.RunE(wsHandoffCmd, nil) })
	if runErr != nil || strings.Contains(out, ingressTestSecret) {
		t.Fatal("work session handoff leaked")
	}
	handoff, err := database.GetLatestHandoff(issue.ID)
	if err != nil || handoff == nil || len(handoff.Done) != 1 || handoff.Done[0] != "API_KEY=[REDACTED:env]" {
		t.Fatal("work session handoff did not scrub file input")
	}
}

func TestAgentTextIngressScrubsJSONEnvironmentDump(t *testing.T) {
	for _, command := range []*cobra.Command{logCmd, handoffCmd, commentCmd, commentsAddCmd} {
		t.Run(command.Name(), func(t *testing.T) {
			dir := t.TempDir()
			setTestBaseDir(t, dir)
			t.Setenv("TD_SESSION_ID", "ingress-json-environment-agent")
			database, err := db.Initialize(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = database.Close() }()
			issue := &models.Issue{Title: "JSON environment ingress"}
			if err := database.CreateIssue(issue); err != nil {
				t.Fatal(err)
			}
			setJSONFlag(t, true)
			var runErr error
			stdout, stderr := captureStdoutStderr(t, func() {
				runErr = command.RunE(command, []string{issue.ID, `["PASSWORD=\"hunter22\""]`})
			})
			if runErr != nil || strings.Contains(stdout+stderr, "hunter22") || !strings.Contains(stderr, "warning: scrubbed") {
				t.Fatal("JSON environment dump reached command output")
			}
			var copies int
			if err := database.Conn().QueryRow(`SELECT count(*) FROM action_log WHERE instr(new_data, 'hunter22') > 0 OR instr(previous_data, 'hunter22') > 0`).Scan(&copies); err != nil {
				t.Fatal(err)
			}
			if copies != 0 {
				t.Fatal("JSON environment dump reached persistent undo/action data")
			}
		})
	}
}

func TestDiagnosticHandoffFlagJSONEnvironment(t *testing.T) {
	dir := t.TempDir()
	setTestBaseDir(t, dir)
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	flag := handoffCmd.Flags().Lookup("done")
	value := flag.Value.(pflag.SliceValue)
	original := append([]string(nil), value.GetSlice()...)
	changed := flag.Changed
	if err := value.Replace([]string{`["PASSWORD=\"hunter22\""]`}); err != nil {
		t.Fatal(err)
	}
	flag.Changed = true
	t.Cleanup(func() {
		_ = value.Replace(original)
		flag.Changed = changed
	})
	event := buildCommandEvent(handoffCmd, nil)
	if !json.Valid([]byte(event.Flags["done"])) {
		t.Fatal("handoff array flags must preserve decoded values as JSON")
	}
	if err := db.LogCommandUsage(dir, event); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".todos", "command_usage.jsonl"))
	if err != nil || strings.Contains(string(data), "hunter22") || !strings.Contains(string(data), "[REDACTED:env]") {
		t.Fatal("actual handoff flag escaping hid credential from diagnostic scrubbing")
	}
}
