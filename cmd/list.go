package cmd

import (
	"fmt"
	"strings"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/output"
	"github.com/marcus/td/internal/query"
	"github.com/marcus/td/internal/session"
	"github.com/spf13/cobra"
)

var listCmd = &cobra.Command{
	Use:     "list [filters]",
	Aliases: []string{"ls"},
	Short:   "List issues matching given filters",
	Long: `List issues matching flags or a TDQ query. By default, show up to 50 issues.
Use --limit 0 to remove the output limit; --all includes closed and deferred
issues and does not change the limit.

--json preserves the issue-array format. --json-envelope emits issues, total,
shown, limit, truncated, total_exact, and scan_limited for pagination-aware callers.
TDQ queries inspect at most 10,000 issues, even with --limit 0. When that scan
cap is reached, total is a lower bound, total_exact is false, and scan_limited
is true. Legacy JSON and text output report incomplete results on stderr.`,
	GroupID: "core",
	RunE: func(cmd *cobra.Command, args []string) error {
		limit, _ := cmd.Flags().GetInt("limit")
		if limit < 0 {
			return fmt.Errorf("--limit must be non-negative (0 means unlimited)")
		}
		jsonEnvelope, _ := cmd.Flags().GetBool("json-envelope")
		baseDir := getBaseDir()

		database, err := db.Open(baseDir)
		if err != nil {
			output.Error("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		// Handle --filter flag (TDQ query expression)
		filterQuery, _ := cmd.Flags().GetString("filter")
		filterFlagProvided := cmd.Flags().Changed("filter")
		positionalQuery := ""
		if len(args) > 0 {
			positionalQuery = strings.TrimSpace(strings.Join(args, " "))
		}

		// Error if --filter provided but empty
		if filterFlagProvided && filterQuery == "" {
			output.Error("--filter requires a non-empty query expression")
			return fmt.Errorf("--filter requires a non-empty query expression")
		}

		if filterQuery != "" && positionalQuery != "" {
			output.Error("cannot use both --filter and positional query")
			return fmt.Errorf("cannot use both --filter and positional query")
		}

		queryStr := filterQuery
		if positionalQuery != "" {
			queryStr = positionalQuery
		}

		hasTDQ := queryStr != ""

		opts := db.ListIssuesOptions{}
		hasExplicitFilter := false

		// Check if --all flag is set
		showAll, _ := cmd.Flags().GetBool("all")

		// Parse status filter (supports both --status open --status closed and --status open,closed)
		// Also accepts "review" as alias for "in_review" and "all" to show all statuses
		if statusStr, _ := cmd.Flags().GetStringArray("status"); len(statusStr) > 0 {
			for _, s := range statusStr {
				// Split on comma to support --status in_progress,in_review
				for _, part := range strings.Split(s, ",") {
					part = strings.TrimSpace(part)
					if part != "" {
						// Handle "all" as special value to show all statuses
						if strings.EqualFold(part, "all") {
							showAll = true
							continue
						}
						status := models.NormalizeStatus(part)
						if !models.IsValidStatus(status) {
							output.Error("invalid status: %s (valid: open, in_progress, blocked, in_review, closed, all)", part)
							return fmt.Errorf("invalid status: %s", part)
						}
						opts.Status = append(opts.Status, status)
						hasExplicitFilter = true
					}
				}
			}
		}
		if !hasTDQ && !showAll && len(opts.Status) == 0 {
			// Default (non-TDQ only): exclude closed issues unless --all is specified.
			// When a TDQ query is given, the expression decides the base set and only
			// explicit CLI filter flags narrow it further.
			opts.Status = []models.Status{
				models.StatusOpen,
				models.StatusInProgress,
				models.StatusBlocked,
				models.StatusInReview,
			}
		}

		// Parse type filter (accepts "story" as alias for "feature")
		if typeStr, _ := cmd.Flags().GetStringArray("type"); len(typeStr) > 0 {
			for _, t := range typeStr {
				typ := models.NormalizeType(t)
				if !models.IsValidType(typ) {
					output.Error("invalid type: %s (valid: bug, feature, task, epic, chore)", t)
					return fmt.Errorf("invalid type: %s", t)
				}
				opts.Type = append(opts.Type, typ)
				hasExplicitFilter = true
			}
		}

		// Parse ID filter
		if ids, _ := cmd.Flags().GetStringArray("id"); len(ids) > 0 {
			opts.IDs = ids
			hasExplicitFilter = true
		}

		// Parse labels filter
		if labels, _ := cmd.Flags().GetStringArray("labels"); len(labels) > 0 {
			opts.Labels = labels
			hasExplicitFilter = true
		}

		// Priority filter
		opts.Priority, _ = cmd.Flags().GetString("priority")
		if opts.Priority != "" {
			hasExplicitFilter = true
		}

		// Points filter
		if pointsStr, _ := cmd.Flags().GetString("points"); pointsStr != "" {
			opts.PointsMin, opts.PointsMax = parsePointsFilter(pointsStr)
			if opts.PointsMin > 0 || opts.PointsMax > 0 {
				hasExplicitFilter = true
			}
		}

		// Search filter
		opts.Search, _ = cmd.Flags().GetString("search")
		if opts.Search != "" {
			hasExplicitFilter = true
		}

		// Implementer/reviewer filters
		opts.Implementer, _ = cmd.Flags().GetString("implementer")
		if opts.Implementer != "" {
			hasExplicitFilter = true
		}
		opts.Reviewer, _ = cmd.Flags().GetString("reviewer")
		if opts.Reviewer != "" {
			hasExplicitFilter = true
		}

		// Parent filter
		if parentID, _ := cmd.Flags().GetString("parent"); parentID != "" {
			resolvedParentID, err := resolveListIssueFilterID(database, baseDir, parentID, "parent")
			if err != nil {
				output.Error("%v", err)
				return err
			}
			opts.ParentID = resolvedParentID
			hasExplicitFilter = true
		}

		// Epic filter
		if epicID, _ := cmd.Flags().GetString("epic"); epicID != "" {
			resolvedEpicID, err := resolveListIssueFilterID(database, baseDir, epicID, "epic")
			if err != nil {
				output.Error("%v", err)
				return err
			}
			opts.EpicID = resolvedEpicID
			hasExplicitFilter = true
		}

		// Reviewable filter
		var reviewableMode bool
		var reviewableIncludeApproved bool
		var reviewableSessionID string
		if reviewable, _ := cmd.Flags().GetBool("reviewable"); reviewable {
			sess, err := session.GetOrCreate(database)
			if err != nil {
				output.Error("%v", err)
				return err
			}
			reviewOpts := reviewableByOptions(getBaseDir(), sess.ID)
			opts.ReviewableBy = reviewOpts.ReviewableBy
			opts.BalancedReviewPolicy = reviewOpts.BalancedReviewPolicy
			opts.ReviewPolicyMode = reviewOpts.ReviewPolicyMode
			reviewableMode = true
			reviewableIncludeApproved, _ = cmd.Flags().GetBool("include-approved")
			reviewableSessionID = sess.ID
			hasExplicitFilter = true
		}

		// Mine filter (issues where current session is implementer)
		if mine, _ := cmd.Flags().GetBool("mine"); mine {
			sess, err := session.GetOrCreate(database)
			if err != nil {
				output.Error("%v", err)
				return err
			}
			opts.Implementer = sess.ID
			hasExplicitFilter = true
		}

		// Open shorthand (--open is equivalent to --status open)
		if open, _ := cmd.Flags().GetBool("open"); open {
			opts.Status = []models.Status{models.StatusOpen}
			hasExplicitFilter = true
		}

		// Date filters
		if created, _ := cmd.Flags().GetString("created"); created != "" {
			opts.CreatedAfter, opts.CreatedBefore = parseDateFilter(created)
			if !opts.CreatedAfter.IsZero() || !opts.CreatedBefore.IsZero() {
				hasExplicitFilter = true
			}
		}
		if updated, _ := cmd.Flags().GetString("updated"); updated != "" {
			opts.UpdatedAfter, opts.UpdatedBefore = parseDateFilter(updated)
			if !opts.UpdatedAfter.IsZero() || !opts.UpdatedBefore.IsZero() {
				hasExplicitFilter = true
			}
		}
		if closed, _ := cmd.Flags().GetString("closed"); closed != "" {
			opts.ClosedAfter, opts.ClosedBefore = parseDateFilter(closed)
			if !opts.ClosedAfter.IsZero() || !opts.ClosedBefore.IsZero() {
				hasExplicitFilter = true
			}
		}

		// Sorting
		opts.SortBy, _ = cmd.Flags().GetString("sort")
		opts.SortDesc, _ = cmd.Flags().GetBool("reverse")

		// Fetch all matches so the count and limit reflect every filter.
		// In particular, reviewable approvals and TDQ+flag compositions must be
		// filtered before limiting.

		// Temporal filters (GTD deferral)
		deferred, _ := cmd.Flags().GetBool("deferred")
		overdue, _ := cmd.Flags().GetBool("overdue")
		surfacing, _ := cmd.Flags().GetBool("surfacing")
		dueSoon, _ := cmd.Flags().GetBool("due-soon")

		if deferred {
			opts.DeferredOnly = true
			hasExplicitFilter = true
		} else if overdue {
			opts.OverdueOnly = true
			hasExplicitFilter = true
		} else if surfacing {
			opts.SurfacingOnly = true
			hasExplicitFilter = true
		} else if dueSoon {
			opts.DueSoonDays = 3
			hasExplicitFilter = true
		} else if !hasTDQ && !showAll {
			opts.ExcludeDeferred = true
		}

		var issues []models.Issue
		var scanLimited bool
		readyReviews := make(map[string]*models.IssueReview)

		if hasTDQ {
			sess, _ := session.GetOrCreate(database)
			sessionID := ""
			if sess != nil {
				sessionID = sess.ID
			}

			// Evaluate TDQ with Limit: 0 so we can compose with any explicit CLI
			// filter flags before counting totals and applying --limit.
			result, err := query.ExecuteDetailed(database, queryStr, sessionID, query.ExecuteOptions{
				Limit:    0,
				SortBy:   opts.SortBy,
				SortDesc: opts.SortDesc,
			})
			if err != nil {
				output.Error("Query error: %v", err)
				return err
			}

			scanLimited = result.ScanLimited
			issues = result.Issues

			if hasExplicitFilter && len(issues) > 0 {
				cliIssues, err := database.ListIssues(opts)
				if err != nil {
					output.Error("failed to list issues: %v", err)
					return err
				}
				if reviewableMode {
					cliIssues, readyReviews, err = listReviewableIssues(database, opts, cliIssues, reviewableSessionID, reviewableIncludeApproved)
					if err != nil {
						return err
					}
				}
				issues = intersectIssuesByID(issues, cliIssues)
			}
		} else {
			issues, err = database.ListIssues(opts)
			if err != nil {
				output.Error("failed to list issues: %v", err)
				return err
			}

			if reviewableMode {
				issues, readyReviews, err = listReviewableIssues(database, opts, issues, reviewableSessionID, reviewableIncludeApproved)
				if err != nil {
					return err
				}
			}
		}

		total := len(issues)
		if limit > 0 && len(issues) > limit {
			issues = issues[:limit]
		}
		metadata := newListEnvelope(issues, total, limit, scanLimited)
		if jsonEnvelope {
			return output.JSON(metadata)
		}
		defer metadata.notice(cmd)

		// Output format (supports --json, --long, --short, and --format)
		format, _ := cmd.Flags().GetString("format")
		jsonOutput := jsonMode(cmd)
		if format == "json" || jsonOutput {
			return output.JSON(jsonList(issues))
		}

		long, _ := cmd.Flags().GetBool("long")
		if format == "long" || long {
			for _, issue := range issues {
				logs, _ := database.GetLogs(issue.ID, 5)
				handoff, _ := database.GetLatestHandoff(issue.ID)
				fmt.Print(output.FormatIssueLong(output.SanitizedForDisplay(&issue), logs, handoff))
				fmt.Println("---")
			}
			return nil
		}

		// Short format (default). Under --reviewable split into awaiting/
		// ready-to-close buckets.
		if reviewableMode {
			awaiting := make([]models.Issue, 0, len(issues))
			ready := make([]models.Issue, 0)
			for _, issue := range issues {
				if readyReviews[issue.ID] != nil {
					ready = append(ready, issue)
				} else {
					awaiting = append(awaiting, issue)
				}
			}
			if len(awaiting) > 0 {
				fmt.Printf("AWAITING YOUR REVIEW (%d):\n", len(awaiting))
				for _, issue := range awaiting {
					fmt.Printf("  %s\n", output.FormatIssueShort(&issue))
				}
			}
			if reviewableIncludeApproved && len(ready) > 0 {
				if len(awaiting) > 0 {
					fmt.Println()
				}
				fmt.Printf("READY TO CLOSE (%d) — approval already recorded:\n", len(ready))
				for _, issue := range ready {
					rev := readyReviews[issue.ID]
					fmt.Printf("  %s  (reviewed by: %s)\n", output.FormatIssueShort(&issue), rev.ReviewerSession)
				}
			}
			if len(awaiting) == 0 && len(ready) == 0 {
				fmt.Println("No issues found")
			}
			return nil
		}

		for _, issue := range issues {
			fmt.Println(output.FormatIssueShort(&issue))
		}

		if len(issues) == 0 {
			fmt.Println("No issues found")
		}

		return nil
	},
}

// listEnvelope reports completeness without changing the legacy JSON array.
// Total is a lower bound when the TDQ engine reaches its scan cap.
type listEnvelope struct {
	Issues      []models.Issue `json:"issues"`
	Total       int            `json:"total"`
	Shown       int            `json:"shown"`
	Limit       int            `json:"limit"`
	Truncated   bool           `json:"truncated"`
	TotalExact  bool           `json:"total_exact"`
	ScanLimited bool           `json:"scan_limited"`
}

func newListEnvelope(issues []models.Issue, total, limit int, scanLimited bool) listEnvelope {
	return listEnvelope{
		Issues: jsonList(issues), Total: total, Shown: len(issues), Limit: limit,
		Truncated:  total > len(issues) || scanLimited,
		TotalExact: !scanLimited, ScanLimited: scanLimited,
	}
}

func (result listEnvelope) notice(cmd *cobra.Command) {
	if result.ScanLimited {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%d of at least %d matching issues shown; TDQ scan cap (%d issues) reached, total unknown. Use ordinary list flags for a complete result; --limit 0 removes only the output limit.\n", result.Shown, result.Total, query.DefaultMaxResults)
	} else if result.Truncated {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%d of %d issues shown; use --limit N or --limit 0 to show more.\n", result.Shown, result.Total)
	}
}

// intersectIssuesByID preserves the order of primary while keeping only issues
// whose ID also appears in allowedIssues.
func intersectIssuesByID(primary, allowedIssues []models.Issue) []models.Issue {
	allowed := make(map[string]bool, len(allowedIssues))
	for _, issue := range allowedIssues {
		allowed[issue.ID] = true
	}
	result := make([]models.Issue, 0, len(primary))
	for _, issue := range primary {
		if allowed[issue.ID] {
			result = append(result, issue)
		}
	}
	return result
}

// Filter recorded approvals before limiting, and combine the two review buckets
// through the same database sorting path used for every other list.
func listReviewableIssues(database *db.DB, opts db.ListIssuesOptions, issues []models.Issue, sessionID string, includeApproved bool) ([]models.Issue, map[string]*models.IssueReview, error) {
	readyReviews := make(map[string]*models.IssueReview)
	ids := make([]string, 0, len(issues))
	for _, issue := range issues {
		rev, err := database.GetActiveApprovalReview(issue.ID)
		if err != nil {
			return nil, nil, err
		}
		if rev == nil {
			ids = append(ids, issue.ID)
		} else if includeApproved && closerAllowed(&issue, sessionID, rev) {
			ids = append(ids, issue.ID)
			readyReviews[issue.ID] = rev
		}
	}
	if includeApproved {
		readyOpts := opts
		readyOpts.ReviewableBy = ""
		readyOpts.ReadyToCloseBy = sessionID
		readyIssues, err := database.ListIssues(readyOpts)
		if err != nil {
			return nil, nil, err
		}
		for _, issue := range readyIssues {
			if readyReviews[issue.ID] != nil {
				continue
			}
			rev, err := database.GetActiveApprovalReview(issue.ID)
			if err != nil {
				return nil, nil, err
			}
			if rev != nil {
				ids = append(ids, issue.ID)
				readyReviews[issue.ID] = rev
			}
		}
	}
	if len(ids) == 0 {
		return nil, readyReviews, nil
	}
	opts.IDs = ids
	opts.ReviewableBy = ""
	opts.ReadyToCloseBy = ""
	filtered, err := database.ListIssues(opts)
	return filtered, readyReviews, err
}

// listShortcutResult holds the result of a shortcut list operation
type listShortcutResult struct {
	issues []models.Issue
}

// runListShortcut is the shared core for all list shortcut commands
func runListShortcut(opts db.ListIssuesOptions) (*listShortcutResult, error) {
	baseDir := getBaseDir()

	database, err := db.Open(baseDir)
	if err != nil {
		output.Error("%v", err)
		return nil, err
	}
	defer func() { _ = database.Close() }()

	issues, err := database.ListIssues(opts)
	if err != nil {
		output.Error("failed to list issues: %v", err)
		return nil, err
	}

	return &listShortcutResult{issues: issues}, nil
}

var reviewableCmd = &cobra.Command{
	Use:   "reviewable",
	Short: "Show issues awaiting review that you can review",
	Long: `Show issues the current session can independently review.

An issue is reviewable by the current session when the issue is in_review and
the session has no implementation involvement on it (no 'started' / 'unstarted'
history, and it isn't the current implementer).

By default this EXCLUDES issues that already have a recorded approval review —
those belong in a separate "ready to close" bucket. Pass --include-approved to
also surface reviewed issues the current session can close. Under
review_policy_mode=delegated, any session can close after an independent
approval exists; non-reviewer closes require --reason.

Examples:
  td reviewable                       # Issues you can review now
  td reviewable --include-approved    # Also show reviewed issues you can close`,
	GroupID: "shortcuts",
	RunE: func(cmd *cobra.Command, args []string) error {
		baseDir := getBaseDir()
		database, err := db.Open(baseDir)
		if err != nil {
			output.Error("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		sess, err := session.GetOrCreate(database)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		includeApproved, _ := cmd.Flags().GetBool("include-approved")

		result, err := runListShortcut(reviewableByOptions(baseDir, sess.ID))
		if err != nil {
			return err
		}

		// Split reviewable issues into "awaiting review"; ready-to-close has
		// its own query because implementers and review-requesters can be valid
		// closers even though they are not reviewable reviewers.
		awaiting := make([]models.Issue, 0, len(result.issues))
		for _, issue := range result.issues {
			rev, _ := database.GetActiveApprovalReview(issue.ID)
			if rev == nil {
				awaiting = append(awaiting, issue)
				continue
			}
		}

		readyToClose := make([]models.Issue, 0)
		readyReviews := make(map[string]*models.IssueReview)
		if includeApproved {
			readyResult, err := runListShortcut(readyToCloseByOptions(baseDir, sess.ID))
			if err != nil {
				return err
			}
			for _, issue := range readyResult.issues {
				rev, _ := database.GetActiveApprovalReview(issue.ID)
				if rev == nil {
					continue
				}
				readyToClose = append(readyToClose, issue)
				readyReviews[issue.ID] = rev
			}
		}

		// Two buckets cannot be a bare array without losing which is which, so
		// --json emits the same object shape `td status --json` already uses for
		// its in_review section: named keys whose values are plain issue arrays.
		if jsonMode(cmd) {
			return output.JSON(map[string]interface{}{
				"awaiting":       jsonList(awaiting),
				"ready_to_close": jsonList(readyToClose),
			})
		}

		if len(awaiting) > 0 {
			fmt.Printf("AWAITING YOUR REVIEW (%d):\n", len(awaiting))
			for _, issue := range awaiting {
				fmt.Printf("  %s  (impl: %s)\n", output.FormatIssueShort(&issue), issue.ImplementerSession)
			}
		}

		if includeApproved && len(readyToClose) > 0 {
			if len(awaiting) > 0 {
				fmt.Println()
			}
			fmt.Printf("READY TO CLOSE (%d) — approval already recorded:\n", len(readyToClose))
			for _, issue := range readyToClose {
				rev := readyReviews[issue.ID]
				fmt.Printf("  %s  (impl: %s, reviewed by: %s)\n", output.FormatIssueShort(&issue), issue.ImplementerSession, rev.ReviewerSession)
			}
		}

		if len(awaiting) == 0 && len(readyToClose) == 0 {
			if includeApproved {
				fmt.Println("No issues awaiting your review or ready to close")
			} else {
				fmt.Println("No issues awaiting your review (try --include-approved for reviewed issues you can close)")
			}
		}
		return nil
	},
}

// closerAllowed reports whether the issue has the active approval needed for
// delegated close. This is a lightweight local check used by reviewable /
// status / context surfaces; the authoritative decision lives in
// reviewpolicy.EvaluateCloseEligibility.
func closerAllowed(issue *models.Issue, sessionID string, rev *models.IssueReview) bool {
	return sessionID != "" && issue != nil && rev != nil
}

var blockedListCmd = &cobra.Command{
	Use:     "blocked",
	Short:   "List blocked issues",
	GroupID: "shortcuts",
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := runListShortcut(db.ListIssuesOptions{
			Status: []models.Status{models.StatusBlocked},
		})
		if err != nil {
			return err
		}

		if jsonMode(cmd) {
			return output.JSON(jsonList(result.issues))
		}

		for _, issue := range result.issues {
			fmt.Println(output.FormatIssueShort(&issue))
		}

		if len(result.issues) == 0 {
			fmt.Println("No blocked issues")
		}
		return nil
	},
}

var inReviewCmd = &cobra.Command{
	Use:     "in-review",
	Aliases: []string{"ir"},
	Short:   "List all issues currently in review",
	GroupID: "shortcuts",
	RunE: func(cmd *cobra.Command, args []string) error {
		database, err := db.Open(getBaseDir())
		if err != nil {
			output.Error("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		sess, err := session.GetOrCreate(database)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		result, err := runListShortcut(db.ListIssuesOptions{
			Status: []models.Status{models.StatusInReview},
			SortBy: "priority",
		})
		if err != nil {
			return err
		}

		// Bare issue array, identical in shape to `td list --json`. The human
		// "[reviewable]" marker is deliberately not folded in as a synthetic
		// field: `td reviewable --json` is the machine-readable answer to that
		// question, and inventing an issue field here would make an issue from
		// this command differ from an issue from every other command.
		if jsonMode(cmd) {
			return output.JSON(jsonList(result.issues))
		}

		reviewable, _ := database.ListIssues(reviewableByOptions(getBaseDir(), sess.ID))
		reviewableIDs := make(map[string]bool, len(reviewable))
		for _, r := range reviewable {
			reviewableIDs[r.ID] = true
		}

		for _, issue := range result.issues {
			reviewable := ""
			if reviewableIDs[issue.ID] {
				reviewable = " [reviewable]"
			}
			fmt.Printf("%s  (impl: %s)%s\n", output.FormatIssueShort(&issue), issue.ImplementerSession, reviewable)
		}

		if len(result.issues) == 0 {
			fmt.Println("No issues in review")
		}
		return nil
	},
}

var readyCmd = &cobra.Command{
	Use:     "ready",
	Short:   "List open issues sorted by priority",
	GroupID: "shortcuts",
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := runListShortcut(db.ListIssuesOptions{
			Status:             []models.Status{models.StatusOpen},
			SortBy:             "priority",
			ExcludeHasOpenDeps: true,
		})
		if err != nil {
			return err
		}

		if jsonMode(cmd) {
			return output.JSON(jsonList(result.issues))
		}

		for _, issue := range result.issues {
			fmt.Println(output.FormatIssueShort(&issue))
		}

		if len(result.issues) == 0 {
			fmt.Println("No open issues")
		}
		return nil
	},
}

var nextCmd = &cobra.Command{
	Use:     "next",
	Short:   "Show highest-priority open issue",
	GroupID: "shortcuts",
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := runListShortcut(db.ListIssuesOptions{
			Status:             []models.Status{models.StatusOpen},
			SortBy:             "priority",
			Limit:              1,
			ExcludeHasOpenDeps: true,
		})
		if err != nil {
			return err
		}

		// `next` answers a singular question, so --json emits one issue object
		// (same field names as `td list --json` / `td show --json`) rather than
		// a one-element array. "no open issues" is null: unlike an empty list
		// there is nothing to iterate, and null cannot be confused with a
		// result.
		if jsonMode(cmd) {
			if len(result.issues) == 0 {
				return output.JSON(nil)
			}
			return output.JSON(&result.issues[0])
		}

		if len(result.issues) == 0 {
			fmt.Println("No open issues")
			return nil
		}

		issue := result.issues[0]
		fmt.Println(output.FormatIssueShort(&issue))
		fmt.Println()
		fmt.Printf("Run `td start %s` to begin working on this issue.\n", issue.ID)
		return nil
	},
}

var deletedCmd = &cobra.Command{
	Use:     "deleted",
	Short:   "Show soft-deleted issues",
	GroupID: "shortcuts",
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := runListShortcut(db.ListIssuesOptions{
			OnlyDeleted: true,
		})
		if err != nil {
			return err
		}

		if jsonOutput := jsonMode(cmd); jsonOutput {
			return output.JSON(jsonList(result.issues))
		}

		for _, issue := range result.issues {
			fmt.Println(output.FormatIssueDeleted(&issue))
		}

		if len(result.issues) == 0 {
			fmt.Println("No deleted issues")
		}
		return nil
	},
}

