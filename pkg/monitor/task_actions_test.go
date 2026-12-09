package monitor

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/query"
	"github.com/marcus/td/internal/reviewpolicy"
	"github.com/marcus/td/pkg/monitor/keymap"
)

func taskActionFixture(t *testing.T, status models.Status) (Model, *models.Issue) {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	issue := &models.Issue{Title: "Action target", Type: models.TypeTask, Status: status}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatal(err)
	}
	m := newTestModel()
	m.DB = database
	m.BaseDir = dir
	m.SessionID = "ses-monitor-reviewer"
	m.TaskListRows = []TaskListRow{{Issue: *issue}}
	return m, issue
}

func pressTaskKey(m Model, key rune) Model {
	updated, _ := m.handleKey(tea.KeyPressMsg{Code: key, Text: string(key)})
	return updated.(Model)
}
func chooseTaskAction(t *testing.T, m Model, command keymap.Command) Model {
	t.Helper()
	for i, item := range m.TaskAction.Items {
		if item.ID == string(command) {
			m.TaskAction.Cursor = i
			updated, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			return updated.(Model)
		}
	}
	t.Fatalf("action %s absent: %+v", command, m.TaskAction.Items)
	return m
}

func TestTaskActionsStatusJourney(t *testing.T) {
	m, issue := taskActionFixture(t, models.StatusOpen)
	for _, step := range []struct {
		command keymap.Command
		status  models.Status
	}{
		{keymap.CmdStartIssue, models.StatusInProgress},
		{keymap.CmdBlockIssue, models.StatusBlocked},
		{keymap.CmdUnblockIssue, models.StatusOpen},
		{keymap.CmdMarkForReview, models.StatusInReview},
	} {
		m = pressTaskKey(m, '.')
		if m.TaskAction == nil || !m.TabOwnsFocus() {
			t.Fatal("task menu did not own input")
		}
		m = chooseTaskAction(t, m, step.command)
		got, err := m.DB.GetIssue(issue.ID)
		if err != nil || got.Status != step.status || m.TaskAction != nil {
			t.Fatalf("%s: issue=%+v err=%v", step.command, got, err)
		}
		if step.status == models.StatusOpen && got.ImplementerSession != "" {
			t.Fatal("unblock retained claim")
		}
	}
	m = pressTaskKey(m, '!')
	if m.TaskAction == nil || !m.TaskAction.Reject {
		t.Fatal("direct reject shortcut did not prompt")
	}
	next, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	got, _ := m.DB.GetIssue(issue.ID)
	if m.TaskAction != nil || got.Status != models.StatusInReview {
		t.Fatal("cancelled rejection changed task")
	}

}

