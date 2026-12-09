package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/features"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/workdir"
	"github.com/spf13/cobra"
)

const completionMaxIssues = 200

var (
	completionsOnce sync.Once

	nonClosedStatuses = []models.Status{
		models.StatusOpen,
		models.StatusInProgress,
		models.StatusInReview,
		models.StatusBlocked,
	}

	statusCompletions = []string{
		"open\tReady to start",
		"in_progress\tCurrently being worked on",
		"in_review\tSubmitted for review",
		"blocked\tWaiting on a blocker",
		"closed\tCompleted",
	}

	listStatusCompletions = append(append([]string(nil), statusCompletions...), "all\tAll statuses including closed")

	typeCompletions = []string{
		"bug\tDefect or regression",
		"feature\tNew capability or story",
		"task\tGeneral work item",
		"epic\tLarge initiative grouping issues",
		"chore\tMaintenance or housekeeping",
	}

	logTypeCompletions = []string{
		"progress\tGeneral progress update",
		"blocker\tImpediment blocking progress",
		"decision\tDesign or implementation decision",
		"hypothesis\tWorking theory under investigation",
		"tried\tApproach attempted",
		"result\tObserved outcome or measurement",
		"orchestration\tMulti-agent coordination note",
	}

	priorityCompletions = []string{
		"P0\tCritical",
		"P1\tHigh",
		"P2\tMedium",
		"P3\tLow",
		"P4\tMinimal",
	}

	listSortCompletions = []string{
		"priority\tSort by priority (P0 first)",
		"created_at\tSort by creation time",
		"updated_at\tSort by last update time",
		"id\tSort by issue ID",
		"title\tSort by title",
		"status\tSort by status",
		"type\tSort by issue type",
		"points\tSort by story points",
		"closed_at\tSort by close time",
		"defer_until\tSort by deferral date",
		"due_date\tSort by due date",
	}

	configKeyDescriptions = map[string]string{
		"sync.url":                "Sync server base URL",
		"sync.enabled":            "Legacy sync flag (use sync.auto.enabled for auto-sync)",
		"sync.auto.enabled":       "Enable or disable automatic sync (true/false)",
		"sync.auto.debounce":      "Debounce duration after mutations (e.g. 3s)",
		"sync.auto.interval":      "Periodic background sync interval (e.g. 5m)",
		"sync.auto.pull":          "Automatically pull remote changes (true/false)",
		"sync.auto.on_start":      "Automatically sync on command start (true/false)",
		"sync.snapshot_threshold": "Event count before snapshot compaction",
	}

	boolConfigKeys = map[string]bool{
		"sync.enabled":       true,
		"sync.auto.enabled":  true,
		"sync.auto.pull":     true,
		"sync.auto.on_start": true,
	}

	reviewPolicyModeCompletions = []string{
		"strict\tIndependent reviewer required; no creator review",
		"balanced\tIndependent reviewer required; creator may review external work",
		"delegated\tIndependent review required; any session may close after approval",
		"trusted\tDefault honesty-based review model",
	}
)

func init() {
	// Register completions during Cobra initialization, after every cmd/*.go
	// init() has registered all subcommands and flags regardless of file order.
	cobra.OnInitialize(registerCompletions)
}

// isCompletionCommandName reports whether name is a Cobra shell-completion command.
func isCompletionCommandName(name string) bool {
	switch name {
	case cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd, "completion":
		return true
	default:
		return false
	}
}

// isCompletionCommand reports whether cmd is a completion request or completion script generator.
func isCompletionCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if isCompletionCommandName(c.Name()) {
			return true
		}
	}
	return false
}

// isCompletionInvocation reports whether raw CLI args invoke Cobra shell completion.
func isCompletionInvocation(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if arg == "-w" || arg == "--work-dir" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return isCompletionCommandName(arg)
	}
	return false
}

