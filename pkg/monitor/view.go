package monitor

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/pkg/monitor/ansifill"
)

// renderView renders the complete TUI view
func (m Model) renderView() string {
	if m.Width == 0 || m.Height == 0 {
		return "Loading..."
	}

	// Handle small terminal sizes gracefully
	if m.Width < MinWidth || m.Height < MinHeight {
		return m.renderCompact()
	}

	// Show error if database issue
	if m.Err != nil {
		return m.renderError()
	}

	if m.HelpOpen {
		base := m.renderBaseView()
		helpModal := m.renderHelp()
		return m.overlayModal(base, helpModal)
	}

	// Render TDQ help modal if open (using declarative modal)
	if m.ShowTDQHelp && m.TDQHelpModal != nil && m.TDQHelpMouseHandler != nil {
		base := m.renderBaseView()
		tdqHelpContent := m.TDQHelpModal.Render(m.Width, m.Height, m.TDQHelpMouseHandler)
		return m.overlayModal(base, tdqHelpContent)
	}

	// Render getting started modal if open (using declarative modal)
	if m.GettingStartedOpen && m.GettingStartedModal != nil && m.GettingStartedMouseHandler != nil {
		base := m.renderBaseView()
		gettingStartedContent := m.GettingStartedModal.Render(m.Width, m.Height, m.GettingStartedMouseHandler)
		return m.overlayModal(base, gettingStartedContent)
	}

	// Render sync prompt modal if open (using declarative modal)
	if m.SyncPromptOpen && m.SyncPromptModal != nil {
		base := m.renderBaseView()
		syncPromptContent := m.SyncPromptModal.Render(m.Width, m.Height, m.SyncPromptMouse)
		return m.overlayModal(base, syncPromptContent)
	}

	// Render base view (panels + footer)
	base := m.renderBaseView()

	if m.TaskAction != nil {
		content := m.TaskAction.Modal.Render(m.Width, m.Height, m.TaskAction.Mouse)
		return m.overlayModal(base, content)
	}

	// Overlay form modal if open
	if m.FormOpen && m.FormState != nil {
		form := m.renderFormModal()
		return m.overlayModal(base, form)
	}

	// Overlay delete confirmation dialog if open
	if m.ConfirmOpen {
		confirm := m.renderDeleteConfirmation()
		return m.overlayModal(base, confirm)
	}

	// Overlay close confirmation dialog if open (declarative modal)
	if m.CloseConfirmOpen && m.CloseConfirmModal != nil && m.CloseConfirmMouseHandler != nil {
		confirm := m.CloseConfirmModal.Render(m.Width, m.Height, m.CloseConfirmMouseHandler)
		return m.overlayModal(base, confirm)
	}

	// Overlay self-review confirmation dialog if open (declarative modal)
	if m.SelfReviewConfirmOpen && m.SelfReviewConfirmModal != nil && m.SelfReviewConfirmMouseHandler != nil {
		sr := m.SelfReviewConfirmModal.Render(m.Width, m.Height, m.SelfReviewConfirmMouseHandler)
		return m.overlayModal(base, sr)
	}

	// Overlay record-review dialog if open (declarative modal)
	if m.RecordReviewOpen && m.RecordReviewModal != nil && m.RecordReviewMouseHandler != nil {
		rr := m.RecordReviewModal.Render(m.Width, m.Height, m.RecordReviewMouseHandler)
		return m.overlayModal(base, rr)
	}

	// Overlay activity detail modal if open
	if m.ActivityDetailOpen && m.ActivityDetailModal != nil && m.ActivityDetailMouseHandler != nil {
		detail := m.ActivityDetailModal.Render(m.Width, m.Height, m.ActivityDetailMouseHandler)
		return m.overlayModal(base, detail)
	}

	// Overlay stats modal if open
	if m.StatsOpen {
		stats := m.renderStatsModal()
		return m.overlayModal(base, stats)
	}

	// Overlay handoffs modal if open
	if m.HandoffsOpen {
		handoffs := m.renderHandoffsModal()
		return m.overlayModal(base, handoffs)
	}

	// Overlay board editor if open (on top of board picker)
	if m.BoardEditorOpen && m.BoardEditorModal != nil && m.BoardEditorMouseHandler != nil {
		boardEditor := m.BoardEditorModal.Render(m.Width, m.Height, m.BoardEditorMouseHandler)
		return m.overlayModal(base, boardEditor)
	}

	// Overlay board picker if open
	if m.BoardPickerOpen {
		picker := m.renderBoardPicker()
		return m.overlayModal(base, picker)
	}

	// Overlay modal if open (issue detail modals - can be opened on top of kanban)
	if m.ModalOpen() {
		modal := m.renderModal()
		return m.overlayModal(base, modal)
	}

	// Kanban view if open (after modal check so modals render on top)
	if m.KanbanOpen {
		kanban := m.renderKanbanView()
		if m.KanbanFullscreen {
			return kanban
		}
		return m.overlayModal(base, kanban)
	}

	return base
}

// renderBaseView renders the panels and footer without any modal overlay.
// This is the background content used for dimmed modal overlays.
func (m Model) renderBaseView() string {
	// Render search bar if active or has query
	searchBar := m.renderSearchBar()
	searchBarHeight := 0
	if searchBar != "" {
		searchBarHeight = 2 // Content + border
	}

	// Calculate panel heights (3 panels + footer + optional search bar)
	footerHeight := 3
	if m.Embedded {
		footerHeight = 0
	}
	availableHeight := m.Height - footerHeight - searchBarHeight

	// Calculate individual panel heights from ratios
	var panelHeights [3]int
	if m.PanelZoomed {
		// Zoomed panel gets all available height, others get 0
		for i := range panelHeights {
			if Panel(i) == m.ZoomedPanel {
				panelHeights[i] = availableHeight
			}
		}
	} else {
		panelHeights = [3]int{
			int(float64(availableHeight) * m.PaneHeights[0]),
			int(float64(availableHeight) * m.PaneHeights[1]),
			int(float64(availableHeight) * m.PaneHeights[2]),
		}
		// Adjust last panel to absorb rounding errors
		panelHeights[2] = availableHeight - panelHeights[0] - panelHeights[1]
	}

	// Render each panel with its specific height (skip panels with 0 height)
	var panelParts []string
	if panelHeights[0] > 0 {
		panelParts = append(panelParts, m.renderCurrentWorkPanel(panelHeights[0]))
	}
	if panelHeights[1] > 0 {
		panelParts = append(panelParts, m.renderTaskListPanel(panelHeights[1]))
	}
	if panelHeights[2] > 0 {
		panelParts = append(panelParts, m.renderActivityPanel(panelHeights[2]))
	}

	// Stack panels vertically (Current Work → Task List → Activity)
	panels := lipgloss.JoinVertical(lipgloss.Left, panelParts...)

	// Add search bar if present
	var content string
	if searchBar != "" {
		content = lipgloss.JoinVertical(lipgloss.Left, searchBar, panels)
	} else {
		content = panels
	}

	// Add footer (unless embedded in sidecar)
	if m.Embedded {
		return content
	}
	footer := m.renderFooter()
	return lipgloss.JoinVertical(lipgloss.Left, content, footer)
}

// renderCompact renders a minimal view for small terminals
func (m Model) renderCompact() string {
	var s strings.Builder

	s.WriteString("td monitor (resize for full view)\n\n")

	// Show just focused issue and counts
	if m.FocusedIssue != nil {
		fmt.Fprintf(&s, "Focus: %s\n", m.FocusedIssue.ID)
	}

	fmt.Fprintf(&s, "In Progress: %d\n", len(m.InProgress))
	fmt.Fprintf(&s, "Ready: %d | WIP: %d | Review: %d | Close: %d | Rework: %d | PRev: %d | Other: %d | Blocked: %d\n",
		len(m.TaskList.Ready),
		len(m.TaskList.InProgress),
		len(m.TaskList.Reviewable),
		len(m.TaskList.ReadyToClose),
		len(m.TaskList.NeedsRework),
		len(m.TaskList.PendingReview),
		len(m.TaskList.PendingOther),
		len(m.TaskList.Blocked))

	s.WriteString("\nq:quit r:refresh ?:help")

	return s.String()
}

// renderError renders an error message
func (m Model) renderError() string {
	return fmt.Sprintf("Error: %v\n\nPress r to retry, q to quit", m.Err)
}

// renderCurrentWorkPanel renders the current work panel (Panel 1)
func (m Model) renderCurrentWorkPanel(height int) string {
	var content strings.Builder
	styles := m.renderStyles()

	totalRows := len(m.CurrentWorkRows)
	if totalRows == 0 {
		return m.wrapPanel("CURRENT WORK",
			m.emptyStateBody(m.withEmbeddedNextStep([]string{emptyCurrentWorkMsg})),
			height, PanelCurrentWork)
	}

	cursor := m.Cursor[PanelCurrentWork]
	isActive := m.ActivePanel == PanelCurrentWork
	offset := m.ScrollOffset[PanelCurrentWork]
	maxLines := height - 3 // Account for title + border

	// Determine scroll indicators needed BEFORE clamping
	needsScroll := totalRows > maxLines
	showUpIndicator := needsScroll && offset > 0

	// Calculate effective maxLines with indicators
	effectiveMaxLines := maxLines
	if showUpIndicator {
		effectiveMaxLines--
	}
	// Reserve space for down indicator if content exceeds visible area
	if needsScroll && offset+effectiveMaxLines < totalRows {
		effectiveMaxLines--
	}

	// Clamp offset using effective maxLines (accounts for indicators)
	if offset > totalRows-effectiveMaxLines && totalRows > effectiveMaxLines {
		offset = totalRows - effectiveMaxLines
	}
	if offset < 0 {
		offset = 0
	}

	// Recalculate indicators after clamping
	showUpIndicator = needsScroll && offset > 0
	effectiveMaxLines = maxLines
	if showUpIndicator {
		effectiveMaxLines--
	}
	hasMoreBelow := needsScroll && offset+effectiveMaxLines < totalRows
	if hasMoreBelow {
		effectiveMaxLines--
	}

	// Build title with position if scrollable
	panelTitle := "CURRENT WORK"
	if needsScroll {
		endPos := offset + effectiveMaxLines
		if endPos > totalRows {
			endPos = totalRows
		}
		panelTitle = fmt.Sprintf("CURRENT WORK (%d-%d of %d)", offset+1, endPos, totalRows)
	}

	// Show up indicator if scrolled down
	if showUpIndicator {
		content.WriteString(styles.subtle.Render("  ▲ more above"))
		content.WriteString("\n")
	}

	rowIdx := 0
	linesWritten := 0

	currentWorkIDs := make([]string, 0, len(m.InProgress)+1)
	if m.FocusedIssue != nil {
		currentWorkIDs = append(currentWorkIDs, m.FocusedIssue.ID)
	}
	for _, issue := range m.InProgress {
		currentWorkIDs = append(currentWorkIDs, issue.ID)
	}
	keyWidth := issueKeyColumnWidth(currentWorkIDs)

	// Focused issue (first row if present)
	if m.FocusedIssue != nil {
		if rowIdx >= offset && linesWritten < effectiveMaxLines {
			focusTag := styles.title.Render("FOCUSED")
			selected := isActive && cursor == rowIdx
			line := m.formatIssueRow(m.FocusedIssue, selected, keyWidth, m.Width-4, focusTag)
			if selected {
				line = m.highlightRow(line, m.Width-4)
			}
			content.WriteString(line)
			content.WriteString("\n")
			linesWritten++
		}
		rowIdx++
	}

	// In-progress issues (skip focused if it's duplicated)
	inProgressVisible := 0
	for _, issue := range m.InProgress {
		if m.FocusedIssue == nil || issue.ID != m.FocusedIssue.ID {
			inProgressVisible++
		}
	}
	if inProgressVisible > 0 && linesWritten < effectiveMaxLines {
		// Only show header if in visible range
		if rowIdx >= offset || (m.FocusedIssue != nil && offset == 0) {
			if linesWritten < effectiveMaxLines {
				// Two blank lines keep the row accounting in input.go's
				// currentWorkRowAtLine stable (it expects 3 header lines).
				content.WriteString("\n\n")
				content.WriteString(m.formatSectionHeaderLine("IN PROGRESS", inProgressVisible,
					styles.category[CategoryInProgress]))
				content.WriteString("\n")
				linesWritten += 3
			}
		}

		for _, issue := range m.InProgress {
			// Skip focused issue if it's also in progress
			if m.FocusedIssue != nil && issue.ID == m.FocusedIssue.ID {
				continue
			}
			if rowIdx >= offset && linesWritten < effectiveMaxLines {
				trailing := ""
				if issue.ImplementerSession != "" {
					trailing = styles.subtle.Render(truncateSession(issue.ImplementerSession))
				}
				selected := isActive && cursor == rowIdx
				line := m.formatIssueRow(&issue, selected, keyWidth, m.Width-4, trailing)
				if selected {
					line = m.highlightRow(line, m.Width-4)
				}
				content.WriteString(line)
				content.WriteString("\n")
				linesWritten++
			}
			rowIdx++
		}
	}

	// Show down indicator if more content below
	if hasMoreBelow {
		content.WriteString(styles.subtle.Render("  ▼ more below"))
		content.WriteString("\n")
	}

	return m.wrapPanel(panelTitle, content.String(), height, PanelCurrentWork)
}

