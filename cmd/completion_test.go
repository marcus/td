package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/spf13/cobra"
)

// runComplete executes `td __complete <args...>` against rootCmd and returns
// the candidate lines (without the trailing `:N` directive) and the directive line.
func runComplete(t *testing.T, cmdName string, args ...string) ([]string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	t.Cleanup(func() {
		// Reset to nil so Cobra keeps resolving os.Stdout/os.Stderr dynamically
		// instead of pinning the current file descriptor across later tests.
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
		// Remove Cobra's dynamically injected __complete command so later
		// tests inspecting rootCmd.Commands() see the pristine command tree.
		for _, sub := range rootCmd.Commands() {
			if sub.Name() == cobra.ShellCompRequestCmd {
				rootCmd.RemoveCommand(sub)
			}
		}
	})

	fullArgs := append([]string{cmdName}, args...)
	rootCmd.SetArgs(fullArgs)
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("rootCmd.Execute(%v) failed: %v\nstderr=%s", fullArgs, err, stderr.String())
	}

	raw := strings.TrimRight(stdout.String(), "\n")
	if raw == "" {
		t.Fatalf("empty stdout from %v (stderr=%q)", fullArgs, stderr.String())
	}
	lines := strings.Split(raw, "\n")
	directive := lines[len(lines)-1]
	return lines[:len(lines)-1], directive
}

func completionValues(lines []string) []string {
	vals := make([]string, len(lines))
	for i, line := range lines {
		vals[i] = strings.SplitN(line, "\t", 2)[0]
	}
	return vals
}

func containsLine(lines []string, target string) bool {
	for _, line := range lines {
		if line == target {
			return true
		}
	}
	return false
}

func containsValue(lines []string, val string) bool {
	for _, v := range completionValues(lines) {
		if v == val {
			return true
		}
	}
	return false
}

type completionFixture struct {
	dir       string
	database  *db.DB
	openIssue *models.Issue
	epicIssue *models.Issue
	inProg    *models.Issue
	inReview  *models.Issue
	blocked   *models.Issue
	closed    *models.Issue
	deleted   *models.Issue
	customBrd *models.Board
}

func setupCompletionFixture(t *testing.T) *completionFixture {
	t.Helper()
	saveAndRestoreGlobals(t)
	t.Setenv("TD_SESSION_ID", "ses_comp_test")

	dir := t.TempDir()
	baseDirOverride = &dir

	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatalf("db.Initialize failed: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	create := func(issue *models.Issue) *models.Issue {
		wantStatus := issue.Status
		if err := database.CreateIssue(issue); err != nil {
			t.Fatalf("CreateIssue(%q) failed: %v", issue.Title, err)
		}
		if wantStatus != "" && wantStatus != models.StatusOpen {
			issue.Status = wantStatus
			if err := database.UpdateIssue(issue); err != nil {
				t.Fatalf("UpdateIssue(%q) failed: %v", issue.Title, err)
			}
		}
		return issue
	}

	epicIssue := create(&models.Issue{
		Title:    "Auth Epic",
		Type:     models.TypeEpic,
		Status:   models.StatusOpen,
		Priority: models.PriorityP1,
		Labels:   []string{"security", "backend"},
	})
	openIssue := create(&models.Issue{
		Title:    "Open Task One",
		Type:     models.TypeTask,
		Status:   models.StatusOpen,
		Priority: models.PriorityP1,
		Labels:   []string{"backend", "cli"},
	})
	inProg := create(&models.Issue{
		Title:    "In Progress Work",
		Type:     models.TypeFeature,
		Status:   models.StatusInProgress,
		Priority: models.PriorityP1,
		Labels:   []string{"frontend"},
	})
	inReview := create(&models.Issue{
		Title:    "Review Pending Bug",
		Type:     models.TypeBug,
		Status:   models.StatusInReview,
		Priority: models.PriorityP0,
	})
	blocked := create(&models.Issue{
		Title:    "Blocked Item",
		Type:     models.TypeTask,
		Status:   models.StatusBlocked,
		Priority: models.PriorityP2,
	})
	closed := create(&models.Issue{
		Title:    "Closed Done Task",
		Type:     models.TypeChore,
		Status:   models.StatusClosed,
		Priority: models.PriorityP3,
	})
	deleted := create(&models.Issue{
		Title:    "Deleted Task",
		Type:     models.TypeTask,
		Status:   models.StatusOpen,
		Priority: models.PriorityP2,
	})
	if err := database.DeleteIssue(deleted.ID); err != nil {
		t.Fatalf("DeleteIssue failed: %v", err)
	}

	if err := database.AddDependency(openIssue.ID, epicIssue.ID, "depends_on"); err != nil {
		t.Fatalf("AddDependency failed: %v", err)
	}

	brd, err := database.CreateBoard("Sprint 1", "status = open")
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}

	return &completionFixture{
		dir:       dir,
		database:  database,
		openIssue: openIssue,
		epicIssue: epicIssue,
		inProg:    inProg,
		inReview:  inReview,
		blocked:   blocked,
		closed:    closed,
		deleted:   deleted,
		customBrd: brd,
	}
}

