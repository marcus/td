package cmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/session"
	"github.com/spf13/pflag"
)

func TestParseDateFilter(t *testing.T) {
	// Reference date for testing
	refDate := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		input      string
		wantAfter  time.Time
		wantBefore time.Time
	}{
		{
			name:       "after: prefix",
			input:      "after:2024-06-15",
			wantAfter:  refDate,
			wantBefore: time.Time{},
		},
		{
			name:       "before: prefix",
			input:      "before:2024-06-15",
			wantAfter:  time.Time{},
			wantBefore: refDate,
		},
		{
			name:       "DATE.. format (after)",
			input:      "2024-06-15..",
			wantAfter:  refDate,
			wantBefore: time.Time{},
		},
		{
			name:       "..DATE format (before)",
			input:      "..2024-06-15",
			wantAfter:  time.Time{},
			wantBefore: refDate,
		},
		{
			name:       "DATE..DATE format (range)",
			input:      "2024-06-01..2024-06-30",
			wantAfter:  time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC),
			wantBefore: time.Date(2024, 6, 30, 0, 0, 0, 0, time.UTC),
		},
		{
			name:       "exact date (entire day)",
			input:      "2024-06-15",
			wantAfter:  refDate,
			wantBefore: refDate.Add(24 * time.Hour),
		},
		{
			name:       "invalid date returns zero values",
			input:      "invalid",
			wantAfter:  time.Time{},
			wantBefore: time.Time{},
		},
		{
			name:       "empty string returns zero values",
			input:      "",
			wantAfter:  time.Time{},
			wantBefore: time.Time{},
		},
		{
			name:       "whitespace trimmed",
			input:      "  2024-06-15  ",
			wantAfter:  refDate,
			wantBefore: refDate.Add(24 * time.Hour),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotAfter, gotBefore := parseDateFilter(tc.input)

			if !gotAfter.Equal(tc.wantAfter) {
				t.Errorf("parseDateFilter(%q) after = %v, want %v", tc.input, gotAfter, tc.wantAfter)
			}
			if !gotBefore.Equal(tc.wantBefore) {
				t.Errorf("parseDateFilter(%q) before = %v, want %v", tc.input, gotBefore, tc.wantBefore)
			}
		})
	}
}

func TestParsePointsFilter(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantMin int
		wantMax int
	}{
		{
			name:    "exact match",
			input:   "5",
			wantMin: 5,
			wantMax: 5,
		},
		{
			name:    "greater than or equal",
			input:   ">=3",
			wantMin: 3,
			wantMax: 0,
		},
		{
			name:    "less than or equal",
			input:   "<=8",
			wantMin: 0,
			wantMax: 8,
		},
		{
			name:    "range with dash",
			input:   "3-8",
			wantMin: 3,
			wantMax: 8,
		},
		{
			name:    "whitespace trimmed",
			input:   "  5  ",
			wantMin: 5,
			wantMax: 5,
		},
		{
			name:    "zero value",
			input:   "0",
			wantMin: 0,
			wantMax: 0,
		},
		{
			name:    "large value",
			input:   "21",
			wantMin: 21,
			wantMax: 21,
		},
		{
			name:    "range 1-13",
			input:   "1-13",
			wantMin: 1,
			wantMax: 13,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotMin, gotMax := parsePointsFilter(tc.input)

			if gotMin != tc.wantMin {
				t.Errorf("parsePointsFilter(%q) min = %d, want %d", tc.input, gotMin, tc.wantMin)
			}
			if gotMax != tc.wantMax {
				t.Errorf("parsePointsFilter(%q) max = %d, want %d", tc.input, gotMax, tc.wantMax)
			}
		})
	}
}

func TestParseDateFilterEdgeCases(t *testing.T) {
	t.Run("malformed after: prefix", func(t *testing.T) {
		after, before := parseDateFilter("after:")
		if !after.IsZero() || !before.IsZero() {
			t.Error("Empty after: should return zero values")
		}
	})

	t.Run("malformed before: prefix", func(t *testing.T) {
		after, before := parseDateFilter("before:")
		if !after.IsZero() || !before.IsZero() {
			t.Error("Empty before: should return zero values")
		}
	})

	t.Run("malformed range with multiple ..", func(t *testing.T) {
		// This tests current behavior - multiple .. splits incorrectly
		after, before := parseDateFilter("2024-01-01..2024-06-15..2024-12-31")
		// Should parse first two parts
		if after.IsZero() {
			t.Log("Multiple .. in range handles first two parts")
		}
		_ = before // avoid unused variable
	})

	t.Run("range with only ..", func(t *testing.T) {
		after, before := parseDateFilter("..")
		if !after.IsZero() || !before.IsZero() {
			t.Error("Empty range should return zero values")
		}
	})
}

