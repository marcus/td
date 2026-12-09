package db

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/marcus/td/internal/models"
)

// RejectIssue returns reviewed work to unclaimed open work. The rejection,
// invalidation of an existing approval, reason, and sync events commit together.
// CLI and monitor callers share this operation.
func (db *DB) RejectIssue(issue *models.Issue, sessionID, reason string) error {
	return db.withWriteLock(func() error {
		return db.withReviewSyncTxLocked(func(tx *sql.Tx) error {
			previous, err := db.scanIssueRowFrom(tx, issue.ID)
			if err != nil {
				return err
			}
			if previous.DeletedAt != nil {
				return ErrIssueChanged
			}
			if previous.Status != models.StatusInReview {
				return &StaleIssueStatusError{IssueID: issue.ID, Expected: models.StatusInReview, Actual: previous.Status}
			}
			if !issue.UpdatedAt.IsZero() && !issue.UpdatedAt.Equal(previous.UpdatedAt) {
				return &StaleIssueUpdateError{IssueID: issue.ID, Loaded: issue.UpdatedAt, Current: previous.UpdatedAt}
			}
			rejected := *previous
			rejected.Status = models.StatusOpen
			rejected.ImplementerSession = ""
			rejected.ReviewerSession = ""
			rejected.ReviewedAt = nil
			rejected.ReviewRequestedBySession = ""
			if err := db.updateIssueAndLogFromPreviousStore(tx, &rejected, previous, sessionID, models.ActionReject); err != nil {
				return err
			}
			logID, err := generateLogID()
			if err != nil {
				return fmt.Errorf("generate log ID: %w", err)
			}
			message := "Rejected"
			if reason != "" {
				message += ": " + reason
			}
			if err := insertLogRowWithSyncEvent(tx, &models.Log{ID: logID, IssueID: issue.ID, SessionID: sessionID, Message: message, Type: models.LogTypeProgress, Timestamp: time.Now()}); err != nil {
				return err
			}
			return nil
		})
	})
}