func TestCompletionIssueIDsByStatus(t *testing.T) {
	f := setupCompletionFixture(t)

	t.Run("start suggests open issues with title description", func(t *testing.T) {
		lines, dir := runComplete(t, cobra.ShellCompRequestCmd, "start", "")
		if dir != ":4" {
			t.Fatalf("directive = %s, want :4", dir)
		}
		if !containsLine(lines, f.openIssue.ID+"\tOpen Task One") {
			t.Fatalf("expected open issue with title, got %v", lines)
		}
		if !containsValue(lines, f.epicIssue.ID) {
			t.Fatalf("expected open epic issue, got %v", lines)
		}
		for _, excluded := range []string{f.inProg.ID, f.inReview.ID, f.blocked.ID, f.closed.ID, f.deleted.ID} {
			if containsValue(lines, excluded) {
				t.Fatalf("start should not suggest %s, got %v", excluded, lines)
			}
		}
	})

	t.Run("start --force also includes blocked issues", func(t *testing.T) {
		// Reset --force flag after Cobra parses it during completion.
		t.Cleanup(func() {
			_ = startCmd.Flags().Set("force", "false")
			startCmd.Flags().Lookup("force").Changed = false
		})
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "start", "--force", "")
		if !containsValue(lines, f.blocked.ID) {
			t.Fatalf("start --force should include blocked issue %s, got %v", f.blocked.ID, lines)
		}
	})

	t.Run("start excludes already specified issue IDs", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "start", f.openIssue.ID, "")
		if containsValue(lines, f.openIssue.ID) {
			t.Fatalf("should exclude already-entered ID %s, got %v", f.openIssue.ID, lines)
		}
		if !containsValue(lines, f.epicIssue.ID) {
			t.Fatalf("should still suggest other open ID %s, got %v", f.epicIssue.ID, lines)
		}
	})

	t.Run("handoff and unstart suggest in_progress only", func(t *testing.T) {
		for _, sub := range []string{"handoff", "unstart"} {
			lines, _ := runComplete(t, cobra.ShellCompRequestCmd, sub, "")
			if !containsLine(lines, f.inProg.ID+"\tIn Progress Work") {
				t.Fatalf("%s expected %s, got %v", sub, f.inProg.ID, lines)
			}
			if containsValue(lines, f.openIssue.ID) || containsValue(lines, f.closed.ID) {
				t.Fatalf("%s should only suggest in_progress, got %v", sub, lines)
			}
		}
		// handoff 2nd arg is a message, not an issue ID.
		lines, dir := runComplete(t, cobra.ShellCompRequestCmd, "handoff", f.inProg.ID, "")
		if len(lines) != 0 || dir != ":4" {
			t.Fatalf("handoff 2nd arg: got lines=%v dir=%s, want empty :4", lines, dir)
		}
	})

	t.Run("approve and reject suggest in_review only", func(t *testing.T) {
		for _, sub := range []string{"approve", "reject"} {
			lines, _ := runComplete(t, cobra.ShellCompRequestCmd, sub, "")
			if !containsLine(lines, f.inReview.ID+"\tReview Pending Bug") {
				t.Fatalf("%s expected %s, got %v", sub, f.inReview.ID, lines)
			}
			if containsValue(lines, f.openIssue.ID) || containsValue(lines, f.inProg.ID) || containsValue(lines, f.closed.ID) {
				t.Fatalf("%s should only suggest in_review, got %v", sub, lines)
			}
		}
	})

	t.Run("review suggests in_progress and open only", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "review", "")
		if !containsValue(lines, f.inProg.ID) || !containsValue(lines, f.openIssue.ID) {
			t.Fatalf("review expected in_progress and open, got %v", lines)
		}
		if containsValue(lines, f.inReview.ID) || containsValue(lines, f.closed.ID) {
			t.Fatalf("review should exclude in_review and closed, got %v", lines)
		}
	})

	t.Run("close defer focus block suggest non-closed issues", func(t *testing.T) {
		for _, sub := range []string{"close", "defer", "focus", "block"} {
			lines, _ := runComplete(t, cobra.ShellCompRequestCmd, sub, "")
			if !containsValue(lines, f.openIssue.ID) || !containsValue(lines, f.inProg.ID) {
				t.Fatalf("%s expected non-closed issues, got %v", sub, lines)
			}
			if containsValue(lines, f.closed.ID) || containsValue(lines, f.deleted.ID) {
				t.Fatalf("%s should exclude closed/deleted, got %v", sub, lines)
			}
		}
	})

	t.Run("unblock suggests blocked issues", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "unblock", "")
		if !containsValue(lines, f.blocked.ID) {
			t.Fatalf("unblock expected blocked issue %s, got %v", f.blocked.ID, lines)
		}
		if containsValue(lines, f.closed.ID) || containsValue(lines, f.openIssue.ID) {
			t.Fatalf("unblock should only suggest blocked issues, got %v", lines)
		}
	})

	t.Run("reopen suggests closed issues only", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "reopen", "")
		if !containsLine(lines, f.closed.ID+"\tClosed Done Task") {
			t.Fatalf("reopen expected closed issue %s, got %v", f.closed.ID, lines)
		}
		if containsValue(lines, f.openIssue.ID) || containsValue(lines, f.inProg.ID) {
			t.Fatalf("reopen should only suggest closed issues, got %v", lines)
		}
	})

	t.Run("show suggests all non-deleted with active before closed", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "show", "")
		vals := completionValues(lines)
		if !containsValue(lines, f.openIssue.ID) || !containsValue(lines, f.closed.ID) {
			t.Fatalf("show expected active and closed issues, got %v", lines)
		}
		if containsValue(lines, f.deleted.ID) {
			t.Fatalf("show should exclude deleted issues, got %v", lines)
		}
		if vals[len(vals)-1] != f.closed.ID {
			t.Fatalf("expected closed issue %s after active issues, got %v", f.closed.ID, vals)
		}
	})

	t.Run("__completeNoDesc omits descriptions", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompNoDescRequestCmd, "reopen", "")
		if !containsLine(lines, f.closed.ID) {
			t.Fatalf("__completeNoDesc expected bare ID %s, got %v", f.closed.ID, lines)
		}
		for _, line := range lines {
			if strings.Contains(line, "\t") {
				t.Fatalf("__completeNoDesc should not include tab descriptions: %q", line)
			}
		}
	})
}