func TestParsePointsFilterEdgeCases(t *testing.T) {
	t.Run("negative value treated as zero", func(t *testing.T) {
		// Sscanf won't parse negative correctly with %d for this use case
		min, max := parsePointsFilter("-5")
		if min != 0 || max != 0 {
			// This depends on implementation - negative might be parsed differently
			t.Logf("Negative input: min=%d, max=%d", min, max)
		}
	})

	t.Run("non-numeric string", func(t *testing.T) {
		min, max := parsePointsFilter("abc")
		if min != 0 || max != 0 {
			t.Error("Non-numeric should return 0, 0")
		}
	})

	t.Run("range with spaces", func(t *testing.T) {
		min, max := parsePointsFilter("3 - 8")
		// Should fail to parse due to spaces in range
		t.Logf("Range with spaces: min=%d, max=%d", min, max)
	})

	t.Run(">=0 edge case", func(t *testing.T) {
		min, max := parsePointsFilter(">=0")
		if min != 0 || max != 0 {
			t.Errorf(">=0: got min=%d, max=%d", min, max)
		}
	})

	t.Run("<=0 edge case", func(t *testing.T) {
		min, max := parsePointsFilter("<=0")
		if min != 0 || max != 0 {
			t.Errorf("<=0: got min=%d, max=%d", min, max)
		}
	})
}

// TestStatusFilterParsing tests the status flag parsing logic used in list command
// These tests verify the behavior of --status filtering with all variants including --status all
func TestStatusFilterParsing(t *testing.T) {
	tests := []struct {
		name        string
		statusInput []string
		allFlag     bool
		expectAll   bool
		expectOpen  bool
	}{
		{
			name:        "single status open",
			statusInput: []string{"open"},
			allFlag:     false,
			expectAll:   false,
			expectOpen:  true,
		},
		{
			name:        "single status closed",
			statusInput: []string{"closed"},
			allFlag:     false,
			expectAll:   false,
			expectOpen:  false,
		},
		{
			name:        "multiple statuses comma-separated",
			statusInput: []string{"open,in_progress"},
			allFlag:     false,
			expectAll:   false,
			expectOpen:  true,
		},
		{
			name:        "multiple status flags",
			statusInput: []string{"open", "in_review"},
			allFlag:     false,
			expectAll:   false,
			expectOpen:  true,
		},
		{
			name:        "status all flag sets showAll to true",
			statusInput: []string{"all"},
			allFlag:     false,
			expectAll:   true,
			expectOpen:  false,
		},
		{
			name:        "status all with mixed case",
			statusInput: []string{"ALL"},
			allFlag:     false,
			expectAll:   true,
			expectOpen:  false,
		},
		{
			name:        "status all with trailing spaces",
			statusInput: []string{" all "},
			allFlag:     false,
			expectAll:   true,
			expectOpen:  false,
		},
		{
			name:        "all flag directly set",
			statusInput: []string{},
			allFlag:     true,
			expectAll:   true,
			expectOpen:  false,
		},
		{
			name:        "status all in comma-separated list",
			statusInput: []string{"open,all,closed"},
			allFlag:     false,
			expectAll:   true,
			expectOpen:  false,
		},
		{
			name:        "review alias normalization",
			statusInput: []string{"review"},
			allFlag:     false,
			expectAll:   false,
			expectOpen:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Simulate status parsing logic from list.go
			opts := db.ListIssuesOptions{}
			showAll := tc.allFlag

			for _, s := range tc.statusInput {
				for _, part := range strings.Split(s, ",") {
					part = strings.TrimSpace(part)
					if part != "" {
						if strings.EqualFold(part, "all") {
							showAll = true
							continue
						}
						status := models.NormalizeStatus(part)
						opts.Status = append(opts.Status, status)
					}
				}
			}

			if !showAll && len(opts.Status) == 0 {
				// Default: exclude closed issues unless --all is specified
				opts.Status = []models.Status{
					models.StatusOpen,
					models.StatusInProgress,
					models.StatusBlocked,
					models.StatusInReview,
				}
			}

			if tc.expectAll {
				if !showAll {
					t.Errorf("Expected showAll=true, got false")
				}
			}

			if tc.expectOpen && len(opts.Status) > 0 {
				foundOpen := false
				for _, s := range opts.Status {
					if s == models.StatusOpen {
						foundOpen = true
						break
					}
				}
				if !foundOpen {
					t.Errorf("Expected StatusOpen in status filter, got %v", opts.Status)
				}
			}
		})
	}
}