// activityTableStyleFunc returns a StyleFunc for the activity table
// that highlights the selected row when the panel is active.
// visibleCursor is the cursor position relative to visible rows (cursor - offset).
func (m Model) activityTableStyleFunc(visibleCursor int, isActive bool, colWidths []int) table.StyleFunc {
	styles := m.renderStyles()
	return func(row, col int) lipgloss.Style {
		style := lipgloss.NewStyle()

		// Header row (row == -1 in lipgloss/table)
		if row == table.HeaderRow {
			style = styles.activityTableHeader
		}

		// Selected row highlight (only when panel is active)
		if isActive && row == visibleCursor && row != table.HeaderRow {
			style = styles.activityTableSelected
		}

		if col >= 0 && col < len(colWidths) && colWidths[col] > 0 {
			style = style.Width(colWidths[col])
		}

		return style
	}
}

// formatActivityRow formats an activity item as table columns.
// Returns: [Time, Session, Type, Issue, Message+Title]
// Cells are pre-styled with ANSI codes for colors.
// Note: Add trailing space to cells to ensure proper column separation
// when ANSI codes affect width calculation.
func (m Model) formatActivityRow(item ActivityItem, messageWidth int) []string {
	styles := m.renderStyles()
	// Pre-styled cells using existing style functions
	timestamp := styles.timestamp.Render(formatLocalTime(item.Timestamp, "15:04"))
	session := styles.subtle.Render(truncateSession(item.SessionID))
	badge := m.formatActivityBadge(item.Type)
	issueID := ""
	if item.IssueID != "" {
		issueID = styles.title.Render(truncateString(item.IssueID, activityColIssueWidth))
	}

	// Build message with optional title suffix (use bullet instead of pipe)
	message := item.Message
	if item.IssueTitle != "" {
		availableForTitle := messageWidth - len(message) - 3 // " • "
		if availableForTitle > 10 {
			message = message + " " + styles.subtle.Render("• "+truncateString(item.IssueTitle, availableForTitle))
		} else {
			// Truncate message to fit some title
			msgWidth := messageWidth - 13 // " • " + 10 char title
			if msgWidth > 0 {
				message = truncateString(message, msgWidth) + " " + styles.subtle.Render("• "+truncateString(item.IssueTitle, 10))
			}
		}
	}
	message = truncateString(message, messageWidth)

	return []string{timestamp, session, badge, issueID, message}
}

