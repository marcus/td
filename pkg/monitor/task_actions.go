package monitor

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/reviewpolicy"
	"github.com/marcus/td/internal/workflow"
	"github.com/marcus/td/pkg/monitor/keymap"
	"github.com/marcus/td/pkg/monitor/modal"
	"github.com/marcus/td/pkg/monitor/mouse"
)

// Keep inputs and list selection behind one pointer. Declarative modal sections
// retain these addresses across Bubble Tea's by-value model updates.
type taskActionState struct {
	IssueID string
	Cursor  int
	Items   []modal.ListItem
	Reject  bool
	Reason  textinput.Model
	Modal   *modal.Modal
	Mouse   *mouse.Handler
}

func (m Model) taskActionIssueID() string {
	if m.TaskAction != nil {
		return m.TaskAction.IssueID
	}
	if entry := m.CurrentModal(); entry != nil && entry.Issue != nil {
		if entry.TaskSectionFocused && entry.EpicTasksCursor >= 0 && entry.EpicTasksCursor < len(entry.EpicTasks) {
			return entry.EpicTasks[entry.EpicTasksCursor].ID
		}
		return entry.IssueID
	}
	if m.KanbanOpen {
		if m.KanbanCol >= 0 && m.KanbanCol < len(kanbanColumnOrder) {
			issues := kanbanColumnIssues(m.BoardMode.SwimlaneData, kanbanColumnOrder[m.KanbanCol])
			if m.KanbanRow >= 0 && m.KanbanRow < len(issues) {
				return issues[m.KanbanRow].ID
			}
		}
		return ""
	}
	return m.SelectedIssueID(m.ActivePanel)
}

func (m Model) selectedTaskIssue() *models.Issue {
	id := m.taskActionIssueID()
	if id == "" || m.DB == nil {
		return nil
	}
	issue, err := m.DB.GetIssue(id)
	if err != nil || issue.DeletedAt != nil {
		return nil
	}
	return issue
}

func (m Model) taskActionOptions(issue *models.Issue) []modal.ListItem {
	var items []modal.ListItem
	add := func(command keymap.Command, label string) {
		items = append(items, modal.ListItem{ID: string(command), Label: label})
	}
	sm := workflow.DefaultMachine()
	if issue.Status == models.StatusOpen {
		add(keymap.CmdStartIssue, "Start → in progress")
	}
	if sm.IsValidTransition(issue.Status, models.StatusInReview) {
		add(keymap.CmdMarkForReview, "Submit for Review → in review")
	}
	if issue.Status == models.StatusInReview {
		inputs := loadMonitorApproveInputs(m.DB, m.BaseDir, m.SessionID, issue)
		decision := monitorApproveDecision(inputs)
		inputs.SelfReviewAcknowledged = true
		if decision.Allowed || monitorApproveDecision(inputs).Allowed || ((inputs.Mode == reviewpolicy.ModeDelegated || inputs.Mode == reviewpolicy.ModeTrusted) && inputs.HasActiveApproval) {
			add(keymap.CmdApprove, "Approve → closed")
		}
		add(keymap.CmdRejectIssue, "Reject… → open")
	}
	if sm.IsValidTransition(issue.Status, models.StatusBlocked) {
		add(keymap.CmdBlockIssue, "Block → blocked")
	}
	if issue.Status == models.StatusBlocked {
		add(keymap.CmdUnblockIssue, "Unblock → open")
	}
	if issue.Status != models.StatusInReview && sm.IsValidTransition(issue.Status, models.StatusClosed) && m.taskCloseDecision(issue).Allowed {
		add(keymap.CmdCloseIssue, "Close… → closed")
	}
	if issue.Status == models.StatusClosed {
		add(keymap.CmdReopenIssue, "Reopen → open")
	}
	add(keymap.CmdCopyIDToClipboard, "Copy ID")
	return items
}

