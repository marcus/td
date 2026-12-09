package sync

import (
	"encoding/json"
	"strings"
	"testing"

	tddb "github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/events"
	"github.com/marcus/td/internal/models"
)

func TestRedactionConvergesAndLateCreateCannotResurrect(t *testing.T) {
	const secret = "ghp_0123456789abcdefghijklmnopqrstuv012345"
	a, err := tddb.Initialize(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	issue := &models.Issue{Title: "sync redaction"}
	if err := a.CreateIssueLogged(issue, "ses_a"); err != nil {
		t.Fatal(err)
	}
	log := &models.Log{IssueID: issue.ID, SessionID: "ses_a", Message: secret, Type: models.LogTypeProgress}
	if err := a.AddLog(log); err != nil {
		t.Fatal(err)
	}
	tx, err := a.Conn().Begin()
	if err != nil {
		t.Fatal(err)
	}
	original, err := GetPendingEvents(tx, "device_a", "ses_a")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for i := range original {
		original[i].ServerSeq = int64(i + 1)
	}
	apply := func(database *tddb.DB, batch []Event) {
		t.Helper()
		tx, err := database.Conn().Begin()
		if err != nil {
			t.Fatal(err)
		}
		result, err := ApplyRemoteEvents(tx, batch, "device_b", events.IsValidEntityType, &farPast)
		if err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if len(result.Failed) > 0 {
			_ = tx.Rollback()
			t.Fatalf("remote apply failed: %v", result.Failed[0].Error)
		}
		if len(result.Conflicts) > 0 {
			_ = tx.Rollback()
			t.Fatal("redaction or replay created a conflict copy")
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := tddb.Initialize(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	apply(b, original)
	old, err := b.GetLogByID(log.ID)
	if err != nil || old == nil || old.Message != secret {
		t.Fatal("test must start with an exposed peer")
	}
	raw, _ := json.Marshal(log)
	if err := b.LogAction(&models.ActionLog{SessionID: "ses_b", ActionType: models.ActionCreate, EntityType: "logs", EntityID: log.ID, PreviousData: string(raw), NewData: string(raw)}); err != nil {
		t.Fatal(err)
	}
	req, _ := tddb.RedactRequest(log.ID, "", "rotated")
	if _, err := a.Redact(req, "ses_a", false, ""); err != nil {
		t.Fatal(err)
	}
	tx, err = a.Conn().Begin()
	if err != nil {
		t.Fatal(err)
	}
	pending, err := GetPendingEvents(tx, "device_a", "ses_a")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var redaction Event
	for _, ev := range pending {
		if strings.Contains(string(ev.Payload), secret) {
			t.Fatal("pending events still expose secret")
		}
		if ev.ActionType == "redact" {
			redaction = ev
		}
	}
	if redaction.ActionType == "" {
		t.Fatal("redaction did not queue convergent event")
	}
	redaction.ServerSeq = int64(len(original) + 1)
	apply(b, []Event{redaction, redaction})
	got, err := b.GetLogByID(log.ID)
	if err != nil || got.Message != req.Marker {
		t.Fatal("peer did not converge")
	}
	var undoCopy string
	if err := b.Conn().QueryRow(`SELECT previous_data||new_data FROM action_log WHERE entity_id=?`, log.ID).Scan(&undoCopy); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(undoCopy, secret) {
		t.Fatal("peer undo copy retained secret")
	}
	// Replay both payloads and previous_data after the redaction. No conflict may
	// record the original value, even when the local row has a recent timestamp.
	for _, ev := range original {
		if ev.EntityType == "logs" {
			apply(b, []Event{ev})
		}
	}
	got, err = b.GetLogByID(log.ID)
	if err != nil || got.Message != req.Marker {
		t.Fatal("replay resurrected secret")
	}
	late, err := tddb.Initialize(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = late.Close() }()
	apply(late, []Event{redaction}) // No issue or log exists yet.
	apply(late, original)
	got, err = late.GetLogByID(log.ID)
	if err != nil || got == nil || got.Message != req.Marker {
		t.Fatal("late create resurrected secret")
	}
}

func TestRedactionClearsSameBatchDiagnostics(t *testing.T) {
	const secret = "ghp_0123456789abcdefghijklmnopqrstuv012345"
	for _, mode := range []string{"conflict", "skipped", "failed"} {
		t.Run(mode, func(t *testing.T) {
			database, err := tddb.Initialize(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = database.Close() }()
			issue := &models.Issue{Title: "batch diagnostics"}
			if err := database.CreateIssue(issue); err != nil {
				t.Fatal(err)
			}
			log := &models.Log{IssueID: issue.ID, SessionID: "ses_local", Message: "safe local message", Type: models.LogTypeProgress}
			if err := database.AddLog(log); err != nil {
				t.Fatal(err)
			}
			id := log.ID
			table := "logs"
			fields := map[string]any{"id": id, "issue_id": issue.ID, "session_id": "ses_remote", "message": secret, "type": "progress", "timestamp": "2026-12-01T00:00:00Z"}
			if mode == "skipped" {
				id = "cm-orphan"
				table = "comments"
				fields = map[string]any{"id": id, "issue_id": "td-absent", "session_id": "ses_remote", "text": secret, "created_at": "2026-12-01T00:00:00Z"}
			}
			if mode == "failed" {
				id = "lg-failed"
				fields["id"] = id
				fields["session_id"] = nil
			}
			payload, _ := json.Marshal(map[string]any{"new_data": fields})
			req, _ := tddb.RedactRequest(id, "", "rotated")
			mask, _ := json.Marshal(map[string]any{"new_data": req})
			tx, err := database.Conn().Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			result, err := ApplyRemoteEvents(tx, []Event{
				{ActionType: "create", EntityType: table, EntityID: id, DeviceID: "other", ServerSeq: 1, Payload: payload},
				{ActionType: "redact", EntityType: table, EntityID: id, DeviceID: "other", ServerSeq: 2, Payload: mask},
			}, "local", events.IsValidEntityType, &farPast)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Conflicts) != 0 || result.Overwrites != 0 {
				t.Fatal("same-batch conflict retained redacted content")
			}
			if mode == "skipped" && len(result.Skipped) != 1 {
				t.Fatal("fixture did not create skipped payload")
			}
			if mode == "failed" && len(result.Failed) != 1 {
				t.Fatal("fixture did not create failed payload")
			}
			for _, f := range result.Failed {
				if strings.Contains(string(f.Payload)+f.Error.Error(), secret) {
					t.Fatal("failed diagnostic retained plaintext")
				}
			}
			for _, s := range result.Skipped {
				if strings.Contains(string(s.Payload)+s.Detail, secret) {
					t.Fatal("skipped diagnostic retained plaintext")
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