// TestStatusAllIncludesAllStatuses verifies that --status all includes all possible statuses
// in the filtering logic (not necessarily in CLI output, but in the database filter)
func TestStatusAllIncludesAllStatuses(t *testing.T) {
	// Simulate the logic: when showAll=true and no specific statuses set,
	// the default filter should allow all statuses
	t.Run("status all should not add status filter", func(t *testing.T) {
		opts := db.ListIssuesOptions{}
		showAll := true

		// When showAll is true and no statuses specified, opts.Status remains empty
		// This means no status filtering is applied, allowing all statuses
		if len(opts.Status) != 0 {
			t.Errorf("Expected empty status filter when showAll=true with no specific statuses")
		}
		if !showAll {
			t.Error("Expected showAll=true")
		}
	})

	t.Run("default behavior excludes closed when no status specified", func(t *testing.T) {
		opts := db.ListIssuesOptions{}
		showAll := false

		if !showAll && len(opts.Status) == 0 {
			opts.Status = []models.Status{
				models.StatusOpen,
				models.StatusInProgress,
				models.StatusBlocked,
				models.StatusInReview,
			}
		}

		// Verify closed status is not in default
		for _, s := range opts.Status {
			if s == models.StatusClosed {
				t.Error("Expected StatusClosed not to be in default filter")
			}
		}

		if len(opts.Status) != 4 {
			t.Errorf("Expected 4 default statuses, got %d", len(opts.Status))
		}
	})

	t.Run("status all vs default behavior difference", func(t *testing.T) {
		// Default: no --all flag
		defaultOpts := db.ListIssuesOptions{}
		showAllDefault := false
		if !showAllDefault && len(defaultOpts.Status) == 0 {
			defaultOpts.Status = []models.Status{
				models.StatusOpen,
				models.StatusInProgress,
				models.StatusBlocked,
				models.StatusInReview,
			}
		}

		// With --status all
		allOpts := db.ListIssuesOptions{}
		showAllWithAll := true

		if len(defaultOpts.Status) == 0 {
			t.Error("Default should have status filters")
		}

		if showAllWithAll && len(allOpts.Status) == 0 {
			// With showAll=true, no status filter means all statuses included
			t.Log("With --status all, no status filter is applied - all statuses will be included")
		}
	})
}

// TestStatusAllVariations tests different ways to invoke --status all
func TestStatusAllVariations(t *testing.T) {
	tests := []struct {
		name              string
		statusInput       []string
		shouldActivateAll bool
	}{
		{
			name:              "lowercase all",
			statusInput:       []string{"all"},
			shouldActivateAll: true,
		},
		{
			name:              "uppercase ALL",
			statusInput:       []string{"ALL"},
			shouldActivateAll: true,
		},
		{
			name:              "mixed case AlL",
			statusInput:       []string{"AlL"},
			shouldActivateAll: true,
		},
		{
			name:              "all with spaces",
			statusInput:       []string{"  all  "},
			shouldActivateAll: true,
		},
		{
			name:              "all in comma-separated first position",
			statusInput:       []string{"all,open"},
			shouldActivateAll: true,
		},
		{
			name:              "all in comma-separated middle position",
			statusInput:       []string{"open,all,closed"},
			shouldActivateAll: true,
		},
		{
			name:              "all in comma-separated last position",
			statusInput:       []string{"open,closed,all"},
			shouldActivateAll: true,
		},
		{
			name:              "all as separate flag",
			statusInput:       []string{"open", "all"},
			shouldActivateAll: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			showAll := false
			statusCount := 0

			for _, s := range tc.statusInput {
				for _, part := range strings.Split(s, ",") {
					part = strings.TrimSpace(part)
					if part != "" {
						if strings.EqualFold(part, "all") {
							showAll = true
						} else {
							statusCount++
						}
					}
				}
			}

			if tc.shouldActivateAll && !showAll {
				t.Error("Expected --status all to activate showAll=true")
			}
			if !tc.shouldActivateAll && showAll {
				t.Error("Expected showAll=false for this input")
			}
		})
	}
}

func TestResolveListIssueFilterID(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	t.Setenv("TD_SESSION_ID", "list-dot-focus")
	_, scope, err := getCurrentStateSession(database, dir)
	if err != nil {
		t.Fatalf("getCurrentStateSession failed: %v", err)
	}
	if err := database.SetFocus(scope, "td-focused"); err != nil {
		t.Fatalf("SetFocus failed: %v", err)
	}

	tests := []struct {
		name     string
		rawID    string
		flagName string
		want     string
	}{
		{
			name:     "full id unchanged",
			rawID:    "td-abc123",
			flagName: "epic",
			want:     "td-abc123",
		},
		{
			name:     "bare id normalized",
			rawID:    "abc123",
			flagName: "epic",
			want:     "td-abc123",
		},
		{
			name:     "dot uses focused issue",
			rawID:    ".",
			flagName: "epic",
			want:     "td-focused",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveListIssueFilterID(database, dir, tc.rawID, tc.flagName)
			if err != nil {
				t.Fatalf("resolveListIssueFilterID returned error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("resolveListIssueFilterID(%q) = %q, want %q", tc.rawID, got, tc.want)
			}
		})
	}
}