func (m Model) taskCloseDecision(issue *models.Issue) reviewpolicy.CloseEligibility {
	in := loadMonitorApproveInputs(m.DB, m.BaseDir, m.SessionID, issue)
	return reviewpolicy.EvaluateCloseEligibility(reviewpolicy.CloseEligibilityInput{
		Mode: in.Mode, Issue: issue, SessionID: m.SessionID,
		SessionIsImplementer:     issue.ImplementerSession != "" && issue.ImplementerSession == m.SessionID,
		SessionIsCreator:         issue.CreatorSession != "" && issue.CreatorSession == m.SessionID,
		HasImplementationHistory: in.HasImplementationHistory, WasAnyInvolved: in.WasAnyInvolved, HasActiveApproval: in.HasActiveApproval,
	})
}

func (m Model) openTaskActions() (tea.Model, tea.Cmd) {
	issue := m.selectedTaskIssue()
	if issue == nil {
		return m, nil
	}
	state := &taskActionState{IssueID: issue.ID, Mouse: mouse.NewHandler()}
	state.Modal = m.newModal("Task actions · "+issue.ID, ModalTypeIssue, modal.WithWidth(52), modal.WithHints(false))
	state.Modal.AddSection(modal.Text(string(issue.Status) + " · " + issue.Title))
	state.Modal.AddSection(modal.Spacer())
	state.Items = m.taskActionOptions(issue)
	state.Modal.AddSection(modal.List("actions", state.Items, &state.Cursor, modal.WithMaxVisible(9)))
	state.Modal.AddSection(modal.Spacer())
	state.Modal.AddSection(modal.Text("Quick status: j/k select  Enter apply  Esc cancel"))
	m.TaskAction = state
	_ = state.Modal.Render(m.Width, m.Height, state.Mouse)
	return m, nil
}

func (m Model) openRejectPrompt() (tea.Model, tea.Cmd) {
	issue := m.selectedTaskIssue()
	if issue == nil || issue.Status != models.StatusInReview {
		return m, nil
	}
	state := &taskActionState{IssueID: issue.ID, Reject: true, Mouse: mouse.NewHandler(), Reason: textinput.New()}
	state.Reason.Placeholder = "What needs rework?"
	state.Reason.SetWidth(44)
	state.Modal = m.newModal("Reject "+issue.ID+"?", ModalTypeConfirmation, modal.WithWidth(54), modal.WithHints(false), modal.WithPrimaryAction("confirm"))
	state.Modal.AddSection(modal.Text("Return to open for rework."))
	state.Modal.AddSection(modal.Spacer())
	state.Modal.AddSection(modal.InputWithLabel("reason", "Reason (required):", &state.Reason, modal.WithSubmitOnEnter(true), modal.WithSubmitAction("confirm")))
	state.Modal.AddSection(modal.Spacer())
	state.Modal.AddSection(modal.Buttons(modal.Btn(" Reject ", "confirm"), modal.Btn(" Cancel ", "cancel")))
	m.TaskAction = state
	_ = state.Modal.Render(m.Width, m.Height, state.Mouse)
	return m, state.Reason.Focus()
}

