package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// runFlagged resets c's local flags to their defaults, applies flags, runs
// RunE and returns stdout. A "json" key sets the persistent --json flag.
func runFlagged(t *testing.T, c *cobra.Command, args []string, flags map[string]string) (string, error) {
	t.Helper()
	_ = c.InheritedFlags()
	reset := func() {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	}
	reset()
	t.Cleanup(reset)
	for k, v := range flags {
		if err := c.Flags().Set(k, v); err != nil {
			t.Fatalf("set --%s=%s: %v", k, v, err)
		}
	}
	var runErr error
	out := captureStdout(t, func() { runErr = c.RunE(c, args) })
	return out, runErr
}

func setupMultiAgentDB(t *testing.T) *db.DB {
	t.Helper()
	saveAndRestoreGlobals(t)
	dir := t.TempDir()
	baseDirOverride = &dir
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	t.Setenv("TD_CONTEXT_ID", "")
	return database
}

// inReviewWithHistory creates an in_review issue implemented by implID, with
// the started history row that drives session inference.
func inReviewWithHistory(t *testing.T, database *db.DB, implID string) *models.Issue {
	t.Helper()
	issue := newInReviewIssueWithImpl(t, database, implID)
	if err := database.RecordSessionAction(issue.ID, implID, models.ActionSessionStarted); err != nil {
		t.Fatalf("RecordSessionAction: %v", err)
	}
	return issue
}

// FM#6: implementer and reviewer sub-agents collapsed into one session. The
// orchestrator declared a different implementer, so the approval is an
// independent review rather than a self-review.
func TestDelegate_DeclaredImplementerMakesCollapsedReviewerIndependent(t *testing.T) {
	database := setupMultiAgentDB(t)
	setTrustedMode(t)
	t.Setenv("TD_SESSION_ID", "collapsed")
	shared := currentSessionID(t, database)

	control := inReviewWithHistory(t, database, shared)
	if out, err := runApproveCmd(t, []string{control.ID}, nil); err == nil {
		t.Fatalf("control: inferred implementer must be refused without attribution\n%s", out)
	}

	issue := inReviewWithHistory(t, database, shared)
	if out, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"implementer": "impl-auth", "reviewer": "reviewer-1"}); err != nil {
		t.Fatalf("delegate: %v\n%s", err, out)
	}
	if out, err := runApproveCmd(t, []string{issue.ID}, nil); err != nil {
		t.Fatalf("approve after declaring another implementer: %v\n%s", err, out)
	}
	got, _ := database.GetIssue(issue.ID)
	if got.Status != models.StatusClosed {
		t.Fatalf("status = %s, want closed", got.Status)
	}
	if rv, _ := database.GetActiveApprovalReview(issue.ID); rv == nil || rv.SelfReview {
		t.Fatalf("review row must be independent, got %+v", rv)
	}
}

// Mechanical modes (delegated) must not let an implementer bypass the
// independence boundary by declaring someone else as implementer.
func TestDelegate_DelegatedModeCannotBypassOwnImplementation(t *testing.T) {
	database := setupMultiAgentDB(t)
	setDelegatedMode(t)
	t.Setenv("TD_SESSION_ID", "impl-session")
	impl := currentSessionID(t, database)

	issue := inReviewWithHistory(t, database, impl)
	if out, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"implementer": "someone-else"}); err != nil {
		t.Fatalf("delegate: %v\n%s", err, out)
	}
	if out, err := runApproveCmd(t, []string{issue.ID}, nil); err == nil {
		t.Fatalf("delegated mode must reject implementer self-approval even after declaring another implementer\n%s", out)
	}
	got, _ := database.GetIssue(issue.ID)
	if got.Status != models.StatusInReview {
		t.Fatalf("status = %s, want in_review", got.Status)
	}
}

// FM#5: the declared implementer comes back under a new session. Rotation
// must not fabricate independence.
func TestDelegate_RotatedDeclaredImplementerStillSelfReview(t *testing.T) {
	database := setupMultiAgentDB(t)
	setTrustedMode(t)
	t.Setenv("TD_CONTEXT_ID", "solo")
	t.Setenv("TD_SESSION_ID", "solo-before")
	before := currentSessionID(t, database)
	issue := inReviewWithHistory(t, database, before)
	if out, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"implementer": selfLabel}); err != nil {
		t.Fatalf("delegate @me: %v\n%s", err, out)
	}
	d, _ := database.GetActiveDelegation(issue.ID, models.RoleImplementer)
	if d == nil || d.ActorLabel != "solo" || d.ResolvedSessionID != before {
		t.Fatalf("@me must expand to TD_CONTEXT_ID and bind the session, got %+v", d)
	}

	t.Setenv("TD_SESSION_ID", "solo-after")
	if currentSessionID(t, database) == before {
		t.Fatal("test needs a rotated session")
	}
	if out, err := runApproveCmd(t, []string{issue.ID}, nil); err == nil {
		t.Fatalf("rotated declared implementer must need an acknowledgement\n%s", out)
	}
	if out, err := runApproveCmd(t, []string{issue.ID}, map[string]string{"self-review": "true", "reason": "checked my diff"}); err != nil {
		t.Fatalf("acknowledged self-review: %v\n%s", err, out)
	}
	if rv, _ := database.GetActiveApprovalReview(issue.ID); rv == nil || !rv.SelfReview {
		t.Fatalf("review row must be marked self-review, got %+v", rv)
	}
}