// renderActivityPanel renders the activity log panel (Panel 2) using lipgloss/table
func (m Model) renderActivityPanel(height int) string {
	styles := m.renderStyles()
	totalRows := len(m.Activity)
	if totalRows == 0 {
		return m.wrapPanel("ACTIVITY LOG", m.emptyStateBody([]string{emptyActivityMsg}), height, PanelActivity)
	}

	cursor := m.Cursor[PanelActivity]
	isActive := m.ActivePanel == PanelActivity
	offset := m.ScrollOffset[PanelActivity]

	layout := activityTableMetrics(height)
	dataRowsVisible := layout.dataRowsVisible

	// Clamp offset
	maxOffset := totalRows - dataRowsVisible
	if maxOffset < 0 {
		maxOffset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	if offset < 0 {
		offset = 0
	}

	endIdx := offset + dataRowsVisible
	if endIdx > totalRows {
		endIdx = totalRows
	}
	hasMoreBelow := endIdx < totalRows

	// Build table title with position indicator
	panelTitle := "ACTIVITY LOG"
	if totalRows > dataRowsVisible {
		endPos := offset + dataRowsVisible
		if endPos > totalRows {
			endPos = totalRows
		}
		panelTitle = fmt.Sprintf("ACTIVITY LOG (%d-%d of %d)", offset+1, endPos, totalRows)
	}

	// Calculate message column width
	// Fixed columns: base widths + 1 space each for separation
	contentWidth := m.Width - 4 // panel border + padding
	timeWidth := activityColTimeWidth + 1
	sessionWidth := activityColSessionWidth + 1
	typeWidth := activityColTypeWidth + 1
	issueWidth := activityColIssueWidth + 1
	fixedWidth := timeWidth + sessionWidth + typeWidth + issueWidth
	messageWidth := contentWidth - fixedWidth
	if messageWidth < 15 {
		messageWidth = 15
	}
	colWidths := []int{
		timeWidth,
		sessionWidth,
		typeWidth,
		issueWidth,
		0, // message column expands to fill
	}

	// Create table with headers
	t := table.New().
		Headers("Time", "Sess", "Type", "Issue", "Message").
		Width(contentWidth).
		StyleFunc(m.activityTableStyleFunc(cursor-offset, isActive, colWidths)).
		Border(lipgloss.HiddenBorder()).
		BorderHeader(false).
		BorderRow(false).
		BorderColumn(false).
		BorderTop(false).
		BorderBottom(false).
		BorderLeft(false).
		BorderRight(false)

	startIdx := offset
	if startIdx < 0 {
		startIdx = 0
	}
	endIdx = offset + dataRowsVisible
	if endIdx > totalRows {
		endIdx = totalRows
	}
	visibleRows := endIdx - startIdx
	if visibleRows < 0 {
		visibleRows = 0
	}

	rows := make([][]string, visibleRows)
	for i := 0; i < visibleRows; i++ {
		rows[i] = m.formatActivityRow(m.Activity[startIdx+i], messageWidth)
	}
	t.Rows(rows...)

	// Build content with table and scroll indicator
	var content strings.Builder
	content.WriteString(t.Render())
	if hasMoreBelow {
		moreCount := totalRows - endIdx
		content.WriteString("\n")
		content.WriteString(styles.subtle.Render(fmt.Sprintf("  ↓ %d more below", moreCount)))
	}

	return m.wrapPanel(panelTitle, content.String(), height, PanelActivity)
}

// renderTaskListPanel renders the task list panel (Panel 3)
// Uses flattened TaskListRows for selection support
func (m Model) renderTaskListPanel(height int) string {
	styles := m.renderStyles()
	// If in board mode, render board view in this panel
	if m.TaskListMode == TaskListModeBoard && m.BoardMode.Board != nil {
		if m.BoardMode.ViewMode == BoardViewSwimlanes {
			return m.renderBoardSwimlanesView(height)
		}
		return m.renderTaskListBoardView(height)
	}

	var content strings.Builder

	totalRows := len(m.TaskListRows)

	// Build sort indicator
	sortIndicator := ""
	switch m.SortMode {
	case SortByCreatedDesc:
		sortIndicator = " [by:created]"
	case SortByUpdatedDesc:
		sortIndicator = " [by:updated]"
	}

	if totalRows == 0 {
		panelTitle := "TASK LIST" + sortIndicator
		if m.SearchQuery != "" || m.IncludeClosed {
			panelTitle = "TASK LIST" + sortIndicator + " (no matches)"
		}
		content.WriteString(styles.subtle.Render("No tasks available"))
		return m.wrapPanel(panelTitle, content.String(), height, PanelTaskList)
	}

	cursor := m.Cursor[PanelTaskList]
	isActive := m.ActivePanel == PanelTaskList
	offset := m.ScrollOffset[PanelTaskList]
	maxLines := height - 3 // Account for title + border

	// Determine scroll indicators needed BEFORE clamping
	needsScroll := totalRows > maxLines
	showUpIndicator := needsScroll && offset > 0

	// Calculate effective maxLines with indicators
	effectiveMaxLines := maxLines
	if showUpIndicator {
		effectiveMaxLines--
	}
	// Reserve space for down indicator if content exceeds visible area
	if needsScroll && offset+effectiveMaxLines < totalRows {
		effectiveMaxLines--
	}

	// Clamp offset using effective maxLines (accounts for indicators)
	if offset > totalRows-effectiveMaxLines && totalRows > effectiveMaxLines {
		offset = totalRows - effectiveMaxLines
	}
	if offset < 0 {
		offset = 0
	}

	// Recalculate indicators after clamping
	showUpIndicator = needsScroll && offset > 0
	effectiveMaxLines = maxLines
	if showUpIndicator {
		effectiveMaxLines--
	}
	hasMoreBelow := needsScroll && offset+effectiveMaxLines < totalRows
	if hasMoreBelow {
		effectiveMaxLines--
	}

	// Build title with position if scrollable
	panelTitle := "TASK LIST" + sortIndicator
	if needsScroll {
		endPos := offset + effectiveMaxLines
		if endPos > totalRows {
			endPos = totalRows
		}
		panelTitle = fmt.Sprintf("TASK LIST%s (%d-%d of %d)", sortIndicator, offset+1, endPos, totalRows)
	} else if m.SearchQuery != "" || m.IncludeClosed {
		panelTitle = fmt.Sprintf("TASK LIST%s (%d results)", sortIndicator, totalRows)
	}

	// Show up indicator if scrolled down
	if showUpIndicator {
		content.WriteString(styles.subtle.Render("  ▲ more above"))
		content.WriteString("\n")
	}

	// Track current category for section headers
	var currentCategory TaskListCategory
	linesWritten := 0
	keyWidth := m.taskListKeyWidth()

	for i, row := range m.TaskListRows {
		if linesWritten >= effectiveMaxLines {
			break
		}

		// Skip rows before offset
		if i < offset {
			currentCategory = row.Category // Track category even when skipping
			continue
		}

		// Add category header when category changes
		if row.Category != currentCategory {
			if linesWritten > 0 && linesWritten < effectiveMaxLines {
				content.WriteString("\n")
				linesWritten++
				if linesWritten >= effectiveMaxLines {
					break
				}
			}
			header := m.formatCategoryHeader(row.Category)
			content.WriteString(header)
			content.WriteString("\n")
			linesWritten++
			currentCategory = row.Category
			if linesWritten >= effectiveMaxLines {
				break
			}
		}

		// Column layout; the section header carries the status, so no tag.
		selected := isActive && cursor == i
		line := m.formatIssueRow(&row.Issue, selected, keyWidth, m.Width-4, "")

		if selected {
			line = m.highlightRow(line, m.Width-4)
		}

		content.WriteString(line)
		content.WriteString("\n")
		linesWritten++
	}

	// Show down indicator if more content below
	if hasMoreBelow {
		content.WriteString(styles.subtle.Render("  ▼ more below"))
		content.WriteString("\n")
	}

	return m.wrapPanel(panelTitle, content.String(), height, PanelTaskList)
}

// renderTaskListBoardView renders board issues in the Task List panel
func (m Model) renderTaskListBoardView(height int) string {
	var content strings.Builder
	styles := m.renderStyles()
	contentWidth := m.Width - 4 // Account for border and padding

	totalRows := len(m.BoardMode.Issues)

	// Empty state
	if totalRows == 0 {
		boardName := "Board"
		if m.BoardMode.Board != nil {
			boardName = m.BoardMode.Board.Name
		}
		panelTitle := fmt.Sprintf("BOARD: %s [backlog] (0)", boardName)
		return m.wrapPanel(panelTitle, m.boardEmptyStateBody(), height, PanelTaskList)
	}

	cursor := m.BoardMode.Cursor
	isActive := m.ActivePanel == PanelTaskList
	offset := m.BoardMode.ScrollOffset
	maxLines := height - 3 // Account for title + border

	// Determine scroll indicators needed BEFORE clamping
	needsScroll := totalRows > maxLines
	showUpIndicator := needsScroll && offset > 0

	// Calculate effective maxLines with indicators
	effectiveMaxLines := maxLines
	if showUpIndicator {
		effectiveMaxLines--
	}
	// Reserve space for down indicator if content exceeds visible area
	if needsScroll && offset+effectiveMaxLines < totalRows {
		effectiveMaxLines--
	}

	// Clamp offset
	if offset > totalRows-effectiveMaxLines && totalRows > effectiveMaxLines {
		offset = totalRows - effectiveMaxLines
	}
	if offset < 0 {
		offset = 0
	}

	// Recalculate indicators after clamping
	showUpIndicator = needsScroll && offset > 0
	effectiveMaxLines = maxLines
	if showUpIndicator {
		effectiveMaxLines--
	}
	hasMoreBelow := needsScroll && offset+effectiveMaxLines < totalRows
	if hasMoreBelow {
		effectiveMaxLines--
	}

	// Build title with board name, view mode indicator, and position info
	boardName := "Board"
	if m.BoardMode.Board != nil {
		boardName = m.BoardMode.Board.Name
	}
	var panelTitle string
	if needsScroll {
		endPos := offset + effectiveMaxLines
		if endPos > totalRows {
			endPos = totalRows
		}
		panelTitle = fmt.Sprintf("BOARD: %s [backlog] (%d-%d of %d)", boardName, offset+1, endPos, totalRows)
	} else {
		panelTitle = fmt.Sprintf("BOARD: %s [backlog] (%d)", boardName, totalRows)
	}

	// Show up indicator if scrolled down
	if showUpIndicator {
		content.WriteString(styles.subtle.Render(fmt.Sprintf("  ↑ %d more above", offset)))
		content.WriteString("\n")
	}

	// Render visible issues
	boardIDs := make([]string, 0, len(m.BoardMode.Issues))
	for _, biv := range m.BoardMode.Issues {
		boardIDs = append(boardIDs, biv.Issue.ID)
	}
	keyWidth := issueKeyColumnWidth(boardIDs)

	endIdx := offset + effectiveMaxLines
	if endIdx > totalRows {
		endIdx = totalRows
	}

	for i := offset; i < endIdx; i++ {
		biv := m.BoardMode.Issues[i]
		issue := biv.Issue

		// Position indicator (muted color like timestamps)
		var posIndicator string
		if biv.HasPosition {
			posIndicator = styles.timestamp.Render(fmt.Sprintf("%3d", biv.Position)) + " "
		} else {
			posIndicator = styles.timestamp.Render("  •") + " "
		}

		// Column layout after the position indicator; the board's status
		// filter is shown in the panel title, so no inline status tag.
		selected := isActive && i == cursor
		line := posIndicator + m.formatIssueRow(&issue, selected, keyWidth,
			contentWidth-lipgloss.Width(posIndicator), "")

		// Highlight if cursor is on this row
		if selected {
			line = m.highlightRow(line, m.Width-4)
		}

		content.WriteString(line)
		content.WriteString("\n")
	}

	// Show down indicator if more items below
	if hasMoreBelow {
		content.WriteString(styles.subtle.Render(fmt.Sprintf("  ↓ %d more below", totalRows-endIdx)))
		content.WriteString("\n")
	}

	return m.wrapPanel(panelTitle, content.String(), height, PanelTaskList)
}

// renderBoardSwimlanesView renders board issues grouped by status category (swimlanes view)
func (m Model) renderBoardSwimlanesView(height int) string {
	var content strings.Builder
	styles := m.renderStyles()

	totalRows := len(m.BoardMode.SwimlaneRows)

	// Build sort indicator
	sortIndicator := ""
	switch m.SortMode {
	case SortByCreatedDesc:
		sortIndicator = " [by:created]"
	case SortByUpdatedDesc:
		sortIndicator = " [by:updated]"
	}

	// Empty state
	if totalRows == 0 {
		boardName := "Board"
		if m.BoardMode.Board != nil {
			boardName = m.BoardMode.Board.Name
		}
		panelTitle := fmt.Sprintf("BOARD: %s [swimlanes]%s (0)", boardName, sortIndicator)
		return m.wrapPanel(panelTitle, m.boardEmptyStateBody(), height, PanelTaskList)
	}

	cursor := m.BoardMode.SwimlaneCursor
	isActive := m.ActivePanel == PanelTaskList
	offset := m.BoardMode.SwimlaneScroll
	maxLines := height - 3 // Account for title + border

	// Determine scroll indicators needed BEFORE clamping.
	// Use total display lines (items + category headers + separators) not raw item count,
	// because swimlane headers/separators consume display space.
	totalDisplayLines := m.swimlaneLinesFromOffset(0, totalRows)
	needsScroll := totalDisplayLines > maxLines

	// Clamp offset using swimlaneMaxScroll (accounts for headers/separators)
	if needsScroll {
		maxOffset := m.swimlaneMaxScroll(maxLines)
		if offset > maxOffset {
			offset = maxOffset
		}
	}
	if offset < 0 {
		offset = 0
	}

	// Recalculate indicators after clamping
	showUpIndicator := needsScroll && offset > 0
	effectiveMaxLines := maxLines
	if showUpIndicator {
		effectiveMaxLines--
	}
	hasMoreBelow := needsScroll && m.swimlaneLinesFromOffset(offset, totalRows) > effectiveMaxLines
	if hasMoreBelow {
		effectiveMaxLines--
	}

	// Build title with board name, view mode indicator, and position info
	boardName := "Board"
	if m.BoardMode.Board != nil {
		boardName = m.BoardMode.Board.Name
	}
	var panelTitle string
	if needsScroll {
		endPos := offset + effectiveMaxLines
		if endPos > totalRows {
			endPos = totalRows
		}
		panelTitle = fmt.Sprintf("BOARD: %s [swimlanes]%s (%d-%d of %d)", boardName, sortIndicator, offset+1, endPos, totalRows)
	} else {
		panelTitle = fmt.Sprintf("BOARD: %s [swimlanes]%s (%d)", boardName, sortIndicator, totalRows)
	}

	// Show up indicator if scrolled down
	if showUpIndicator {
		content.WriteString(styles.subtle.Render("  ▲ more above"))
		content.WriteString("\n")
	}

	// Track current category for section headers
	var currentCategory TaskListCategory
	linesWritten := 0
	keyWidth := m.swimlaneKeyWidth()

	for i, row := range m.BoardMode.SwimlaneRows {
		if linesWritten >= effectiveMaxLines {
			break
		}

		// Skip rows before offset
		if i < offset {
			currentCategory = row.Category // Track category even when skipping
			continue
		}

		// Add category header when category changes
		if row.Category != currentCategory {
			if linesWritten > 0 && linesWritten < effectiveMaxLines {
				content.WriteString("\n")
				linesWritten++
				if linesWritten >= effectiveMaxLines {
					break
				}
			}
			header := m.formatSwimlaneCategoryHeader(row.Category)
			content.WriteString(header)
			content.WriteString("\n")
			linesWritten++
			currentCategory = row.Category
			if linesWritten >= effectiveMaxLines {
				break
			}
		}

		// Column layout; the swimlane header carries the status.
		selected := isActive && cursor == i
		line := m.formatIssueRow(&row.Issue, selected, keyWidth, m.Width-4, "")

		if selected {
			line = m.highlightRow(line, m.Width-4)
		}

		content.WriteString(line)
		content.WriteString("\n")
		linesWritten++
	}

	// Show down indicator if more content below
	if hasMoreBelow {
		content.WriteString(styles.subtle.Render("  ▼ more below"))
		content.WriteString("\n")
	}

	return m.wrapPanel(panelTitle, content.String(), height, PanelTaskList)
}

// formatSwimlaneCategoryHeader returns the section header for a swimlane category
func (m Model) formatSwimlaneCategoryHeader(cat TaskListCategory) string {
	count := 0
	label := ""
	switch cat {
	case CategoryReviewable:
		count = len(m.BoardMode.SwimlaneData.Reviewable)
		label = "★ REVIEWABLE"
	case CategoryReadyToClose:
		count = len(m.BoardMode.SwimlaneData.ReadyToClose)
		label = "✓ READY TO CLOSE"
	case CategoryNeedsRework:
		count = len(m.BoardMode.SwimlaneData.NeedsRework)
		label = "⚠ NEEDS REWORK"
	case CategoryInProgress:
		count = len(m.BoardMode.SwimlaneData.InProgress)
		label = "IN PROGRESS"
	case CategoryReady:
		count = len(m.BoardMode.SwimlaneData.Ready)
		label = "READY"
	case CategoryPendingReview:
		count = len(m.BoardMode.SwimlaneData.PendingReview)
		label = "PENDING REVIEW"
	case CategoryPendingOther:
		count = len(m.BoardMode.SwimlaneData.PendingOther)
		label = "PENDING OTHER"
	case CategoryBlocked:
		count = len(m.BoardMode.SwimlaneData.Blocked)
		label = "BLOCKED"
	case CategoryClosed:
		count = len(m.BoardMode.SwimlaneData.Closed)
		label = "CLOSED"
	}
	style, ok := m.renderStyles().category[cat]
	if !ok {
		return ""
	}
	return m.formatSectionHeaderLine(label, count, style)
}

// formatCategoryHeader returns the section header for a category
func (m Model) formatCategoryHeader(cat TaskListCategory) string {
	count := 0
	label := ""
	switch cat {
	case CategoryReviewable:
		count = len(m.TaskList.Reviewable)
		label = "★ REVIEWABLE"
	case CategoryReadyToClose:
		count = len(m.TaskList.ReadyToClose)
		label = "✓ READY TO CLOSE"
	case CategoryNeedsRework:
		count = len(m.TaskList.NeedsRework)
		label = "⚠ NEEDS REWORK"
	case CategoryInProgress:
		count = len(m.TaskList.InProgress)
		label = "IN PROGRESS"
	case CategoryReady:
		count = len(m.TaskList.Ready)
		label = "READY"
	case CategoryPendingReview:
		count = len(m.TaskList.PendingReview)
		label = "PENDING REVIEW"
	case CategoryPendingOther:
		count = len(m.TaskList.PendingOther)
		label = "PENDING OTHER"
	case CategoryBlocked:
		count = len(m.TaskList.Blocked)
		label = "BLOCKED"
	case CategoryClosed:
		count = len(m.TaskList.Closed)
		label = "CLOSED"
	}
	style, ok := m.renderStyles().category[cat]
	if !ok {
		return ""
	}
	return m.formatSectionHeaderLine(label, count, style)
}

// formatCategoryTag returns a short tag for inline display
func (m Model) formatCategoryTag(cat TaskListCategory) string {
	label, ok := categoryTagLabels[cat]
	if !ok {
		return ""
	}
	style, ok := m.renderStyles().category[cat]
	if !ok {
		return label
	}
	return style.Render(label)
}

// renderModal renders the centered issue details modal.
//
// Output is memoized: a host that repaints on every message (mouse motion,
// streaming panes, other plugins' ticks) calls this orders of magnitude more
// often than the standalone TUI, and rebuilding the modal costs milliseconds
// plus megabytes of garbage per frame. The fingerprint in modalRenderKeyFor
// must cover every input buildIssueModalView reads — keep them in sync.
func (m Model) renderModal() string {
	modal := m.CurrentModal()
	if modal == nil {
		return ""
	}
	key := m.modalRenderKeyFor(modal)
	if m.modalRender != nil && key.equal(m.modalRender.key) {
		return m.modalRender.out
	}
	out := m.buildIssueModalView(modal)
	if m.modalRender != nil {
		m.modalRender.key = key
		m.modalRender.out = out
	}
	return out
}

// buildIssueModalView assembles the issue-detail modal from scratch. Reads no
// database state: everything it renders was fetched into the ModalEntry by
// fetchIssueDetails.
func (m Model) buildIssueModalView(modal *ModalEntry) string {
	styles := m.renderStyles()

	// Calculate modal dimensions (80% of terminal, capped)
	modalWidth := m.Width * 80 / 100
	if modalWidth > 100 {
		modalWidth = 100
	}
	if modalWidth < 40 {
		modalWidth = 40
	}
	modalHeight := m.Height * 80 / 100
	if modalHeight > 40 {
		modalHeight = 40
	}
	if modalHeight < 15 {
		modalHeight = 15
	}

	contentWidth := modalInnerWidth(modalWidth)

	var content strings.Builder

	// Loading state
	if modal.Loading {
		content.WriteString(styles.subtle.Render("Loading..."))
		return m.wrapModalWithDepth(content.String(), modalWidth, modalHeight)
	}

	// Error state
	if modal.Error != nil {
		content.WriteString(styles.modalError.Render(fmt.Sprintf("Error: %v", modal.Error)))
		content.WriteString("\n\n")
		content.WriteString(styles.subtle.Render("Press esc to close"))
		return m.wrapModalWithDepth(content.String(), modalWidth, modalHeight)
	}

	// No issue loaded
	if modal.Issue == nil {
		content.WriteString(styles.subtle.Render("No issue data"))
		return m.wrapModalWithDepth(content.String(), modalWidth, modalHeight)
	}

	issue := modal.Issue

	// Build all content lines for scrolling
	var lines []string

	// Status first for quicker scanning in the issue detail modal.
	lines = append(lines, m.formatIssueDetailStatus(issue.Status))
	lines = append(lines, styles.title.Render(issue.ID)+" "+issue.Title)
	lines = append(lines, "")

	// Metadata line: type, priority, points, timestamps
	metadataLine := fmt.Sprintf("%s  %s",
		m.formatTypeIcon(issue.Type),
		m.formatPriority(issue.Priority))
	if issue.Points > 0 {
		metadataLine += fmt.Sprintf("  %dpts", issue.Points)
	}
	// Add created timestamp in subtle style
	metadataLine += styles.subtle.Render(fmt.Sprintf("  created %s", formatLocalTime(issue.CreatedAt, "2006-01-02 15:04")))
	// Add closed timestamp if closed
	if issue.ClosedAt != nil {
		metadataLine += styles.subtle.Render(fmt.Sprintf("  closed %s", formatLocalTime(*issue.ClosedAt, "2006-01-02 15:04")))
	}
	lines = append(lines, metadataLine)

	// Parent epic (if exists) - selectable row
	if modal.ParentEpic != nil {
		epicText := "Epic: " + modal.ParentEpic.ID + " " +
			truncateString(modal.ParentEpic.Title, contentWidth-20)
		if modal.ParentEpicFocused {
			lines = append(lines, styles.modalParentFocused.Render("> "+epicText)+" [Enter:open]")
		} else {
			lines = append(lines, styles.modalParent.Render("  "+epicText))
		}
	}

	// Labels
	if len(issue.Labels) > 0 {
		labelStr := styles.subtle.Render("Labels: ") + strings.Join(issue.Labels, ", ")
		lines = append(lines, labelStr)
	}

	// Implementer/Reviewer
	if issue.ImplementerSession != "" {
		lines = append(lines, styles.subtle.Render("Impl: ")+truncateSession(issue.ImplementerSession))
	}
	if issue.ReviewerSession != "" {
		reviewerLine := styles.subtle.Render("Reviewer: ") + truncateSession(issue.ReviewerSession)
		if issue.ReviewedAt != nil {
			reviewerLine += styles.subtle.Render("  at ") + formatLocalTime(*issue.ReviewedAt, "2006-01-02 15:04")
		}
		// Freshness: only emit (fresh) when an active (non-superseded)
		// approval row exists. Relying on ReviewerSession alone is lossy once
		// changes_requested reviews (which don't clear ReviewerSession) are
		// recordable from the TUI. HasActiveApproval mirrors
		// GetActiveApprovalReview and is refreshed by fetchIssueDetails.
		if issue.Status == models.StatusInReview && modal.HasActiveApproval {
			reviewerLine += styles.subtle.Render("  (fresh)")
		}
		lines = append(lines, reviewerLine)
	}
	if issue.ClosedBySession != "" && issue.Status == models.StatusClosed {
		lines = append(lines, styles.subtle.Render("Closed by: ")+truncateSession(issue.ClosedBySession))
	}
	// Recent review history (last 3) from issue_reviews, fetched with the
	// issue details so View never queries the database.
	if reviews := modal.Reviews; len(reviews) > 0 {
		// Take last 3 in reverse chronological order.
		start := 0
		if len(reviews) > 3 {
			start = len(reviews) - 3
		}
		lines = append(lines, styles.subtle.Render("Recent reviews:"))
		for i := len(reviews) - 1; i >= start; i-- {
			r := reviews[i]
			status := ""
			if r.SupersededAt != nil {
				status = " (superseded)"
			}
			lines = append(lines, "  "+truncateSession(r.ReviewerSession)+" "+r.Decision+status+" "+formatLocalTime(r.CreatedAt, "2006-01-02 15:04"))
		}
	}

	// Defer/Due fields
	if issue.DeferUntil != nil {
		lines = append(lines, styles.subtle.Render("Deferred: ")+m.formatDeferUntil(*issue.DeferUntil))
	}
	if issue.DueDate != nil {
		lines = append(lines, styles.subtle.Render("Due: ")+m.formatDueDate(*issue.DueDate))
	}
	if issue.DeferCount > 0 {
		s := "s"
		if issue.DeferCount == 1 {
			s = ""
		}
		lines = append(lines, styles.subtle.Render(fmt.Sprintf("Deferred %d time%s", issue.DeferCount, s)))
	}

	lines = append(lines, "")

	// Epic tasks section (if this is an epic with children)
	if issue.Type == models.TypeEpic && len(modal.EpicTasks) > 0 {
		header := fmt.Sprintf("TASKS IN EPIC (%d)", len(modal.EpicTasks))
		if modal.TaskSectionFocused {
			header = styles.modalEpicFocused.Render(header + " [j/k:nav Enter:open Tab:scroll]")
		} else {
			header = styles.sectionHeader.Render(header + " [Tab:focus]")
		}
		lines = append(lines, header)

		for i, task := range modal.EpicTasks {
			prefix := "  "
			taskLine := fmt.Sprintf("%s %s %s %s",
				m.formatTypeIcon(task.Type),
				styles.subtle.Render(task.ID),
				m.formatStatus(task.Status),
				truncateString(task.Title, contentWidth-29))

			if modal.TaskSectionFocused && i == modal.EpicTasksCursor {
				taskLine = styles.modalSelected.Render("> " + m.formatTypeIcon(task.Type) + " " + task.ID + " " + m.formatStatus(task.Status) + " " + truncateString(task.Title, contentWidth-29))
			} else {
				taskLine = prefix + taskLine
			}
			lines = append(lines, taskLine)
		}
		lines = append(lines, "")
	}

	// Description (use pre-rendered markdown from model)
	if issue.Description != "" {
		lines = append(lines, styles.sectionHeader.Render("DESCRIPTION"))
		rendered := modal.DescRender
		if rendered == "" {
			rendered = issue.Description // fallback if not rendered yet
		}
		lines = append(lines, strings.Split(rendered, "\n")...)
		lines = append(lines, "")
	}

	// Acceptance criteria (use pre-rendered markdown from model)
	if issue.Acceptance != "" {
		lines = append(lines, styles.sectionHeader.Render("ACCEPTANCE CRITERIA"))
		rendered := modal.AcceptRender
		if rendered == "" {
			rendered = issue.Acceptance // fallback if not rendered yet
		}
		lines = append(lines, strings.Split(rendered, "\n")...)
		lines = append(lines, "")
	}

	// Blocked by (dependencies) - split into active blockers vs resolved
	if len(modal.BlockedBy) > 0 {
		var activeBlockers, resolvedDeps []models.Issue
		for _, dep := range modal.BlockedBy {
			if dep.Status == models.StatusClosed {
				resolvedDeps = append(resolvedDeps, dep)
			} else {
				activeBlockers = append(activeBlockers, dep)
			}
		}

		// Show active blockers prominently
		if len(activeBlockers) > 0 {
			header := fmt.Sprintf("⚠ BLOCKED BY (%d)", len(activeBlockers))
			if modal.BlockedBySectionFocused {
				header = styles.modalBlockedFocused.Render(header + " [j/k:nav Enter:open Tab:next]")
			} else {
				header = styles.modalError.Render(header + " [Tab:focus]")
			}
			lines = append(lines, header)

			for i, dep := range activeBlockers {
				depLine := fmt.Sprintf("%s %s %s %s",
					m.formatTypeIcon(dep.Type),
					styles.title.Render(dep.ID),
					m.formatStatus(dep.Status),
					truncateString(dep.Title, contentWidth-24))
				if modal.BlockedBySectionFocused && i == modal.BlockedByCursor {
					depLine = styles.modalSelected.Render("> " + depLine)
				} else {
					depLine = "  " + depLine
				}
				lines = append(lines, depLine)
			}
			lines = append(lines, "")
		}

		// Show resolved dependencies dimmed
		if len(resolvedDeps) > 0 {
			lines = append(lines, styles.subtle.Render(fmt.Sprintf("✓ RESOLVED DEPS (%d)", len(resolvedDeps))))
			for _, dep := range resolvedDeps {
				depLine := styles.subtle.Render(fmt.Sprintf("  %s %s",
					dep.ID,
					truncateString(dep.Title, contentWidth-15)))
				lines = append(lines, depLine)
			}
			lines = append(lines, "")
		}
	}

	// Blocks (dependents)
	if len(modal.Blocks) > 0 {
		header := fmt.Sprintf("BLOCKS (%d)", len(modal.Blocks))
		if modal.BlocksSectionFocused {
			header = styles.modalBlocksFocused.Render(header + " [j/k:nav Enter:open Tab:next]")
		} else {
			header = styles.sectionHeader.Render(header + " [Tab:focus]")
		}
		lines = append(lines, header)

		for i, dep := range modal.Blocks {
			depLine := fmt.Sprintf("%s %s %s %s",
				m.formatTypeIcon(dep.Type),
				styles.title.Render(dep.ID),
				m.formatStatus(dep.Status),
				truncateString(dep.Title, contentWidth-24))
			if modal.BlocksSectionFocused && i == modal.BlocksCursor {
				depLine = styles.modalSelected.Render("> " + depLine)
			} else {
				depLine = "  " + depLine
			}
			lines = append(lines, depLine)
		}
		lines = append(lines, "")
	}

	// Latest handoff
	if modal.Handoff != nil {
		lines = append(lines, styles.sectionHeader.Render("LATEST HANDOFF"))
		lines = append(lines, styles.timestamp.Render(formatLocalTime(modal.Handoff.Timestamp, "2006-01-02 15:04"))+" "+
			styles.subtle.Render(truncateSession(modal.Handoff.SessionID)))
		if len(modal.Handoff.Done) > 0 {
			lines = append(lines, styles.modalSuccess.Render("Done:"))
			for _, item := range modal.Handoff.Done {
				lines = append(lines, "  • "+item)
			}
		}
		if len(modal.Handoff.Remaining) > 0 {
			lines = append(lines, styles.category[CategoryReviewable].Render("Remaining:"))
			for _, item := range modal.Handoff.Remaining {
				lines = append(lines, "  • "+item)
			}
		}
		if len(modal.Handoff.Uncertain) > 0 {
			lines = append(lines, styles.modalError.Render("Uncertain:"))
			for _, item := range modal.Handoff.Uncertain {
				lines = append(lines, "  • "+item)
			}
		}
		lines = append(lines, "")
	}

	// Recent logs
	if len(modal.Logs) > 0 {
		lines = append(lines, styles.sectionHeader.Render(fmt.Sprintf("RECENT LOGS (%d)", len(modal.Logs))))
		for _, log := range modal.Logs {
			lines = append(lines, m.renderLogLines(log, contentWidth)...)
		}
	}

	// Comments
	if len(modal.Comments) > 0 {
		lines = append(lines, styles.sectionHeader.Render(fmt.Sprintf("COMMENTS (%d)", len(modal.Comments))))
		for _, c := range modal.Comments {
			line := styles.timestamp.Render(formatLocalTime(c.CreatedAt, "01-02 15:04")) + " " +
				styles.subtle.Render(truncateSession(c.SessionID)) + " " +
				truncateString(c.Text, contentWidth-25)
			lines = append(lines, line)
		}
	}

	// Apply scroll offset
	visibleHeight := modalHeight - 4 // Account for border and footer
	totalLines := len(lines)

	// Clamp scroll
	maxScroll := totalLines - visibleHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	scroll := modal.Scroll
	if scroll > maxScroll {
		scroll = maxScroll
	}

	// Get visible lines
	endIdx := scroll + visibleHeight
	if endIdx > totalLines {
		endIdx = totalLines
	}
	visibleLines := lines[scroll:endIdx]

	// Build content
	content.WriteString(strings.Join(visibleLines, "\n"))

	// Add scroll indicator if needed
	if totalLines > visibleHeight {
		content.WriteString("\n")
		scrollInfo := styles.subtle.Render(fmt.Sprintf("─ %d/%d ─", scroll+1, totalLines))
		content.WriteString(scrollInfo)
	}

	return m.wrapModalWithDepth(content.String(), modalWidth, modalHeight)
}

// wrapStatsModal wraps stats content in a modal box
func (m Model) wrapStatsModal(content string, width, height int) string {
	// Use custom renderer if provided (for embedded mode with custom theming)
	if m.ModalRenderer != nil {
		// Add vertical padding to match lipgloss Padding(1, 2) behavior.
		// Custom renderer only handles horizontal padding, so we add blank lines
		// for top/bottom padding manually.
		paddedContent := m.fillModalSurface("\n"+content+"\n", hostContentWidth(width))
		// The host draws its own border and padding inside this outer box, so it
		// gets the same outer dimensions the standalone box would occupy.
		return m.ModalRenderer(paddedContent, width, height, ModalTypeStats, 1)
	}

	// Default lipgloss rendering
	modalStyle := m.renderStyles().kanbanBox.
		Padding(1, 2).
		Width(width).
		Height(height)

	return modalStyle.Render(m.fillModalSurface(content, 0))
}

// renderStatsModal renders the stats modal using the declarative modal library
func (m Model) renderStatsModal() string {
	// Use declarative modal when available and data is ready
	if m.StatsModal != nil && !m.StatsLoading && m.StatsError == nil &&
		m.StatsData != nil && m.StatsData.Error == nil {
		return m.StatsModal.Render(m.Width, m.Height, m.StatsMouseHandler)
	}

	// Fallback to legacy rendering for loading/error states
	return m.renderStatsModalLegacy()
}

// renderStatsModalLegacy is the legacy rendering for loading/error states
func (m Model) renderStatsModalLegacy() string {
	styles := m.renderStyles()
	// Calculate modal dimensions (80% of terminal, capped)
	modalWidth := m.Width * 80 / 100
	if modalWidth > 100 {
		modalWidth = 100
	}
	if modalWidth < 50 {
		modalWidth = 50
	}
	modalHeight := m.Height * 80 / 100
	if modalHeight > 40 {
		modalHeight = 40
	}
	if modalHeight < 20 {
		modalHeight = 20
	}

	var content strings.Builder

	// Loading state
	if m.StatsLoading {
		content.WriteString(styles.subtle.Render("Loading statistics..."))
		return m.wrapStatsModal(content.String(), modalWidth, modalHeight)
	}

	// Error state
	if m.StatsError != nil || m.StatsData == nil || m.StatsData.Error != nil {
		var errMsg string
		if m.StatsError != nil {
			errMsg = m.StatsError.Error()
		} else if m.StatsData != nil && m.StatsData.Error != nil {
			errMsg = m.StatsData.Error.Error()
		} else {
			errMsg = "Unknown error"
		}
		content.WriteString(styles.errorText.Render(fmt.Sprintf("Error: %s", errMsg)))
		content.WriteString("\n\n")
		content.WriteString(styles.subtle.Render("Press esc to close"))
		return m.wrapStatsModal(content.String(), modalWidth, modalHeight)
	}

	if m.StatsData == nil || m.StatsData.ExtendedStats == nil {
		content.WriteString(styles.subtle.Render("No stats available"))
		return m.wrapStatsModal(content.String(), modalWidth, modalHeight)
	}

	// Should not reach here - data ready means we use declarative modal
	return m.wrapStatsModal("Loading...", modalWidth, modalHeight)
}

// renderStatsContent renders the statistics content for the declarative modal.
// This is called from the Custom section and returns all content lines.
// The modal library handles scrolling automatically.
func (m Model) renderStatsContent(contentWidth int) string {
	styles := m.renderStyles()
	// Handle missing data gracefully (shouldn't happen, but be safe)
	if m.StatsData == nil || m.StatsData.ExtendedStats == nil {
		return styles.subtle.Render("No stats available")
	}

	stats := m.StatsData.ExtendedStats
	var lines []string

	// Status bar chart
	lines = append(lines, styles.sectionHeader.Render("STATUS BREAKDOWN"))
	lines = append(lines, m.renderStatusBarChart(stats, contentWidth))
	lines = append(lines, "")

	// Type breakdown (compact)
	typeBreakdown := m.formatTypeBreakdown(stats)
	if typeBreakdown != "" {
		lines = append(lines, styles.sectionHeader.Render("BY TYPE"))
		lines = append(lines, typeBreakdown)
		lines = append(lines, "")
	}

	// Priority breakdown (compact)
	priorityBreakdown := m.formatPriorityBreakdown(stats)
	if priorityBreakdown != "" {
		lines = append(lines, styles.sectionHeader.Render("BY PRIORITY"))
		lines = append(lines, priorityBreakdown)
		lines = append(lines, "")
	}

	// Summary stats
	lines = append(lines, styles.sectionHeader.Render("SUMMARY"))
	lines = append(lines, fmt.Sprintf("%s Total: %d", styles.statsTableLabel.Render("  "), stats.Total))
	lines = append(lines, fmt.Sprintf("%s Points: %d", styles.statsTableLabel.Render("  "), stats.TotalPoints))
	if stats.Total > 0 {
		lines = append(lines, fmt.Sprintf("%s Avg Points: %.1f", styles.statsTableLabel.Render("  "), stats.AvgPointsPerTask))
	}
	completionPct := int(stats.CompletionRate * 100)
	lines = append(lines, fmt.Sprintf("%s Completion: %d%%", styles.statsTableLabel.Render("  "), completionPct))
	lines = append(lines, "")

	// Timeline
	lines = append(lines, styles.sectionHeader.Render("TIMELINE"))
	if stats.OldestOpen != nil {
		age := time.Since(stats.OldestOpen.CreatedAt)
		ageDays := int(age.Hours() / 24)
		lines = append(lines, fmt.Sprintf("%s Oldest open: %s (%dd)", styles.statsTableLabel.Render("  "),
			stats.OldestOpen.ID, ageDays))
	}
	if stats.LastClosed != nil {
		lines = append(lines, fmt.Sprintf("%s Last closed: %s", styles.statsTableLabel.Render("  "),
			stats.LastClosed.ID))
	}
	lines = append(lines, fmt.Sprintf("%s Created today: %d", styles.statsTableLabel.Render("  "), stats.CreatedToday))
	lines = append(lines, fmt.Sprintf("%s Created this week: %d", styles.statsTableLabel.Render("  "), stats.CreatedThisWeek))
	lines = append(lines, "")

	// Activity
	lines = append(lines, styles.sectionHeader.Render("ACTIVITY"))
	lines = append(lines, fmt.Sprintf("%s Total logs: %d", styles.statsTableLabel.Render("  "), stats.TotalLogs))
	lines = append(lines, fmt.Sprintf("%s Total handoffs: %d", styles.statsTableLabel.Render("  "), stats.TotalHandoffs))
	if stats.MostActiveSession != "" {
		lines = append(lines, fmt.Sprintf("%s Most active: %s", styles.statsTableLabel.Render("  "),
			truncateSession(stats.MostActiveSession)))
	}

	return strings.Join(lines, "\n")
}

// renderHandoffsModal renders the handoffs modal
func (m Model) renderHandoffsModal() string {
	// Use declarative modal when available and data is ready
	if m.HandoffsModal != nil && !m.HandoffsLoading && m.HandoffsError == nil && len(m.HandoffsData) > 0 {
		return m.HandoffsModal.Render(m.Width, m.Height, m.HandoffsMouseHandler)
	}

	// Fallback to legacy rendering for loading/error/empty states
	return m.renderHandoffsModalLegacy()
}

// renderHandoffsModalLegacy is the legacy rendering for loading/error/empty states
func (m Model) renderHandoffsModalLegacy() string {
	styles := m.renderStyles()
	// Calculate modal dimensions (80% of terminal, capped)
	modalWidth := m.Width * 80 / 100
	if modalWidth > 100 {
		modalWidth = 100
	}
	if modalWidth < 50 {
		modalWidth = 50
	}
	modalHeight := m.Height * 80 / 100
	if modalHeight > 40 {
		modalHeight = 40
	}
	if modalHeight < 15 {
		modalHeight = 15
	}

	var content strings.Builder

	// Loading state
	if m.HandoffsLoading {
		content.WriteString(styles.subtle.Render("Loading handoffs..."))
		return m.wrapHandoffsModal(content.String(), modalWidth, modalHeight)
	}

	// Error state
	if m.HandoffsError != nil {
		content.WriteString(styles.modalError.Render(fmt.Sprintf("Error: %v", m.HandoffsError)))
		content.WriteString("\n\n")
		content.WriteString(styles.subtle.Render("Press esc to close"))
		return m.wrapHandoffsModal(content.String(), modalWidth, modalHeight)
	}

	// Empty state
	if len(m.HandoffsData) == 0 {
		content.WriteString(styles.subtle.Render("No handoffs found"))
		return m.wrapHandoffsModal(content.String(), modalWidth, modalHeight)
	}

	// This should not be reached in practice (declarative modal handles this case)
	content.WriteString(styles.subtle.Render("Loading..."))
	return m.wrapHandoffsModal(content.String(), modalWidth, modalHeight)
}

// wrapHandoffsModal wraps content in a modal box with green border
func (m Model) wrapHandoffsModal(content string, width, height int) string {
	styles := m.renderStyles()
	footer := styles.subtle.Render("↑↓:select  Enter:open issue  Esc:close  r:refresh")
	inner := lipgloss.JoinVertical(lipgloss.Left, content, "", footer)

	// Use custom renderer if provided (for embedded mode with custom theming)
	if m.ModalRenderer != nil {
		// Add vertical padding to match lipgloss Padding(1, 2) behavior.
		// Custom renderer only handles horizontal padding, so we add blank lines
		// for top/bottom padding manually.
		paddedInner := m.fillModalSurface("\n"+inner+"\n", hostContentWidth(width))
		// The host draws its own border and padding inside this outer box, so it
		// gets the same outer dimensions the standalone box would occupy.
		return m.ModalRenderer(paddedInner, width, height, ModalTypeHandoffs, 1)
	}

	// Default lipgloss rendering
	modalStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(m.themeOrDefault().Success)).
		Foreground(lipgloss.Color(m.themeOrDefault().TextPrimary)).
		Background(lipgloss.Color(m.themeOrDefault().Surface)).
		Padding(1, 2).
		Width(width).
		Height(height)

	return modalStyle.Render(m.fillModalSurface(inner, 0))
}

