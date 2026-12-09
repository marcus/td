package models

import "time"

// DelegationRole is a role an actor can be declared for on an issue.
type DelegationRole string

const (
	RoleImplementer DelegationRole = "implementer"
	RoleReviewer    DelegationRole = "reviewer"
)

// RoleDelegation is one declaration from `td delegate`. The newest
// non-superseded row per (issue, role) is the active declaration; an empty
// ActorLabel records an explicit clear (back to session inference).
type RoleDelegation struct {
	ID                string         `json:"id"`
	IssueID           string         `json:"issue_id"`
	Role              DelegationRole `json:"role"`
	ActorLabel        string         `json:"actor_label"`
	DeclaredBySession string         `json:"declared_by_session"`
	ResolvedSessionID string         `json:"resolved_session_id,omitempty"`
	Reason            string         `json:"reason,omitempty"`
	Superseded        bool           `json:"superseded"`
	CreatedAt         time.Time      `json:"created_at"`
}

// VerificationVerdict is the outcome of a recorded check.
type VerificationVerdict string

const (
	VerdictPass VerificationVerdict = "pass"
	VerdictFail VerificationVerdict = "fail"
	VerdictSkip VerificationVerdict = "skip"
)

// IsValidVerdict reports whether v is pass, fail or skip.
func IsValidVerdict(v string) bool {
	switch VerificationVerdict(v) {
	case VerdictPass, VerdictFail, VerdictSkip:
		return true
	}
	return false
}

// Verification is a structured proof record: which check ran, against which
// VCS ref, and what it concluded.
type Verification struct {
	ID        string              `json:"id"`
	IssueID   string              `json:"issue_id"`
	SessionID string              `json:"session_id"`
	Command   string              `json:"command"`
	VCSRef    string              `json:"vcs_ref"`
	Verdict   VerificationVerdict `json:"verdict"`
	Artifact  string              `json:"artifact,omitempty"`
	Note      string              `json:"note,omitempty"`
	CreatedAt time.Time           `json:"created_at"`
}
