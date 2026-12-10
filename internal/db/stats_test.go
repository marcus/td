package db

import (
	"testing"
	"time"

	"github.com/marcus/td/internal/models"
)

func TestGetExtendedStatsHandlesNullPoints(t *testing.T) {
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	openIssue := &models.Issue{
		Title:    "Oldest open with null points",
		Status:   models.StatusOpen,
		Type:     models.TypeTask,
		Priority: models.PriorityP2,
	}
	if err := database.CreateIssue(openIssue); err != nil {
		t.Fatalf("CreateIssue open failed: %v", err)
	}

	closedAt := time.Now().UTC().Add(-time.Minute)
	closedIssue := &models.Issue{
		Title:    "Last closed with null points",
		Status:   models.StatusClosed,
		Type:     models.TypeBug,
		Priority: models.PriorityP1,
		ClosedAt: &closedAt,
	}
	if err := database.CreateIssue(closedIssue); err != nil {
		t.Fatalf("CreateIssue closed failed: %v", err)
	}

	newestIssue := &models.Issue{
		Title:    "Newest with null points",
		Status:   models.StatusInProgress,
		Type:     models.TypeFeature,
		Priority: models.PriorityP2,
	}
	if err := database.CreateIssue(newestIssue); err != nil {
		t.Fatalf("CreateIssue newest failed: %v", err)
	}

	// Simulate pre-fix synced rows with NULL points and explicit timestamps so
	// OldestOpen, NewestTask, and LastClosed each target a distinct NULL-points row.
	t1 := time.Now().UTC().Add(-3 * time.Hour)
	t2 := time.Now().UTC().Add(-2 * time.Hour)
	t3 := time.Now().UTC().Add(-1 * time.Hour)
	if _, err := database.Conn().Exec(`UPDATE issues SET points = NULL, created_at = ? WHERE id = ?`, t1, openIssue.ID); err != nil {
		t.Fatalf("null points open: %v", err)
	}
	if _, err := database.Conn().Exec(`UPDATE issues SET points = NULL, created_at = ?, closed_at = ? WHERE id = ?`, t2, t2, closedIssue.ID); err != nil {
		t.Fatalf("null points closed: %v", err)
	}
	if _, err := database.Conn().Exec(`UPDATE issues SET points = NULL, created_at = ? WHERE id = ?`, t3, newestIssue.ID); err != nil {
		t.Fatalf("null points newest: %v", err)
	}

	stats, err := database.GetExtendedStats()
	if err != nil {
		t.Fatalf("GetExtendedStats failed: %v", err)
	}
	if stats.OldestOpen == nil || stats.OldestOpen.ID != openIssue.ID || stats.OldestOpen.Points != 0 {
		t.Fatalf("OldestOpen = %+v, want ID=%s Points=0", stats.OldestOpen, openIssue.ID)
	}
	if stats.NewestTask == nil || stats.NewestTask.ID != newestIssue.ID || stats.NewestTask.Points != 0 {
		t.Fatalf("NewestTask = %+v, want ID=%s Points=0", stats.NewestTask, newestIssue.ID)
	}
	if stats.LastClosed == nil || stats.LastClosed.ID != closedIssue.ID || stats.LastClosed.Points != 0 {
		t.Fatalf("LastClosed = %+v, want ID=%s Points=0", stats.LastClosed, closedIssue.ID)
	}
}