// renderBoardPicker renders the board picker modal
func (m Model) renderBoardPicker() string {
	styles := m.renderStyles()
	// Use declarative modal when available
	if m.BoardPickerModal != nil && m.BoardPickerMouseHandler != nil && len(m.AllBoards) > 0 {
		return m.BoardPickerModal.Render(m.Width, m.Height, m.BoardPickerMouseHandler)
	}

	// Fallback: render empty state or loading state
	modalWidth := m.Width * 60 / 100
	if modalWidth > 80 {
		modalWidth = 80
	}
	if modalWidth < 40 {
		modalWidth = 40
	}
	modalHeight := m.Height * 60 / 100
	if modalHeight > 30 {
		modalHeight = 30
	}
	if modalHeight < 10 {
		modalHeight = 10
	}

	var content strings.Builder

	// Empty state
	if len(m.AllBoards) == 0 {
		content.WriteString(styles.subtle.Render("No boards found"))
		content.WriteString("\n\n")
		content.WriteString(styles.subtle.Render("Create a board with: td board create <name>"))
	} else {
		// Loading state (modal not yet created)
		content.WriteString(styles.subtle.Render("Loading boards..."))
	}

	return m.wrapBoardPickerModal(content.String(), modalWidth, modalHeight)
}

// wrapBoardPickerModal wraps board picker content in a styled modal
func (m Model) wrapBoardPickerModal(content string, width, height int) string {
	footer := m.renderStyles().subtle.Render("↑↓:select  Enter:open  Esc:close")
	inner := lipgloss.JoinVertical(lipgloss.Left, content, "", footer)

	// Use custom renderer if provided (for embedded mode with custom theming)
	if m.ModalRenderer != nil {
		// Add vertical padding to match lipgloss Padding(1, 2) behavior.
		// Custom renderer only handles horizontal padding, so we add blank lines
		// for top/bottom padding manually.
		paddedInner := m.fillModalSurface("\n"+inner+"\n", hostContentWidth(width))
		// The host draws its own border and padding inside this outer box, so it
		// gets the same outer dimensions the standalone box would occupy.
		return m.ModalRenderer(paddedInner, width, height, ModalTypeBoardPicker, 1)
	}

	// Default lipgloss rendering
	modalStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(m.themeOrDefault().Primary)).
		Foreground(lipgloss.Color(m.themeOrDefault().TextPrimary)).
		Background(lipgloss.Color(m.themeOrDefault().Surface)).
		Padding(1, 2).
		Width(width).
		Height(height)

	return modalStyle.Render(m.fillModalSurface(inner, 0))
}