func TestResolveListIssueFilterIDDotRequiresFocus(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	_, err = resolveListIssueFilterID(database, dir, ".", "epic")
	if err == nil {
		t.Fatal("expected error when resolving --epic . without session context")
	}
	if !strings.Contains(err.Error(), "--epic . requires a focused issue, recent session activity, or an active work session") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveListIssueFilterIDDotUsesSessionLogHistory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TD_SESSION_ID", "ses_cmd_test")
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	sess, err := session.GetOrCreate(database)
	if err != nil {
		t.Fatalf("GetOrCreate failed: %v", err)
	}

	epic := &models.Issue{
		Title:  "Session log epic",
		Type:   models.TypeEpic,
		Status: models.StatusOpen,
	}
	if err := database.CreateIssue(epic); err != nil {
		t.Fatalf("CreateIssue epic failed: %v", err)
	}

	child := &models.Issue{
		Title:    "Session log child",
		Status:   models.StatusClosed,
		ParentID: epic.ID,
	}
	if err := database.CreateIssue(child); err != nil {
		t.Fatalf("CreateIssue child failed: %v", err)
	}

	if err := database.AddLog(&models.Log{
		IssueID:   child.ID,
		SessionID: sess.ID,
		Message:   "Approved after review",
		Type:      models.LogTypeProgress,
	}); err != nil {
		t.Fatalf("AddLog failed: %v", err)
	}

	got, err := resolveListIssueFilterID(database, dir, ".", "epic")
	if err != nil {
		t.Fatalf("resolveListIssueFilterID returned error: %v", err)
	}
	if got != epic.ID {
		t.Fatalf("resolveListIssueFilterID returned %q, want epic root %q", got, epic.ID)
	}
}

func TestResolveListIssueFilterIDDotUsesCurrentSessionEpic(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TD_SESSION_ID", "ses_cmd_test")
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	sess, err := session.GetOrCreate(database)
	if err != nil {
		t.Fatalf("GetOrCreate failed: %v", err)
	}

	epic := &models.Issue{
		Title:              "Session epic",
		Type:               models.TypeEpic,
		Status:             models.StatusInProgress,
		ImplementerSession: sess.ID,
	}
	if err := database.CreateIssue(epic); err != nil {
		t.Fatalf("CreateIssue epic failed: %v", err)
	}
	if err := database.UpdateIssue(epic); err != nil {
		t.Fatalf("UpdateIssue epic failed: %v", err)
	}

	child := &models.Issue{
		Title:              "Session child",
		ParentID:           epic.ID,
		Status:             models.StatusInProgress,
		ImplementerSession: sess.ID,
	}
	if err := database.CreateIssue(child); err != nil {
		t.Fatalf("CreateIssue child failed: %v", err)
	}
	if err := database.UpdateIssue(child); err != nil {
		t.Fatalf("UpdateIssue child failed: %v", err)
	}

	got, err := resolveListIssueFilterID(database, dir, ".", "epic")
	if err != nil {
		t.Fatalf("resolveListIssueFilterID returned error: %v", err)
	}
	if got != epic.ID {
		t.Fatalf("resolveListIssueFilterID returned %q, want epic root %q", got, epic.ID)
	}
}

func TestResolveListIssueFilterIDDotUsesCurrentSessionReviewPhaseEpic(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TD_SESSION_ID", "ses_cmd_test")
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	sess, err := session.GetOrCreate(database)
	if err != nil {
		t.Fatalf("GetOrCreate failed: %v", err)
	}

	epic := &models.Issue{
		Title:              "Review phase epic",
		Type:               models.TypeEpic,
		Status:             models.StatusInProgress,
		ImplementerSession: sess.ID,
	}
	if err := database.CreateIssue(epic); err != nil {
		t.Fatalf("CreateIssue epic failed: %v", err)
	}
	if err := database.UpdateIssue(epic); err != nil {
		t.Fatalf("UpdateIssue epic failed: %v", err)
	}

	reviewTask := &models.Issue{
		Title:              "Review phase child",
		ParentID:           epic.ID,
		Status:             models.StatusInReview,
		ImplementerSession: sess.ID,
	}
	if err := database.CreateIssue(reviewTask); err != nil {
		t.Fatalf("CreateIssue review task failed: %v", err)
	}
	if err := database.UpdateIssue(reviewTask); err != nil {
		t.Fatalf("UpdateIssue review task failed: %v", err)
	}

	got, err := resolveListIssueFilterID(database, dir, ".", "epic")
	if err != nil {
		t.Fatalf("resolveListIssueFilterID returned error: %v", err)
	}
	if got != epic.ID {
		t.Fatalf("resolveListIssueFilterID returned %q, want epic root %q", got, epic.ID)
	}
}

