package db

import (
	"testing"

	"github.com/marcus/td/internal/config"
	"github.com/marcus/td/internal/models"
)

func newDelegationTestDB(t *testing.T) (*DB, string) {
	t.Helper()
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database, dir
}

// Migration 39 must reach a database created by the previous release, and
// replaying it must be harmless.
func TestMigration39_TablesCreatedOnUpgradeAndIdempotent(t *testing.T) {
	database, _ := newDelegationTestDB(t)
	for _, table := range []string{"issue_role_delegations", "issue_verifications"} {
		if _, err := database.conn.Exec("DROP TABLE " + table); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := database.setSchemaVersionInternal(38); err != nil {
			t.Fatalf("rewind: %v", err)
		}
		if n, err := database.RunMigrations(); err != nil || n != 1 {
			t.Fatalf("RunMigrations pass %d: n=%d err=%v", i, n, err)
		}
		for _, table := range []string{"issue_role_delegations", "issue_verifications"} {
			ok, err := database.tableExists(table)
			if err != nil || !ok {
				t.Fatalf("pass %d: %s missing (err=%v)", i, table, err)
			}
		}
	}
	var mode string
	if err := database.conn.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "truncate" {
		t.Fatalf("journal_mode = %q (err=%v), must stay truncate", mode, err)
	}
}

func TestDelegationSupersedeAndClear(t *testing.T) {
	database, _ := newDelegationTestDB(t)
	issue := "td-abc123"

	if d, err := database.GetActiveDelegation(issue, models.RoleImplementer); err != nil || d != nil {
		t.Fatalf("undeclared: got %+v err=%v", d, err)
	}
	if _, err := database.RecordDelegation(issue, models.RoleImplementer, "impl-a", "ses_orch", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := database.RecordDelegation(issue, models.RoleImplementer, "impl-b", "ses_orch", "", "reassign"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.RecordDelegation(issue, models.RoleReviewer, "rev-1", "ses_orch", "", ""); err != nil {
		t.Fatal(err)
	}
	d, err := database.GetActiveDelegation(issue, models.RoleImplementer)
	if err != nil || d == nil || d.ActorLabel != "impl-b" || d.Reason != "reassign" {
		t.Fatalf("active implementer: %+v err=%v", d, err)
	}

	if err := database.BindDelegationSession(issue, models.RoleImplementer, "impl-b", "ses_b"); err != nil {
		t.Fatal(err)
	}
	if err := database.BindDelegationSession(issue, models.RoleImplementer, "impl-b", "ses_other"); err != nil {
		t.Fatal(err)
	}
	if d, _ := database.GetActiveDelegation(issue, models.RoleImplementer); d.ResolvedSessionID != "ses_b" {
		t.Fatalf("bind must keep the first observed session, got %q", d.ResolvedSessionID)
	}

	if _, err := database.RecordDelegation(issue, models.RoleImplementer, "", "ses_orch", "", "back to inference"); err != nil {
		t.Fatal(err)
	}
	if d, _ := database.GetActiveDelegation(issue, models.RoleImplementer); d != nil {
		t.Fatalf("cleared implementer must read as undeclared, got %+v", d)
	}
	if d, _ := database.GetActiveDelegation(issue, models.RoleReviewer); d == nil || d.ActorLabel != "rev-1" {
		t.Fatalf("clearing implementer must not touch reviewer, got %+v", d)
	}
	history, err := database.ListDelegations(issue)
	if err != nil || len(history) != 4 {
		t.Fatalf("history: %d rows err=%v", len(history), err)
	}
	if _, err := database.RecordDelegation(issue, "owner", "x", "ses_orch", "", ""); err == nil {
		t.Fatal("invalid role must be rejected")
	}
}

func TestVerificationRecordAndList(t *testing.T) {
	database, _ := newDelegationTestDB(t)
	v := &models.Verification{IssueID: "abc123", SessionID: "ses_x", Command: "go test ./...", VCSRef: "abc123", Verdict: models.VerdictPass}
	if err := database.RecordVerification(v); err != nil {
		t.Fatal(err)
	}
	if v.ID == "" || v.IssueID != "td-abc123" {
		t.Fatalf("record must assign id and normalize issue id: %+v", v)
	}
	if err := database.RecordVerification(&models.Verification{IssueID: "td-abc123", Verdict: "maybe"}); err == nil {
		t.Fatal("invalid verdict must be rejected")
	}
	list, err := database.ListVerifications("td-abc123")
	if err != nil || len(list) != 1 || list[0].Command != "go test ./..." || list[0].Verdict != models.VerdictPass {
		t.Fatalf("list: %+v err=%v", list, err)
	}
}

// GitHub #94: the legacy global active work session in config.json must not
// leak to every new agent session; only its owner inherits it.
func TestLegacyActiveWorkSessionOnlyReachesOwner(t *testing.T) {
	database, dir := newDelegationTestDB(t)
	ws := &models.WorkSession{Name: "visual", SessionID: "ses_owner"}
	if err := database.CreateWorkSession(ws); err != nil {
		t.Fatal(err)
	}
	if err := config.SetActiveWorkSession(dir, ws.ID); err != nil {
		t.Fatal(err)
	}
	scope := func(sessionID string) SessionStateScope {
		return SessionStateScope{SessionID: sessionID, ConfigBaseDir: dir, LegacyGetActiveWorkSession: config.GetActiveWorkSession}
	}
	if got, _ := database.GetActiveWorkSession(scope("ses_owner")); got != ws.ID {
		t.Fatalf("owner should inherit legacy ws, got %q", got)
	}
	if got, _ := database.GetActiveWorkSession(scope("ses_other")); got != "" {
		t.Fatalf("other agent must not inherit legacy ws, got %q", got)
	}

	// Two agents each hold their own work session.
	ws2 := &models.WorkSession{Name: "algo", SessionID: "ses_other"}
	if err := database.CreateWorkSession(ws2); err != nil {
		t.Fatal(err)
	}
	if err := database.SetActiveWorkSession(scope("ses_owner"), ws.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.SetActiveWorkSession(scope("ses_other"), ws2.ID); err != nil {
		t.Fatal(err)
	}
	holders, err := database.ListWorkSessionHolders()
	if err != nil || len(holders[ws.ID]) != 1 || len(holders[ws2.ID]) != 1 {
		t.Fatalf("holders: %v err=%v", holders, err)
	}
	if found, err := database.FindOpenWorkSessions("algo"); err != nil || len(found) != 1 || found[0].ID != ws2.ID {
		t.Fatalf("find by name: %+v err=%v", found, err)
	}
}