// renderFormModal renders the form modal using huh form
func (m Model) renderFormModal() string {
	if m.FormState == nil || m.FormState.Form == nil {
		return ""
	}

	modalWidth, _ := m.formModalDimensions()

	// Set form width to the modal content area.
	formWidth := modalInnerWidth(modalWidth)
	if formWidth > 0 {
		m.FormState.Width = formWidth
		m.FormState.Form.WithWidth(formWidth)
	}

	// Render the huh form
	formView := m.FormState.Form.View()

	// Interactive buttons
	submitFocused := m.FormState.ButtonFocus == formButtonFocusSubmit
	cancelFocused := m.FormState.ButtonFocus == formButtonFocusCancel
	submitHovered := m.FormState.ButtonHover == 1
	cancelHovered := m.FormState.ButtonHover == 2
	styles := m.renderStyles()
	theme := m.themeOrDefault()
	buttons := m.renderButtonPair("Submit", "Cancel", submitFocused, cancelFocused, submitHovered, cancelHovered, false, false)

	// Build footer with key hints (truncated to fit modal content width)
	var footerParts []string
	if m.FormState.ShowExtended {
		footerParts = append(footerParts, styles.subtle.Render("Ctrl+X:hide extended"))
	} else {
		footerParts = append(footerParts, styles.subtle.Render("Ctrl+X:show extended"))
	}
	footerParts = append(footerParts, styles.subtle.Render("Tab:next  Shift+Tab:prev  Enter:select"))
	footerParts = append(footerParts, styles.subtle.Render("Ctrl+S:submit  Esc:cancel"))
	footer := strings.Join(footerParts, "  ")
	if lipgloss.Width(footer) > formWidth {
		footer = lipgloss.NewStyle().MaxWidth(formWidth).Render(footer)
	}

	// Render autofill dropdown if active and inject inline below the focused field.
	dropdownView := m.renderFormAutofillDropdown()

	if dropdownView != "" && m.FormState.Autofill != nil {
		switch m.FormState.Autofill.FieldKey {
		case formKeyParent:
			// Inject dropdown between Parent Epic and Story Points fields
			formView = insertDropdownAfterField(formView, dropdownView, "Story Points")
		case formKeyDependencies:
			if m.FormState.Mode == FormModeEdit {
				// In edit mode, Status follows Dependencies — inject before it
				formView = insertDropdownAfterField(formView, dropdownView, "Status")
			} else {
				// In create mode, Dependencies is last field — append after form
				formView = formView + "\n" + dropdownView
			}
		}
	}

	// Combine form (with inline dropdown if any) and footer
	inner := lipgloss.JoinVertical(lipgloss.Left, formView, "", buttons, "", footer)

	// Dynamic modal height: content-sized, capped at terminal height.
	// Account for border (2) and vertical padding (2 top + 2 bottom from Padding(1,2)).
	maxHeight := m.Height - 2
	// Available lines inside the modal box (inside border + padding)
	availableLines := maxHeight - 4 // 2 border + 2 padding rows
	if availableLines < 5 {
		availableLines = 5
	}

	// Apply scroll windowing when content overflows.
	allLines := strings.Split(inner, "\n")
	totalLines := len(allLines)
	scrollOffset := m.FormScrollOffset
	scrolled := totalLines > availableLines

	var visibleInner string
	if scrolled {
		// Clamp scroll offset
		maxScroll := totalLines - availableLines
		if maxScroll < 0 {
			maxScroll = 0
		}
		if scrollOffset > maxScroll {
			scrollOffset = maxScroll
		}
		if scrollOffset < 0 {
			scrollOffset = 0
		}

		// Slice visible window (reserve 1 line for scroll indicators)
		indicatorLines := 1
		viewLines := availableLines - indicatorLines
		if viewLines < 1 {
			viewLines = 1
		}
		end := scrollOffset + viewLines
		if end > totalLines {
			end = totalLines
		}
		visible := allLines[scrollOffset:end]

		// Build scroll indicator line
		var indicator string
		canScrollUp := scrollOffset > 0
		canScrollDown := end < totalLines
		upArrow := styles.subtle.Render("▲")
		downArrow := styles.subtle.Render("▼")
		switch {
		case canScrollUp && canScrollDown:
			indicator = upArrow + styles.subtle.Render(" scroll ") + downArrow
		case canScrollUp:
			indicator = upArrow + styles.subtle.Render(" top visible — PgUp/Shift+Tab to scroll")
		default:
			indicator = downArrow + styles.subtle.Render(" more below — PgDn/Tab to scroll")
		}

		visibleInner = strings.Join(visible, "\n") + "\n" + indicator
	} else {
		visibleInner = inner
	}

	// Use custom renderer if provided (for embedded mode with custom theming)
	if m.ModalRenderer != nil {
		// Add vertical padding to match lipgloss Padding(1, 2) behavior.
		// Custom renderer only handles horizontal padding, so we add blank lines
		// for top/bottom padding manually.
		paddedInner := m.fillModalSurface("\n"+visibleInner+"\n", hostContentWidth(modalWidth))
		var renderedHeight int
		if scrolled {
			renderedHeight = maxHeight
		} else {
			renderedHeight = lipgloss.Height(paddedInner) + 2 // +2 for borders
			if renderedHeight > maxHeight {
				renderedHeight = maxHeight
			}
		}
		return m.ModalRenderer(paddedInner, modalWidth, renderedHeight, ModalTypeForm, 1)
	}

	// Default lipgloss rendering
	// Select border color - cyan for forms (different from issue modals)
	borderColor := lipgloss.Color(theme.Info)

	var actualHeight int
	if scrolled {
		actualHeight = maxHeight
	} else {
		// Measure actual content height and cap at terminal bounds
		contentHeight := lipgloss.Height(visibleInner)
		actualHeight = contentHeight + 2 // +2 for Padding(1, 2) vertical
		if actualHeight > maxHeight {
			actualHeight = maxHeight
		}
	}

	modalStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Foreground(lipgloss.Color(theme.TextPrimary)).
		Background(lipgloss.Color(theme.Surface)).
		Padding(1, 2).
		Width(modalWidth).
		Height(actualHeight)

	return modalStyle.Render(m.fillModalSurface(visibleInner, 0))
}

