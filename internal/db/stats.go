package db

import (
	"database/sql"
	"strings"
	"time"

	"github.com/marcus/td/internal/models"
)

// GetStats returns database statistics
func (db *DB) GetStats() (map[string]int, error) {
	stats := make(map[string]int)

	// Total issues
	var total int
	_ = db.conn.QueryRow(`SELECT COUNT(*) FROM issues WHERE deleted_at IS NULL`).Scan(&total)
	stats["total"] = total

	// By status
	rows, err := db.conn.Query(`SELECT status, COUNT(*) FROM issues WHERE deleted_at IS NULL GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		stats[status] = count
	}

	// By type
	rows, err = db.conn.Query(`SELECT type, COUNT(*) FROM issues WHERE deleted_at IS NULL GROUP BY type`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var typ string
		var count int
		if err := rows.Scan(&typ, &count); err != nil {
			return nil, err
		}
		stats["type_"+typ] = count
	}

	return stats, nil
}

// GetExtendedStats returns detailed statistics for dashboard/stats displays
func (db *DB) GetExtendedStats() (*models.ExtendedStats, error) {
	stats := &models.ExtendedStats{
		ByStatus:   make(map[models.Status]int),
		ByType:     make(map[models.Type]int),
		ByPriority: make(map[models.Priority]int),
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	tomorrow := today.AddDate(0, 0, 1)
	weekAgo := now.AddDate(0, 0, -7)

	// Consolidate scalar counts into single query
	err := db.conn.QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(points), 0),
			SUM(CASE WHEN created_at >= ? AND created_at < ? THEN 1 ELSE 0 END),
			SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END),
			(SELECT COUNT(*) FROM logs),
			(SELECT COUNT(*) FROM handoffs)
		FROM issues WHERE deleted_at IS NULL
	`, today, tomorrow, weekAgo).Scan(
		&stats.Total, &stats.TotalPoints, &stats.CreatedToday, &stats.CreatedThisWeek,
		&stats.TotalLogs, &stats.TotalHandoffs,
	)
	if err != nil {
		return nil, err
	}

	// Consolidate GROUP BY queries using UNION ALL
	rows, err := db.conn.Query(`
		SELECT 'status' as category, status as value, COUNT(*) as cnt FROM issues WHERE deleted_at IS NULL GROUP BY status
		UNION ALL
		SELECT 'type' as category, type as value, COUNT(*) as cnt FROM issues WHERE deleted_at IS NULL GROUP BY type
		UNION ALL
		SELECT 'priority' as category, priority as value, COUNT(*) as cnt FROM issues WHERE deleted_at IS NULL GROUP BY priority
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var category, value string
		var count int
		if err := rows.Scan(&category, &value, &count); err != nil {
			return nil, err
		}
		switch category {
		case "status":
			stats.ByStatus[models.Status(value)] = count
		case "type":
			stats.ByType[models.Type(value)] = count
		case "priority":
			stats.ByPriority[models.Priority(value)] = count
		}
	}

	// Oldest open issue
	var oldestIssue models.Issue
	// NullString for every TEXT DEFAULT '' column — see internal/db/issues.go GetIssue.
	var description, labels sql.NullString
	var pointsNull1 sql.NullInt64
	var closedAt, deletedAt, reviewedAt sql.NullTime
	var parentID1, acceptance1, sprint1 sql.NullString
	var implSession1, creatorSession1, reviewerSession1 sql.NullString
	var reviewRequestedBy1, closedBy1 sql.NullString
	var createdBranch1 sql.NullString
	var deferUntil1, dueDate1 sql.NullString
	err = db.conn.QueryRow(`
		SELECT id, title, description, status, type, priority, points, labels, parent_id, acceptance, sprint,
		       implementer_session, creator_session, reviewer_session, review_requested_by_session, closed_by_session,
		       created_at, updated_at, reviewed_at, closed_at, deleted_at, minor, created_branch,
		       defer_until, due_date, defer_count
		FROM issues WHERE status = ? AND deleted_at IS NULL ORDER BY created_at ASC LIMIT 1
	`, models.StatusOpen).Scan(
		&oldestIssue.ID, &oldestIssue.Title, &description, &oldestIssue.Status, &oldestIssue.Type,
		&oldestIssue.Priority, &pointsNull1, &labels, &parentID1, &acceptance1, &sprint1,
		&implSession1, &creatorSession1, &reviewerSession1, &reviewRequestedBy1, &closedBy1,
		&oldestIssue.CreatedAt, &oldestIssue.UpdatedAt,
		&reviewedAt, &closedAt, &deletedAt, &oldestIssue.Minor, &createdBranch1,
		&deferUntil1, &dueDate1, &oldestIssue.DeferCount,
	)
	if err == nil {
		if pointsNull1.Valid {
			oldestIssue.Points = int(pointsNull1.Int64)
		}
		oldestIssue.Description = description.String
		if labels.Valid && labels.String != "" {
			oldestIssue.Labels = strings.Split(labels.String, ",")
		}
		if reviewedAt.Valid {
			oldestIssue.ReviewedAt = &reviewedAt.Time
		}
		if closedAt.Valid {
			oldestIssue.ClosedAt = &closedAt.Time
		}
		if deletedAt.Valid {
			oldestIssue.DeletedAt = &deletedAt.Time
		}
		oldestIssue.ParentID = parentID1.String
		oldestIssue.Acceptance = acceptance1.String
		oldestIssue.Sprint = sprint1.String
		oldestIssue.ImplementerSession = implSession1.String
		oldestIssue.CreatorSession = creatorSession1.String
		oldestIssue.ReviewerSession = reviewerSession1.String
		oldestIssue.ReviewRequestedBySession = reviewRequestedBy1.String
		oldestIssue.ClosedBySession = closedBy1.String
		oldestIssue.CreatedBranch = createdBranch1.String
		if deferUntil1.Valid {
			oldestIssue.DeferUntil = &deferUntil1.String
		}
		if dueDate1.Valid {
			oldestIssue.DueDate = &dueDate1.String
		}
		stats.OldestOpen = &oldestIssue
	}

	// Newest task (created most recently)
	var newestIssue models.Issue
	description = sql.NullString{}
	labels = sql.NullString{}
	closedAt = sql.NullTime{}
	deletedAt = sql.NullTime{}
	reviewedAt = sql.NullTime{}
	var parentID2, acceptance2, sprint2 sql.NullString
	var pointsNull2 sql.NullInt64
	var implSession2, creatorSession2, reviewerSession2 sql.NullString
	var reviewRequestedBy2, closedBy2 sql.NullString
	var createdBranch2 sql.NullString
	var deferUntil2, dueDate2 sql.NullString
	err = db.conn.QueryRow(`
		SELECT id, title, description, status, type, priority, points, labels, parent_id, acceptance, sprint,
		       implementer_session, creator_session, reviewer_session, review_requested_by_session, closed_by_session,
		       created_at, updated_at, reviewed_at, closed_at, deleted_at, minor, created_branch,
		       defer_until, due_date, defer_count
		FROM issues WHERE deleted_at IS NULL ORDER BY created_at DESC LIMIT 1
	`).Scan(
		&newestIssue.ID, &newestIssue.Title, &description, &newestIssue.Status, &newestIssue.Type,
		&newestIssue.Priority, &pointsNull2, &labels, &parentID2, &acceptance2, &sprint2,
		&implSession2, &creatorSession2, &reviewerSession2, &reviewRequestedBy2, &closedBy2,
		&newestIssue.CreatedAt, &newestIssue.UpdatedAt,
		&reviewedAt, &closedAt, &deletedAt, &newestIssue.Minor, &createdBranch2,
		&deferUntil2, &dueDate2, &newestIssue.DeferCount,
	)
	if err == nil {
		if pointsNull2.Valid {
			newestIssue.Points = int(pointsNull2.Int64)
		}
		newestIssue.Description = description.String
		if labels.Valid && labels.String != "" {
			newestIssue.Labels = strings.Split(labels.String, ",")
		}
		if reviewedAt.Valid {
			newestIssue.ReviewedAt = &reviewedAt.Time
		}
		if closedAt.Valid {
			newestIssue.ClosedAt = &closedAt.Time
		}
		if deletedAt.Valid {
			newestIssue.DeletedAt = &deletedAt.Time
		}
		newestIssue.ParentID = parentID2.String
		newestIssue.Acceptance = acceptance2.String
		newestIssue.Sprint = sprint2.String
		newestIssue.ImplementerSession = implSession2.String
		newestIssue.CreatorSession = creatorSession2.String
		newestIssue.ReviewerSession = reviewerSession2.String
		newestIssue.ReviewRequestedBySession = reviewRequestedBy2.String
		newestIssue.ClosedBySession = closedBy2.String
		newestIssue.CreatedBranch = createdBranch2.String
		if deferUntil2.Valid {
			newestIssue.DeferUntil = &deferUntil2.String
		}
		if dueDate2.Valid {
			newestIssue.DueDate = &dueDate2.String
		}
		stats.NewestTask = &newestIssue
	}

	// Last closed issue
	var closedIssue models.Issue
	description = sql.NullString{}
	labels = sql.NullString{}
	closedAt = sql.NullTime{}
	deletedAt = sql.NullTime{}
	reviewedAt = sql.NullTime{}
	var parentID3, acceptance3, sprint3 sql.NullString
	var pointsNull3 sql.NullInt64
	var implSession3, creatorSession3, reviewerSession3 sql.NullString
	var reviewRequestedBy3, closedBy3 sql.NullString
	var createdBranch3 sql.NullString
	var deferUntil3, dueDate3 sql.NullString
	err = db.conn.QueryRow(`
		SELECT id, title, description, status, type, priority, points, labels, parent_id, acceptance, sprint,
		       implementer_session, creator_session, reviewer_session, review_requested_by_session, closed_by_session,
		       created_at, updated_at, reviewed_at, closed_at, deleted_at, minor, created_branch,
		       defer_until, due_date, defer_count
		FROM issues WHERE status = ? AND closed_at IS NOT NULL AND deleted_at IS NULL
		ORDER BY closed_at DESC LIMIT 1
	`, models.StatusClosed).Scan(
		&closedIssue.ID, &closedIssue.Title, &description, &closedIssue.Status, &closedIssue.Type,
		&closedIssue.Priority, &pointsNull3, &labels, &parentID3, &acceptance3, &sprint3,
		&implSession3, &creatorSession3, &reviewerSession3, &reviewRequestedBy3, &closedBy3,
		&closedIssue.CreatedAt, &closedIssue.UpdatedAt,
		&reviewedAt, &closedAt, &deletedAt, &closedIssue.Minor, &createdBranch3,
		&deferUntil3, &dueDate3, &closedIssue.DeferCount,
	)
	if err == nil {
		if pointsNull3.Valid {
			closedIssue.Points = int(pointsNull3.Int64)
		}
		closedIssue.Description = description.String
		if labels.Valid && labels.String != "" {
			closedIssue.Labels = strings.Split(labels.String, ",")
		}
		if reviewedAt.Valid {
			closedIssue.ReviewedAt = &reviewedAt.Time
		}
		if closedAt.Valid {
			closedIssue.ClosedAt = &closedAt.Time
		}
		if deletedAt.Valid {
			closedIssue.DeletedAt = &deletedAt.Time
		}
		closedIssue.ParentID = parentID3.String
		closedIssue.Acceptance = acceptance3.String
		closedIssue.Sprint = sprint3.String
		closedIssue.ImplementerSession = implSession3.String
		closedIssue.CreatorSession = creatorSession3.String
		closedIssue.ReviewerSession = reviewerSession3.String
		closedIssue.ReviewRequestedBySession = reviewRequestedBy3.String
		closedIssue.ClosedBySession = closedBy3.String
		closedIssue.CreatedBranch = createdBranch3.String
		if deferUntil3.Valid {
			closedIssue.DeferUntil = &deferUntil3.String
		}
		if dueDate3.Valid {
			closedIssue.DueDate = &dueDate3.String
		}
		stats.LastClosed = &closedIssue
	}

	// Derived stats
	if stats.Total > 0 {
		stats.AvgPointsPerTask = float64(stats.TotalPoints) / float64(stats.Total)
		closedCount := stats.ByStatus[models.StatusClosed]
		stats.CompletionRate = float64(closedCount) / float64(stats.Total)
	}

	// Most active session (by log count)
	var mostActiveSession string
	err = db.conn.QueryRow(`
		SELECT session_id FROM logs WHERE session_id != ''
		GROUP BY session_id ORDER BY COUNT(*) DESC LIMIT 1
	`).Scan(&mostActiveSession)
	if err == nil {
		stats.MostActiveSession = mostActiveSession
	}

	return stats, nil
}

// GetChangeToken returns the MAX(rowid) from action_log as a string.
// This serves as a lightweight change-detection token for the HTTP API:
// clients compare consecutive tokens to know whether any mutation has occurred.
func (db *DB) GetChangeToken() (string, error) {
	var token string
	err := db.conn.QueryRow(`SELECT CAST(COALESCE(MAX(rowid), 0) AS TEXT) FROM action_log`).Scan(&token)
	if err != nil {
		return "0", err
	}
	return token, nil
}