// registerCompletions attaches dynamic ValidArgsFunction and flag completion
// handlers across td commands. Safe to call multiple times.
func registerCompletions() {
	completionsOnce.Do(func() {
		_ = rootCmd.MarkPersistentFlagDirname("work-dir")

		// Workflow & lifecycle positional issue ID completions
		startCmd.ValidArgsFunction = completeStartArgs
		handoffCmd.ValidArgsFunction = completeFirstArgIssues(models.StatusInProgress)
		unstartCmd.ValidArgsFunction = completeMultiArgIssues(models.StatusInProgress)
		approveCmd.ValidArgsFunction = completeMultiArgIssues(models.StatusInReview)
		rejectCmd.ValidArgsFunction = completeMultiArgIssues(models.StatusInReview)
		reviewCmd.ValidArgsFunction = completeReviewArgs
		closeCmd.ValidArgsFunction = completeMultiArgIssues(nonClosedStatuses...)
		blockCmd.ValidArgsFunction = completeMultiArgIssues(nonClosedStatuses...)
		unblockCmd.ValidArgsFunction = completeMultiArgIssues(models.StatusBlocked)
		reopenCmd.ValidArgsFunction = completeMultiArgIssues(models.StatusClosed)
		restoreCmd.ValidArgsFunction = completeDeletedIssueArgs

		deferCmd.ValidArgsFunction = completeFirstArgIssues(nonClosedStatuses...)
		dueCmd.ValidArgsFunction = completeFirstArgIssues(nonClosedStatuses...)
		focusCmd.ValidArgsFunction = completeFirstArgIssues(nonClosedStatuses...)

		// General non-deleted issue ID commands (active issues first, then closed)
		showCmd.ValidArgsFunction = completeAllNonDeletedMultiArg
		updateCmd.ValidArgsFunction = completeAllNonDeletedMultiArg
		deleteCmd.ValidArgsFunction = completeAllNonDeletedMultiArg

		logCmd.ValidArgsFunction = completeLogArgs
		linkCmd.ValidArgsFunction = completeLinkArgs
		unlinkCmd.ValidArgsFunction = completeUnlinkArgs
		filesCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		commentCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		commentsCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		commentsAddCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		treeCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		historyCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		delegateCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		verifyCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		blockedByCmd.ValidArgsFunction = completeAllNonDeletedFirstArg
		dependsOnCmd.ValidArgsFunction = completeAllNonDeletedFirstArg

		// Dependency commands
		depCmd.ValidArgsFunction = completeDepArgs
		depAddCmd.ValidArgsFunction = completeAllNonDeletedMultiArg
		depRmCmd.ValidArgsFunction = completeDepRmArgs

		// Work session issue commands
		wsTagCmd.ValidArgsFunction = completeMultiArgIssues(nonClosedStatuses...)
		wsUntagCmd.ValidArgsFunction = completeAllNonDeletedMultiArg

		// Board completions
		boardShowCmd.ValidArgsFunction = completeBoardFirstArg(true)
		boardEditCmd.ValidArgsFunction = completeBoardFirstArg(true)
		boardDeleteCmd.ValidArgsFunction = completeBoardFirstArg(false)
		boardMoveCmd.ValidArgsFunction = completeBoardThenIssueArgs
		boardUnpositionCmd.ValidArgsFunction = completeBoardThenIssueArgs

		// Config & feature key completions
		configGetCmd.ValidArgsFunction = completeConfigGetArgs
		configSetCmd.ValidArgsFunction = completeConfigSetArgs
		featureGetCmd.ValidArgsFunction = completeFeatureKeyArgs
		featureUnsetCmd.ValidArgsFunction = completeFeatureKeyArgs
		featureSetCmd.ValidArgsFunction = completeFeatureSetArgs

		// Flag completions
		registerFlagComp(listCmd, "status", completeCommaList(listStatusCompletions))
		registerFlagComp(updateCmd, "status", completeStaticList(statusCompletions))
		registerFlagComp(searchCmd, "status", completeCommaList(statusCompletions))
		registerFlagComp(boardShowCmd, "status", completeCommaList(statusCompletions))

		for _, c := range []*cobra.Command{listCmd, createCmd, updateCmd, searchCmd} {
			registerFlagComp(c, "type", completeStaticList(typeCompletions))
		}
		registerFlagComp(logCmd, "type", completeStaticList(logTypeCompletions))

		for _, c := range []*cobra.Command{listCmd, createCmd, updateCmd, searchCmd, epicCreateCmd, taskCreateCmd} {
			registerFlagComp(c, "priority", completeStaticList(priorityCompletions))
		}

		// Label flags
		for _, c := range []*cobra.Command{listCmd, createCmd, updateCmd, searchCmd, epicCreateCmd, taskCreateCmd} {
			for _, name := range []string{"labels", "label", "tags", "tag", "add-label", "remove-label"} {
				registerFlagComp(c, name, completeLabelsFlag)
			}
		}

		// Issue-reference flags
		for _, c := range []*cobra.Command{listCmd, createCmd, epicCreateCmd, taskCreateCmd} {
			registerFlagComp(c, "epic", completeEpicIDFlag)
		}
		for _, c := range []*cobra.Command{listCmd, createCmd, updateCmd, epicCreateCmd, taskCreateCmd} {
			registerFlagComp(c, "parent", completeIssueIDFlag)
		}
		for _, c := range []*cobra.Command{createCmd, updateCmd, epicCreateCmd, taskCreateCmd, linkCmd, depAddCmd} {
			registerFlagComp(c, "depends-on", completeCommaIssueIDFlag)
		}
		for _, c := range []*cobra.Command{createCmd, updateCmd, epicCreateCmd, taskCreateCmd} {
			registerFlagComp(c, "blocks", completeCommaIssueIDFlag)
		}
		registerFlagComp(logCmd, "issue", completeIssueIDFlag)
		registerFlagComp(logCmd, "task", completeIssueIDFlag)
		registerFlagComp(wsLogCmd, "only", completeIssueIDFlag)

		// Sort & format flags
		registerFlagComp(listCmd, "sort", completeStaticList(listSortCompletions))
		registerFlagComp(queryCmd, "sort", completeQuerySortFlag)

		registerFlagComp(listCmd, "format", completeStaticList([]string{
			"short\tCompact single-line output",
			"long\tDetailed multi-line output",
			"json\tJSON array of issues",
		}))
		registerFlagComp(showCmd, "format", completeStaticList([]string{
			"json\tMachine-readable JSON output",
		}))
		registerFlagComp(queryCmd, "output", completeStaticList([]string{
			"table\tFormatted table output",
			"json\tJSON array of issues",
			"ids\tMatching issue IDs only",
			"count\tCount of matching issues",
		}))
		registerFlagComp(exportCmd, "format", completeStaticList([]string{
			"json\tJSON export format",
			"md\tMarkdown export format",
		}))
		registerFlagComp(importCmd, "format", completeStaticList([]string{
			"json\tJSON import format",
			"md\tMarkdown import format",
		}))

		// Enum flags
		registerFlagComp(linkCmd, "role", completeStaticList([]string{
			"implementation\tSource implementation file",
			"test\tTest file",
			"reference\tReference or documentation file",
			"config\tConfiguration file",
		}))
		registerFlagComp(verifyCmd, "verdict", completeStaticList([]string{
			"pass\tCheck succeeded",
			"fail\tCheck failed",
			"skip\tCheck skipped",
		}))
		registerFlagComp(approveCmd, "decision", completeStaticList([]string{
			"approved\tApprove the issue",
			"changes_requested\tRequest changes without closing",
		}))
		registerFlagComp(boardEditCmd, "view-mode", completeStaticList([]string{
			"swimlanes\tStatus-grouped swimlane view",
			"backlog\tFlat backlog view",
		}))
	})
}