// renderStatusBarChart renders a horizontal bar chart for status breakdown
func (m Model) renderStatusBarChart(stats *models.ExtendedStats, width int) string {
	styles := m.renderStyles()
	var lines []string

	statuses := []models.Status{
		models.StatusOpen,
		models.StatusInProgress,
		models.StatusBlocked,
		models.StatusInReview,
		models.StatusClosed,
	}

	// Find max count for scaling
	var maxCount int
	for _, status := range statuses {
		if count := stats.ByStatus[status]; count > maxCount {
			maxCount = count
		}
	}

	if maxCount == 0 {
		maxCount = 1 // Avoid division by zero
	}

	// Bar width (account for label and count)
	barWidth := width - 20

	for _, status := range statuses {
		count := stats.ByStatus[status]

		// Calculate bar length (proportional to max)
		barLen := 0
		if count > 0 && maxCount > 0 {
			barLen = (count * barWidth) / maxCount
		}

		// Build bar with appropriate color from pre-created styles
		statusColor := styles.statusChart[status]

		// Build filled and empty segments
		filled := strings.Repeat(statsBarFilled, barLen)
		empty := strings.Repeat(statsBarEmpty, barWidth-barLen)
		bar := statusColor.Render(filled) + styles.subtle.Render(empty)

		// Format label and count
		label := fmt.Sprintf("%-11s", string(status))
		countStr := fmt.Sprintf("%2d", count)

		line := fmt.Sprintf("  %s %s %s", label, bar, countStr)
		lines = append(lines, line)
	}

	return strings.Join(lines, "\n")
}

// formatTypeBreakdown formats a compact type breakdown
func (m Model) formatTypeBreakdown(stats *models.ExtendedStats) string {
	types := []models.Type{
		models.TypeBug,
		models.TypeFeature,
		models.TypeTask,
		models.TypeEpic,
		models.TypeChore,
	}

	var parts []string
	for _, t := range types {
		count := stats.ByType[t]
		if count > 0 {
			parts = append(parts, fmt.Sprintf("%s:%d", t, count))
		}
	}

	if len(parts) == 0 {
		return ""
	}

	return m.renderStyles().statsTableLabel.Render("  ") + strings.Join(parts, "  ")
}

// formatPriorityBreakdown formats a compact priority breakdown
func (m Model) formatPriorityBreakdown(stats *models.ExtendedStats) string {
	priorities := []models.Priority{
		models.PriorityP0,
		models.PriorityP1,
		models.PriorityP2,
		models.PriorityP3,
		models.PriorityP4,
	}

	var parts []string
	for _, p := range priorities {
		count := stats.ByPriority[p]
		if count > 0 {
			parts = append(parts, fmt.Sprintf("%s:%d", p, count))
		}
	}

	if len(parts) == 0 {
		return ""
	}

	return m.renderStyles().statsTableLabel.Render("  ") + strings.Join(parts, "  ")
}

// fillModalSurface paints the modal surface behind every cell of content.
//
// Lip Gloss only emits the block background at the start of a line and around
// padding it adds itself, so a nested style's reset clears it for the rest of
// the line. Host chrome renderers pad short lines with unstyled spaces of their
// own. Both leave the surface splotchy behind styled text; re-applying the
// background after every SGR (and padding to width when the host owns the
// chrome) keeps it solid. width <= 0 leaves padding to Lip Gloss.
func (m Model) fillModalSurface(content string, width int) string {
	return ansifill.Lines(content, ansifill.Code(m.themeOrDefault().Surface), width)
}

// modalInnerWidth returns the columns available to content inside a modal box
// of the given outer width.
//
// Lip Gloss v2 counts border and padding inside Width, so a Width(outer) box
// with Padding(1, 2) leaves outer-6 columns. Content built for outer-4 (the v1
// budget) overruns by two cells and Lip Gloss re-wraps the overrun onto its own
// unindented line, which is what made wrapped log and description text jagged.
func modalInnerWidth(outer int) int {
	return outer - 6
}

// hostContentWidth converts a modal outer width into the interior width its
// chrome renderer exposes: the host spends one cell per side on the border and
// one more per side on padding, so its interior runs two cells wider than the
// standalone one. Content is wrapped to modalInnerWidth for both; the surface
// fill covers the difference so the host never pads with unstyled spaces.
func hostContentWidth(width int) int {
	return width - 4
}

// wrapModalWithDepth wraps content in a modal box with depth-aware styling
func (m Model) wrapModalWithDepth(content string, width, height int) string {
	depth := m.ModalDepth()
	styles := m.renderStyles()
	theme := m.themeOrDefault()

	// Build footer with breadcrumb if depth > 1
	var footerParts []string

	// Add status message if present (not in embedded mode - sidecar handles toasts)
	if m.StatusMessage != "" && !m.Embedded {
		footerParts = append(footerParts, styles.modalSuccess.Render(m.StatusMessage))
	}

	// Add breadcrumb for stacked modals
	if breadcrumb := m.ModalBreadcrumb(); breadcrumb != "" {
		footerParts = append(footerParts, styles.modalBreadcrumb.Render(breadcrumb))
	}

	// Add key hints
	modal := m.CurrentModal()
	if modal != nil && modal.TaskSectionFocused {
		footerParts = append(footerParts, styles.subtle.Render("↑↓:navigate  Enter:open  Tab:scroll  Esc:close"))
	} else if depth > 1 {
		// Show Tab hint if this is an epic with tasks
		if modal != nil && modal.Issue != nil && modal.Issue.Type == models.TypeEpic && len(modal.EpicTasks) > 0 {
			footerParts = append(footerParts, styles.subtle.Render("↑↓:scroll  Tab:tasks  Esc:back  r:refresh"))
		} else {
			footerParts = append(footerParts, styles.subtle.Render("↑↓:scroll  Esc:back  r:refresh"))
		}
	} else {
		footerParts = append(footerParts, styles.subtle.Render(m.Keymap.ModalFooterHelp()))
	}

	footer := strings.Join(footerParts, "\n")
	inner := lipgloss.JoinVertical(lipgloss.Left, content, "", footer)

	// Use custom renderer if provided (for embedded mode with custom theming)
	if m.ModalRenderer != nil {
		// Add vertical padding to match lipgloss Padding(1, 2) behavior.
		// Custom renderer only handles horizontal padding, so we add blank lines
		// for top/bottom padding manually.
		paddedInner := m.fillModalSurface("\n"+inner+"\n", hostContentWidth(width))
		// The host draws its own border and padding inside this outer box, so it
		// gets the same outer dimensions the standalone box would occupy.
		return m.ModalRenderer(paddedInner, width, height, ModalTypeIssue, depth)
	}

	// Default lipgloss rendering
	// Select border color based on depth
	var borderColor color.Color
	switch depth {
	case 1:
		borderColor = lipgloss.Color(theme.Primary)
	case 2:
		borderColor = lipgloss.Color(theme.Info)
	default:
		borderColor = lipgloss.Color(theme.Warning)
	}

	modalStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Foreground(lipgloss.Color(theme.TextPrimary)).
		Background(lipgloss.Color(theme.Surface)).
		Padding(1, 2).
		Width(width).
		Height(height)

	return modalStyle.Render(m.fillModalSurface(inner, 0))
}