func TestCompletionMultiArgCommands(t *testing.T) {
	f := setupCompletionFixture(t)

	t.Run("link completes issue ID for 1st arg and files for 2nd arg", func(t *testing.T) {
		lines, dir := runComplete(t, cobra.ShellCompRequestCmd, "link", "")
		if dir != ":4" || !containsValue(lines, f.openIssue.ID) {
			t.Fatalf("link arg 0: lines=%v dir=%s", lines, dir)
		}
		lines, dir = runComplete(t, cobra.ShellCompRequestCmd, "link", f.openIssue.ID, "")
		if dir != ":0" || len(lines) != 0 {
			t.Fatalf("link arg 1 should fall back to shell file completion (:0), got lines=%v dir=%s", lines, dir)
		}
	})

	t.Run("dep add completes issue IDs excluding already entered", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "dep", "add", f.openIssue.ID, "")
		if containsValue(lines, f.openIssue.ID) {
			t.Fatalf("dep add 2nd arg should exclude 1st arg %s, got %v", f.openIssue.ID, lines)
		}
		if !containsValue(lines, f.epicIssue.ID) {
			t.Fatalf("dep add 2nd arg should include %s, got %v", f.epicIssue.ID, lines)
		}
	})

	t.Run("dep rm completes existing dependencies for 2nd arg", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "dep", "rm", f.openIssue.ID, "")
		if !containsValue(lines, f.epicIssue.ID) {
			t.Fatalf("dep rm 2nd arg expected existing dep %s, got %v", f.epicIssue.ID, lines)
		}
		if containsValue(lines, f.inProg.ID) {
			t.Fatalf("dep rm 2nd arg should prioritize existing deps only, got %v", lines)
		}
	})
}

