package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/workdir"
)

// CreateWorkSession creates a new work session
func (db *DB) CreateWorkSession(ws *models.WorkSession) error {
	return db.withWriteLock(func() error {
		id, err := generateWSID()
		if err != nil {
			return err
		}
		ws.ID = id
		ws.StartedAt = time.Now()
		if err := db.populateWorkSessionWorktree(ws); err != nil {
			return err
		}

		_, err = db.conn.Exec(`
			INSERT INTO work_sessions
				(id, name, session_id, worktree_id, worktree_root, repo_root, started_at, start_sha)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, ws.ID, ws.Name, ws.SessionID, ws.WorktreeID, ws.WorktreeRoot, ws.RepoRoot, ws.StartedAt, ws.StartSHA)
		if err != nil {
			return err
		}

		actionID, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate action ID: %w", err)
		}
		newData, _ := json.Marshal(map[string]interface{}{
			"id": ws.ID, "name": ws.Name, "session_id": ws.SessionID,
			"started_at": ws.StartedAt, "start_sha": ws.StartSHA,
		})
		actionTS := actionLogTimestampNow()
		_, err = db.conn.Exec(`INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			actionID, ws.SessionID, "create", "work_sessions", ws.ID, "", string(newData), actionTS)
		if err != nil {
			return fmt.Errorf("log action: %w", err)
		}

		return nil
	})
}

// GetWorkSession retrieves a work session
func (db *DB) GetWorkSession(id string) (*models.WorkSession, error) {
	var ws models.WorkSession
	var endedAt sql.NullTime

	err := db.conn.QueryRow(`
		SELECT id, name, session_id, worktree_id, worktree_root, repo_root, started_at, ended_at, start_sha, end_sha
		FROM work_sessions WHERE id = ?
	`, id).Scan(&ws.ID, &ws.Name, &ws.SessionID, &ws.WorktreeID, &ws.WorktreeRoot, &ws.RepoRoot,
		&ws.StartedAt, &endedAt, &ws.StartSHA, &ws.EndSHA)

	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("work session not found: %s", id)
	}
	if err != nil {
		return nil, err
	}

	if endedAt.Valid {
		ws.EndedAt = &endedAt.Time
	}

	return &ws, nil
}

// UpdateWorkSession updates a work session
func (db *DB) UpdateWorkSession(ws *models.WorkSession) error {
	return db.withWriteLock(func() error {
		_, err := db.conn.Exec(`
			UPDATE work_sessions SET name = ?, ended_at = ?, end_sha = ?
			WHERE id = ?
		`, ws.Name, ws.EndedAt, ws.EndSHA, ws.ID)
		if err != nil {
			return err
		}

		actionID, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate action ID: %w", err)
		}
		newData, _ := json.Marshal(map[string]interface{}{
			"id": ws.ID, "name": ws.Name, "session_id": ws.SessionID,
			"started_at": ws.StartedAt, "ended_at": ws.EndedAt,
			"start_sha": ws.StartSHA, "end_sha": ws.EndSHA,
		})
		actionTS := actionLogTimestampNow()
		_, err = db.conn.Exec(`INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			actionID, ws.SessionID, "update", "work_sessions", ws.ID, "", string(newData), actionTS)
		if err != nil {
			return fmt.Errorf("log action: %w", err)
		}

		return nil
	})
}

// TagIssueToWorkSession links an issue to a work session
func (db *DB) TagIssueToWorkSession(wsID, issueID, sessionID string) error {
	// Normalize before computing the deterministic WsiID and writing the
	// work_session_issues.issue_id FK. Must match UntagIssueFromWorkSession so
	// tag/untag resolve to the same row id.
	issueID = NormalizeIssueID(issueID)
	err := db.withWriteLock(func() error {
		id := WsiID(wsID, issueID)
		now := time.Now()
		_, err := db.conn.Exec(`
			INSERT OR IGNORE INTO work_session_issues (id, work_session_id, issue_id, tagged_at)
			VALUES (?, ?, ?, ?)
		`, id, wsID, issueID, now)
		if err != nil {
			return err
		}

		actionID, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate action ID: %w", err)
		}
		newData, _ := json.Marshal(map[string]interface{}{
			"id": id, "work_session_id": wsID, "issue_id": issueID, "tagged_at": now,
		})
		actionTS := formatActionLogTimestamp(now)
		_, err = db.conn.Exec(`INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			actionID, sessionID, string(models.ActionWorkSessionTag), "work_session_issues", id, "", string(newData), actionTS)
		if err != nil {
			return fmt.Errorf("log action: %w", err)
		}

		return nil
	})
	if err == nil {
		// WorkSessionTagsChanged invalidation. Best-effort.
		db.supersedeApprovalIfLinked(issueID, sessionID)
	}
	return err
}

