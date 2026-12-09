package db

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/marcus/td/internal/models"
)

const delegationIDPrefix = "dlg-"

// RecordDelegation declares actorLabel for role on issueID, superseding any
// active declaration for the same (issue, role). An empty actorLabel records
// an explicit clear: the role reverts to session inference. resolvedSessionID
// may be empty when the actor has not been observed yet.
func (db *DB) RecordDelegation(issueID string, role models.DelegationRole, actorLabel, declaredBySession, resolvedSessionID, reason string) (*models.RoleDelegation, error) {
	if role != models.RoleImplementer && role != models.RoleReviewer {
		return nil, fmt.Errorf("invalid delegation role %q", role)
	}
	issueID = NormalizeIssueID(issueID)
	var out *models.RoleDelegation
	err := db.withWriteLock(func() error {
		tx, err := db.conn.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		if _, err := tx.Exec(`UPDATE issue_role_delegations SET superseded = 1
			WHERE issue_id = ? AND role = ? AND superseded = 0`, issueID, string(role)); err != nil {
			return fmt.Errorf("supersede delegation: %w", err)
		}
		id, err := generateTextID(delegationIDPrefix)
		if err != nil {
			return fmt.Errorf("generate delegation id: %w", err)
		}
		now := time.Now()
		// A clear is recorded already superseded so it is audit-only and
		// never reads back as an active declaration.
		superseded := 0
		if actorLabel == "" {
			superseded = 1
		}
		if _, err := tx.Exec(`INSERT INTO issue_role_delegations
			(id, issue_id, role, actor_label, declared_by_session, resolved_session_id, reason, superseded, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, issueID, string(role), actorLabel, declaredBySession, resolvedSessionID, reason, superseded, now); err != nil {
			return fmt.Errorf("insert delegation: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		out = &models.RoleDelegation{
			ID: id, IssueID: issueID, Role: role, ActorLabel: actorLabel,
			DeclaredBySession: declaredBySession, ResolvedSessionID: resolvedSessionID,
			Reason: reason, Superseded: superseded == 1, CreatedAt: now,
		}
		return nil
	})
	return out, err
}

// GetActiveDelegation returns the active declaration for (issue, role), or
// nil when the role is undeclared.
func (db *DB) GetActiveDelegation(issueID string, role models.DelegationRole) (*models.RoleDelegation, error) {
	row := db.conn.QueryRow(`SELECT id, issue_id, role, actor_label, declared_by_session, resolved_session_id, reason, superseded, created_at
		FROM issue_role_delegations
		WHERE issue_id = ? AND role = ? AND superseded = 0
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, NormalizeIssueID(issueID), string(role))
	d, err := scanDelegation(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return d, err
}

// ListDelegations returns every declaration for an issue, oldest first,
// including superseded rows and clears.
func (db *DB) ListDelegations(issueID string) ([]models.RoleDelegation, error) {
	rows, err := db.conn.Query(`SELECT id, issue_id, role, actor_label, declared_by_session, resolved_session_id, reason, superseded, created_at
		FROM issue_role_delegations WHERE issue_id = ?
		ORDER BY created_at ASC, rowid ASC`, NormalizeIssueID(issueID))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []models.RoleDelegation
	for rows.Next() {
		d, err := scanDelegation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// BindDelegationSession records the concrete session observed acting as the
// active declared actor, when it has not been bound yet. It is advisory: the
// label stays the identity policy evaluates.
func (db *DB) BindDelegationSession(issueID string, role models.DelegationRole, actorLabel, sessionID string) error {
	if actorLabel == "" || sessionID == "" {
		return nil
	}
	return db.withWriteLock(func() error {
		_, err := db.conn.Exec(`UPDATE issue_role_delegations SET resolved_session_id = ?
			WHERE issue_id = ? AND role = ? AND actor_label = ? AND superseded = 0 AND resolved_session_id = ''`,
			sessionID, NormalizeIssueID(issueID), string(role), actorLabel)
		return err
	})
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDelegation(r rowScanner) (*models.RoleDelegation, error) {
	var d models.RoleDelegation
	var role string
	var superseded int
	if err := r.Scan(&d.ID, &d.IssueID, &role, &d.ActorLabel, &d.DeclaredBySession,
		&d.ResolvedSessionID, &d.Reason, &superseded, &d.CreatedAt); err != nil {
		return nil, err
	}
	d.Role = models.DelegationRole(role)
	d.Superseded = superseded != 0
	return &d, nil
}

const verificationIDPrefix = "vf-"

// RecordVerification stores a structured proof record for an issue.
func (db *DB) RecordVerification(v *models.Verification) error {
	if v == nil || v.IssueID == "" {
		return fmt.Errorf("verification requires an issue id")
	}
	if !models.IsValidVerdict(string(v.Verdict)) {
		return fmt.Errorf("invalid verdict %q (want pass|fail|skip)", v.Verdict)
	}
	v.IssueID = NormalizeIssueID(v.IssueID)
	return db.withWriteLock(func() error {
		id, err := generateTextID(verificationIDPrefix)
		if err != nil {
			return fmt.Errorf("generate verification id: %w", err)
		}
		now := time.Now()
		if _, err := db.conn.Exec(`INSERT INTO issue_verifications
			(id, issue_id, session_id, command, vcs_ref, verdict, artifact, note, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, v.IssueID, v.SessionID, v.Command, v.VCSRef, string(v.Verdict), v.Artifact, v.Note, now); err != nil {
			return fmt.Errorf("insert verification: %w", err)
		}
		v.ID = id
		v.CreatedAt = now
		return nil
	})
}

// ListVerifications returns an issue's proof records, oldest first.
func (db *DB) ListVerifications(issueID string) ([]models.Verification, error) {
	rows, err := db.conn.Query(`SELECT id, issue_id, session_id, command, vcs_ref, verdict, artifact, note, created_at
		FROM issue_verifications WHERE issue_id = ?
		ORDER BY created_at ASC, rowid ASC`, NormalizeIssueID(issueID))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []models.Verification
	for rows.Next() {
		var v models.Verification
		var verdict string
		if err := rows.Scan(&v.ID, &v.IssueID, &v.SessionID, &v.Command, &v.VCSRef, &verdict,
			&v.Artifact, &v.Note, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.Verdict = models.VerificationVerdict(verdict)
		out = append(out, v)
	}
	return out, rows.Err()
}