func TestCompletionFlags(t *testing.T) {
	f := setupCompletionFixture(t)

	t.Run("list --status completes statuses and comma-separated values", func(t *testing.T) {
		lines, dir := runComplete(t, cobra.ShellCompRequestCmd, "list", "--status", "")
		if dir != ":4" {
			t.Fatalf("directive = %s, want :4", dir)
		}
		for _, want := range []string{"open", "in_progress", "in_review", "blocked", "closed", "all"} {
			if !containsValue(lines, want) {
				t.Fatalf("missing status %q in %v", want, lines)
			}
		}

		commaLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "list", "--status", "open,in")
		if !containsValue(commaLines, "open,in_progress") || !containsValue(commaLines, "open,in_review") {
			t.Fatalf("expected comma-prefixed status completions, got %v", commaLines)
		}
		if containsValue(commaLines, "open,open") {
			t.Fatalf("should not repeat already-selected status, got %v", commaLines)
		}
	})

	t.Run("list --type completes issue types while log --type completes log types", func(t *testing.T) {
		issueTypeLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "list", "--type", "")
		for _, want := range []string{"bug", "feature", "task", "epic", "chore"} {
			if !containsValue(issueTypeLines, want) {
				t.Fatalf("missing issue type %q in %v", want, issueTypeLines)
			}
		}

		logTypeLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "log", "--type", "")
		for _, want := range []string{"progress", "blocker", "decision"} {
			if !containsValue(logTypeLines, want) {
				t.Fatalf("missing log type %q in %v", want, logTypeLines)
			}
		}
		if containsValue(logTypeLines, "epic") {
			t.Fatalf("log --type should not suggest issue types, got %v", logTypeLines)
		}
	})

	t.Run("--priority completes P0..P4", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "create", "--priority", "")
		for _, want := range []string{"P0", "P1", "P2", "P3", "P4"} {
			if !containsValue(lines, want) {
				t.Fatalf("missing priority %q in %v", want, lines)
			}
		}
	})

	t.Run("--labels and --add-label complete distinct DB labels", func(t *testing.T) {
		lines, _ := runComplete(t, cobra.ShellCompRequestCmd, "list", "--labels", "")
		for _, want := range []string{"backend", "cli", "frontend", "security"} {
			if !containsValue(lines, want) {
				t.Fatalf("missing label %q in %v", want, lines)
			}
		}

		commaLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "update", "--add-label", "backend,c")
		if !containsValue(commaLines, "backend,cli") {
			t.Fatalf("expected backend,cli in %v", commaLines)
		}
	})

	t.Run("--epic completes epics only and --parent completes issues", func(t *testing.T) {
		epicLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "list", "--epic", "")
		if !containsLine(epicLines, f.epicIssue.ID+"\tAuth Epic") {
			t.Fatalf("expected epic %s, got %v", f.epicIssue.ID, epicLines)
		}
		if containsValue(epicLines, f.openIssue.ID) {
			t.Fatalf("--epic should only suggest epics, got %v", epicLines)
		}

		parentLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "create", "--parent", "")
		if !containsValue(parentLines, f.epicIssue.ID) || !containsValue(parentLines, f.openIssue.ID) {
			t.Fatalf("--parent should suggest non-deleted issues, got %v", parentLines)
		}
	})

	t.Run("--sort and --format/-o completions", func(t *testing.T) {
		sortLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "list", "--sort", "")
		if !containsValue(sortLines, "priority") || !containsValue(sortLines, "created_at") {
			t.Fatalf("list --sort missing fields: %v", sortLines)
		}

		descSortLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "query", "--sort=-pr")
		if !containsValue(descSortLines, "-priority") {
			t.Fatalf("query --sort descending prefix failed: %v", descSortLines)
		}

		ascSortLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "query", "--sort", "")
		if !containsValue(ascSortLines, "priority") {
			t.Fatalf("query --sort empty prefix failed: %v", ascSortLines)
		}

		listFmt, _ := runComplete(t, cobra.ShellCompRequestCmd, "list", "--format", "")
		for _, want := range []string{"short", "long", "json"} {
			if !containsValue(listFmt, want) {
				t.Fatalf("list --format missing %q: %v", want, listFmt)
			}
		}

		queryFmt, _ := runComplete(t, cobra.ShellCompRequestCmd, "query", "-o", "")
		for _, want := range []string{"table", "json", "ids", "count"} {
			if !containsValue(queryFmt, want) {
				t.Fatalf("query -o missing %q: %v", want, queryFmt)
			}
		}
	})
}

