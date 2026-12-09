package db

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/marcus/td/internal/models"
)

// ============================================================================
// Log Functions
// ============================================================================

// AddLog adds a log entry to an issue
func (db *DB) AddLog(log *models.Log) error {
	return db.withWriteLock(func() error {
		log.Timestamp = time.Now()

		id, err := generateLogID()
		if err != nil {
			return fmt.Errorf("generate ID: %w", err)
		}
		log.ID = id

		_, err = db.conn.Exec(`
			INSERT INTO logs (id, issue_id, session_id, work_session_id, message, type, timestamp)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, log.ID, log.IssueID, log.SessionID, log.WorkSessionID, log.Message, log.Type, log.Timestamp)
		if err != nil {
			return err
		}

		actionID, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate action ID: %w", err)
		}
		newData, _ := json.Marshal(map[string]interface{}{
			"id": log.ID, "issue_id": log.IssueID, "session_id": log.SessionID,
			"work_session_id": log.WorkSessionID, "message": log.Message,
			"type": log.Type, "timestamp": log.Timestamp,
		})
		actionTS := actionLogTimestampNow()
		_, err = db.conn.Exec(`INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			actionID, log.SessionID, "create", "logs", log.ID, "", string(newData), actionTS)
		if err != nil {
			return fmt.Errorf("log action: %w", err)
		}

		return nil
	})
}

// GetLogs retrieves logs for an issue, including work session logs
func (db *DB) GetLogs(issueID string, limit int) ([]models.Log, error) {
	issueID = NormalizeIssueID(issueID)
	// Get logs that are either:
	// 1. Directly assigned to this issue (issue_id = ?)
	// 2. Work session logs (issue_id = '') from sessions where this issue is tagged
	// COALESCE: a log row left with a NULL id by the Jan 2026 text-ID
	// migration would otherwise fail the scan and lose every log for the issue.
	query := `SELECT COALESCE(CAST(l.id AS TEXT), ''), l.issue_id, l.session_id, l.work_session_id, l.message, l.type, l.timestamp
	          FROM logs l
	          WHERE l.issue_id = ?
	          OR (l.issue_id = '' AND l.work_session_id IN (
	              SELECT work_session_id FROM work_session_issues WHERE issue_id = ?
	          ))
	          ORDER BY l.timestamp DESC`
	args := []interface{}{issueID, issueID}

	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var logs []models.Log
	for rows.Next() {
		var log models.Log
		err := rows.Scan(&log.ID, &log.IssueID, &log.SessionID, &log.WorkSessionID, &log.Message, &log.Type, &log.Timestamp)
		if err != nil {
			return nil, err
		}
		logs = append(logs, log)
	}

	// Reverse to get chronological order
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return logs, nil
}