func parsePointsFilter(s string) (min, max int) {
	s = strings.TrimSpace(s)

	if strings.HasPrefix(s, ">=") {
		if n, err := fmt.Sscanf(strings.TrimPrefix(s, ">="), "%d", &min); n != 1 || err != nil {
			return 0, 0 // Invalid format, no filter
		}
		return min, 0
	}
	if strings.HasPrefix(s, "<=") {
		if n, err := fmt.Sscanf(strings.TrimPrefix(s, "<="), "%d", &max); n != 1 || err != nil {
			return 0, 0
		}
		return 0, max
	}
	if strings.Contains(s, "-") {
		parts := strings.Split(s, "-")
		if len(parts) == 2 {
			n1, _ := fmt.Sscanf(parts[0], "%d", &min)
			n2, _ := fmt.Sscanf(parts[1], "%d", &max)
			if n1 == 1 && n2 == 1 {
				return min, max
			}
			return 0, 0
		}
	}

	// Exact match
	var exact int
	if n, err := fmt.Sscanf(s, "%d", &exact); n != 1 || err != nil {
		return 0, 0
	}
	return exact, exact
}

func parseDateFilter(s string) (after, before time.Time) {
	s = strings.TrimSpace(s)

	// Handle "after:DATE" format
	if strings.HasPrefix(s, "after:") {
		dateStr := strings.TrimPrefix(s, "after:")
		after, _ = time.Parse("2006-01-02", dateStr)
		return after, time.Time{}
	}

	// Handle "before:DATE" format
	if strings.HasPrefix(s, "before:") {
		dateStr := strings.TrimPrefix(s, "before:")
		before, _ = time.Parse("2006-01-02", dateStr)
		return time.Time{}, before
	}

	// Handle "DATE.." format (after)
	if strings.HasSuffix(s, "..") {
		dateStr := strings.TrimSuffix(s, "..")
		after, _ = time.Parse("2006-01-02", dateStr)
		return after, time.Time{}
	}

	// Handle "..DATE" format (before)
	if strings.HasPrefix(s, "..") {
		dateStr := strings.TrimPrefix(s, "..")
		before, _ = time.Parse("2006-01-02", dateStr)
		return time.Time{}, before
	}

	// Handle "DATE..DATE" format (range)
	if strings.Contains(s, "..") {
		parts := strings.Split(s, "..")
		if len(parts) == 2 {
			after, _ = time.Parse("2006-01-02", parts[0])
			before, _ = time.Parse("2006-01-02", parts[1])
			return after, before
		}
	}

	// Exact date - treat as entire day
	date, err := time.Parse("2006-01-02", s)
	if err == nil {
		return date, date.Add(24 * time.Hour)
	}

	return time.Time{}, time.Time{}
}