func registerFlagComp(cmd *cobra.Command, flagName string, fn func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective)) {
	if cmd == nil || cmd.Flags().Lookup(flagName) == nil {
		return
	}
	_ = cmd.RegisterFlagCompletionFunc(flagName, fn)
}

// completionBaseDir resolves the project directory for completion without ever
// exiting the process or mutating files.
func completionBaseDir(cmd *cobra.Command) string {
	if baseDirOverride != nil {
		return *baseDirOverride
	}
	if cmd != nil {
		if wd, err := cmd.Flags().GetString("work-dir"); err == nil && wd != "" {
			if norm := normalizeWorkDirSafe(wd); norm != "" {
				return workdir.ResolveBaseDir(norm)
			}
		}
	}
	if workDirFlag != "" {
		if norm := normalizeWorkDirSafe(workDirFlag); norm != "" {
			return workdir.ResolveBaseDir(norm)
		}
	}
	if envDir := os.Getenv("TD_WORK_DIR"); envDir != "" {
		if norm := normalizeWorkDirSafe(envDir); norm != "" {
			return workdir.ResolveBaseDir(norm)
		}
	}
	if baseDir != "" {
		return baseDir
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return workdir.ResolveBaseDir(cwd)
}

func normalizeWorkDirSafe(dir string) string {
	if filepath.Base(dir) == ".todos" {
		dir = filepath.Dir(dir)
	}
	if !filepath.IsAbs(dir) {
		cwd, err := os.Getwd()
		if err != nil {
			return ""
		}
		dir = filepath.Join(cwd, dir)
	}
	return filepath.Clean(dir)
}

// openCompletionDB opens an existing project DB in strict read-only mode.
// Returns nil without side effects if no .todos/issues.db exists.
func openCompletionDB(cmd *cobra.Command) *db.DB {
	dir := completionBaseDir(cmd)
	if dir == "" {
		return nil
	}
	resolvedDir := db.ResolveBaseDir(dir)
	dbPath := filepath.Join(resolvedDir, ".todos", "issues.db")
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() {
		return nil
	}
	conn, err := db.OpenSQLite(dbPath, db.OpenOptions{
		ReadOnly:    true,
		BusyTimeout: 500 * time.Millisecond,
	})
	if err != nil {
		return nil
	}
	return db.NewWithConn(conn, resolvedDir)
}

func sanitizeCompletionDesc(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	return strings.TrimSpace(s)
}

func formatIssueCompletion(issue models.Issue) string {
	desc := sanitizeCompletionDesc(issue.Title)
	if desc == "" {
		return issue.ID
	}
	return issue.ID + "\t" + desc
}

func issueMatchesPrefix(id, toComplete string) bool {
	if toComplete == "" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(id), strings.ToLower(toComplete))
}