// GetLogsByWorkSession retrieves logs for a specific work session
func (db *DB) GetLogsByWorkSession(wsID string) ([]models.Log, error) {
	query := `SELECT CAST(id AS TEXT), issue_id, session_id, work_session_id, message, type, timestamp
	          FROM logs WHERE work_session_id = ? ORDER BY timestamp`

	rows, err := db.conn.Query(query, wsID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var logs []models.Log
	for rows.Next() {
		var log models.Log
		err := rows.Scan(&log.ID, &log.IssueID, &log.SessionID, &log.WorkSessionID, &log.Message, &log.Type, &log.Timestamp)
		if err != nil {
			return nil, err
		}
		logs = append(logs, log)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return logs, nil
}

// GetRecentLogsAll returns recent logs across all issues
func (db *DB) GetRecentLogsAll(limit int) ([]models.Log, error) {
	query := `SELECT CAST(id AS TEXT), issue_id, session_id, work_session_id, message, type, timestamp
	          FROM logs ORDER BY timestamp DESC`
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

	var logs []models.Log
	for rows.Next() {
		var log models.Log
		err := rows.Scan(&log.ID, &log.IssueID, &log.SessionID, &log.WorkSessionID, &log.Message, &log.Type, &log.Timestamp)
		if err != nil {
			return nil, err
		}
		logs = append(logs, log)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return logs, nil
}

// GetLogByID retrieves a single log entry by ID
func (db *DB) GetLogByID(id string) (*models.Log, error) {
	var log models.Log
	err := db.conn.QueryRow(`
		SELECT CAST(id AS TEXT), issue_id, session_id, work_session_id, message, type, timestamp
		FROM logs WHERE id = ?
	`, id).Scan(&log.ID, &log.IssueID, &log.SessionID, &log.WorkSessionID, &log.Message, &log.Type, &log.Timestamp)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &log, nil
}

// GetActiveSessions returns distinct session IDs with activity since the given time
func (db *DB) GetActiveSessions(since time.Time) ([]string, error) {
	query := `SELECT session_id FROM logs
	          WHERE session_id != '' AND timestamp > ?
	          GROUP BY session_id
	          ORDER BY MAX(timestamp) DESC`

	rows, err := db.conn.Query(query, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var sessions []string
	for rows.Next() {
		var sessionID string
		if err := rows.Scan(&sessionID); err != nil {
			continue
		}
		if sessionID != "" {
			sessions = append(sessions, sessionID)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sessions, nil
}

// ============================================================================
// Handoff Functions
// ============================================================================

// AddHandoff adds a handoff entry and logs it to action_log for sync/undo.
func (db *DB) AddHandoff(handoff *models.Handoff) error {
	return db.withWriteLock(func() error {
		// Normalize issue_id to the canonical td- form before persisting.
		// The handoffs.issue_id FK references issues(id), whose PKs always
		// carry the prefix; a bare id (e.g. "abc123") would violate the FK
		// once foreign_keys=ON (migration 30).
		handoff.IssueID = NormalizeIssueID(handoff.IssueID)
		handoff.Timestamp = time.Now()

		doneJSON, _ := json.Marshal(handoff.Done)
		remainingJSON, _ := json.Marshal(handoff.Remaining)
		decisionsJSON, _ := json.Marshal(handoff.Decisions)
		uncertainJSON, _ := json.Marshal(handoff.Uncertain)

		id, err := generateHandoffID()
		if err != nil {
			return fmt.Errorf("generate ID: %w", err)
		}
		handoff.ID = id

		_, err = db.conn.Exec(`
			INSERT INTO handoffs (id, issue_id, session_id, done, remaining, decisions, uncertain, timestamp)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, handoff.ID, handoff.IssueID, handoff.SessionID, doneJSON, remainingJSON, decisionsJSON, uncertainJSON, handoff.Timestamp)
		if err != nil {
			return err
		}

		// Log to action_log for sync and undo support
		newData, _ := json.Marshal(map[string]any{
			"id":         handoff.ID,
			"issue_id":   handoff.IssueID,
			"session_id": handoff.SessionID,
			"done":       string(doneJSON),
			"remaining":  string(remainingJSON),
			"decisions":  string(decisionsJSON),
			"uncertain":  string(uncertainJSON),
			"timestamp":  handoff.Timestamp.Format(time.RFC3339),
		})
		actionID, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate action ID: %w", err)
		}
		actionTS := formatActionLogTimestamp(handoff.Timestamp)
		_, err = db.conn.Exec(`
			INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, new_data, timestamp, undone)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0)
		`, actionID, handoff.SessionID, models.ActionHandoff, "handoff", handoff.ID, string(newData), actionTS)
		if err != nil {
			return fmt.Errorf("log handoff action: %w", err)
		}

		return nil
	})
}

// decodeHandoffList decodes a handoff list column. Handoffs written between
// roughly Dec 2025 and Feb 2026 stored the JSON base64-encoded (a []byte
// round-trip), e.g. "W10=" for "[]"; those rows are decoded transparently.
func decodeHandoffList(raw string, dst *[]string) error {
	err := json.Unmarshal([]byte(raw), dst)
	if err == nil {
		return nil
	}
	if decoded, b64err := base64.StdEncoding.DecodeString(raw); b64err == nil {
		if json.Unmarshal(decoded, dst) == nil {
			return nil
		}
	}
	return err
}

// GetLatestHandoff retrieves the latest handoff for an issue. It orders exactly
// like GetHandoffs, so it always equals GetHandoffs(issueID)[0].
func (db *DB) GetLatestHandoff(issueID string) (*models.Handoff, error) {
	issueID = NormalizeIssueID(issueID)
	var handoff models.Handoff
	var doneJSON, remainingJSON, decisionsJSON, uncertainJSON string

	err := db.conn.QueryRow(`
		SELECT CAST(id AS TEXT), issue_id, session_id, done, remaining, decisions, uncertain, timestamp
		FROM handoffs WHERE issue_id = ? ORDER BY timestamp DESC, rowid DESC LIMIT 1
	`, issueID).Scan(
		&handoff.ID, &handoff.IssueID, &handoff.SessionID,
		&doneJSON, &remainingJSON, &decisionsJSON, &uncertainJSON, &handoff.Timestamp,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if err := decodeHandoffList(doneJSON, &handoff.Done); err != nil {
		return nil, fmt.Errorf("failed to unmarshal done: %w", err)
	}
	if err := decodeHandoffList(remainingJSON, &handoff.Remaining); err != nil {
		return nil, fmt.Errorf("failed to unmarshal remaining: %w", err)
	}
	if err := decodeHandoffList(decisionsJSON, &handoff.Decisions); err != nil {
		return nil, fmt.Errorf("failed to unmarshal decisions: %w", err)
	}
	if err := decodeHandoffList(uncertainJSON, &handoff.Uncertain); err != nil {
		return nil, fmt.Errorf("failed to unmarshal uncertain: %w", err)
	}

	return &handoff, nil
}

// GetHandoffs retrieves all handoffs for an issue, newest first. Handoffs
// written in the same instant fall back to insertion order (rowid), newest
// first. The issue ID is normalized, so "abc123" and "td-abc123" match.
func (db *DB) GetHandoffs(issueID string) ([]models.Handoff, error) {
	issueID = NormalizeIssueID(issueID)
	var handoffs []models.Handoff

	rows, err := db.conn.Query(`
		SELECT CAST(id AS TEXT), issue_id, session_id, done, remaining, decisions, uncertain, timestamp
		FROM handoffs WHERE issue_id = ? ORDER BY timestamp DESC, rowid DESC
	`, issueID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var h models.Handoff
		var doneJSON, remainingJSON, decisionsJSON, uncertainJSON string
		err := rows.Scan(&h.ID, &h.IssueID, &h.SessionID,
			&doneJSON, &remainingJSON, &decisionsJSON, &uncertainJSON, &h.Timestamp)
		if err != nil {
			return nil, fmt.Errorf("failed to scan handoff row: %w", err)
		}
		if err := decodeHandoffList(doneJSON, &h.Done); err != nil {
			return nil, fmt.Errorf("failed to unmarshal done: %w", err)
		}
		if err := decodeHandoffList(remainingJSON, &h.Remaining); err != nil {
			return nil, fmt.Errorf("failed to unmarshal remaining: %w", err)
		}
		if err := decodeHandoffList(decisionsJSON, &h.Decisions); err != nil {
			return nil, fmt.Errorf("failed to unmarshal decisions: %w", err)
		}
		if err := decodeHandoffList(uncertainJSON, &h.Uncertain); err != nil {
			return nil, fmt.Errorf("failed to unmarshal uncertain: %w", err)
		}
		handoffs = append(handoffs, h)
	}

	return handoffs, nil
}

// DeleteHandoff removes a handoff by ID (for undo support)
func (db *DB) DeleteHandoff(handoffID string) error {
	return db.withWriteLock(func() error {
		_, err := db.conn.Exec(`DELETE FROM handoffs WHERE id = ?`, handoffID)
		return err
	})
}

// GetRecentHandoffs retrieves recent handoffs across all issues
func (db *DB) GetRecentHandoffs(limit int, since time.Time) ([]models.Handoff, error) {
	var handoffs []models.Handoff

	rows, err := db.conn.Query(`
		SELECT CAST(id AS TEXT), issue_id, session_id, done, remaining, decisions, uncertain, timestamp
		FROM handoffs WHERE timestamp > ? ORDER BY timestamp DESC LIMIT ?
	`, since, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var h models.Handoff
		var doneJSON, remainingJSON, decisionsJSON, uncertainJSON string
		err := rows.Scan(&h.ID, &h.IssueID, &h.SessionID,
			&doneJSON, &remainingJSON, &decisionsJSON, &uncertainJSON, &h.Timestamp)
		if err != nil {
			return nil, fmt.Errorf("failed to scan handoff row: %w", err)
		}
		if err := decodeHandoffList(doneJSON, &h.Done); err != nil {
			return nil, fmt.Errorf("failed to unmarshal done: %w", err)
		}
		if err := decodeHandoffList(remainingJSON, &h.Remaining); err != nil {
			return nil, fmt.Errorf("failed to unmarshal remaining: %w", err)
		}
		if err := decodeHandoffList(decisionsJSON, &h.Decisions); err != nil {
			return nil, fmt.Errorf("failed to unmarshal decisions: %w", err)
		}
		if err := decodeHandoffList(uncertainJSON, &h.Uncertain); err != nil {
			return nil, fmt.Errorf("failed to unmarshal uncertain: %w", err)
		}
		handoffs = append(handoffs, h)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return handoffs, nil
}

// ============================================================================
// Comment Functions
// ============================================================================

// AddComment adds a comment to an issue
func (db *DB) AddComment(comment *models.Comment) error {
	return db.withWriteLock(func() error {
		return db.withReviewSyncTxLocked(func(tx *sql.Tx) error {
			return db.addCommentStore(tx, comment)
		})
	})
}

func (db *DB) addCommentStore(store reviewSyncStore, comment *models.Comment) error {
	// Normalize issue_id to canonical td- form (comments.issue_id FK).
	comment.IssueID = NormalizeIssueID(comment.IssueID)
	comment.CreatedAt = time.Now()

	id, err := generateCommentID()
	if err != nil {
		return fmt.Errorf("generate ID: %w", err)
	}
	comment.ID = id

	_, err = store.Exec(`
		INSERT INTO comments (id, issue_id, session_id, text, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, comment.ID, comment.IssueID, comment.SessionID, comment.Text, comment.CreatedAt)
	if err != nil {
		return err
	}

	actionID, err := generateActionID()
	if err != nil {
		return fmt.Errorf("generate action ID: %w", err)
	}
	newData, _ := json.Marshal(map[string]interface{}{
		"id": comment.ID, "issue_id": comment.IssueID, "session_id": comment.SessionID,
		"text": comment.Text, "created_at": comment.CreatedAt,
	})
	actionTS := actionLogTimestampNow()
	_, err = store.Exec(`INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		actionID, comment.SessionID, "create", "comments", comment.ID, "", string(newData), actionTS)
	if err != nil {
		return fmt.Errorf("log action: %w", err)
	}

	return nil
}

// GetComments retrieves comments for an issue
func (db *DB) GetComments(issueID string) ([]models.Comment, error) {
	rows, err := db.conn.Query(`
		SELECT CAST(id AS TEXT), issue_id, session_id, text, created_at
		FROM comments WHERE issue_id = ? ORDER BY created_at
	`, issueID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var comments []models.Comment
	for rows.Next() {
		var c models.Comment
		if err := rows.Scan(&c.ID, &c.IssueID, &c.SessionID, &c.Text, &c.CreatedAt); err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return comments, nil
}

// GetRecentCommentsAll returns recent comments across all issues
func (db *DB) GetRecentCommentsAll(limit int) ([]models.Comment, error) {
	query := `SELECT CAST(id AS TEXT), issue_id, session_id, text, created_at
	          FROM comments ORDER BY created_at DESC`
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

	var comments []models.Comment
	for rows.Next() {
		var c models.Comment
		if err := rows.Scan(&c.ID, &c.IssueID, &c.SessionID, &c.Text, &c.CreatedAt); err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return comments, nil
}

// GetCommentByID retrieves a single comment by ID
func (db *DB) GetCommentByID(id string) (*models.Comment, error) {
	var c models.Comment
	err := db.conn.QueryRow(`
		SELECT CAST(id AS TEXT), issue_id, session_id, text, created_at
		FROM comments WHERE id = ?
	`, id).Scan(&c.ID, &c.IssueID, &c.SessionID, &c.Text, &c.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// DeleteCommentLogged hard-deletes a comment and logs the action atomically.
func (db *DB) DeleteCommentLogged(commentID, sessionID string) error {
	return db.withWriteLock(func() error {
		// Capture the comment before deletion
		var c models.Comment
		err := db.conn.QueryRow(`
			SELECT CAST(id AS TEXT), issue_id, session_id, text, created_at
			FROM comments WHERE id = ?
		`, commentID).Scan(&c.ID, &c.IssueID, &c.SessionID, &c.Text, &c.CreatedAt)
		if err == sql.ErrNoRows {
			return fmt.Errorf("comment not found: %s", commentID)
		}
		if err != nil {
			return err
		}

		// Delete the comment
		_, err = db.conn.Exec(`DELETE FROM comments WHERE id = ?`, commentID)
		if err != nil {
			return err
		}

		// Log the action
		actionID, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate action ID: %w", err)
		}
		previousData, _ := json.Marshal(map[string]interface{}{
			"id": c.ID, "issue_id": c.IssueID, "session_id": c.SessionID,
			"text": c.Text, "created_at": c.CreatedAt,
		})
		actionTS := actionLogTimestampNow()
		_, err = db.conn.Exec(`INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			actionID, sessionID, "delete", "comments", commentID, string(previousData), "", actionTS)
		if err != nil {
			return fmt.Errorf("log action: %w", err)
		}

		return nil
	})
}

// ============================================================================
// Action Log Functions (Undo Support)
// ============================================================================

// LogAction records an action for undo support
func (db *DB) LogAction(action *models.ActionLog) error {
	return db.withWriteLock(func() error {
		action.Timestamp = time.Now().UTC()

		id, err := generateActionID()
		if err != nil {
			return fmt.Errorf("generate ID: %w", err)
		}
		action.ID = id

		actionTS := formatActionLogTimestamp(action.Timestamp)
		_, err = db.conn.Exec(`
			INSERT INTO action_log (id, session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)
		`, action.ID, action.SessionID, action.ActionType, action.EntityType, action.EntityID, action.PreviousData, action.NewData, actionTS)
		if err != nil {
			return err
		}

		return nil
	})
}

// GetLastAction returns the most recent undoable action for a session
func (db *DB) GetLastAction(sessionID string) (*models.ActionLog, error) {
	var action models.ActionLog
	var undone int

	err := db.conn.QueryRow(`
		SELECT CAST(id AS TEXT), session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone
		FROM action_log
		WHERE session_id = ? AND undone = 0 AND action_type != 'redact'
		  AND entity_type NOT IN ('logs', 'comments', 'work_sessions', 'issue_review', 'issue_reviews')
		ORDER BY timestamp DESC LIMIT 1
	`, sessionID).Scan(
		&action.ID, &action.SessionID, &action.ActionType, &action.EntityType,
		&action.EntityID, &action.PreviousData, &action.NewData, &action.Timestamp, &undone,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	action.Undone = undone == 1
	return &action, nil
}

// MarkActionUndone marks an action as undone
func (db *DB) MarkActionUndone(actionID string) error {
	return db.withWriteLock(func() error {
		_, err := db.conn.Exec(`UPDATE action_log SET undone = 1 WHERE id = ?`, actionID)
		return err
	})
}

// GetRecentActions returns recent actions for a session
func (db *DB) GetRecentActions(sessionID string, limit int) ([]models.ActionLog, error) {
	query := `
		SELECT CAST(id AS TEXT), session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone
		FROM action_log
		WHERE session_id = ?
		  AND entity_type NOT IN ('logs', 'comments', 'work_sessions', 'issue_review', 'issue_reviews')
		ORDER BY timestamp DESC`
	args := []interface{}{sessionID}

	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var actions []models.ActionLog
	for rows.Next() {
		var action models.ActionLog
		var undone int
		err := rows.Scan(
			&action.ID, &action.SessionID, &action.ActionType, &action.EntityType,
			&action.EntityID, &action.PreviousData, &action.NewData, &action.Timestamp, &undone,
		)
		if err != nil {
			return nil, err
		}
		action.Undone = undone == 1
		actions = append(actions, action)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return actions, nil
}

// GetRecentActionsAll returns recent action_log entries across all sessions
func (db *DB) GetRecentActionsAll(limit int) ([]models.ActionLog, error) {
	query := `
		SELECT CAST(id AS TEXT), session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone
		FROM action_log
		ORDER BY timestamp DESC`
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

	var actions []models.ActionLog
	for rows.Next() {
		var action models.ActionLog
		var undone int
		err := rows.Scan(
			&action.ID, &action.SessionID, &action.ActionType, &action.EntityType,
			&action.EntityID, &action.PreviousData, &action.NewData, &action.Timestamp, &undone,
		)
		if err != nil {
			return nil, err
		}
		action.Undone = undone == 1
		actions = append(actions, action)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return actions, nil
}

// GetActionLogByID retrieves a single action log entry by ID
func (db *DB) GetActionLogByID(id string) (*models.ActionLog, error) {
	var action models.ActionLog
	var undone int
	err := db.conn.QueryRow(`
		SELECT CAST(id AS TEXT), session_id, action_type, entity_type, entity_id, previous_data, new_data, timestamp, undone
		FROM action_log WHERE id = ?
	`, id).Scan(
		&action.ID, &action.SessionID, &action.ActionType, &action.EntityType,
		&action.EntityID, &action.PreviousData, &action.NewData, &action.Timestamp, &undone,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	action.Undone = undone == 1
	return &action, nil
}

// GetRejectedInProgressIssueIDs returns IDs of open or in_progress issues that have a
// recent ActionReject without a subsequent ActionReview (needs rework).
// Rejected issues are reset to open; they may then be picked up (in_progress).
func (db *DB) GetRejectedInProgressIssueIDs() (map[string]bool, error) {
	query := `
		SELECT DISTINCT i.id FROM issues i
		WHERE i.status IN ('open', 'in_progress') AND i.deleted_at IS NULL
		  AND EXISTS (
			SELECT 1 FROM action_log al
			WHERE al.entity_id = i.id AND al.action_type = 'reject' AND al.undone = 0
			  AND NOT EXISTS (
				SELECT 1 FROM action_log al2
				WHERE al2.entity_id = i.id AND al2.action_type = 'review'
				  AND al2.timestamp > al.timestamp
			  )
		  )
	`

	rows, err := db.conn.Query(query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// ============================================================================
// Git Snapshot Functions
// ============================================================================

// AddGitSnapshot records a git state snapshot
func (db *DB) AddGitSnapshot(snapshot *models.GitSnapshot) error {
	return db.withWriteLock(func() error {
		// Normalize issue_id to canonical td- form (git_snapshots.issue_id FK).
		snapshot.IssueID = NormalizeIssueID(snapshot.IssueID)
		snapshot.Timestamp = time.Now()

		id, err := generateSnapshotID()
		if err != nil {
			return fmt.Errorf("generate ID: %w", err)
		}
		snapshot.ID = id

		_, err = db.conn.Exec(`
			INSERT INTO git_snapshots (id, issue_id, event, commit_sha, branch, dirty_files, timestamp)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, snapshot.ID, snapshot.IssueID, snapshot.Event, snapshot.CommitSHA, snapshot.Branch, snapshot.DirtyFiles, snapshot.Timestamp)
		if err != nil {
			return err
		}

		return nil
	})
}

// GetStartSnapshot returns the start snapshot for an issue
func (db *DB) GetStartSnapshot(issueID string) (*models.GitSnapshot, error) {
	issueID = NormalizeIssueID(issueID)
	var snapshot models.GitSnapshot

	err := db.conn.QueryRow(`
		SELECT CAST(id AS TEXT), issue_id, event, commit_sha, branch, dirty_files, timestamp
		FROM git_snapshots WHERE issue_id = ? AND event = 'start' ORDER BY timestamp DESC LIMIT 1
	`, issueID).Scan(
		&snapshot.ID, &snapshot.IssueID, &snapshot.Event,
		&snapshot.CommitSHA, &snapshot.Branch, &snapshot.DirtyFiles, &snapshot.Timestamp,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return &snapshot, nil
}