func resolveListIssueFilterID(database *db.DB, baseDir, rawID, flagName string) (string, error) {
	trimmedID := strings.TrimSpace(rawID)
	if trimmedID == "" {
		return "", nil
	}

	if trimmedID == "." {
		sess, scope, err := getCurrentStateSession(database, baseDir)
		if err != nil {
			return "", fmt.Errorf("resolve --%s . session: %w", flagName, err)
		}

		focusedID, err := database.GetFocus(scope)
		if err != nil {
			return "", fmt.Errorf("resolve --%s .: %w", flagName, err)
		}
		if strings.TrimSpace(focusedID) == "" {
			var resolveErr error
			if resolvedID, err := resolveListIssueFilterFromSession(database, sess.ID); err == nil && resolvedID != "" {
				return resolvedID, nil
			} else if err != nil {
				resolveErr = err
			}

			if resolvedID, err := resolveListIssueFilterFromWorkSession(database, scope); err == nil && resolvedID != "" {
				return resolvedID, nil
			} else if err != nil {
				resolveErr = err
			}

			if resolveErr != nil {
				return "", fmt.Errorf("--%s . requires a focused issue, recent session activity, or an active work session: %w", flagName, resolveErr)
			}
			return "", fmt.Errorf("--%s . requires a focused issue, recent session activity, or an active work session", flagName)
		}
		return db.NormalizeIssueID(focusedID), nil
	}

	return db.NormalizeIssueID(trimmedID), nil
}