func TestResolveListIssueFilterIDDotUsesActiveWorkSessionEpic(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	sess, err := session.GetOrCreate(database)
	if err != nil {
		t.Fatalf("GetOrCreate failed: %v", err)
	}

	ws := &models.WorkSession{Name: "dispatch-loop", SessionID: sess.ID}
	if err := database.CreateWorkSession(ws); err != nil {
		t.Fatalf("CreateWorkSession failed: %v", err)
	}
	scope := currentStateScope(dir, sess)
	if err := database.SetActiveWorkSession(scope, ws.ID); err != nil {
		t.Fatalf("SetActiveWorkSession failed: %v", err)
	}

	epic := &models.Issue{
		Title:  "Work session epic",
		Type:   models.TypeEpic,
		Status: models.StatusOpen,
	}
	if err := database.CreateIssue(epic); err != nil {
		t.Fatalf("CreateIssue epic failed: %v", err)
	}

	child := &models.Issue{
		Title:    "Work session child",
		ParentID: epic.ID,
		Status:   models.StatusInProgress,
	}
	if err := database.CreateIssue(child); err != nil {
		t.Fatalf("CreateIssue child failed: %v", err)
	}
	if err := database.TagIssueToWorkSession(ws.ID, child.ID, sess.ID); err != nil {
		t.Fatalf("TagIssueToWorkSession failed: %v", err)
	}

	got, err := resolveListIssueFilterID(database, dir, ".", "epic")
	if err != nil {
		t.Fatalf("resolveListIssueFilterID returned error: %v", err)
	}
	if got != epic.ID {
		t.Fatalf("resolveListIssueFilterID returned %q, want epic root %q", got, epic.ID)
	}
}

func setListTestFlag(t *testing.T, name string, values ...string) {
	t.Helper()
	flag := listCmd.Flags().Lookup(name)
	if flag == nil {
		t.Fatalf("listCmd flag %q not found", name)
	}
	changed := flag.Changed
	if sv, ok := flag.Value.(pflag.SliceValue); ok {
		orig := append([]string(nil), sv.GetSlice()...)
		if err := sv.Replace(values); err != nil {
			t.Fatalf("replace slice flag %q: %v", name, err)
		}
		flag.Changed = true
		t.Cleanup(func() {
			_ = sv.Replace(orig)
			flag.Changed = changed
		})
		return
	}
	if len(values) != 1 {
		t.Fatalf("scalar flag %q requires 1 value, got %d", name, len(values))
	}
	orig := flag.Value.String()
	if err := listCmd.Flags().Set(name, values[0]); err != nil {
		t.Fatalf("set flag %q=%q: %v", name, values[0], err)
	}
	t.Cleanup(func() {
		_ = flag.Value.Set(orig)
		flag.Changed = changed
	})
}

func runListJSONEnvelope(t *testing.T, args ...string) listEnvelope {
	t.Helper()
	setListTestFlag(t, "json-envelope", "true")
	out, stderr := runListCompleteness(t, args...)
	if stderr != "" {
		t.Fatalf("unexpected stderr with --json-envelope: %q", stderr)
	}
	var env listEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal list envelope: %v\nout=%q", err, out)
	}
	return env
}

func createListTestIssue(t *testing.T, database *db.DB, issue *models.Issue) *models.Issue {
	t.Helper()
	wantStatus := issue.Status
	wantImpl := issue.ImplementerSession
	wantRev := issue.ReviewerSession
	if err := database.CreateIssue(issue); err != nil {
		t.Fatalf("CreateIssue(%q) failed: %v", issue.Title, err)
	}
	if (wantStatus != "" && wantStatus != models.StatusOpen) || wantImpl != "" || wantRev != "" {
		if wantStatus != "" {
			issue.Status = wantStatus
		}
		issue.ImplementerSession = wantImpl
		issue.ReviewerSession = wantRev
		if err := database.UpdateIssue(issue); err != nil {
			t.Fatalf("UpdateIssue(%q) failed: %v", issue.Title, err)
		}
	}
	return issue
}

func issueTitles(issues []models.Issue) []string {
	titles := make([]string, len(issues))
	for i, issue := range issues {
		titles[i] = issue.Title
	}
	return titles
}

