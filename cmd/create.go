package cmd

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/marcus/td/internal/config"
	"github.com/marcus/td/internal/dateparse"
	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/output"
	"github.com/marcus/td/internal/session"
	"github.com/marcus/td/internal/vcs"
	"github.com/spf13/cobra"
)

var createCmd = &cobra.Command{
	Use:     "create [title]",
	Aliases: []string{"add", "new"},
	Short:   "Create a new issue",
	Long:    `Create a new issue with optional flags for type, priority, labels, and more.`,
	Example: "  td create \"Add user auth\" --type feature --priority P1\n" +
		"  td create \"Rich markdown issue\" --description-file description.md --acceptance-file acceptance.md\n" +
		"  cat acceptance.md | td create \"Import from stdin\" --acceptance-file -",
	GroupID: "core",
	RunE: func(cmd *cobra.Command, args []string) error {
		// Route "td new task Title" → td create --type task "Title"
		// When first arg is a known type and there are more args, treat it as --type
		if len(args) >= 2 {
			candidate := strings.ToLower(args[0])
			normalized := models.NormalizeType(candidate)
			if models.IsValidType(normalized) {
				typeFlag, _ := cmd.Flags().GetString("type")
				if typeFlag == "" {
					_ = cmd.Flags().Set("type", string(normalized))
				}
				args = args[1:]
			}
		}

		baseDir := getBaseDir()

		// emitErr surfaces a failure. In json mode it stays silent so the
		// top-level Execute() converts the returned error into a single JSON
		// error envelope (avoiding a double-print). In human mode it prints the
		// existing human-oriented error text.
		emitErr := func(format string, args ...interface{}) {
			if !jsonMode(cmd) {
				output.Error(format, args...)
			}
		}
		// emitWarn prints a non-fatal warning in human mode only; in json mode it
		// stays silent so stray text never corrupts the JSON envelope on stdout.
		emitWarn := func(format string, args ...interface{}) {
			if !jsonMode(cmd) {
				output.Warning(format, args...)
			}
		}

		database, err := db.Open(baseDir)
		if err != nil {
			emitErr("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		// Get title from args or flag
		title, _ := cmd.Flags().GetString("title")
		if len(args) > 0 {
			title = args[0]
		}

		if title == "" {
			emitErr("title is required")
			return fmt.Errorf("title is required")
		}

		// Parse type prefix from title if --type not explicitly provided
		var extractedType models.Type
		typeFlag, _ := cmd.Flags().GetString("type")
		if typeFlag == "" {
			extractedType, title = parseTypeFromTitle(title)
		}

		// Validate title quality. A too-short title now produces a non-fatal
		// warning and creation proceeds; generic and over-max titles remain
		// hard errors.
		minLen, maxLen, _ := config.GetTitleLengthLimits(baseDir)
		titleWarning, err := validateTitle(title, minLen, maxLen)
		if err != nil {
			emitErr("%v", err)
			return err
		}
		if titleWarning != "" {
			emitWarn("%s", titleWarning)
		}

		// Build issue
		issue := &models.Issue{
			Title: title,
		}

		// Apply extracted type if no explicit --type
		if extractedType != "" {
			issue.Type = extractedType
		}

		// Type (supports "story" as alias for "feature")
		if t := typeFlag; t != "" {
			issue.Type = models.NormalizeType(t)
			if !models.IsValidType(issue.Type) {
				emitErr("invalid type: %s (valid: bug, feature, task, epic, chore)", t)
				return fmt.Errorf("invalid type: %s", t)
			}
		}

		// Priority (supports numeric: "1" as alias for "P1")
		if p, _ := cmd.Flags().GetString("priority"); p != "" {
			issue.Priority = models.NormalizePriority(p)
			if !models.IsValidPriority(issue.Priority) {
				emitErr("invalid priority: %s (valid: P0, P1, P2, P3, P4)", p)
				return fmt.Errorf("invalid priority: %s", p)
			}
		}

		// Points
		if pts, _ := cmd.Flags().GetInt("points"); pts > 0 {
			if !models.IsValidPoints(pts) {
				emitErr("invalid points: %d (must be Fibonacci: 1,2,3,5,8,13,21)", pts)
				return fmt.Errorf("invalid points")
			}
			issue.Points = pts
		}

		// Labels (support --labels, --label, --tags, --tag)
		// All label flags support repeated flags (-l a -l b) and comma-separated (-l "a,b")
		labelsArr, _ := cmd.Flags().GetStringArray("labels")
		if len(labelsArr) == 0 {
			if arr, _ := cmd.Flags().GetStringArray("label"); len(arr) > 0 {
				labelsArr = arr
			}
		}
		if len(labelsArr) == 0 {
			if arr, _ := cmd.Flags().GetStringArray("tags"); len(arr) > 0 {
				labelsArr = arr
			}
		}
		if len(labelsArr) == 0 {
			if arr, _ := cmd.Flags().GetStringArray("tag"); len(arr) > 0 {
				labelsArr = arr
			}
		}
		if len(labelsArr) > 0 {
			issue.Labels = mergeMultiValueFlag(labelsArr)
		}

		stdinUsed := false

		description, descriptionProvided, nextStdinUsed, err := resolveRichTextField(
			cmd,
			[]string{"description", "desc", "body", "notes"},
			"description-file",
			stdinUsed,
		)
		if err != nil {
			emitErr("%v", err)
			return err
		}
		if descriptionProvided {
			issue.Description = description
		}
		stdinUsed = nextStdinUsed

		acceptance, acceptanceProvided, _, err := resolveRichTextField(
			cmd,
			[]string{"acceptance"},
			"acceptance-file",
			stdinUsed,
		)
		if err != nil {
			emitErr("%v", err)
			return err
		}
		if acceptanceProvided {
			issue.Acceptance = acceptance
		}

		// Parent (supports --parent and --epic)
		issue.ParentID, _ = cmd.Flags().GetString("parent")
		if issue.ParentID == "" {
			if epic, _ := cmd.Flags().GetString("epic"); epic != "" {
				issue.ParentID = epic
			}
		}

		// Minor (allows self-review)
		issue.Minor, _ = cmd.Flags().GetBool("minor")

		// Defer date
		if deferStr, _ := cmd.Flags().GetString("defer"); deferStr != "" {
			parsed, err := dateparse.ParseDate(deferStr)
			if err != nil {
				emitErr("invalid defer date: %v", err)
				return fmt.Errorf("invalid defer date: %v", err)
			}
			issue.DeferUntil = &parsed
		}

		// Due date
		if dueStr, _ := cmd.Flags().GetString("due"); dueStr != "" {
			parsed, err := dateparse.ParseDate(dueStr)
			if err != nil {
				emitErr("invalid due date: %v", err)
				return fmt.Errorf("invalid due date: %v", err)
			}
			issue.DueDate = &parsed
		}

		// Get session BEFORE creating issue (needed for CreatorSession)
		sess, err := session.GetOrCreate(database)
		if err != nil {
			emitErr("failed to create session: %v", err)
			return fmt.Errorf("failed to create session: %w", err)
		}
		issue.CreatorSession = sess.ID

		// Capture current git branch
		gitState, _ := vcs.Current().State()
		if gitState != nil {
			issue.CreatedBranch = gitState.Branch
		}

		// Create the issue (atomic create + action log)
		if err := database.CreateIssueLogged(issue, sess.ID); err != nil {
			emitErr("failed to create issue: %v", err)
			return err
		}

		// Record session action for bypass prevention
		if err := database.RecordSessionAction(issue.ID, sess.ID, models.ActionSessionCreated); err != nil {
			emitWarn("failed to record session history: %v", err)
		}

		// Handle dependencies (support repeated flags and comma-separated)
		if dependsArr, _ := cmd.Flags().GetStringArray("depends-on"); len(dependsArr) > 0 {
			for _, dep := range mergeMultiValueFlag(dependsArr) {
				if err := database.AddDependencyLogged(issue.ID, dep, "depends_on", sess.ID); err != nil {
					emitWarn("failed to add dependency %s: %v", dep, err)
				}
			}
		}

		if blocksArr, _ := cmd.Flags().GetStringArray("blocks"); len(blocksArr) > 0 {
			for _, blocked := range mergeMultiValueFlag(blocksArr) {
				if err := database.AddDependencyLogged(blocked, issue.ID, "depends_on", sess.ID); err != nil {
					emitWarn("failed to add blocks %s: %v", blocked, err)
				}
			}
		}

		if jsonMode(cmd) {
			return output.EmitIssue("created", issue, nil)
		}

		fmt.Printf("CREATED %s\n", issue.ID)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(createCmd)

	createCmd.Flags().String("title", "", "Issue title (max 200 characters)")
	createCmd.Flags().StringP("type", "t", "", "Issue type (bug, feature, task, epic, chore)")
	createCmd.Flags().StringP("priority", "p", "", "Priority (P0, P1, P2, P3, P4)")
	createCmd.Flags().Int("points", 0, "Story points (Fibonacci: 1,2,3,5,8,13,21)")
	createCmd.Flags().StringArrayP("labels", "l", nil, "Labels (repeatable, comma-separated)")
	createCmd.Flags().StringArray("label", nil, "Alias for --labels")
	createCmd.Flags().StringArray("tags", nil, "Alias for --labels")
	createCmd.Flags().StringArray("tag", nil, "Alias for --labels")
	createCmd.Flags().StringP("description", "d", "", "Description text")
	createCmd.Flags().String("desc", "", "Alias for --description")
	createCmd.Flags().String("body", "", "Alias for --description")
	createCmd.Flags().String("notes", "", "Alias for --description")
	createCmd.Flags().String("description-file", "", "Read description from file or - for stdin (preserves formatting)")
	createCmd.Flags().String("acceptance", "", "Acceptance criteria")
	createCmd.Flags().String("acceptance-file", "", "Read acceptance criteria from file or - for stdin (preserves formatting)")
	createCmd.Flags().String("parent", "", "Parent issue ID")
	createCmd.Flags().String("epic", "", "Parent issue ID (alias for --parent)")
	createCmd.Flags().StringArray("depends-on", nil, "Issues this depends on (repeatable, comma-separated)")
	createCmd.Flags().StringArray("blocks", nil, "Issues this blocks (repeatable, comma-separated)")
	createCmd.Flags().Bool("minor", false, "Mark as minor task (allows self-review)")
	createCmd.Flags().String("defer", "", "Defer until date (e.g., +7d, monday, 2026-03-01)")
	createCmd.Flags().String("due", "", "Due date (e.g., friday, +2w, 2026-03-15)")
}

// parseTypeFromTitle extracts type prefix from title (e.g., "epic: Title" → "epic", "Title")
// Returns the extracted type (or empty Type) and the cleaned title
func parseTypeFromTitle(title string) (models.Type, string) {
	// Check for "type: title" pattern
	if idx := strings.Index(title, ":"); idx > 0 && idx < len(title)-1 {
		prefix := strings.TrimSpace(title[:idx])
		prefixLower := strings.ToLower(prefix)

		// Only extract if prefix is a valid type
		normalizedType := models.NormalizeType(prefixLower)
		if models.IsValidType(normalizedType) {
			rest := strings.TrimSpace(title[idx+1:])
			if rest != "" {
				return normalizedType, rest
			}
		}
	}
	return "", title
}

// mergeMultiValueFlag takes a string array from a repeated flag, splits each
// element on commas, trims whitespace, and deduplicates. This allows both
// `-l "a,b"` and `-l a -l b` (and mixed: `-l "a,b" -l c`) to work.
func mergeMultiValueFlag(values []string) []string {
	var result []string
	seen := make(map[string]bool)
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part != "" && !seen[part] {
				seen[part] = true
				result = append(result, part)
			}
		}
	}
	return result
}

// validateTitle checks that the title is descriptive enough. It returns a hard
// error for titles that should abort creation (generic titles, over-max length)
// and a non-empty warning string for soft issues that should be surfaced but
// still allow creation to proceed (under-min length).
func validateTitle(title string, minLength, maxLength int) (warning string, err error) {
	// Generic titles that should be rejected (case-insensitive)
	genericTitles := []string{
		"task", "issue", "bug", "feature", "fix", "update", "change",
		"todo", "work", "item", "thing", "stuff", "test", "new", "add",
	}

	trimmed := strings.TrimSpace(title)
	lower := strings.ToLower(trimmed)

	// Check for exact match with generic titles
	for _, generic := range genericTitles {
		if lower == generic {
			return "", fmt.Errorf("title '%s' is too generic - describe what it does or fixes", title)
		}
	}

	// Check length using rune count (correct for unicode)
	// Use trimmed length to prevent whitespace padding exploit
	runeCount := utf8.RuneCountInString(trimmed)
	// Over-max stays a hard error - move details to the description.
	if runeCount > maxLength {
		return "", fmt.Errorf("title too long (%d chars, max %d) - move details to description", runeCount, maxLength)
	}
	// Under-min is now a warning, not a rejection: surface it but proceed.
	if runeCount < minLength {
		return fmt.Sprintf("title is short (%d chars, recommended %d+) - e.g. 'Fix login timeout' not 'Fix bug'", runeCount, minLength), nil
	}

	return "", nil
}