func TestCompletionBoardsAndConfigFeatures(t *testing.T) {
	f := setupCompletionFixture(t)

	t.Run("board show and delete completions", func(t *testing.T) {
		showLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "board", "show", "")
		if !containsValue(showLines, "Sprint 1") {
			t.Fatalf("board show expected custom board 'Sprint 1', got %v", showLines)
		}
		if !containsValue(showLines, "All Issues") {
			t.Fatalf("board show expected builtin board 'All Issues', got %v", showLines)
		}

		deleteLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "board", "delete", "")
		if !containsValue(deleteLines, "Sprint 1") {
			t.Fatalf("board delete expected custom board 'Sprint 1', got %v", deleteLines)
		}
		if containsValue(deleteLines, "All Issues") {
			t.Fatalf("board delete should exclude builtin boards, got %v", deleteLines)
		}
	})

	t.Run("board move completes board then issue ID", func(t *testing.T) {
		brdLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "board", "move", "")
		if !containsValue(brdLines, "Sprint 1") {
			t.Fatalf("board move arg 0 expected board, got %v", brdLines)
		}

		issueLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "board", "move", "Sprint 1", "")
		if !containsValue(issueLines, f.openIssue.ID) {
			t.Fatalf("board move arg 1 expected issue ID, got %v", issueLines)
		}
	})

	t.Run("feature get and set completions", func(t *testing.T) {
		keyLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "feature", "get", "")
		if !containsValue(keyLines, "review_policy_mode") || !containsValue(keyLines, "sync_autosync") {
			t.Fatalf("feature get expected known feature keys, got %v", keyLines)
		}

		modeLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "feature", "set", "review_policy_mode", "")
		for _, want := range []string{"strict", "balanced", "delegated", "trusted"} {
			if !containsValue(modeLines, want) {
				t.Fatalf("feature set review_policy_mode missing %q: %v", want, modeLines)
			}
		}

		boolLines, _ := runComplete(t, cobra.ShellCompRequestCmd, "feature", "set", "sync_autosync", "")
		if !containsValue(boolLines, "true") || !containsValue(boolLines, "false") {
			t.Fatalf("feature set bool feature expected true/false, got %v", boolLines)
		}
	})

	t.Run("config key and bool value completions", func(t *testing.T) {
		registerCompletions()
		keys, dir := configGetCmd.ValidArgsFunction(configGetCmd, nil, "sync.")
		if dir != cobra.ShellCompDirectiveNoFileComp || !containsValue(keys, "sync.url") || !containsValue(keys, "sync.enabled") {
			t.Fatalf("config get completions: keys=%v dir=%v", keys, dir)
		}

		vals, dir := configSetCmd.ValidArgsFunction(configSetCmd, []string{"sync.enabled"}, "")
		if dir != cobra.ShellCompDirectiveNoFileComp || !containsValue(vals, "true") || !containsValue(vals, "false") {
			t.Fatalf("config set bool completions: vals=%v dir=%v", vals, dir)
		}
	})
}