func TestDelegate_ShowClearAndValidation(t *testing.T) {
	database := setupMultiAgentDB(t)
	t.Setenv("TD_SESSION_ID", "orch")
	issue := &models.Issue{Title: "delegated"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}

	if _, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"implementer": "a", "clear-implementer": "true"}); err == nil {
		t.Fatal("--implementer with --clear-implementer must conflict")
	}
	if _, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"reviewer": "two words"}); err == nil {
		t.Fatal("labels with whitespace must be rejected")
	}
	if _, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"implementer": "impl-1", "reason": "kickoff"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"clear-implementer": "true"}); err != nil {
		t.Fatal(err)
	}

	out, err := runFlagged(t, delegateCmd, []string{issue.ID}, map[string]string{"show": "true", "json": "true"})
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		IssueID     string                  `json:"issue_id"`
		Implementer *models.RoleDelegation  `json:"implementer"`
		Reviewer    *models.RoleDelegation  `json:"reviewer"`
		History     []models.RoleDelegation `json:"history"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if view.Implementer != nil || view.Reviewer != nil || len(view.History) != 2 || view.History[0].Reason != "kickoff" {
		t.Fatalf("unexpected view: %+v", view)
	}
}

func TestVerify_RecordListAndShowJSON(t *testing.T) {
	database := setupMultiAgentDB(t)
	t.Setenv("TD_SESSION_ID", "prover")
	issue := &models.Issue{Title: "proved"}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}

	if _, err := runFlagged(t, verifyCmd, []string{issue.ID}, map[string]string{"verdict": "maybe"}); err == nil {
		t.Fatal("invalid verdict must be rejected")
	}
	if _, err := runFlagged(t, verifyCmd, []string{issue.ID}, map[string]string{"cmd": "go test ./..."}); err == nil {
		t.Fatal("--cmd without --verdict must be rejected")
	}
	if _, err := runFlagged(t, verifyCmd, []string{issue.ID}, map[string]string{
		"cmd": "go test ./...", "ref": "abc123", "verdict": "PASS", "artifact": "/tmp/out.log",
	}); err != nil {
		t.Fatal(err)
	}

	out, err := runFlagged(t, showCmd, []string{issue.ID}, map[string]string{"json": "true"})
	if err != nil {
		t.Fatal(err)
	}
	var shown struct {
		DeclaredRoles map[string]*models.RoleDelegation `json:"declared_roles"`
		Verifications []models.Verification             `json:"verifications"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("decode show: %v\n%s", err, out)
	}
	if len(shown.Verifications) != 1 {
		t.Fatalf("verifications: %+v", shown.Verifications)
	}
	v := shown.Verifications[0]
	if v.Verdict != models.VerdictPass || v.VCSRef != "abc123" || v.Command != "go test ./..." || v.Artifact != "/tmp/out.log" {
		t.Fatalf("verification: %+v", v)
	}
	if _, ok := shown.DeclaredRoles["implementer"]; !ok {
		t.Fatal("declared_roles.implementer must always be present")
	}

	human, err := runFlagged(t, showCmd, []string{issue.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(human, "go test ./...") || !strings.Contains(human, "abc123") {
		t.Fatalf("td show must render the proof record:\n%s", human)
	}
}

// GitHub #94: parallel agents each hold their own active work session.
func TestWorkSessions_ParallelAgentsEachHoldOne(t *testing.T) {
	database := setupMultiAgentDB(t)

	t.Setenv("TD_SESSION_ID", "agent-visual")
	if out, err := runFlagged(t, wsStartCmd, []string{"visual"}, nil); err != nil {
		t.Fatalf("agent A ws start: %v\n%s", err, out)
	}
	t.Setenv("TD_SESSION_ID", "agent-algo")
	if out, err := runFlagged(t, wsStartCmd, []string{"algo"}, nil); err != nil {
		t.Fatalf("agent B ws start must not collide with A: %v\n%s", err, out)
	}

	out, err := runFlagged(t, wsActiveCmd, nil, map[string]string{"json": "true"})
	if err != nil {
		t.Fatal(err)
	}
	var active struct {
		WorkSession *models.WorkSession `json:"work_session"`
	}
	if err := json.Unmarshal([]byte(out), &active); err != nil || active.WorkSession == nil || active.WorkSession.Name != "algo" {
		t.Fatalf("agent B active: %s (err=%v)", out, err)
	}

	out, err = runFlagged(t, wsListCmd, nil, map[string]string{"active": "true", "json": "true"})
	if err != nil {
		t.Fatal(err)
	}
	var entries []wsListEntry
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		t.Fatalf("decode list: %v\n%s", err, out)
	}
	if len(entries) != 2 {
		t.Fatalf("both work sessions must be active, got %+v", entries)
	}
	for _, e := range entries {
		if e.Status != "active" || len(e.HeldBy) != 1 || e.Current != (e.Name == "algo") {
			t.Fatalf("entry %+v", e)
		}
	}

	// Agent A switches to B's work session by name; B is unaffected.
	t.Setenv("TD_SESSION_ID", "agent-visual")
	if _, err := runFlagged(t, wsActiveCmd, []string{"algo"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := runFlagged(t, wsActiveCmd, []string{"nope"}, nil); err == nil {
		t.Fatal("unknown work session must be rejected")
	}
	holders, _ := database.ListWorkSessionHolders()
	for _, e := range entries {
		if e.Name == "algo" && len(holders[e.ID]) != 2 {
			t.Fatalf("algo should now be held by both agents: %v", holders)
		}
	}
}
