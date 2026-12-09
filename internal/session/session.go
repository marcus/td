// Package session manages terminal and agent work sessions scoped by git
// branch and agent identity.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/vcs"
	"github.com/marcus/td/internal/workdir"
)

const (
	sessionPrefix = "ses_"
	defaultBranch = "default" // used when git not available
)

var getOrCreateMu sync.Mutex

// Session represents the current terminal session
type Session struct {
	ID                string    `json:"id"`
	Name              string    `json:"name,omitempty"`
	Branch            string    `json:"branch,omitempty"`           // git branch for session scoping
	AgentType         string    `json:"agent_type,omitempty"`       // agent type (claude-code, cursor, terminal, etc.)
	AgentPID          int       `json:"agent_pid,omitempty"`        // stable parent agent process ID
	ContextID         string    `json:"context_id,omitempty"`       // audit-only execution-context fingerprint
	MatchContextID    string    `json:"match_context_id,omitempty"` // identity-key dimension fed by TD_CONTEXT_ID
	WorktreeID        string    `json:"worktree_id,omitempty"`
	WorktreeRoot      string    `json:"worktree_root,omitempty"`
	RepoRoot          string    `json:"repo_root,omitempty"`
	PreviousSessionID string    `json:"previous_session_id,omitempty"`
	StartedAt         time.Time `json:"started_at"`
	LastActivity      time.Time `json:"last_activity,omitempty"` // heartbeat for session liveness
	IsNew             bool      `json:"-"`                       // True if session was just created (not persisted)
}

// Display returns the session ID with name if set: "ses_abc123 (my-name)" or just "ses_abc123"
func (s *Session) Display() string {
	if s.Name != "" {
		return fmt.Sprintf("%s (%s)", s.ID, s.Name)
	}
	return s.ID
}

// LastActive returns the session's liveness timestamp: its last recorded
// activity, falling back to its start time for sessions that predate activity
// tracking (or were never touched again). This is the single definition of
// "when was this session last seen" shared by `session list`, `session
// cleanup`, and stale-claim reclamation.
func (s *Session) LastActive() time.Time {
	if s.LastActivity.IsZero() {
		return s.StartedAt
	}
	return s.LastActivity
}

// DisplayWithAgent returns session info including agent: "ses_abc123 [claude-code]" or with name
func (s *Session) DisplayWithAgent() string {
	base := s.ID
	if s.Name != "" {
		base = fmt.Sprintf("%s (%s)", s.ID, s.Name)
	}
	if s.AgentType != "" {
		return fmt.Sprintf("%s [%s]", base, s.AgentType)
	}
	return base
}

// FormatSessionID formats a session ID with optional name lookup.
func FormatSessionID(database *db.DB, sessionID string) string {
	row, err := database.GetSessionByID(sessionID)
	if err == nil && row != nil && row.Name != "" {
		return fmt.Sprintf("%s (%s)", sessionID, row.Name)
	}
	return sessionID
}

// generateID creates a new random session ID
func generateID() (string, error) {
	bytes := make([]byte, 3) // 6 hex characters
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return sessionPrefix + hex.EncodeToString(bytes), nil
}

// getCurrentBranch returns the current git branch, or "default" if not in a repo
func getCurrentBranch() string {
	state, err := vcs.Current().State()
	if err != nil {
		return defaultBranch
	}
	branch := state.Branch
	if branch == "" || branch == "HEAD" {
		// Detached HEAD - use short commit SHA
		if len(state.CommitSHA) >= 8 {
			return "detached-" + state.CommitSHA[:8]
		}
		return defaultBranch
	}
	return branch
}

// matchContextID returns the explicit context dimension used in the session
// identity key. It is sourced solely from TD_CONTEXT_ID. When unset (the normal
// interactive case) it returns "", which makes the lookup behave exactly as
// before: empty matches the empty match_context_id of existing rows.
//
// This is intentionally separate from getContextID() (the audit-only context
// fingerprint). The stored match_context_id and the lookup value MUST use this
// same normalization so a session created under TD_CONTEXT_ID=foo is re-found
// (not recreated) on a later lookup with the same TD_CONTEXT_ID=foo.
func matchContextID() string {
	return os.Getenv("TD_CONTEXT_ID")
}