// UntagIssueFromWorkSession removes an issue from a work session
func (db *DB) UntagIssueFromWorkSession(wsID, issueID, sessionID string) error {
	// Normalize to match TagIssueToWorkSession's deterministic WsiID.
	issueID = NormalizeIssueID(issueID)
	err := db.withWriteLock(func() error {
		id := WsiID(wsID, issueID)
		_, err := db.conn.Exec(`DELETE FROM work_session_issues WHERE id = ?`, id)
		if err != nil {
			return err
		}

		actionID, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate action ID: %w", err)
		}
		newData, _ := json.Marshal(map[string]interface{}{
			"id": id, "work_session_id": wsID, "issue_id": issueID,
		})
		actionTS := actionLogTimestampNow()
		_, err = db.conn.Exec(`INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			actionID, sessionID, string(models.ActionWorkSessionUntag), "work_session_issues", id, "", string(newData), actionTS)
		if err != nil {
			return fmt.Errorf("log action: %w", err)
		}

		return nil
	})
	if err == nil {
		// WorkSessionTagsChanged invalidation. Best-effort. The DELETE
		// is a no-op when the row doesn't exist, but supersede is also
		// a no-op when there's no active approval, so this is safe.
		db.supersedeApprovalIfLinked(issueID, sessionID)
	}
	return err
}

// GetWorkSessionIssues returns issues tagged to a work session
func (db *DB) GetWorkSessionIssues(wsID string) ([]string, error) {
	rows, err := db.conn.Query(`
		SELECT issue_id FROM work_session_issues WHERE work_session_id = ? ORDER BY tagged_at
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// FindOpenWorkSessions returns open (not ended) work sessions whose id or
// name equals ref, newest first. More than one result means the name is
// ambiguous.
func (db *DB) FindOpenWorkSessions(ref string) ([]models.WorkSession, error) {
	rows, err := db.conn.Query(`SELECT id FROM work_sessions
		WHERE ended_at IS NULL AND (id = ? OR name = ?) ORDER BY started_at DESC`, ref, ref)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]models.WorkSession, 0, len(ids))
	for _, id := range ids {
		ws, err := db.GetWorkSession(id)
		if err != nil {
			return nil, err
		}
		out = append(out, *ws)
	}
	return out, nil
}

// ListWorkSessions returns recent work sessions
func (db *DB) ListWorkSessions(limit int) ([]models.WorkSession, error) {
	query := `SELECT id, name, session_id, worktree_id, worktree_root, repo_root, started_at, ended_at, start_sha, end_sha
	          FROM work_sessions ORDER BY started_at DESC`
	args := []interface{}{}

	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var sessions []models.WorkSession
	for rows.Next() {
		var ws models.WorkSession
		var endedAt sql.NullTime

		if err := rows.Scan(&ws.ID, &ws.Name, &ws.SessionID, &ws.WorktreeID, &ws.WorktreeRoot, &ws.RepoRoot,
			&ws.StartedAt, &endedAt, &ws.StartSHA, &ws.EndSHA); err != nil {
			return nil, err
		}

		if endedAt.Valid {
			ws.EndedAt = &endedAt.Time
		}

		sessions = append(sessions, ws)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sessions, nil
}

func (db *DB) populateWorkSessionWorktree(ws *models.WorkSession) error {
	if ws.WorktreeID != "" || ws.WorktreeRoot != "" || ws.RepoRoot != "" {
		return nil
	}

	if ws.SessionID != "" {
		sess, err := db.GetSessionByID(ws.SessionID)
		if err != nil {
			return err
		}
		if sess != nil {
			ws.WorktreeID = sess.WorktreeID
			ws.WorktreeRoot = sess.WorktreeRoot
			ws.RepoRoot = sess.RepoRoot
		}
	}
	if ws.WorktreeID != "" || ws.WorktreeRoot != "" || ws.RepoRoot != "" {
		return nil
	}

	wt, err := workdir.CurrentWorktree()
	if err != nil {
		return err
	}
	ws.WorktreeID = wt.WorktreeID
	ws.WorktreeRoot = wt.WorktreeRoot
	ws.RepoRoot = wt.RepoRoot
	return nil
}