func TestTaskActionsRejectReasonAndReworkParity(t *testing.T) {
	m, issue := taskActionFixture(t, models.StatusInReview)
	issue.ImplementerSession = "ses-impl"
	issue.ReviewerSession = "ses-old-reviewer"
	issue.ReviewRequestedBySession = "ses-impl"
	if err := m.DB.UpdateIssue(issue); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DB.CreateIssueReview(db.NewReview{IssueID: issue.ID, ReviewerSession: "ses-old-reviewer", Decision: reviewpolicy.DecisionApproved}); err != nil {
		t.Fatal(err)
	}
	m = pressTaskKey(m, '.')
	m = chooseTaskAction(t, m, keymap.CmdRejectIssue)
	next, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	got, _ := m.DB.GetIssue(issue.ID)
	if got.Status != models.StatusInReview || m.TaskAction == nil {
		t.Fatal("blank rejection reason accepted")
	}
	// Paste goes through Update, typed punctuation and global shortcuts stay in input.
	next, _ = m.Update(tea.PasteMsg{Content: "fix c.q!"})
	m = next.(Model)
	next, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	got, _ = m.DB.GetIssue(issue.ID)
	if got.Status != models.StatusOpen || got.ImplementerSession != "" || got.ReviewerSession != "" || got.ReviewRequestedBySession != "" || got.ReviewedAt != nil || m.TaskAction != nil {
		t.Fatalf("reject result: %+v", got)
	}
	logs, err := m.DB.GetLogs(issue.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].Message != "Rejected: fix c.q!" {
		t.Fatalf("rejection logs: %+v", logs)
	}
	active, err := m.DB.GetActiveApprovalReview(issue.ID)
	if err != nil || active != nil {
		t.Fatalf("rejected approval survived: %+v %v", active, err)
	}
	assertReworkParity := func(want bool) {
		t.Helper()
		results, err := query.Execute(m.DB, "rework()", m.SessionID, query.ExecuteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if (len(results) == 1) != want {
			t.Fatalf("CLI rework: %+v", results)
		}
		for _, search := range []string{"", "Action", "rework()"} {
			data := fetchTaskListWithMode(m.DB, m.SessionID, search, "auto", false, SortByPriority, reviewpolicy.ModeTrusted)
			if (len(data.NeedsRework) == 1) != want {
				t.Fatalf("rework search %q: %+v", search, data)
			}
		}
		latest, _ := m.DB.GetIssue(issue.ID)
		board := []models.BoardIssueView{{Issue: *latest}}
		ComputeBoardIssueCategories(m.DB, board, m.SessionID, nil)
		if (board[0].Category == string(CategoryNeedsRework)) != want {
			t.Fatalf("board category: %s", board[0].Category)
		}
	}
	assertReworkParity(true)
	next, _ = m.markForReview()
	m = next.(Model)
	assertReworkParity(false)
}

func TestTaskActionsPinTargetAndCancel(t *testing.T) {
	m, issue := taskActionFixture(t, models.StatusOpen)
	m = pressTaskKey(m, '.')
	m.TaskListRows = []TaskListRow{{Issue: models.Issue{ID: "td-other"}}}
	var copied string
	m.ClipboardFn = func(text string) error { copied = text; return nil }
	m = chooseTaskAction(t, m, keymap.CmdCopyIDToClipboard)
	if copied != issue.ID {
		t.Fatalf("copied refreshed selection: %s", copied)
	}
	m.TaskListRows = []TaskListRow{{Issue: *issue}}
	m = pressTaskKey(m, '.')
	next, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	got, _ := m.DB.GetIssue(issue.ID)
	if m.TaskAction != nil || got.Status != models.StatusOpen {
		t.Fatal("cancel changed issue")
	}
}

func TestTaskActionsDetailsApproveAndClosedOptions(t *testing.T) {
	t.Setenv("TD_FEATURE_REVIEW_POLICY_MODE", "trusted")
	m, issue := taskActionFixture(t, models.StatusInReview)
	m.ActivePanel = PanelCurrentWork
	m.ModalStack = []ModalEntry{{IssueID: issue.ID, Issue: issue}}
	m = pressTaskKey(m, '.')
	m = chooseTaskAction(t, m, keymap.CmdApprove)
	got, _ := m.DB.GetIssue(issue.ID)
	if got.Status != models.StatusClosed {
		t.Fatalf("approve from details: %+v", got)
	}
	m = pressTaskKey(m, '.')
	for _, item := range m.TaskAction.Items {
		if item.ID != string(keymap.CmdReopenIssue) && item.ID != string(keymap.CmdCopyIDToClipboard) {
			t.Fatalf("invalid closed action: %+v", item)
		}
	}
	m = chooseTaskAction(t, m, keymap.CmdReopenIssue)
	got, _ = m.DB.GetIssue(issue.ID)
	if got.Status != models.StatusOpen {
		t.Fatal("reopen failed")
	}
}

func TestTaskActionsRefuseChangedStatus(t *testing.T) {
	m, issue := taskActionFixture(t, models.StatusOpen)
	m = pressTaskKey(m, '.')
	issue.Status = models.StatusBlocked
	if err := m.DB.UpdateIssue(issue); err != nil {
		t.Fatal(err)
	}
	m = chooseTaskAction(t, m, keymap.CmdStartIssue)
	got, _ := m.DB.GetIssue(issue.ID)
	if got.Status != models.StatusBlocked || !m.StatusIsError || !strings.Contains(m.StatusMessage, "changed") {
		t.Fatal("stale menu applied start")
	}
}

func TestTaskActionsBoardEpicAndMouseTargets(t *testing.T) {
	m, issue := taskActionFixture(t, models.StatusOpen)
	m.TaskListMode = TaskListModeBoard
	m.BoardMode.ViewMode = BoardViewBacklog
	m.BoardMode.Issues = []models.BoardIssueView{{Issue: *issue}}
	m = pressTaskKey(m, '.')
	if m.TaskAction == nil || m.TaskAction.IssueID != issue.ID {
		t.Fatal("board task actions missing")
	}
	// Click the first list row, which is Start for open work.
	for _, region := range m.TaskAction.Mouse.HitMap.Regions() {
		if region.ID == "actions" {
			updated, _ := m.handleMouse(tea.MouseClickMsg{X: region.Rect.X, Y: region.Rect.Y, Button: tea.MouseLeft})
			m = updated.(Model)
			break
		}
	}
	got, _ := m.DB.GetIssue(issue.ID)
	if got.Status != models.StatusInProgress {
		t.Fatal("mouse action did not start board task")
	}
	m.ModalStack = []ModalEntry{{IssueID: "td-parent", Issue: &models.Issue{ID: "td-parent"}, TaskSectionFocused: true, EpicTasks: []models.Issue{*issue}, EpicTasksCursor: 0}}
	m = pressTaskKey(m, '.')
	if m.TaskAction == nil || m.TaskAction.IssueID != issue.ID {
		t.Fatal("epic task action targeted parent")
	}
}