func resolveListIssueFilterFromSession(database *db.DB, sessionID string) (string, error) {
	issues, err := database.ListIssues(db.ListIssuesOptions{
		// Review-phase work still needs to resolve the epic root when the
		// current session has already moved the issue into review.
		Status:      []models.Status{models.StatusInProgress, models.StatusInReview},
		Implementer: sessionID,
	})
	if err != nil {
		return "", err
	}
	if resolved, err := resolveCommonIssueRootAncestorID(database, issueIDsFromIssues(issues)); err != nil || resolved != "" {
		return resolved, err
	}

	// Fall back to the session's logged issue history so the dot path keeps
	// working after review transitions have cleared the focused work item.
	sessionLogIDs, err := database.GetIssueSessionLog(sessionID)
	if err != nil {
		return "", err
	}

	return resolveCommonIssueRootAncestorID(database, sessionLogIDs)
}

func resolveListIssueFilterFromWorkSession(database *db.DB, scope db.SessionStateScope) (string, error) {
	wsID, err := database.GetActiveWorkSession(scope)
	if err != nil || strings.TrimSpace(wsID) == "" {
		return "", err
	}

	issueIDs, err := database.GetWorkSessionIssues(wsID)
	if err != nil {
		return "", err
	}

	return resolveCommonIssueRootAncestorID(database, issueIDs)
}