// getContextID generates a unique identifier for the current execution context.
func getContextID() string {
	if val := os.Getenv("TD_SESSION_ID"); val != "" {
		return "explicit:" + val
	}

	for _, envVar := range []string{
		"CLAUDE_CODE_SSE_PORT",
		"CLAUDE_SESSION_ID",
		"ANTHROPIC_SESSION_ID",
		"AI_SESSION_ID",
		"CURSOR_SESSION_ID",
		"COPILOT_SESSION_ID",
	} {
		if val := os.Getenv(envVar); val != "" {
			return "ai:" + val
		}
	}

	for _, envVar := range []string{
		"TERM_SESSION_ID",
		"WINDOWID",
		"TMUX_PANE",
		"STY",
		"KONSOLE_DBUS_SESSION",
		"GNOME_TERMINAL_SCREEN",
		"SSH_TTY",
	} {
		if val := os.Getenv(envVar); val != "" {
			return "term:" + envVar + "=" + val
		}
	}

	ppid := os.Getppid()
	tty := ""
	if link, err := os.Readlink("/dev/fd/0"); err == nil {
		tty = link
	}
	if tty != "" {
		return fmt.Sprintf("proc:ppid=%d tty=%s", ppid, tty)
	}
	if shlvl := os.Getenv("SHLVL"); shlvl != "" {
		return fmt.Sprintf("proc:ppid=%d shlvl=%s", ppid, shlvl)
	}
	return fmt.Sprintf("proc:ppid=%d", ppid)
}

// sessionFromRow converts a db.SessionRow to a Session
func sessionFromRow(row *db.SessionRow) *Session {
	return &Session{
		ID:                row.ID,
		Name:              row.Name,
		Branch:            row.Branch,
		AgentType:         row.AgentType,
		AgentPID:          row.AgentPID,
		ContextID:         row.ContextID,
		MatchContextID:    row.MatchContextID,
		WorktreeID:        row.WorktreeID,
		WorktreeRoot:      row.WorktreeRoot,
		RepoRoot:          row.RepoRoot,
		PreviousSessionID: row.PreviousSessionID,
		StartedAt:         row.StartedAt,
		LastActivity:      row.LastActivity,
	}
}

func currentWorktree() (workdir.WorktreeInfo, error) {
	wt, err := workdir.CurrentWorktree()
	if err != nil {
		return workdir.WorktreeInfo{}, fmt.Errorf("resolve worktree identity: %w", err)
	}
	return wt, nil
}

// GetOrCreate returns the current session for the current git branch and agent.
// Sessions are scoped by branch + agent fingerprint - same agent on same branch = same session.
// Creates a new session if none exists for this branch/agent combination.
func GetOrCreate(database *db.DB) (*Session, error) {
	getOrCreateMu.Lock()
	defer getOrCreateMu.Unlock()

	branch := getCurrentBranch()
	fp := GetAgentFingerprint()
	wt, err := currentWorktree()
	if err != nil {
		return nil, err
	}

	// One-time migration from filesystem (no-op after first run)
	// Migrate from the resolved root dir and also from cwd (for worktrees)
	_ = database.MigrateFileSystemSessions(database.BaseDir())
	if cwd, err := os.Getwd(); err == nil && cwd != database.BaseDir() {
		_ = database.MigrateFileSystemSessions(cwd)
	}

	// Look up existing session for this branch + agent fingerprint + context.
	// The context dimension (TD_CONTEXT_ID) keeps distinct sub-agent contexts
	// that share one process/branch/checkout from collapsing into one session.
	row, err := database.GetSessionByIdentity(branch, fp.String(), fp.PID, matchContextID(), wt.WorktreeID)
	if err != nil {
		return nil, fmt.Errorf("lookup session: %w", err)
	}

	if row != nil {
		if row.WorktreeID == "" && wt.WorktreeID != "" {
			_ = database.UpdateSessionWorktreeMetadata(row.ID, wt.WorktreeID, wt.WorktreeRoot, wt.RepoRoot)
			row.WorktreeID = wt.WorktreeID
			row.WorktreeRoot = wt.WorktreeRoot
			row.RepoRoot = wt.RepoRoot
		}
		// Found existing session - update heartbeat
		now := time.Now()
		_ = database.UpdateSessionActivity(row.ID, now)
		sess := sessionFromRow(row)
		sess.LastActivity = now
		sess.IsNew = false
		return sess, nil
	}

	// No session found - create new one
	return createSession(database, branch, fp, "", wt)
}

