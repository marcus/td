package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
)

func TestRedactCommandNoLeakDryRunJSONAndErrors(t *testing.T) {
	dir := t.TempDir()
	setTestBaseDir(t, dir)
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "redact command"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	log := &models.Log{IssueID: issue.ID, SessionID: "ses_test", Message: ingressTestSecret, Type: models.LogTypeProgress}
	if err := database.AddLog(log); err != nil {
		t.Fatal(err)
	}
	for _, jsonOut := range []bool{false, true} {
		for _, dry := range []bool{true, false} {
			t.Run("output", func(t *testing.T) {
				setJSONFlag(t, jsonOut)
				for name, value := range map[string]string{"reason": "credential rotated", "field": "", "manifest": "", "dry-run": map[bool]string{true: "true", false: "false"}[dry]} {
					f := redactCmd.Flags().Lookup(name)
					old := f.Value.String()
					if err := f.Value.Set(value); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = f.Value.Set(old) })
				}
				var out, errOut bytes.Buffer
				redactCmd.SetOut(&out)
				redactCmd.SetErr(&errOut)
				t.Cleanup(func() { redactCmd.SetOut(nil); redactCmd.SetErr(nil) })
				err := redactCmd.RunE(redactCmd, []string{log.ID})
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(out.String()+errOut.String(), ingressTestSecret) {
					t.Fatal("redaction output leaked content")
				}
				if jsonOut && !json.Valid(out.Bytes()) {
					t.Fatal("redaction JSON invalid")
				}
				if err := redactCmd.RunE(redactCmd, []string{"lg-00000000"}); !errors.Is(err, db.ErrRedactNotFound) {
					t.Fatal("missing entry not rejected")
				}
				if err := redactCmd.Flags().Set("field", ingressTestSecret); err != nil {
					t.Fatal(err)
				}
				err = redactCmd.RunE(redactCmd, []string{log.ID})
				if err == nil || strings.Contains(err.Error(), ingressTestSecret) {
					t.Fatal("invalid field error leaked content")
				}
			})
		}
	}
}

func TestRedactIssueUndoAndStaleWritesCannotRestoreSecret(t *testing.T) {
	database, err := db.Initialize(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "before", Description: ingressTestSecret}
	if err := database.CreateIssueLogged(issue, "ses_test"); err != nil {
		t.Fatal(err)
	}
	issue.Title = "after"
	if err := database.UpdateIssueLogged(issue, "ses_test", models.ActionUpdate); err != nil {
		t.Fatal(err)
	}
	stale, err := database.GetIssue(issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := db.RedactRequest(issue.ID, "", "rotated")
	if _, err := database.Redact(req, "ses_test", false, ""); err != nil {
		t.Fatal(err)
	}
	stale.Title = "stale writer"
	err = database.UpdateIssueLogged(stale, "ses_test", models.ActionUpdate)
	var conflict *db.StaleIssueUpdateError
	if !errors.As(err, &conflict) {
		t.Fatal("redaction failed to invalidate loaded issue snapshot")
	}
	action, err := database.GetLastAction("ses_test")
	if err != nil || action == nil {
		t.Fatal("undo fixture missing")
	}
	if err := performUndo(database, action, "ses_test"); err != nil {
		t.Fatal(err)
	}
	got, err := database.GetIssue(issue.ID)
	if err != nil || got.Description != req.Marker || got.Title != "before" {
		t.Fatal("undo restored removed description")
	}
	// The explicit unconditional writer and unlogged legacy writer also retain
	// the permanent mask, even when passed a stale in-memory object.
	stale.Description = ingressTestSecret
	if err := database.UpdateIssueLoggedUnconditional(stale, "ses_test", models.ActionUpdate); err != nil {
		t.Fatal(err)
	}
	stale.Description = ingressTestSecret
	if err := database.UpdateIssue(stale); err != nil {
		t.Fatal(err)
	}
	got, err = database.GetIssue(issue.ID)
	if err != nil || got.Description != req.Marker {
		t.Fatal("live writer restored secret")
	}
	var copies int
	if err := database.Conn().QueryRow(`SELECT count(*) FROM action_log WHERE instr(new_data,?)>0 OR instr(previous_data,?)>0`, ingressTestSecret, ingressTestSecret).Scan(&copies); err != nil || copies != 0 {
		t.Fatal("live writer retained undo secret")
	}
}
