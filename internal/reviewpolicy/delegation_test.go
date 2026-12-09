package reviewpolicy

import (
	"testing"

	"github.com/marcus/td/internal/models"
)

func reviewIssue(minor bool) *models.Issue {
	return &models.Issue{ID: "td-dlg", Status: models.StatusInReview, ImplementerSession: "ses_impl", Minor: minor}
}

// FM#6: implementer and reviewer sub-agents collapsed into one session. The
// orchestrator declared a different implementer, so the reviewer is
// independent and needs no acknowledgement.
func TestDeclaredRoleWins_CollapsedSessionIsIndependent(t *testing.T) {
	for _, mode := range []Mode{ModeDelegated, ModeTrusted, ModeBalanced} {
		in := ReviewerEligibilityInput{
			Mode: mode, Issue: reviewIssue(false), SessionID: "ses_impl",
			SessionIsImplementer: true, HasImplementationHistory: true,
			HasDeclaredImplementer: true, CallerIsDeclaredImplementer: false,
		}
		got := EvaluateReviewerEligibility(in)
		if !got.Allowed || got.SelfReview {
			t.Errorf("%s: want independent allow, got %+v", mode, got)
		}
	}
}

// FM#5: the declared implementer rotated its session, so inference sees no
// history. The declaration still makes it a self-review.
func TestDeclaredRoleWins_RotatedSessionStillSelfReview(t *testing.T) {
	in := ReviewerEligibilityInput{
		Mode: ModeTrusted, Issue: reviewIssue(false), SessionID: "ses_rotated",
		HasDeclaredImplementer: true, CallerIsDeclaredImplementer: true,
	}
	if got := EvaluateReviewerEligibility(in); got.Allowed {
		t.Fatalf("trusted without acknowledgement must reject, got %+v", got)
	}
	in.SelfReviewAcknowledged = true
	if got := EvaluateReviewerEligibility(in); !got.Allowed || !got.SelfReview || !got.RequiresReason {
		t.Fatalf("acknowledged self-review: got %+v", got)
	}
	in.Mode = ModeDelegated
	if got := EvaluateReviewerEligibility(in); got.Allowed {
		t.Fatalf("delegated must reject the declared implementer, got %+v", got)
	}
	in.Mode = ModeStrict
	if got := EvaluateReviewerEligibility(in); got.Allowed {
		t.Fatalf("strict must reject the declared implementer, got %+v", got)
	}
}

// Strict never loosens: a declaration naming someone else does not clear a
// session that implemented.
func TestDeclaredRole_StrictOnlyTightens(t *testing.T) {
	in := ReviewerEligibilityInput{
		Mode: ModeStrict, Issue: reviewIssue(false), SessionID: "ses_impl",
		SessionIsImplementer: true, WasAnyInvolved: true,
		HasDeclaredImplementer: true, CallerIsDeclaredImplementer: false,
	}
	if got := EvaluateReviewerEligibility(in); got.Allowed {
		t.Fatalf("strict must still reject involved session, got %+v", got)
	}
}

func TestDeclaredRole_MinorStillShortCircuits(t *testing.T) {
	in := ReviewerEligibilityInput{
		Mode: ModeDelegated, Issue: reviewIssue(true),
		HasDeclaredImplementer: true, CallerIsDeclaredImplementer: true,
	}
	if got := EvaluateReviewerEligibility(in); !got.Allowed {
		t.Fatalf("minor must bypass, got %+v", got)
	}
}

// Without a declaration, inference is unchanged.
func TestNoDeclaration_FallsBackToInference(t *testing.T) {
	in := ReviewerEligibilityInput{
		Mode: ModeDelegated, Issue: reviewIssue(false), SessionID: "ses_x",
		HasImplementationHistory:    true,
		CallerIsDeclaredImplementer: false,
	}
	if got := EvaluateReviewerEligibility(in); got.Allowed {
		t.Fatalf("inference must still reject implementation history, got %+v", got)
	}
}

func TestDeclaredRole_CloseCase2FollowsDeclaration(t *testing.T) {
	base := CloseEligibilityInput{
		Issue: reviewIssue(false), SessionID: "ses_impl",
		SessionIsImplementer: true, HasImplementationHistory: true,
		HasDeclaredImplementer: true, CallerIsDeclaredImplementer: false,
	}
	for _, mode := range []Mode{ModeDelegated, ModeTrusted} {
		in := base
		in.Mode = mode
		if got := EvaluateCloseEligibility(in); !got.Allowed {
			t.Errorf("%s: declared-independent direct close should be allowed, got %+v", mode, got)
		}
		in.CallerIsDeclaredImplementer = true
		in.SessionIsImplementer, in.HasImplementationHistory = false, false
		if got := EvaluateCloseEligibility(in); got.Allowed {
			t.Errorf("%s: declared implementer direct close must reject, got %+v", mode, got)
		}
	}
}