func TestCompletionOutsideProjectSafetyAndHooks(t *testing.T) {
	t.Run("outside td project creates no .todos directory and exits cleanly", func(t *testing.T) {
		saveAndRestoreGlobals(t)
		emptyDir := t.TempDir()
		baseDirOverride = &emptyDir

		startupCalled := false
		mutationCalled := false
		origHooks := syncFeatureHooks
		syncFeatureHooks = SyncFeatureHooks{
			OnStartup:         func(string) { startupCalled = true },
			OnAfterMutation:   func() { mutationCalled = true },
			IsMutatingCommand: func(string) bool { return true },
		}
		t.Cleanup(func() { syncFeatureHooks = origHooks })

		lines, dir := runComplete(t, cobra.ShellCompRequestCmd, "start", "")
		if len(lines) != 0 || dir != ":4" {
			t.Fatalf("outside project expected empty :4, got lines=%v dir=%s", lines, dir)
		}
		if _, err := os.Stat(filepath.Join(emptyDir, ".todos")); !os.IsNotExist(err) {
			t.Fatalf("completion must never create .todos directory, stat err=%v", err)
		}
		if startupCalled || mutationCalled {
			t.Fatalf("completion must skip sync hooks: startup=%v mutation=%v", startupCalled, mutationCalled)
		}
	})

	t.Run("isCompletionInvocation detects completion commands cleanly", func(t *testing.T) {
		cases := []struct {
			args []string
			want bool
		}{
			{[]string{"__complete", "start", ""}, true},
			{[]string{"__completeNoDesc", "list", "--status", ""}, true},
			{[]string{"completion", "zsh"}, true},
			{[]string{"-w", "/tmp/proj", "__complete", "start", ""}, true},
			{[]string{"--work-dir=/tmp/proj", "__complete", "start", ""}, true},
			{[]string{"list", "--open"}, false},
			{[]string{"create", "completion"}, false},
			{[]string{"--", "__complete"}, false},
		}
		for _, tc := range cases {
			if got := isCompletionInvocation(tc.args); got != tc.want {
				t.Errorf("isCompletionInvocation(%v) = %v, want %v", tc.args, got, tc.want)
			}
		}
	})

	t.Run("completion keeps journal_mode TRUNCATE and leaves no WAL files", func(t *testing.T) {
		f := setupCompletionFixture(t)
		_, _ = runComplete(t, cobra.ShellCompRequestCmd, "show", "")

		for _, suffix := range []string{"-wal", "-shm"} {
			walPath := filepath.Join(f.dir, ".todos", "issues.db"+suffix)
			if _, err := os.Stat(walPath); !os.IsNotExist(err) {
				t.Fatalf("unexpected WAL artifact %s after completion", walPath)
			}
		}
	})
}

func TestCompletionShellScriptGeneration(t *testing.T) {
	bin := buildTD(t)
	emptyDir := t.TempDir()

	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			child := exec.Command(bin, "completion", shell)
			child.Dir = emptyDir
			var stdout, stderr bytes.Buffer
			child.Stdout = &stdout
			child.Stderr = &stderr
			if err := child.Run(); err != nil {
				t.Fatalf("td completion %s failed: %v\nstderr=%s", shell, err, stderr.String())
			}
			if stdout.Len() == 0 {
				t.Fatalf("td completion %s emitted empty script", shell)
			}
			if !strings.Contains(stdout.String(), "__complete") {
				t.Fatalf("td completion %s output missing __complete integration", shell)
			}
		})
	}

	if _, err := os.Stat(filepath.Join(emptyDir, ".todos")); !os.IsNotExist(err) {
		t.Fatalf("td completion must not create .todos directory, stat err=%v", err)
	}
}

func TestCompletionSubprocessEndToEnd(t *testing.T) {
	bin := buildTD(t)

	t.Run("outside project creates no .todos and exits 0", func(t *testing.T) {
		emptyDir := t.TempDir()
		child := exec.Command(bin, "__complete", "start", "")
		child.Dir = emptyDir
		child.Env = append(os.Environ(), "TD_ANALYTICS=true", "TD_UPDATE_CHECK_DISABLE=0")
		var stdout, stderr bytes.Buffer
		child.Stdout = &stdout
		child.Stderr = &stderr
		if err := child.Run(); err != nil {
			t.Fatalf("td __complete outside project failed: %v\nstderr=%s", err, stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != ":4" {
			t.Fatalf("expected only directive :4, got %q", stdout.String())
		}
		if _, err := os.Stat(filepath.Join(emptyDir, ".todos")); !os.IsNotExist(err) {
			t.Fatalf("td __complete created .todos outside project, stat err=%v", err)
		}
	})

	t.Run("work-dir flag resolves project during __complete", func(t *testing.T) {
		f := setupCompletionFixture(t)
		otherDir := t.TempDir()

		child := exec.Command(bin, "__complete", "-w", f.dir, "start", "")
		child.Dir = otherDir
		var stdout, stderr bytes.Buffer
		child.Stdout = &stdout
		child.Stderr = &stderr
		if err := child.Run(); err != nil {
			t.Fatalf("td __complete -w failed: %v\nstderr=%s", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), f.openIssue.ID+"\tOpen Task One") {
			t.Fatalf("expected open issue from -w project, got %q", stdout.String())
		}
		if _, err := os.Stat(filepath.Join(otherDir, ".todos")); !os.IsNotExist(err) {
			t.Fatalf("td __complete -w created .todos in cwd, stat err=%v", err)
		}
	})
}