func excludedIDSet(args []string) map[string]bool {
	if len(args) == 0 {
		return nil
	}
	set := make(map[string]bool, len(args))
	for _, arg := range args {
		norm := db.NormalizeIssueID(strings.TrimSpace(arg))
		if norm != "" {
			set[norm] = true
		}
	}
	return set
}

func buildIssueCompletions(issues []models.Issue, toComplete string, exclude map[string]bool) []string {
	out := make([]string, 0, len(issues))
	seen := make(map[string]bool, len(issues))
	for _, issue := range issues {
		if seen[issue.ID] || (exclude != nil && exclude[issue.ID]) {
			continue
		}
		if !issueMatchesPrefix(issue.ID, toComplete) {
			continue
		}
		seen[issue.ID] = true
		out = append(out, formatIssueCompletion(issue))
	}
	return out
}

func fetchIssuesByStatuses(database *db.DB, statuses []models.Status, types []models.Type, limit int) []models.Issue {
	issues, err := database.ListIssues(db.ListIssuesOptions{
		Status:   statuses,
		Type:     types,
		SortBy:   "updated_at",
		SortDesc: true,
		Limit:    limit,
	})
	if err != nil {
		return nil
	}
	return issues
}

func fetchActiveFirstIssues(database *db.DB, types []models.Type) []models.Issue {
	active := fetchIssuesByStatuses(database, nonClosedStatuses, types, completionMaxIssues)
	if len(active) >= completionMaxIssues {
		return active
	}
	closed := fetchIssuesByStatuses(database, []models.Status{models.StatusClosed}, types, completionMaxIssues-len(active))
	return append(active, closed...)
}

func completeStartArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	issues := fetchIssuesByStatuses(database, []models.Status{models.StatusOpen}, nil, completionMaxIssues)
	if force, _ := cmd.Flags().GetBool("force"); force && len(issues) < completionMaxIssues {
		blocked := fetchIssuesByStatuses(database, []models.Status{models.StatusBlocked}, nil, completionMaxIssues-len(issues))
		issues = append(issues, blocked...)
	}
	return buildIssueCompletions(issues, toComplete, excludedIDSet(args)), cobra.ShellCompDirectiveNoFileComp
}

func completeReviewArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	inProgress := fetchIssuesByStatuses(database, []models.Status{models.StatusInProgress}, nil, completionMaxIssues)
	issues := inProgress
	if len(issues) < completionMaxIssues {
		open := fetchIssuesByStatuses(database, []models.Status{models.StatusOpen}, nil, completionMaxIssues-len(issues))
		issues = append(issues, open...)
	}
	return buildIssueCompletions(issues, toComplete, excludedIDSet(args)), cobra.ShellCompDirectiveNoFileComp
}

func completeFirstArgIssues(statuses ...models.Status) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		database := openCompletionDB(cmd)
		if database == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		defer func() { _ = database.Close() }()

		issues := fetchIssuesByStatuses(database, statuses, nil, completionMaxIssues)
		return buildIssueCompletions(issues, toComplete, nil), cobra.ShellCompDirectiveNoFileComp
	}
}

func completeMultiArgIssues(statuses ...models.Status) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		database := openCompletionDB(cmd)
		if database == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		defer func() { _ = database.Close() }()

		issues := fetchIssuesByStatuses(database, statuses, nil, completionMaxIssues)
		return buildIssueCompletions(issues, toComplete, excludedIDSet(args)), cobra.ShellCompDirectiveNoFileComp
	}
}

func completeDeletedIssueArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	issues, err := database.ListIssues(db.ListIssuesOptions{
		OnlyDeleted: true,
		SortBy:      "deleted_at",
		SortDesc:    true,
		Limit:       completionMaxIssues,
	})
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return buildIssueCompletions(issues, toComplete, excludedIDSet(args)), cobra.ShellCompDirectiveNoFileComp
}

func completeAllNonDeletedFirstArg(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeAllNonDeletedMultiArg(cmd, args, toComplete)
}

func completeAllNonDeletedMultiArg(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	issues := fetchActiveFirstIssues(database, nil)
	return buildIssueCompletions(issues, toComplete, excludedIDSet(args)), cobra.ShellCompDirectiveNoFileComp
}

func completeLogArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	if issueFlag, _ := cmd.Flags().GetString("issue"); issueFlag != "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	if taskFlag, _ := cmd.Flags().GetString("task"); taskFlag != "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeAllNonDeletedMultiArg(cmd, args, toComplete)
}

func completeLinkArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return completeAllNonDeletedMultiArg(cmd, args, toComplete)
	}
	return nil, cobra.ShellCompDirectiveDefault
}

func completeUnlinkArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return completeAllNonDeletedMultiArg(cmd, args, toComplete)
	}
	if len(args) == 1 {
		database := openCompletionDB(cmd)
		if database != nil {
			defer func() { _ = database.Close() }()
			files, err := database.GetLinkedFiles(db.NormalizeIssueID(args[0]))
			if err == nil && len(files) > 0 {
				var out []string
				for _, f := range files {
					if strings.ContainsAny(f.FilePath, "\t\r\n") {
						continue
					}
					if strings.HasPrefix(f.FilePath, toComplete) {
						out = append(out, f.FilePath+"\t"+sanitizeCompletionDesc(string(f.Role)))
					}
				}
				return out, cobra.ShellCompDirectiveNoFileComp
			}
		}
		return nil, cobra.ShellCompDirectiveDefault
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

func completeDepArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) >= 2 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeAllNonDeletedMultiArg(cmd, args, toComplete)
}

func completeDepRmArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return completeAllNonDeletedMultiArg(cmd, args, toComplete)
	}
	if len(args) == 1 {
		database := openCompletionDB(cmd)
		if database == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		defer func() { _ = database.Close() }()

		depIDs, err := database.GetDependencies(db.NormalizeIssueID(args[0]))
		if err == nil && len(depIDs) > 0 {
			issues, err := database.GetIssuesByIDs(depIDs)
			if err == nil && len(issues) > 0 {
				return buildIssueCompletions(issues, toComplete, nil), cobra.ShellCompDirectiveNoFileComp
			}
		}
		issues := fetchActiveFirstIssues(database, nil)
		return buildIssueCompletions(issues, toComplete, excludedIDSet(args)), cobra.ShellCompDirectiveNoFileComp
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

func completeBoards(cmd *cobra.Command, toComplete string, includeBuiltin bool) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	boards, err := database.ListBoards()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	out := make([]string, 0, len(boards))
	lowerPrefix := strings.ToLower(toComplete)
	for _, b := range boards {
		if !includeBuiltin && b.IsBuiltin {
			continue
		}
		if strings.ContainsAny(b.Name, "\t\r\n") {
			continue
		}
		if toComplete != "" && !strings.HasPrefix(strings.ToLower(b.Name), lowerPrefix) {
			continue
		}
		desc := sanitizeCompletionDesc(b.Query)
		if desc == "" {
			if b.IsBuiltin {
				desc = "builtin board"
			} else {
				desc = b.ID
			}
		}
		out = append(out, b.Name+"\t"+desc)
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func completeBoardFirstArg(includeBuiltin bool) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return completeBoards(cmd, toComplete, includeBuiltin)
	}
}

func completeBoardThenIssueArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	switch len(args) {
	case 0:
		return completeBoards(cmd, toComplete, true)
	case 1:
		return completeAllNonDeletedMultiArg(cmd, nil, toComplete)
	default:
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
}

func completeConfigKeys(toComplete string) ([]string, cobra.ShellCompDirective) {
	out := make([]string, 0, len(validConfigKeys))
	for _, key := range validConfigKeys {
		if toComplete != "" && !strings.HasPrefix(key, toComplete) {
			continue
		}
		if desc := configKeyDescriptions[key]; desc != "" {
			out = append(out, key+"\t"+desc)
		} else {
			out = append(out, key)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func completeConfigGetArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeConfigKeys(toComplete)
}

func completeConfigSetArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return completeConfigKeys(toComplete)
	}
	if len(args) == 1 && boolConfigKeys[args[0]] {
		return filterCompletions([]string{"true", "false"}, toComplete), cobra.ShellCompDirectiveNoFileComp
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

func completeFeatureKeyArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeFeatureKeys(toComplete), cobra.ShellCompDirectiveNoFileComp
}

func completeFeatureSetArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return completeFeatureKeys(toComplete), cobra.ShellCompDirectiveNoFileComp
	}
	if len(args) == 1 {
		if isStringFeature(normalizeFeatureArg(args[0])) {
			return filterCompletions(reviewPolicyModeCompletions, toComplete), cobra.ShellCompDirectiveNoFileComp
		}
		return filterCompletions([]string{"true", "false"}, toComplete), cobra.ShellCompDirectiveNoFileComp
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

func completeFeatureKeys(toComplete string) []string {
	all := features.ListAll()
	out := make([]string, 0, len(all)+1)
	for _, f := range all {
		if toComplete != "" && !strings.HasPrefix(f.Name, toComplete) {
			continue
		}
		out = append(out, f.Name+"\t"+sanitizeCompletionDesc(f.Description))
	}
	if toComplete == "" || strings.HasPrefix(features.ReviewPolicyMode, toComplete) {
		out = append(out, features.ReviewPolicyMode+"\tReview policy: strict|balanced|delegated|trusted")
	}
	return out
}

func filterCompletions(candidates []string, toComplete string) []string {
	if toComplete == "" {
		return append([]string(nil), candidates...)
	}
	lowerPrefix := strings.ToLower(toComplete)
	out := make([]string, 0, len(candidates))
	for _, cand := range candidates {
		val := strings.SplitN(cand, "\t", 2)[0]
		if strings.HasPrefix(strings.ToLower(val), lowerPrefix) {
			out = append(out, cand)
		}
	}
	return out
}

func completeStaticList(candidates []string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return filterCompletions(candidates, toComplete), cobra.ShellCompDirectiveNoFileComp
	}
}