// wrapConfirmationModal wraps content in a confirmation modal box with standard styling
func (m Model) wrapConfirmationModal(content string, width int) string {
	// Calculate height from content lines + padding (1 top + 1 bottom)
	height := strings.Count(content, "\n") + 1 + 2

	// Use custom renderer if provided (for embedded mode with custom theming)
	if m.ModalRenderer != nil {
		// Add vertical padding to match lipgloss Padding(1, 2) behavior.
		// Custom renderer only handles horizontal padding, so we add blank lines
		// for top/bottom padding manually.
		paddedContent := m.fillModalSurface("\n"+content+"\n", hostContentWidth(width))
		// The host draws its own border and padding inside this outer box, so it
		// gets the same outer dimensions the standalone box would occupy.
		return m.ModalRenderer(paddedContent, width, height, ModalTypeConfirmation, 1)
	}

	// Default lipgloss rendering
	modalStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(m.themeOrDefault().Error)).
		Foreground(lipgloss.Color(m.themeOrDefault().TextPrimary)).
		Background(lipgloss.Color(m.themeOrDefault().Surface)).
		Padding(1, 2).
		Width(width)

	return modalStyle.Render(m.fillModalSurface(content, 0))
}

// renderDeleteConfirmation renders the delete confirmation dialog using the declarative modal library
func (m Model) renderDeleteConfirmation() string {
	// Use declarative modal when available
	if m.DeleteConfirmModal != nil && m.DeleteConfirmMouseHandler != nil {
		return m.DeleteConfirmModal.Render(m.Width, m.Height, m.DeleteConfirmMouseHandler)
	}

	// Fallback to legacy rendering (should not happen in normal flow)
	return m.renderDeleteConfirmationLegacy()
}

// renderDeleteConfirmationLegacy is the legacy rendering for the delete confirmation dialog
// Kept for backward compatibility and edge cases
func (m Model) renderDeleteConfirmationLegacy() string {
	styles := m.renderStyles()
	width := 40
	if len(m.ConfirmTitle) > 30 {
		width = len(m.ConfirmTitle) + 10
	}
	if width > 60 {
		width = 60
	}

	var content strings.Builder

	// Title
	action := "Delete"
	if m.ConfirmAction != "delete" {
		action = m.ConfirmAction
	}
	content.WriteString(styles.title.Render(fmt.Sprintf("%s %s?", action, m.ConfirmIssueID)))
	content.WriteString("\n")

	// Issue title (truncated to fit on one line)
	// Content width is width - 6 (border 2 + padding 4), minus 2 for quotes
	maxTitleLen := width - 10
	if maxTitleLen < 20 {
		maxTitleLen = 20
	}
	title := m.ConfirmTitle
	if len(title) > maxTitleLen {
		title = title[:maxTitleLen-3] + "..."
	}
	content.WriteString(styles.subtle.Render(fmt.Sprintf("\"%s\"", title)))
	content.WriteString("\n\n")

	// Interactive buttons
	yesFocused := m.ConfirmButtonFocus == 0
	noFocused := m.ConfirmButtonFocus == 1
	yesHovered := m.ConfirmButtonHover == 1
	noHovered := m.ConfirmButtonHover == 2

	yesBtn := m.renderButton("Yes", yesFocused, yesHovered, true)
	noBtn := m.renderButton("No", noFocused, noHovered, false)

	content.WriteString(yesBtn)
	content.WriteString("  ")
	content.WriteString(noBtn)
	content.WriteString("\n\n")

	// Shortcut hints
	content.WriteString(styles.subtle.Render("Tab:switch  Y/N:quick  Esc:cancel"))

	return m.wrapConfirmationModal(content.String(), width)
}

// Legacy renderCloseConfirmation removed - close confirmation now uses declarative modal

func renderLogLines(log models.Log, contentWidth int) []string {
	styles := newMonitorStyles(DefaultTheme())
	prefix := styles.timestamp.Render(formatLocalTime(log.Timestamp, "01-02 15:04")) + " " +
		styles.subtle.Render(truncateSession(log.SessionID)) + " "
	prefixWidth := lipgloss.Width(prefix)
	messageWidth := contentWidth - prefixWidth
	if messageWidth < 1 {
		messageWidth = 1
	}

	wrappedMessage := cellbuf.Wrap(log.Message, messageWidth, "")
	messageLines := strings.Split(wrappedMessage, "\n")

	indent := strings.Repeat(" ", prefixWidth)
	lines := make([]string, 0, len(messageLines))
	for i, line := range messageLines {
		if i == 0 {
			lines = append(lines, prefix+line)
		} else {
			lines = append(lines, indent+line)
		}
	}

	return lines
}

func (m Model) renderLogLines(log models.Log, contentWidth int) []string {
	styles := m.renderStyles()
	prefix := styles.timestamp.Render(formatLocalTime(log.Timestamp, "01-02 15:04")) + " " +
		styles.subtle.Render(truncateSession(log.SessionID)) + " "
	prefixWidth := lipgloss.Width(prefix)
	messageWidth := contentWidth - prefixWidth
	if messageWidth < 1 {
		messageWidth = 1
	}
	wapped := cellbuf.Wrap(log.Message, messageWidth, "")
	messageLines := strings.Split(wapped, "\n")
	indent := strings.Repeat(" ", prefixWidth)
	lines := make([]string, 0, len(messageLines))
	for i, line := range messageLines {
		if i == 0 {
			lines = append(lines, prefix+line)
		} else {
			lines = append(lines, indent+line)
		}
	}
	return lines
}

// formatLocalTime formats t in the process local timezone.
// All monitor wall-clock timestamps should go through this (or .Local()) so
// UTC-stored DB values render as local time rather than UTC wall clock.
func formatLocalTime(t time.Time, layout string) string {
	return t.Local().Format(layout)
}

// calendarDaysBetween returns the signed count of civil calendar days from
// start to end (end − start). Both times are reduced to their calendar dates
// in their own locations; the difference is computed at noon UTC so a
// 23-hour spring-forward or 25-hour fall-back day still counts as one day.
// Using t.Sub(...).Hours()/24 truncates those DST transitions to 0 or 1
// incorrectly (e.g. "tomorrow" during US spring-forward becomes "today").
func calendarDaysBetween(start, end time.Time) int {
	y1, m1, d1 := start.Date()
	y2, m2, d2 := end.Date()
	a := time.Date(y1, m1, d1, 12, 0, 0, 0, time.UTC)
	b := time.Date(y2, m2, d2, 12, 0, 0, 0, time.UTC)
	return int(b.Sub(a).Hours() / 24)
}