// Get returns the current session without creating one
func Get(database *db.DB) (*Session, error) {
	branch := getCurrentBranch()
	fp := GetAgentFingerprint()
	wt, err := currentWorktree()
	if err != nil {
		return nil, err
	}

	row, err := database.GetSessionByIdentity(branch, fp.String(), fp.PID, matchContextID(), wt.WorktreeID)
	if err != nil {
		return nil, fmt.Errorf("lookup session: %w", err)
	}
	if row == nil {
		return nil, fmt.Errorf("session not found: run 'td init' first")
	}
	return sessionFromRow(row), nil
}

// ForceNewSession creates a new session on the current branch/agent, regardless of existing session
func ForceNewSession(database *db.DB) (*Session, error) {
	branch := getCurrentBranch()
	fp := GetAgentFingerprint()
	wt, err := currentWorktree()
	if err != nil {
		return nil, err
	}

	// Get previous session ID if exists
	var previousID string
	row, err := database.GetSessionByIdentity(branch, fp.String(), fp.PID, matchContextID(), wt.WorktreeID)
	if err == nil && row != nil {
		previousID = row.ID
	}

	return createSession(database, branch, fp, previousID, wt)
}

// SetName sets the session name
func SetName(database *db.DB, name string) (*Session, error) {
	sess, err := GetOrCreate(database)
	if err != nil {
		return nil, err
	}

	if err := database.UpdateSessionName(sess.ID, name); err != nil {
		return nil, err
	}
	sess.Name = name
	return sess, nil
}

// ListSessions returns all sessions
func ListSessions(database *db.DB) ([]Session, error) {
	rows, err := database.ListAllSessions()
	if err != nil {
		return nil, err
	}

	sessions := make([]Session, len(rows))
	for i, row := range rows {
		r := row // avoid loop variable capture
		sessions[i] = *sessionFromRow(&r)
	}
	return sessions, nil
}

// CleanupStaleSessions removes sessions older than maxAge
func CleanupStaleSessions(database *db.DB, maxAge time.Duration) (int, error) {
	before := time.Now().Add(-maxAge)
	count, err := database.DeleteStaleSessions(before)
	return int(count), err
}

// createSession creates a new session in the DB
func createSession(database *db.DB, branch string, fp AgentFingerprint, previousID string, wt workdir.WorktreeInfo) (*Session, error) {
	id, err := generateID()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	row := &db.SessionRow{
		ID:                id,
		Name:              "",
		Branch:            branch,
		AgentType:         fp.String(),
		AgentPID:          fp.PID,
		ContextID:         getContextID(),
		MatchContextID:    matchContextID(),
		WorktreeID:        wt.WorktreeID,
		WorktreeRoot:      wt.WorktreeRoot,
		RepoRoot:          wt.RepoRoot,
		PreviousSessionID: previousID,
		StartedAt:         now,
		LastActivity:      now,
	}

	if err := database.UpsertSession(row); err != nil {
		return nil, fmt.Errorf("save session: %w", err)
	}

	sess := sessionFromRow(row)
	sess.IsNew = true
	return sess, nil
}

// GetWithContextCheck returns the current session and checks if context changed.
func GetWithContextCheck(database *db.DB) (*Session, error) {
	return GetOrCreate(database)
}

// maxDurationDays is the largest whole-day value time.Duration can hold
// (math.MaxInt64 nanoseconds ≈ 106751 days). Anything beyond it overflows.
const maxDurationDays = int64(1<<63-1) / int64(24*time.Hour)

// ParseDuration parses human-readable duration strings.
//
// The `d` (days) suffix is td's own extension — time.ParseDuration stops at
// hours. Days are multiplied into nanoseconds, so the multiplication MUST be
// range-checked: an unchecked `days * 24 * time.Hour` wraps silently, and a
// wrapped value that lands back in positive territory is indistinguishable
// from a deliberate short duration. That is not a cosmetic bug where the
// result gates a destructive sweep — an operator writing an
// intended-as-never `--stale 213504d` would get a 25-minute reaper.
func ParseDuration(s string) (time.Duration, error) {
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}

	if strings.HasSuffix(s, "d") {
		days, err := strconv.ParseInt(strings.TrimSuffix(s, "d"), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid duration: %s", s)
		}
		if days > maxDurationDays || days < -maxDurationDays {
			return 0, fmt.Errorf("duration out of range: %s (max %dd)", s, maxDurationDays)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}

	return 0, fmt.Errorf("invalid duration: %s", s)
}

// GetCurrentBranch returns the current git branch (exported for display)
func GetCurrentBranch() string {
	return getCurrentBranch()
}