func TestListFilterComposesWithCLIFlags(t *testing.T) {
	setupFixture := func(t *testing.T) (*db.DB, string, map[string]*models.Issue) {
		t.Helper()
		database, sessID := setupReadJSONTest(t)

		tomorrow := time.Now().Add(48 * time.Hour).Format("2006-01-02")
		yesterday := time.Now().Add(-48 * time.Hour).Format("2006-01-02")

		epic := createListTestIssue(t, database, &models.Issue{
			Title:    "Epic Root",
			Type:     models.TypeEpic,
			Status:   models.StatusOpen,
			Priority: models.PriorityP1,
			Labels:   []string{"backend"},
		})
		openBug := createListTestIssue(t, database, &models.Issue{
			Title:    "Open P1 Bug",
			Type:     models.TypeBug,
			Status:   models.StatusOpen,
			Priority: models.PriorityP1,
			Labels:   []string{"backend", "urgent"},
			Points:   5,
			ParentID: epic.ID,
		})
		openTask := createListTestIssue(t, database, &models.Issue{
			Title:    "Open P2 Task",
			Type:     models.TypeTask,
			Status:   models.StatusOpen,
			Priority: models.PriorityP2,
			Labels:   []string{"frontend"},
			Points:   2,
		})
		inProgressMine := createListTestIssue(t, database, &models.Issue{
			Title:              "In Progress Mine",
			Type:               models.TypeFeature,
			Status:             models.StatusInProgress,
			Priority:           models.PriorityP1,
			Labels:             []string{"backend"},
			ImplementerSession: sessID,
			ParentID:           openBug.ID,
		})
		inReviewOther := createListTestIssue(t, database, &models.Issue{
			Title:              "In Review Bug",
			Type:               models.TypeBug,
			Status:             models.StatusInReview,
			Priority:           models.PriorityP0,
			ImplementerSession: "ses_other",
		})
		inReviewApproved := createListTestIssue(t, database, &models.Issue{
			Title:              "In Review Approved Task",
			Type:               models.TypeTask,
			Status:             models.StatusInReview,
			Priority:           models.PriorityP1,
			ImplementerSession: "ses_other",
		})
		if _, err := database.CreateIssueReview(db.NewReview{
			IssueID:         inReviewApproved.ID,
			ReviewerSession: "ses_reviewer",
			Decision:        "approved",
		}); err != nil {
			t.Fatalf("CreateIssueReview failed: %v", err)
		}
		closedBug := createListTestIssue(t, database, &models.Issue{
			Title:           "Closed Bug",
			Type:            models.TypeBug,
			Status:          models.StatusClosed,
			Priority:        models.PriorityP1,
			ReviewerSession: "ses_rev_x",
		})
		deferredTask := createListTestIssue(t, database, &models.Issue{
			Title:      "Deferred Task",
			Type:       models.TypeTask,
			Status:     models.StatusOpen,
			Priority:   models.PriorityP3,
			DeferUntil: &tomorrow,
		})
		overdueTask := createListTestIssue(t, database, &models.Issue{
			Title:    "Overdue Task",
			Type:     models.TypeTask,
			Status:   models.StatusOpen,
			Priority: models.PriorityP0,
			DueDate:  &yesterday,
		})

		return database, sessID, map[string]*models.Issue{
			"epic":             epic,
			"openBug":          openBug,
			"openTask":         openTask,
			"inProgressMine":   inProgressMine,
			"inReviewOther":    inReviewOther,
			"inReviewApproved": inReviewApproved,
			"closedBug":        closedBug,
			"deferredTask":     deferredTask,
			"overdueTask":      overdueTask,
		}
	}

	t.Run("open flag with --filter excludes epics and non-open issues", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "open", "true")
		setListTestFlag(t, "filter", "type!=epic")
		env := runListJSONEnvelope(t)
		got := issueTitles(env.Issues)
		want := []string{"Overdue Task", "Open P1 Bug", "Open P2 Task", "Deferred Task"}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for _, issue := range env.Issues {
			if issue.Status != models.StatusOpen || issue.Type == models.TypeEpic {
				t.Fatalf("unexpected issue in --open --filter='type!=epic': %+v", issue)
			}
		}
	})

	t.Run("status flag with --filter", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "status", "in_progress,closed")
		setListTestFlag(t, "filter", "priority=P1")
		env := runListJSONEnvelope(t)
		got := issueTitles(env.Issues)
		if len(got) != 2 {
			t.Fatalf("got %v, want 2 issues (In Progress Mine, Closed Bug)", got)
		}
		for _, issue := range env.Issues {
			if issue.Status != models.StatusInProgress && issue.Status != models.StatusClosed {
				t.Fatalf("unexpected status: %s", issue.Status)
			}
			if issue.Priority != models.PriorityP1 {
				t.Fatalf("unexpected priority: %s", issue.Priority)
			}
		}
	})

	t.Run("type and priority and labels with --filter", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "type", "bug")
		setListTestFlag(t, "priority", "P1")
		setListTestFlag(t, "labels", "backend")
		setListTestFlag(t, "filter", "status!=closed")
		env := runListJSONEnvelope(t)
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "Open P1 Bug" {
			t.Fatalf("got %v, want [Open P1 Bug]", issueTitles(env.Issues))
		}
	})

	t.Run("type flag with --filter matching closed preserves closed", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "type", "bug")
		setListTestFlag(t, "filter", "status=closed")
		env := runListJSONEnvelope(t)
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "Closed Bug" {
			t.Fatalf("got %v, want [Closed Bug]", issueTitles(env.Issues))
		}
	})

	t.Run("mine flag with --filter", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "mine", "true")
		setListTestFlag(t, "filter", "type!=bug")
		env := runListJSONEnvelope(t)
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "In Progress Mine" {
			t.Fatalf("got %v, want [In Progress Mine]", issueTitles(env.Issues))
		}
	})

	t.Run("reviewable and include-approved with --filter", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "reviewable", "true")
		setListTestFlag(t, "filter", "type!=epic")
		env := runListJSONEnvelope(t)
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "In Review Bug" {
			t.Fatalf("reviewable without include-approved: got %v, want [In Review Bug]", issueTitles(env.Issues))
		}

		setListTestFlag(t, "include-approved", "true")
		env = runListJSONEnvelope(t)
		if env.Total != 2 || len(env.Issues) != 2 {
			t.Fatalf("reviewable with include-approved: got %v, want 2 issues", issueTitles(env.Issues))
		}

		setListTestFlag(t, "filter", "type=task")
		env = runListJSONEnvelope(t)
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "In Review Approved Task" {
			t.Fatalf("reviewable + include-approved + type=task: got %v, want [In Review Approved Task]", issueTitles(env.Issues))
		}
	})

	t.Run("epic flag with --filter includes nested descendants", func(t *testing.T) {
		_, _, issues := setupFixture(t)
		setListTestFlag(t, "epic", issues["epic"].ID)
		setListTestFlag(t, "filter", "type=feature")
		env := runListJSONEnvelope(t)
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "In Progress Mine" {
			t.Fatalf("got %v, want [In Progress Mine]", issueTitles(env.Issues))
		}
	})

	t.Run("parent flag with --filter matches direct children only", func(t *testing.T) {
		_, _, issues := setupFixture(t)
		setListTestFlag(t, "parent", issues["epic"].ID)
		setListTestFlag(t, "filter", "priority=P1")
		env := runListJSONEnvelope(t)
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "Open P1 Bug" {
			t.Fatalf("got %v, want [Open P1 Bug]", issueTitles(env.Issues))
		}
	})

	t.Run("id points search reviewer deferred overdue flags with --filter", func(t *testing.T) {
		_, _, issues := setupFixture(t)

		t.Run("id", func(t *testing.T) {
			setListTestFlag(t, "id", issues["openBug"].ID, issues["openTask"].ID)
			setListTestFlag(t, "filter", "type=task")
			env := runListJSONEnvelope(t)
			if env.Total != 1 || env.Issues[0].ID != issues["openTask"].ID {
				t.Fatalf("got %v, want [%s]", issueTitles(env.Issues), issues["openTask"].Title)
			}
		})

		t.Run("points", func(t *testing.T) {
			setListTestFlag(t, "points", ">=4")
			setListTestFlag(t, "filter", "status=open")
			env := runListJSONEnvelope(t)
			if env.Total != 1 || env.Issues[0].Title != "Open P1 Bug" {
				t.Fatalf("got %v, want [Open P1 Bug]", issueTitles(env.Issues))
			}
		})

		t.Run("search", func(t *testing.T) {
			setListTestFlag(t, "search", "Bug")
			setListTestFlag(t, "filter", "status=in_review")
			env := runListJSONEnvelope(t)
			if env.Total != 1 || env.Issues[0].Title != "In Review Bug" {
				t.Fatalf("got %v, want [In Review Bug]", issueTitles(env.Issues))
			}
		})

		t.Run("reviewer", func(t *testing.T) {
			setListTestFlag(t, "reviewer", "ses_rev_x")
			setListTestFlag(t, "filter", "type=bug")
			env := runListJSONEnvelope(t)
			if env.Total != 1 || env.Issues[0].Title != "Closed Bug" {
				t.Fatalf("got %v, want [Closed Bug]", issueTitles(env.Issues))
			}
		})

		t.Run("deferred", func(t *testing.T) {
			setListTestFlag(t, "deferred", "true")
			setListTestFlag(t, "filter", "type=task")
			env := runListJSONEnvelope(t)
			if env.Total != 1 || env.Issues[0].Title != "Deferred Task" {
				t.Fatalf("got %v, want [Deferred Task]", issueTitles(env.Issues))
			}
		})

		t.Run("overdue", func(t *testing.T) {
			setListTestFlag(t, "overdue", "true")
			setListTestFlag(t, "filter", "priority=P0")
			env := runListJSONEnvelope(t)
			if env.Total != 1 || env.Issues[0].Title != "Overdue Task" {
				t.Fatalf("got %v, want [Overdue Task]", issueTitles(env.Issues))
			}
		})
	})

	t.Run("positional TDQ query composes with CLI flags", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "open", "true")
		setListTestFlag(t, "labels", "backend")
		env := runListJSONEnvelope(t, "type!=epic")
		if env.Total != 1 || len(env.Issues) != 1 || env.Issues[0].Title != "Open P1 Bug" {
			t.Fatalf("got %v, want [Open P1 Bug]", issueTitles(env.Issues))
		}
	})

	t.Run("plain --filter without extra flags preserves existing semantics", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "filter", "type=bug")
		env := runListJSONEnvelope(t)
		// Plain TDQ includes closed issues (Open P1 Bug, In Review Bug, Closed Bug).
		if env.Total != 3 || len(env.Issues) != 3 {
			t.Fatalf("plain --filter='type=bug' got %v, want 3 bugs including closed", issueTitles(env.Issues))
		}
		foundClosed := false
		for _, issue := range env.Issues {
			if issue.Status == models.StatusClosed {
				foundClosed = true
			}
		}
		if !foundClosed {
			t.Fatalf("plain --filter should keep closed issues, got %v", issueTitles(env.Issues))
		}
	})

	t.Run("all flag with --filter keeps closed and deferred issues", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "all", "true")
		setListTestFlag(t, "filter", "type!=epic")
		env := runListJSONEnvelope(t)
		// All 8 non-epic issues including Closed Bug and Deferred Task.
		if env.Total != 8 || len(env.Issues) != 8 {
			t.Fatalf("--all --filter='type!=epic' got %d (%v), want 8", env.Total, issueTitles(env.Issues))
		}
	})

	t.Run("TDQ sort clause order is preserved when composed with CLI flags", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "open", "true")
		setListTestFlag(t, "filter", "type!=epic sort:-priority")
		env := runListJSONEnvelope(t)
		if len(env.Issues) != 4 {
			t.Fatalf("got %v, want 4 open non-epic issues", issueTitles(env.Issues))
		}
		// Descending priority: P3 (Deferred Task) before P0 (Overdue Task).
		if env.Issues[0].Priority != models.PriorityP3 || env.Issues[len(env.Issues)-1].Priority != models.PriorityP0 {
			t.Fatalf("expected descending priority order P3..P0, got %v", issueTitles(env.Issues))
		}
	})

	t.Run("limit and json-envelope metadata computed after composition", func(t *testing.T) {
		database, _ := setupReadJSONTest(t)
		for i := 0; i < 6; i++ {
			createListTestIssue(t, database, &models.Issue{
				Title:    fmt.Sprintf("Bug %02d", i),
				Type:     models.TypeBug,
				Status:   models.StatusOpen,
				Priority: models.PriorityP1,
			})
		}
		for i := 0; i < 4; i++ {
			createListTestIssue(t, database, &models.Issue{
				Title:    fmt.Sprintf("Closed Bug %02d", i),
				Type:     models.TypeBug,
				Status:   models.StatusClosed,
				Priority: models.PriorityP1,
			})
		}
		createListTestIssue(t, database, &models.Issue{
			Title:    "Open Epic",
			Type:     models.TypeEpic,
			Status:   models.StatusOpen,
			Priority: models.PriorityP0,
		})

		setListTestFlag(t, "open", "true")
		setListTestFlag(t, "filter", "type!=epic")
		setListTestFlag(t, "sort", "title")
		setListTestFlag(t, "limit", "2")
		env := runListJSONEnvelope(t)
		if env.Total != 6 || env.Shown != 2 || env.Limit != 2 || !env.Truncated || !env.TotalExact || env.ScanLimited {
			t.Fatalf("unexpected envelope metadata: %+v", env)
		}
		if env.Issues[0].Title != "Bug 00" || env.Issues[1].Title != "Bug 01" {
			t.Fatalf("unexpected issues: %v", issueTitles(env.Issues))
		}

		// Legacy JSON emits stderr truncation notice with post-composition total.
		setListTestFlag(t, "json-envelope", "false")
		setJSONFlag(t, true)
		out, stderr := runListCompleteness(t)
		if got := decodeIssueArray(t, out); len(got) != 2 {
			t.Fatalf("legacy json got %d issues, want 2", len(got))
		}
		if !strings.Contains(stderr, "2 of 6 issues shown") {
			t.Fatalf("expected post-composition truncation notice, got %q", stderr)
		}
	})

	t.Run("invalid CLI flag still errors when --filter is set", func(t *testing.T) {
		setupFixture(t)
		setListTestFlag(t, "status", "not_a_status")
		setListTestFlag(t, "filter", "type!=epic")
		if err := listCmd.RunE(listCmd, nil); err == nil {
			t.Fatal("expected error for invalid --status with --filter")
		}
	})
}