// formatDeferUntil formats a defer_until date string for display.
// dateStr is a civil date (YYYY-MM-DD) interpreted in the local timezone.
func formatDeferUntil(dateStr string) string {
	t, err := time.ParseInLocation("2006-01-02", dateStr, time.Local)
	if err != nil {
		return dateStr
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	days := calendarDaysBetween(today, t)
	switch {
	case days < 0:
		return newMonitorStyles(DefaultTheme()).modalWarning.Render(t.Format("Jan 2") + " (past)")
	case days == 0:
		return "today"
	case days == 1:
		return "tomorrow"
	default:
		return fmt.Sprintf("%s (%d days)", t.Format("Jan 2"), days)
	}
}

func (m Model) formatDeferUntil(dateStr string) string {
	t, err := time.ParseInLocation("2006-01-02", dateStr, time.Local)
	if err != nil {
		return dateStr
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	days := calendarDaysBetween(today, t)
	if days < 0 {
		return m.renderStyles().modalWarning.Render(t.Format("Jan 2") + " (past)")
	}
	if days == 0 {
		return "today"
	}
	if days == 1 {
		return "tomorrow"
	}
	return fmt.Sprintf("%s (%d days)", t.Format("Jan 2"), days)
}

// formatDueDate formats a due_date string for display with urgency styling.
// dateStr is a civil date (YYYY-MM-DD) interpreted in the local timezone.
func formatDueDate(dateStr string) string {
	t, err := time.ParseInLocation("2006-01-02", dateStr, time.Local)
	if err != nil {
		return dateStr
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	days := calendarDaysBetween(today, t)
	switch {
	case days < 0:
		n := -days
		s := "s"
		if n == 1 {
			s = ""
		}
		return newMonitorStyles(DefaultTheme()).modalError.Render(fmt.Sprintf("OVERDUE by %d day%s", n, s))
	case days == 0:
		return newMonitorStyles(DefaultTheme()).modalWarning.Render("due TODAY")
	case days <= 7:
		return newMonitorStyles(DefaultTheme()).modalWarning.Render(fmt.Sprintf("%s (%d days)", t.Format("Jan 2"), days))
	default:
		return fmt.Sprintf("%s (%d days)", t.Format("Jan 2"), days)
	}
}

func (m Model) formatDueDate(dateStr string) string {
	t, err := time.ParseInLocation("2006-01-02", dateStr, time.Local)
	if err != nil {
		return dateStr
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	days := calendarDaysBetween(today, t)
	styles := m.renderStyles()
	switch {
	case days < 0:
		n := -days
		suffix := "s"
		if n == 1 {
			suffix = ""
		}
		return styles.modalError.Render(fmt.Sprintf("OVERDUE by %d day%s", n, suffix))
	case days == 0:
		return styles.modalWarning.Render("due TODAY")
	case days <= 7:
		return styles.modalWarning.Render(fmt.Sprintf("%s (%d days)", t.Format("Jan 2"), days))
	default:
		return fmt.Sprintf("%s (%d days)", t.Format("Jan 2"), days)
	}
}

// renderSearchBar renders the search input bar when search mode is active
func (m Model) renderSearchBar() string {
	if !m.SearchMode && m.SearchQuery == "" {
		return ""
	}

	var sb strings.Builder
	styles := m.renderStyles()

	// Icon: triangle with color indicating state
	// Pink when in search mode, orange when filter active, subtle otherwise
	if m.SearchMode {
		sb.WriteString(styles.searchEditing.Render("▸"))
		sb.WriteString(" ")
	} else {
		// Orange triangle to match the active filter query
		sb.WriteString(styles.searchActive.Render("▸"))
		sb.WriteString(" ")
	}

	// Render the textinput (includes cursor and query)
	if m.SearchMode {
		sb.WriteString(m.SearchInput.View())
	} else {
		// Not in search mode but have a query - show it bright to indicate active filtering
		sb.WriteString(styles.searchActive.Render(m.SearchQuery))
	}

	// Closed indicator
	if m.IncludeClosed {
		numClosed := len(m.TaskList.Closed)
		sb.WriteString("  ")
		sb.WriteString(styles.subtle.Render(fmt.Sprintf("[%d closed]", numClosed)))
	}

	// Hint
	padding := m.Width - lipgloss.Width(sb.String()) - 12
	if padding > 0 {
		sb.WriteString(strings.Repeat(" ", padding))
	}
	sb.WriteString(styles.subtle.Render("[Esc:exit]"))

	return styles.searchBar.Render(sb.String())
}

// renderFooter renders the footer with key bindings and refresh time
func (m Model) renderFooter() string {
	styles := m.renderStyles()
	// Use board-specific footer when in board mode
	var keysStr string
	if m.TaskListMode == TaskListModeBoard {
		keysStr = m.Keymap.BoardFooterHelp()
	} else {
		keysStr = m.Keymap.FooterHelp()
	}
	keys := styles.help.Render(keysStr)

	// Show active sessions indicator
	sessionsIndicator := ""
	if len(m.ActiveSessions) > 0 {
		sessionsIndicator = styles.activeSession.Render(fmt.Sprintf(" %d active ", len(m.ActiveSessions)))
	}

	// Show prominent handoff alert if new handoffs occurred
	handoffAlert := ""
	if len(m.RecentHandoffs) > 0 {
		handoffAlert = styles.handoffAlert.Render(fmt.Sprintf(" [%d HANDOFF] ", len(m.RecentHandoffs)))
	}

	// Show prominent review alert if items need review
	reviewAlert := ""
	if len(m.TaskList.Reviewable) > 0 {
		reviewAlert = styles.reviewAlert.Render(fmt.Sprintf(" [%d TO REVIEW] ", len(m.TaskList.Reviewable)))
	}

	// Show update available notification
	updateNotif := ""
	if m.UpdateAvail != nil {
		updateNotif = styles.updateAvailable.Render(fmt.Sprintf(" [UPDATE: %s] ", m.UpdateAvail.LatestVersion))
	}

	// Show status message toast (yank confirmation, errors, etc.)
	statusToast := ""
	if m.StatusMessage != "" {
		style := styles.toast
		if m.StatusIsError {
			style = styles.toastError
		}
		statusToast = style.Render(fmt.Sprintf(" %s ", m.StatusMessage))
	}

	refresh := styles.timestamp.Render(fmt.Sprintf("Last: %s", formatLocalTime(m.LastRefresh, "15:04:05")))

	// Calculate spacing
	padding := m.Width - lipgloss.Width(keys) - lipgloss.Width(sessionsIndicator) - lipgloss.Width(handoffAlert) - lipgloss.Width(reviewAlert) - lipgloss.Width(updateNotif) - lipgloss.Width(statusToast) - lipgloss.Width(refresh) - 2
	if padding < 0 {
		padding = 0
	}

	return fmt.Sprintf(" %s%s%s%s%s%s%s%s", keys, strings.Repeat(" ", padding), sessionsIndicator, handoffAlert, reviewAlert, updateNotif, statusToast, refresh)
}

// renderHelp renders the help modal with scrolling support
func (m Model) renderHelp() string {
	styles := m.renderStyles()
	theme := m.themeOrDefault()
	// Calculate modal dimensions (80% of terminal, clamped)
	modalWidth := m.Width * 80 / 100
	if modalWidth > 80 {
		modalWidth = 80
	}
	if modalWidth < 50 {
		modalWidth = 50
	}
	modalHeight := m.Height * 80 / 100
	if modalHeight > 40 {
		modalHeight = 40
	}
	if modalHeight < 15 {
		modalHeight = 15
	}

	// Get help text and split into lines
	helpText := m.Keymap.GenerateHelp()
	allLines := strings.Split(helpText, "\n")

	// Filter lines if filter is active
	var displayLines []string
	if m.HelpFilter != "" {
		filterLower := strings.ToLower(m.HelpFilter)
		for _, line := range allLines {
			if strings.Contains(strings.ToLower(line), filterLower) {
				displayLines = append(displayLines, line)
			}
		}
	} else {
		displayLines = allLines
	}

	// Calculate visible area
	visibleHeight := modalHeight - 4 // Account for border and footer
	if m.HelpFilterMode || m.HelpFilter != "" {
		visibleHeight-- // Account for filter input line
	}
	totalLines := len(displayLines)
	scroll := m.HelpScroll

	// Clamp scroll
	maxScroll := totalLines - visibleHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}

	// Build visible content
	var content strings.Builder

	// Show filter input if filtering
	if m.HelpFilterMode {
		filterStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Primary))
		content.WriteString(filterStyle.Render("/ " + m.HelpFilter + "█"))
		content.WriteString("\n")
	} else if m.HelpFilter != "" {
		filterStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Primary))
		matchInfo := styles.subtle.Render(fmt.Sprintf(" (%d matches)", totalLines))
		content.WriteString(filterStyle.Render("/ "+m.HelpFilter) + matchInfo)
		content.WriteString("\n")
	}

	// Show up indicator if scrolled down
	if scroll > 0 {
		content.WriteString(styles.subtle.Render(fmt.Sprintf("  ▲ %d more above\n", scroll)))
		visibleHeight-- // Reduce visible lines for indicator
	}

	// Get visible lines
	endIdx := scroll + visibleHeight
	if endIdx > totalLines {
		endIdx = totalLines
	}
	if scroll < totalLines {
		for i := scroll; i < endIdx; i++ {
			content.WriteString(m.renderHelpLine(displayLines[i]))
			if i < endIdx-1 {
				content.WriteString("\n")
			}
		}
	}

	// Show down indicator if more content below
	linesBelow := totalLines - endIdx
	if linesBelow > 0 {
		content.WriteString("\n")
		content.WriteString(styles.subtle.Render(fmt.Sprintf("  ▼ %d more below", linesBelow)))
	}

	// Build footer with scroll info
	var footerParts []string
	if totalLines > visibleHeight {
		scrollInfo := styles.subtle.Render(fmt.Sprintf("─ %d/%d ─", scroll+1, totalLines))
		footerParts = append(footerParts, scrollInfo)
	}
	if m.HelpFilter != "" {
		footerParts = append(footerParts, styles.subtle.Render("Esc:clear  j/k:scroll  ?:close"))
	} else {
		footerParts = append(footerParts, styles.subtle.Render("/:filter  j/k:scroll  Ctrl+d/u:½page  G/gg:end/start  ?/Esc:close"))
	}
	footer := strings.Join(footerParts, "  ")

	// Combine content and footer
	inner := lipgloss.JoinVertical(lipgloss.Left, content.String(), "", footer)
	if m.ModalRenderer != nil {
		paddedInner := m.fillModalSurface("\n"+inner+"\n", hostContentWidth(modalWidth))
		return m.ModalRenderer(paddedInner, modalWidth, modalHeight, ModalTypeHelp, 1)
	}

	// Style the modal
	modalStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(theme.Secondary)).
		Foreground(lipgloss.Color(theme.TextPrimary)).
		Background(lipgloss.Color(theme.Surface)).
		Padding(1, 2).
		Width(modalWidth).
		Height(modalHeight)

	return modalStyle.Render(m.fillModalSurface(inner, 0))
}

// determinePanelState determines the visual state of a panel for theming
func (m Model) determinePanelState(panel Panel) PanelState {
	// Check divider states first (more specific)
	dividerForPanel := -1
	switch panel {
	case PanelCurrentWork:
		dividerForPanel = 0
	case PanelTaskList:
		dividerForPanel = 1
	}

	if dividerForPanel >= 0 {
		if m.DraggingDivider == dividerForPanel {
			return PanelStateDividerActive
		}
		if m.DividerHover == dividerForPanel && m.DraggingDivider < 0 {
			return PanelStateDividerHover
		}
	}

	// Then check panel states
	if m.ActivePanel == panel {
		return PanelStateActive
	}
	if m.HoverPanel == panel {
		return PanelStateHover
	}
	return PanelStateNormal
}

const (
	emptyCurrentWorkMsg   = "Ask an agent to start a task with td and it will show up here."
	emptyBoardNoTasksMsg  = "No tasks yet. Ask an agent to create tasks with td or run td create."
	emptyBoardFilteredMsg = "No issues match the board query, try adjusting the status filter."
	emptyBoardFilterHint  = "Try adjusting the status filter with 'c' or 'F'"
	emptyActivityMsg      = "No recent activity"
	embeddedNextStepMsg   = "Next: Press [3] for Workspaces to create a worktree and start an agent shell."
)

// panelTitleIndent is the visible left pad of a panel title, so empty-state
// copy lines up with the title letters (the 'C' in CURRENT WORK).
func (m Model) panelTitleIndent() string {
	const marker = "T"
	plain := ansi.Strip(m.renderStyles().panelTitle.Render(marker))
	n := strings.Index(plain, marker)
	if n <= 0 {
		return " "
	}
	return strings.Repeat(" ", n)
}

func (m Model) withEmbeddedNextStep(lines []string) []string {
	if !m.Embedded || m.HasIssues {
		return lines
	}
	out := make([]string, 0, len(lines)+2)
	out = append(out, lines...)
	out = append(out, "", embeddedNextStepMsg)
	return out
}

func (m Model) boardEmptyStateBody() string {
	if m.HasIssues {
		return m.emptyStateBody([]string{emptyBoardFilteredMsg, "", emptyBoardFilterHint})
	}
	return m.emptyStateBody(m.withEmbeddedNextStep([]string{emptyBoardNoTasksMsg}))
}

// emptyStateBody renders empty-pane copy: a blank line under the header, then
// each line indented to match the panel title text.
func (m Model) emptyStateBody(lines []string) string {
	styles := m.renderStyles()
	indent := m.panelTitleIndent()
	indentWidth := lipgloss.Width(indent)
	contentWidth := m.Width - 4
	wrapWidth := contentWidth - indentWidth
	if wrapWidth < 16 {
		wrapWidth = contentWidth
		indent = ""
	}

	var b strings.Builder
	b.WriteByte('\n')
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if line == "" {
			continue
		}
		wrapped := cellbuf.Wrap(line, wrapWidth, "")
		for j, part := range strings.Split(wrapped, "\n") {
			if j > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(indent)
			b.WriteString(styles.subtle.Render(part))
		}
	}
	b.WriteByte('\n')
	return b.String()
}

// wrapPanel wraps content in a panel with title and border
func (m Model) wrapPanel(title, content string, height int, panel Panel) string {
	styles := m.renderStyles()
	// Use custom renderer if provided (for embedded mode with custom theming)
	if m.PanelRenderer != nil {
		state := m.determinePanelState(panel)
		// Render title
		titleStr := styles.panelTitle.Render(title)
		// Calculate content width
		contentWidth := m.Width - 4 // Account for border and padding
		// Truncate/pad content to fit
		lines := strings.Split(content, "\n")
		contentHeight := height - 3 // Title + border
		// Pad or truncate lines
		for len(lines) < contentHeight {
			lines = append(lines, "")
		}
		if len(lines) > contentHeight {
			lines = lines[:contentHeight]
		}
		// Ensure each line fits width
		for i, line := range lines {
			if lipgloss.Width(line) > contentWidth {
				lines[i] = truncateString(line, contentWidth)
			}
		}
		body := strings.Join(lines, "\n")
		// Combine title and body
		inner := lipgloss.JoinVertical(lipgloss.Left, titleStr, body)
		// Pass outer width (m.Width) - renderer expects outer dimensions including borders
		return m.PanelRenderer(inner, m.Width, height, state)
	}

	// Default lipgloss rendering
	style := styles.panel
	if m.ActivePanel == panel {
		style = styles.activePanel
	} else if m.HoverPanel == panel {
		style = styles.hoverPanel
	}

	// Override style for divider drag/hover feedback
	// Divider 0 is bottom of PanelCurrentWork, Divider 1 is bottom of PanelTaskList
	dividerForPanel := -1
	switch panel {
	case PanelCurrentWork:
		dividerForPanel = 0
	case PanelTaskList:
		dividerForPanel = 1
	}

	if dividerForPanel >= 0 {
		if m.DraggingDivider == dividerForPanel {
			style = styles.dividerActivePanel
		} else if m.DividerHover == dividerForPanel && m.DraggingDivider < 0 {
			style = styles.dividerHoverPanel
		}
	}

	// Render title
	titleStr := styles.panelTitle.Render(title)

	// Calculate content width
	contentWidth := m.Width - 4 // Account for border and padding

	// Truncate/pad content to fit
	lines := strings.Split(content, "\n")
	contentHeight := height - 3 // Title + border

	// Pad or truncate lines
	for len(lines) < contentHeight {
		lines = append(lines, "")
	}
	if len(lines) > contentHeight {
		lines = lines[:contentHeight]
	}

	// Ensure each line fits width
	for i, line := range lines {
		if lipgloss.Width(line) > contentWidth {
			lines[i] = truncateString(line, contentWidth)
		}
	}

	body := strings.Join(lines, "\n")

	// Combine title and body
	inner := lipgloss.JoinVertical(lipgloss.Left, titleStr, body)

	return style.Width(m.Width - 2).Render(inner)
}

// truncateString truncates a string to maxLen with ellipsis (ANSI-aware)
func truncateString(s string, maxLen int) string {
	if maxLen <= 3 {
		return s
	}
	if lipgloss.Width(s) <= maxLen {
		return s
	}
	// Use ANSI-aware truncation to handle styled text properly
	return ansi.Truncate(s, maxLen-3, "...")
}

// truncateSession shortens a session ID for display
func truncateSession(sessionID string) string {
	if len(sessionID) <= 10 {
		return sessionID
	}
	return sessionID[:10]
}