func issueIDsFromIssues(issues []models.Issue) []string {
	ids := make([]string, 0, len(issues))
	for _, issue := range issues {
		ids = append(ids, issue.ID)
	}
	return ids
}

func resolveCommonIssueRootAncestorID(database *db.DB, issueIDs []string) (string, error) {
	resolved := ""
	for _, issueID := range issueIDs {
		rootID, err := resolveIssueRootAncestorID(database, issueID)
		if err != nil {
			return "", err
		}
		if rootID == "" {
			continue
		}
		if resolved == "" {
			resolved = rootID
			continue
		}
		if resolved != rootID {
			return "", fmt.Errorf("multiple issue roots found")
		}
	}
	return resolved, nil
}

func resolveIssueRootAncestorID(database *db.DB, issueID string) (string, error) {
	currentID := db.NormalizeIssueID(strings.TrimSpace(issueID))
	if currentID == "" {
		return "", nil
	}

	seen := map[string]bool{}
	for {
		if seen[currentID] {
			return "", fmt.Errorf("cycle detected while resolving issue root for %s", currentID)
		}
		seen[currentID] = true

		issue, err := database.GetIssue(currentID)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(issue.ParentID) == "" {
			return issue.ID, nil
		}
		currentID = issue.ParentID
	}
}

func init() {
	rootCmd.AddCommand(listCmd)
	rootCmd.AddCommand(reviewableCmd)
	rootCmd.AddCommand(blockedListCmd)
	rootCmd.AddCommand(inReviewCmd)
	rootCmd.AddCommand(readyCmd)
	rootCmd.AddCommand(nextCmd)
	rootCmd.AddCommand(deletedCmd)

	listCmd.Flags().StringArrayP("id", "i", nil, "Filter by issue IDs")
	listCmd.Flags().StringArrayP("status", "s", nil, "Status filter")
	listCmd.Flags().StringArrayP("type", "t", nil, "Type filter")
	listCmd.Flags().StringArrayP("labels", "l", nil, "Labels filter")
	listCmd.Flags().StringP("priority", "p", "", "Priority filter")
	listCmd.Flags().String("points", "", "Points filter")
	listCmd.Flags().StringP("search", "q", "", "Search title/description")
	listCmd.Flags().String("implementer", "", "Filter by implementer session")
	listCmd.Flags().String("reviewer", "", "Filter by reviewer session")
	listCmd.Flags().Bool("reviewable", false, "Show issues you can review")
	listCmd.Flags().Bool("include-approved", false, "With --reviewable: also show issues with recorded approval that you can close")
	reviewableCmd.Flags().Bool("include-approved", false, "Also show issues with recorded approval that you can close")
	listCmd.Flags().String("parent", "", "Filter by parent issue ID")
	listCmd.Flags().String("epic", "", "Filter by epic (shows all tasks within epic)")
	listCmd.Flags().BoolP("mine", "m", false, "Show issues where you are the implementer")
	listCmd.Flags().BoolP("open", "o", false, "Show only open issues (shorthand for --status open)")
	listCmd.Flags().String("created", "", "Created date filter")
	listCmd.Flags().String("updated", "", "Updated date filter")
	listCmd.Flags().String("closed", "", "Closed date filter")
	listCmd.Flags().String("sort", "", "Sort by field")
	listCmd.Flags().BoolP("reverse", "r", false, "Reverse sort order")
	listCmd.Flags().IntP("limit", "n", 50, "Maximum issues shown (0 = unlimited; TDQ scan cap still applies)")
	listCmd.Flags().Bool("json-envelope", false, "JSON object with issues and count/truncation metadata")
	listCmd.Flags().Bool("long", false, "Detailed output")
	listCmd.Flags().Bool("short", false, "Compact output (default)")
	listCmd.Flags().BoolP("all", "a", false, "Include closed and deferred issues")

	listCmd.Flags().Bool("deferred", false, "Show only currently deferred tasks")
	listCmd.Flags().Bool("overdue", false, "Show tasks past their due date")
	listCmd.Flags().Bool("surfacing", false, "Show tasks that just resurfaced (previously deferred)")
	listCmd.Flags().Bool("due-soon", false, "Show tasks due within 3 days")

	listCmd.Flags().String("format", "", "Output format (short, long, json)")
	listCmd.Flags().Bool("no-pager", false, "Disable paging (no-op, td list does not page)")
	listCmd.Flags().StringP("filter", "f", "", "TDQ query expression (e.g., 'status=open AND type=bug')")
}