func (m Model) handleTaskAction(action string) (tea.Model, tea.Cmd) {
	if action == "actions" {
		return m, nil
	}
	if action == "cancel" {
		m.TaskAction = nil
		return m, nil
	}
	if m.TaskAction == nil {
		return m, nil
	}
	if m.TaskAction.Reject {
		if action != "confirm" {
			return m, nil
		}
		reason := strings.TrimSpace(m.TaskAction.Modal.InputValue("reason"))
		if reason == "" {
			return m, m.taskActionError("Enter a rejection reason")
		}
		issue := m.selectedTaskIssue()
		if issue == nil {
			return m, m.taskActionError("Issue is no longer available")
		}
		if err := m.DB.RejectIssue(issue, m.SessionID, reason); err != nil {
			return m, m.issueWriteFailure("reject", err)
		}
		m.TaskAction = nil
		m.StatusMessage, m.StatusIsError = "REJECTED "+issue.ID+" → open", false
		return m, m.refreshAfterTaskAction()
	}
	// Refresh availability at submission: periodic refreshes or another session
	// may have changed the issue while the menu was open. Keep the pinned ID.
	issue := m.selectedTaskIssue()
	if issue == nil {
		m.TaskAction = nil
		return m, m.taskActionError("Issue is no longer available")
	}
	allowed := false
	for _, item := range m.taskActionOptions(issue) {
		if item.ID == action {
			allowed = true
			break
		}
	}
	if !allowed {
		m.TaskAction = nil
		return m, m.taskActionError("Issue changed; reopen task actions")
	}
	if action == string(keymap.CmdRejectIssue) {
		return m.openRejectPrompt()
	}
	updated, cmd := m.executeCommand(keymap.Command(action))
	result := updated.(Model)
	result.TaskAction = nil
	// Approval also works from details; refresh that retained modal after close.
	if action == string(keymap.CmdApprove) {
		if entry := result.CurrentModal(); entry != nil {
			cmd = tea.Batch(cmd, result.fetchIssueDetails(entry.IssueID))
		}
	}
	return result, cmd
}

func (m *Model) taskActionError(message string) tea.Cmd {
	m.StatusMessage, m.StatusIsError = message, true
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return ClearStatusMsg{} })
}

func (m Model) changeTaskStatus(command keymap.Command) (tea.Model, tea.Cmd) {
	issue := m.selectedTaskIssue()
	if issue == nil {
		return m, nil
	}
	var status models.Status
	var action models.ActionType
	var message string
	switch command {
	case keymap.CmdStartIssue:
		if issue.Status != models.StatusOpen {
			return m, m.taskActionError("Start requires an open issue")
		}
		status, action, message = models.StatusInProgress, models.ActionStart, "Started work"
		issue.ImplementerSession = m.SessionID
	case keymap.CmdBlockIssue:
		status, action, message = models.StatusBlocked, models.ActionBlock, "Blocked"
	case keymap.CmdUnblockIssue:
		if issue.Status != models.StatusBlocked {
			return m, m.taskActionError("Issue is not blocked")
		}
		status, action, message = models.StatusOpen, models.ActionUnblock, "Unblocked"
	}
	if !workflow.DefaultMachine().IsValidTransition(issue.Status, status) {
		return m, m.taskActionError(fmt.Sprintf("Cannot change %s to %s", issue.Status, status))
	}
	issue.Status = status
	if err := m.DB.UpdateIssueLogged(issue, m.SessionID, action); err != nil {
		return m, m.issueWriteFailure("change status", err)
	}
	if command == keymap.CmdStartIssue {
		_ = m.DB.RecordSessionAction(issue.ID, m.SessionID, models.ActionSessionStarted)
	}
	if err := m.DB.AddLog(&models.Log{IssueID: issue.ID, SessionID: m.SessionID, Message: message, Type: models.LogTypeProgress}); err != nil {
		return m, m.issueWriteFailure("log status change", err)
	}
	m.StatusMessage, m.StatusIsError = message+": "+issue.ID, false
	return m, m.refreshAfterTaskAction()
}

func (m Model) refreshAfterTaskAction() tea.Cmd {
	m.wakeSync()
	cmds := []tea.Cmd{m.fetchData(), tea.Tick(3*time.Second, func(time.Time) tea.Msg { return ClearStatusMsg{} })}
	if m.TaskListMode == TaskListModeBoard && m.BoardMode.Board != nil {
		cmds = append(cmds, m.fetchBoardIssues(m.BoardMode.Board.ID))
	}
	if entry := m.CurrentModal(); entry != nil {
		cmds = append(cmds, m.fetchIssueDetails(entry.IssueID))
	}
	return tea.Batch(cmds...)
}
