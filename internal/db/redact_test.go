package db

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/redact"
)

const redactTestSecret = "ghp_0123456789abcdefghijklmnopqrstuv012345"

func TestRedactAllLocalCopies(t *testing.T) {
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "redact test", Description: redactTestSecret}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	log := &models.Log{IssueID: issue.ID, SessionID: "ses_test", Message: redactTestSecret, Type: models.LogTypeProgress}
	if err := database.AddLog(log); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"id": log.ID, "message": redactTestSecret})
	if _, err := database.conn.Exec(`UPDATE action_log SET previous_data=? WHERE entity_id=?`, string(raw), log.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.conn.Exec(`INSERT INTO sync_conflicts(entity_type,entity_id,server_seq,local_data,remote_data) VALUES('logs',?,1,?,?)`, log.ID, string(raw), string(raw)); err != nil {
		t.Fatal(err)
	}
	envelope, _ := json.Marshal(map[string]any{"new_data": json.RawMessage(raw), "previous_data": json.RawMessage(raw)})
	if _, err := database.conn.Exec(`INSERT INTO sync_skipped_events(server_seq,entity_type,entity_id,reason,payload) VALUES(1,'logs',?,'quarantined',?)`, log.ID, string(envelope)); err != nil {
		t.Fatal(err)
	}
	// Seed legacy sidecar copies directly, before ingress prevention existed.
	for _, name := range []string{"command_usage.jsonl", "agent_errors.jsonl"} {
		b, _ := json.Marshal(map[string]any{"flags": map[string]string{"message": redactTestSecret}, "args": []string{"log", log.ID, redactTestSecret}})
		if err := os.WriteFile(filepath.Join(dir, ".todos", name), append(b, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
	req, err := RedactRequest(log.ID, "", "credential rotation")
	if err != nil {
		t.Fatal(err)
	}
	dry, err := database.Redact(req, "ses_test", true, "")
	if err != nil {
		t.Fatal(err)
	}
	if dry.Bytes != len(redactTestSecret) || dry.Copies < 3 {
		t.Fatal("dry run missing copy metadata")
	}
	old, err := database.GetLogByID(log.ID)
	if err != nil || old.Message != redactTestSecret {
		t.Fatal("dry run changed target")
	}
	manifest := filepath.Join(dir, "rotation.json")
	if _, err := database.Redact(req, "ses_test", false, manifest); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`SELECT message FROM logs WHERE id=?`,
		`SELECT previous_data||new_data FROM action_log WHERE entity_id=?`,
		`SELECT local_data||remote_data FROM sync_conflicts WHERE entity_id=?`,
		`SELECT payload FROM sync_skipped_events WHERE entity_id=?`,
	} {
		rows, err := database.conn.Query(query, log.ID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(raw, redactTestSecret) {
				t.Fatal("secret survived database redaction")
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	for _, name := range []string{"command_usage.jsonl", "agent_errors.jsonl"} {
		b, err := os.ReadFile(filepath.Join(dir, ".todos", name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), redactTestSecret) || !json.Valid(b) {
			t.Fatal("sidecar not safely scrubbed")
		}
	}
	info, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal("manifest not private")
	}
	b, _ := os.ReadFile(manifest)
	if strings.Contains(string(b), redactTestSecret) {
		t.Fatal("manifest leaked credential")
	}
	var mode string
	if err := database.conn.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "truncate" {
		t.Fatal("journal mode changed")
	}
	// The issue deliberately still holds the same secret until redacted too.
	b, err = os.ReadFile(filepath.Join(dir, ".todos", "issues.db"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), redactTestSecret) {
		t.Fatal("expected unredacted issue secret to remain in database bytes prior to issue redaction")
	}
	issueReq, _ := RedactRequest(issue.ID, "", "rotation")
	if _, err := database.Redact(issueReq, "ses_test", false, ""); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(filepath.Join(dir, ".todos", "issues.db"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), redactTestSecret) {
		t.Fatal("secret bytes survived compaction")
	}
	findings, err := database.ScanRedactions(time.Time{}, "")
	if err != nil || len(findings) != 0 {
		t.Fatalf("post-redaction scan: count=%d err=%v", len(findings), err)
	}
}

func TestRedactHandoffStillReadableAndNonUndoable(t *testing.T) {
	database, err := Initialize(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "handoff"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	handoff := &models.Handoff{IssueID: issue.ID, SessionID: "ses_test", Done: []string{redactTestSecret}, Remaining: []string{"later"}, Decisions: []string{"one"}, Uncertain: []string{"two"}}
	if err := database.AddHandoff(handoff); err != nil {
		t.Fatal(err)
	}
	req, _ := RedactRequest(handoff.ID, "", "rotated")
	if _, err := database.Redact(req, "ses_test", false, ""); err != nil {
		t.Fatal(err)
	}
	h, err := database.GetLatestHandoff(issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Done) != 1 || h.Done[0] != req.Marker {
		t.Fatal("handoff no longer readable")
	}
	action, err := database.GetLastAction("ses_test")
	if err != nil {
		t.Fatal(err)
	}
	if action != nil && string(action.ActionType) == "redact" {
		t.Fatal("redaction is undoable")
	}
}

func TestRedactMissingAndLiveReader(t *testing.T) {
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	r, _ := RedactRequest("lg-00000000", "", "rotation")
	if _, err := database.Redact(r, "ses_test", false, ""); !errors.Is(err, ErrRedactNotFound) {
		t.Fatal("missing target not refused")
	}
	issue := &models.Issue{Title: "live reader"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	log := &models.Log{IssueID: issue.ID, SessionID: "ses_test", Message: redactTestSecret, Type: models.LogTypeProgress}
	if err := database.AddLog(log); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenSQLite(filepath.Join(dir, ".todos", "issues.db"), OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	tx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM logs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	r, _ = RedactRequest(log.ID, "", "rotation")
	go func() { _, err := database.Redact(r, "ses_test", false, ""); done <- err }()
	// The reader releases naturally; the writer waits instead of requiring a kill.
	time.Sleep(100 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("redaction did not resume after reader finished")
	}
}

func TestRedactCompactBusyIsActionable(t *testing.T) {
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	reader, err := OpenSQLite(filepath.Join(dir, ".todos", "issues.db"), OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	tx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM issues`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	// Exercise the real cleanup timeout and its resume hint while a live
	// reader holds the file. No external process or reader is terminated.
	started := time.Now()
	err = redact.Compact(database.conn)
	if err == nil || !strings.Contains(err.Error(), "redaction committed; VACUUM failed; retry cleanup") {
		t.Fatalf("missing committed-state cleanup hint: %v", err)
	}
	if time.Since(started) < 25*time.Second {
		t.Fatal("cleanup ignored 30-second busy timeout")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := redact.Compact(database.conn); err != nil {
		t.Fatal(err)
	}
}

func TestRedactSidecarRetryKeepsSourceAndMetadata(t *testing.T) {
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "retry", Description: "unrecognized-credential-value"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	usage := filepath.Join(dir, ".todos", "command_usage.jsonl")
	agent := filepath.Join(dir, ".todos", "agent_errors.jsonl")
	line := `{"cmd":"handoff","session":"ses_a","flags":{"done":"unrecognized-credential-value"}}` + "\n"
	if err := os.WriteFile(usage, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent, []byte("{broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	req, _ := RedactRequest(issue.ID, "", "rotation")
	if _, err := database.Redact(req, "ses_test", false, ""); err == nil || !strings.Contains(err.Error(), "database unchanged") {
		t.Fatal("expected actionable rollback after sidecar failure")
	}
	current, err := database.GetIssue(issue.ID)
	if err != nil || current.Description != "unrecognized-credential-value" {
		t.Fatal("lost retry source on cleanup failure")
	}
	if err := os.WriteFile(agent, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Redact(req, "ses_test", false, ""); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{usage, agent} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "unrecognized-credential-value") {
			t.Fatal("retry retained unrecognized credential")
		}
	}
	// A one-character field should be removed exactly from the diagnostic value
	// without replacing matching characters in command/session identifiers.
	issue2 := &models.Issue{Title: "short", Description: "a"}
	if err := database.CreateIssue(issue2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(usage, []byte(`{"cmd":"handoff","session":"ses_a","flags":{"done":"a","other":"bar"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	req, _ = RedactRequest(issue2.ID, "", "rotation")
	if _, err := database.Redact(req, "ses_test", false, ""); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(usage)
	var value struct {
		Command string            `json:"cmd"`
		Session string            `json:"session"`
		Flags   map[string]string `json:"flags"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	if value.Command != "handoff" || value.Session != "ses_a" || value.Flags["other"] != "bar" || value.Flags["done"] != req.Marker {
		t.Fatal("short-text redaction damaged diagnostic metadata")
	}
}