func splitCommaPrefix(toComplete string) (prefix, last string, used map[string]bool) {
	idx := strings.LastIndex(toComplete, ",")
	if idx < 0 {
		return "", toComplete, nil
	}
	prefix = toComplete[:idx+1]
	last = toComplete[idx+1:]
	used = make(map[string]bool)
	for _, part := range strings.Split(toComplete[:idx], ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			used[strings.ToLower(part)] = true
		}
	}
	return prefix, last, used
}

func completeCommaList(candidates []string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		prefix, last, used := splitCommaPrefix(toComplete)
		if prefix == "" {
			return filterCompletions(candidates, toComplete), cobra.ShellCompDirectiveNoFileComp
		}
		lowerLast := strings.ToLower(last)
		out := make([]string, 0, len(candidates))
		for _, cand := range candidates {
			parts := strings.SplitN(cand, "\t", 2)
			val := parts[0]
			if used[strings.ToLower(val)] {
				continue
			}
			if last != "" && !strings.HasPrefix(strings.ToLower(val), lowerLast) {
				continue
			}
			if len(parts) == 2 {
				out = append(out, prefix+val+"\t"+parts[1])
			} else {
				out = append(out, prefix+val)
			}
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
}

func completeLabelsFlag(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	labels, err := database.ListDistinctLabels()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	prefix, last, used := splitCommaPrefix(toComplete)
	lowerLast := strings.ToLower(last)
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		if strings.ContainsAny(label, "\t\r\n") {
			continue
		}
		if used != nil && used[strings.ToLower(label)] {
			continue
		}
		if last != "" && !strings.HasPrefix(strings.ToLower(label), lowerLast) {
			continue
		}
		out = append(out, prefix+label)
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func completeEpicIDFlag(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	epics := fetchActiveFirstIssues(database, []models.Type{models.TypeEpic})
	return buildIssueCompletions(epics, toComplete, nil), cobra.ShellCompDirectiveNoFileComp
}

func completeIssueIDFlag(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	issues := fetchActiveFirstIssues(database, nil)
	return buildIssueCompletions(issues, toComplete, nil), cobra.ShellCompDirectiveNoFileComp
}

func completeCommaIssueIDFlag(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	prefix, last, used := splitCommaPrefix(toComplete)
	if prefix == "" {
		return completeIssueIDFlag(cmd, args, toComplete)
	}
	database := openCompletionDB(cmd)
	if database == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer func() { _ = database.Close() }()

	issues := fetchActiveFirstIssues(database, nil)
	out := make([]string, 0, len(issues))
	for _, issue := range issues {
		if used[strings.ToLower(issue.ID)] || used[strings.ToLower(strings.TrimPrefix(issue.ID, "td-"))] {
			continue
		}
		if !issueMatchesPrefix(issue.ID, last) {
			continue
		}
		desc := sanitizeCompletionDesc(issue.Title)
		if desc != "" {
			out = append(out, prefix+issue.ID+"\t"+desc)
		} else {
			out = append(out, prefix+issue.ID)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func completeQuerySortFlag(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if strings.HasPrefix(toComplete, "-") {
		rest := strings.TrimPrefix(toComplete, "-")
		out := make([]string, 0, len(listSortCompletions))
		for _, cand := range listSortCompletions {
			parts := strings.SplitN(cand, "\t", 2)
			if rest != "" && !strings.HasPrefix(strings.ToLower(parts[0]), strings.ToLower(rest)) {
				continue
			}
			if len(parts) == 2 {
				out = append(out, "-"+parts[0]+"\t"+parts[1]+" (descending)")
			} else {
				out = append(out, "-"+parts[0])
			}
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
	return filterCompletions(listSortCompletions, toComplete), cobra.ShellCompDirectiveNoFileComp
}
