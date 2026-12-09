package db

import (
	"testing"

	"github.com/marcus/td/internal/models"
)

func TestRejectIssueRollsBackWhenReasonCannotBeLogged(t *testing.T) {
	database, err := Initialize(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	issue := &models.Issue{Title: "Reject atomically", Status: models.StatusInReview}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	reviewID, err := database.CreateIssueReview(NewReview{IssueID: issue.ID, ReviewerSession: "ses-reviewer", Decision: "approved"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Conn().Exec(`CREATE TRIGGER fail_reason_event BEFORE INSERT ON action_log WHEN NEW.entity_type='logs' BEGIN SELECT RAISE(ABORT,'injected log failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := database.RejectIssue(issue, "ses-rejector", "fix validation"); err == nil {
		t.Fatal("rejection succeeded without reason sync event")
	}
	got, _ := database.GetIssue(issue.ID)
	if got.Status != models.StatusInReview {
		t.Fatal("failed rejection changed status")
	}
	logs, _ := database.GetLogs(issue.ID, 0)
	if len(logs) != 0 {
		t.Fatal("failed rejection left a reason log")
	}
	active, err := database.GetActiveApprovalReview(issue.ID)
	if err != nil || active == nil || active.ID != reviewID {
		t.Fatal("failed rejection invalidated approval")
	}
	if _, err := database.Conn().Exec(`DROP TRIGGER fail_reason_event`); err != nil {
		t.Fatal(err)
	}
	if err := database.RejectIssue(issue, "ses-rejector", "fix validation"); err != nil {
		t.Fatal(err)
	}
	got, _ = database.GetIssue(issue.ID)
	logs, _ = database.GetLogs(issue.ID, 0)
	if got.Status != models.StatusOpen || len(logs) != 1 || logs[0].Message != "Rejected: fix validation" {
		t.Fatalf("retry failed: issue=%+v logs=%+v", got, logs)
	}
}
