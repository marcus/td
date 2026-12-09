package keymap

import (
	"fmt"
	"sort"
	"strings"
)

// HelpSection represents a group of bindings in help text
type HelpSection struct {
	Title    string
	Bindings []HelpBinding
}

// HelpBinding represents a single binding for display
type HelpBinding struct {
	Keys        string // Combined keys like "j / k" or "↑ / ↓"
	Description string
}

// GenerateHelp generates help text from the registry bindings
func (r *Registry) GenerateHelp() string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var sb strings.Builder
	sb.WriteString("\nMONITOR TUI - Key Bindings\n")

	// Build navigation section manually for better grouping
	sb.WriteString("\nNAVIGATION:\n")
	navBindings := []HelpBinding{
		{Keys: "Tab / Shift+Tab", Description: "Switch between panels"},
		{Keys: "z", Description: "Zoom active panel / restore layout (zoom follows panel switches)"},
		{Keys: "↑ / ↓ / j / k", Description: "Move cursor"},
		{Keys: "Ctrl+d / Ctrl+u", Description: "Half page down/up"},
		{Keys: "Ctrl+f / Ctrl+b", Description: "Full page down/up"},
		{Keys: "G / g g", Description: "Jump to bottom/top"},
		{Keys: "Enter", Description: "Open issue details"},
	}
	for _, b := range navBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nMODALS:\n")
	modalBindings := []HelpBinding{
		{Keys: "↑ / ↓ / j / k", Description: "Scroll (k at top focuses parent epic)"},
		{Keys: "Ctrl+d / Ctrl+u", Description: "Half page down/up"},
		{Keys: "← / → / h / l", Description: "Navigate prev/next issue"},
		{Keys: "Enter", Description: "Open focused epic / close modal"},
		{Keys: "Esc", Description: "Close modal (return to previous)"},
		{Keys: "r", Description: "Refresh modal content"},
		{Keys: "y", Description: "Copy to clipboard (markdown)"},
		{Keys: "Tab", Description: "Focus epic task list (if epic)"},
	}
	for _, b := range modalBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nEPIC TASKS (when focused):\n")
	epicBindings := []HelpBinding{
		{Keys: "↑ / ↓ / j / k", Description: "Select task in list"},
		{Keys: "Enter", Description: "Open selected task"},
		{Keys: "Tab", Description: "Exit task list"},
		{Keys: "y", Description: "Copy epic to clipboard (markdown)"},
		{Keys: "Esc", Description: "Close modal"},
	}
	for _, b := range epicBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nCRUD:\n")
	crudBindings := []HelpBinding{
		{Keys: "n", Description: "New issue"},
		{Keys: "e", Description: "Edit selected/open issue"},
		{Keys: "x", Description: "Delete issue (confirmation required)"},
		{Keys: "C", Description: "Close issue"},
		{Keys: "O", Description: "Reopen closed issue"},
	}
	for _, b := range crudBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nCONFIRMATION DIALOGS:\n")
	confirmBindings := []HelpBinding{
		{Keys: "Tab / Shift+Tab", Description: "Switch between buttons"},
		{Keys: "Enter", Description: "Execute focused button"},
		{Keys: "Y / y", Description: "Confirm (delete dialog)"},
		{Keys: "N / n", Description: "Cancel (delete dialog)"},
		{Keys: "Esc", Description: "Cancel and close"},
		{Keys: "Click", Description: "Click buttons directly"},
	}
	for _, b := range confirmBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nFORM (when editing):\n")
	formBindings := []HelpBinding{
		{Keys: "Ctrl+S", Description: "Save form"},
		{Keys: "Esc", Description: "Cancel form"},
		{Keys: "Ctrl+X", Description: "Toggle extended fields"},
		{Keys: "Ctrl+O", Description: "Edit description in $EDITOR"},
	}
	for _, b := range formBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nACTIONS:\n")
	actionBindings := []HelpBinding{
		{Keys: ".", Description: "Task action menu and quick status (also in details and boards)"},
		{Keys: "!", Description: "Reject reviewed work with a reason; return to open"},
		{Keys: "r", Description: "Mark for review (Current Work) / Refresh"},
		{Keys: "a", Description: "Approve issue (review + close, or close using recorded approval)"},
		{Keys: "V", Description: "Record approval review without closing (delegated mode)"},
		{Keys: "s", Description: "Show statistics dashboard"},
		{Keys: "h", Description: "Show handoffs modal"},
		{Keys: "S", Description: "Cycle sort (priority/created/updated)"},
		{Keys: "T", Description: "Cycle type filter (epic/task/bug/...)"},
		{Keys: "/", Description: "Search tasks"},
		{Keys: "Esc", Description: "Clear search filter"},
		{Keys: "c", Description: "Toggle closed tasks"},
		{Keys: "q / Ctrl+C", Description: "Quit"},
	}
	for _, b := range actionBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nREVIEW BUCKETS (Task List):\n")
	reviewBucketLines := []HelpBinding{
		{Keys: "Reviewable", Description: "You can review these (independent session, no active approval)"},
		{Keys: "Ready to Close", Description: "Approval already recorded; ready for delegated close"},
		{Keys: "Needs Rework", Description: "Rejected open or in-progress issues awaiting resubmission"},
		{Keys: "Pending Review", Description: "Your implementations waiting on someone else to review"},
		{Keys: "Pending Other", Description: "Someone else's work waiting on a reviewer who is not you"},
	}
	for _, b := range reviewBucketLines {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nGETTING STARTED:\n")
	gettingStartedBindings := []HelpBinding{
		{Keys: "H", Description: "Open getting started guide"},
		{Keys: "I", Description: "Add td guidance to agent file"},
	}
	for _, b := range gettingStartedBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nHANDOFFS MODAL:\n")
	handoffBindings := []HelpBinding{
		{Keys: "↑ / ↓ / j / k", Description: "Select handoff"},
		{Keys: "Enter", Description: "Open issue for selected handoff"},
		{Keys: "Esc", Description: "Close handoffs modal"},
		{Keys: "r", Description: "Refresh handoffs"},
	}
	for _, b := range handoffBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nBOARDS:\n")
	boardBindings := []HelpBinding{
		{Keys: "b", Description: "Open board picker"},
		{Keys: "Enter", Description: "Select board"},
		{Keys: "Esc / q", Description: "Close picker / exit board"},
		{Keys: "← / →", Description: "Switch columns (swimlanes)"},
		{Keys: "J / K", Description: "Move issue down/up in column"},
		{Keys: "Ctrl+J / Ctrl+K", Description: "Move issue to bottom/top"},
		{Keys: "v", Description: "Toggle swimlanes/backlog view"},
		{Keys: "c", Description: "Toggle closed issues"},
		{Keys: "F", Description: "Cycle status filter"},
	}
	for _, b := range boardBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nSEARCH (TDQ Query Language):\n")
	searchBindings := []HelpBinding{
		{Keys: "Enter", Description: "Confirm search"},
		{Keys: "Esc", Description: "Cancel search"},
		{Keys: "Backspace", Description: "Delete character"},
		{Keys: "?", Description: "Show TDQ syntax help"},
	}
	for _, b := range searchBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nMOUSE:\n")
	mouseBindings := []HelpBinding{
		{Keys: "Click", Description: "Select panel/row"},
		{Keys: "Double-click", Description: "Open issue details"},
		{Keys: "Scroll wheel", Description: "Scroll hovered panel"},
	}
	for _, b := range mouseBindings {
		fmt.Fprintf(&sb, "  %-20s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nPress ? to close help\n")

	return sb.String()
}

// GenerateTDQHelp generates help text for TDQ query language
func (r *Registry) GenerateTDQHelp() string {
	var sb strings.Builder

	sb.WriteString("\nTDQ QUERY LANGUAGE - Search Syntax\n")
	sb.WriteString("═══════════════════════════════════\n\n")

	sb.WriteString("BASIC OPERATORS:\n")
	ops := []HelpBinding{
		{Keys: "field = value", Description: "Exact match"},
		{Keys: "field != value", Description: "Not equal"},
		{Keys: `field ~ "text"`, Description: "Contains (case-insensitive)"},
		{Keys: "field < value", Description: "Less than"},
		{Keys: "field > value", Description: "Greater than"},
		{Keys: "field <= value", Description: "Less than or equal"},
		{Keys: "field >= value", Description: "Greater than or equal"},
	}
	for _, b := range ops {
		fmt.Fprintf(&sb, "  %-22s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nBOOLEAN LOGIC:\n")
	bools := []HelpBinding{
		{Keys: "expr AND expr", Description: "Both must match"},
		{Keys: "expr OR expr", Description: "Either matches"},
		{Keys: "NOT expr", Description: "Negation"},
		{Keys: "(expr)", Description: "Grouping"},
	}
	for _, b := range bools {
		fmt.Fprintf(&sb, "  %-22s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nFIELDS:\n")
	fields := []HelpBinding{
		{Keys: "status", Description: "open, in_progress, blocked, in_review, closed"},
		{Keys: "type", Description: "bug, feature, task, epic, chore"},
		{Keys: "priority", Description: "P0, P1, P2, P3, P4"},
		{Keys: "points", Description: "1, 2, 3, 5, 8, 13, 21"},
		{Keys: "labels", Description: "comma-separated tags"},
		{Keys: "title / description", Description: "text search"},
		{Keys: "created / updated", Description: "date fields"},
		{Keys: "implementer / reviewer", Description: "session IDs"},
	}
	for _, b := range fields {
		fmt.Fprintf(&sb, "  %-22s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nFUNCTIONS:\n")
	funcs := []HelpBinding{
		{Keys: "has(field)", Description: "Field is not empty"},
		{Keys: "is(status)", Description: "Shorthand status check"},
		{Keys: "any(field, v1, v2)", Description: "Field matches any value"},
		{Keys: "descendant_of(id)", Description: "Children of epic"},
	}
	for _, b := range funcs {
		fmt.Fprintf(&sb, "  %-22s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nCROSS-ENTITY:\n")
	cross := []HelpBinding{
		{Keys: `log.message ~ "x"`, Description: "Search log messages"},
		{Keys: "log.type = blocker", Description: "Filter by log type"},
		{Keys: `comment.text ~ "x"`, Description: "Search comments"},
		{Keys: "file.role = test", Description: "Linked file role"},
	}
	for _, b := range cross {
		fmt.Fprintf(&sb, "  %-22s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nSPECIAL VALUES:\n")
	special := []HelpBinding{
		{Keys: "@me", Description: "Current session"},
		{Keys: "today / -7d", Description: "Relative dates"},
		{Keys: "EMPTY", Description: "Empty/null field"},
	}
	for _, b := range special {
		fmt.Fprintf(&sb, "  %-22s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nSORTING:\n")
	sortOps := []HelpBinding{
		{Keys: "sort:priority", Description: "Sort by priority (default)"},
		{Keys: "sort:-created", Description: "Newest first"},
		{Keys: "sort:-updated", Description: "Recently updated first"},
		{Keys: "sort:created", Description: "Oldest first"},
	}
	for _, b := range sortOps {
		fmt.Fprintf(&sb, "  %-22s %s\n", b.Keys, b.Description)
	}

	sb.WriteString("\nEXAMPLES:\n")
	examples := []string{
		`  type = bug AND priority <= P1`,
		`  status = open AND created >= -7d`,
		`  sort:-created status = open`,
		`  implementer = @me AND is(in_progress)`,
		`  log.type = blocker`,
	}
	for _, ex := range examples {
		sb.WriteString(ex + "\n")
	}

	sb.WriteString("\nPress ? to close | Plain text = simple search\n")

	return sb.String()
}

// FooterHelp generates a compact help string for the footer
func (r *Registry) FooterHelp() string {
	// Grouped: actions | view controls | search/nav
	return ".:actions !:reject n:new e:edit x:del a:approve r:review V:record  S:sort T:type c:closed b:boards  /:search s:stats z:zoom tab:panel ?:help"
}

// BoardFooterHelp generates help text for board mode footer
func (r *Registry) BoardFooterHelp() string {
	// Board-specific: v:view toggles swimlanes/backlog, F:filter cycles status
	return ".:actions !:reject n:new e:edit x:del a:approve  v:view S:sort T:type F:filter c:closed b:boards  /:search s:stats z:zoom tab:panel ?:help"
}

// ModalFooterHelp generates help text for the modal footer
func (r *Registry) ModalFooterHelp() string {
	return ".:actions !:reject  ↑↓:scroll  ←→:prev/next  y:copy  esc:close  r:refresh"
}

// StatsFooterHelp generates help text for the stats modal footer
func (r *Registry) StatsFooterHelp() string {
	return "↑↓:scroll  Ctrl+d/u:½page  esc:close  r:refresh"
}

// CommandHelp returns help info for a specific command
func CommandHelp(cmd Command) string {
	switch cmd {
	case CmdQuit:
		return "Exit the monitor"
	case CmdToggleHelp:
		return "Show/hide keyboard shortcuts"
	case CmdRefresh:
		return "Refresh data from database"
	case CmdNextPanel:
		return "Move focus to next panel"
	case CmdPrevPanel:
		return "Move focus to previous panel"
	case CmdCursorDown:
		return "Move cursor down one row"
	case CmdCursorUp:
		return "Move cursor up one row"
	case CmdCursorTop:
		return "Jump to first row"
	case CmdCursorBottom:
		return "Jump to last row"
	case CmdHalfPageDown:
		return "Scroll down half a page"
	case CmdHalfPageUp:
		return "Scroll up half a page"
	case CmdFullPageDown:
		return "Scroll down a full page"
	case CmdFullPageUp:
		return "Scroll up a full page"
	case CmdOpenDetails:
		return "Open issue details modal"
	case CmdOpenStats:
		return "Open statistics dashboard"
	case CmdOpenHandoffs:
		return "Open handoffs modal"
	case CmdSearch:
		return "Enter search mode"
	case CmdToggleClosed:
		return "Show/hide closed tasks"
	case CmdCycleSortMode:
		return "Cycle sort: priority → created → updated"
	case CmdCycleTypeFilter:
		return "Cycle type filter: epic → task → bug → feature → chore → all"
	case CmdMarkForReview:
		return "Mark issue for review"
	case CmdApprove:
		return "Approve: review + close, or close using a recorded approval"
	case CmdRecordReview:
		return "Record an approval review without closing (delegated mode)"
	case CmdDelete:
		return "Delete an issue"
	case CmdFocusTaskSection:
		return "Toggle focus on epic task list"
	case CmdOpenEpicTask:
		return "Open selected task from epic"
	case CmdOpenParentEpic:
		return "Open parent epic from story/task"
	case CmdOpenBlockedByIssue:
		return "Open selected blocker issue"
	case CmdOpenBlocksIssue:
		return "Open selected blocked issue"
	case CmdCopyToClipboard:
		return "Copy issue as markdown to clipboard"
	case CmdCopyIDToClipboard:
		return "Copy issue ID to clipboard"
	case CmdFormOpenEditor:
		return "Open form field in external editor"
	case CmdTaskActions:
		return "Task actions and quick status picker"
	case CmdRejectIssue:
		return "Reject reviewed work with a reason"
	case CmdTogglePanelZoom:
		return "Toggle panel zoom"
	case CmdCloseIssue:
		return "Close the selected issue"
	case CmdReopenIssue:
		return "Reopen a closed issue"
	case CmdOpenBoardPicker:
		return "Open board picker to select a board"
	case CmdSelectBoard:
		return "Select the highlighted board"
	case CmdCloseBoardPicker:
		return "Close board picker"
	case CmdMoveIssueUp:
		return "Move issue up in column"
	case CmdMoveIssueDown:
		return "Move issue down in column"
	case CmdMoveIssueToTop:
		return "Move issue to top of column"
	case CmdMoveIssueToBottom:
		return "Move issue to bottom of column"
	case CmdExitBoardMode:
		return "Exit board mode to All Issues"
	case CmdToggleBoardClosed:
		return "Toggle closed issues in board"
	case CmdCycleBoardStatusFilter:
		return "Cycle status filter in board"
	case CmdToggleBoardView:
		return "Toggle swimlanes/backlog view"
	case CmdOpenGettingStarted:
		return "Open the getting started guide"
	case CmdInstallInstructions:
		return "Add td guidance to agent file"
	default:
		return string(cmd)
	}
}

// BindingsByCommand groups bindings by command for help generation
func (r *Registry) BindingsByCommand(context Context) map[Command][]string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make(map[Command][]string)

	// Add bindings for this context
	for _, b := range r.bindings[context] {
		result[b.Command] = append(result[b.Command], formatKey(b.Key))
	}

	// Add global bindings
	if context != ContextGlobal {
		for _, b := range r.bindings[ContextGlobal] {
			// Don't add if already defined in context
			if _, exists := result[b.Command]; !exists {
				result[b.Command] = append(result[b.Command], formatKey(b.Key))
			}
		}
	}

	return result
}

// formatKey formats a key string for display
func formatKey(key string) string {
	replacements := map[string]string{
		"up":        "↑",
		"down":      "↓",
		"left":      "←",
		"right":     "→",
		"enter":     "Enter",
		"esc":       "Esc",
		"tab":       "Tab",
		"shift+tab": "Shift+Tab",
		"space":     "Space",
		"backspace": "Backspace",
		"ctrl+":     "Ctrl+",
		"pgup":      "PgUp",
		"pgdown":    "PgDn",
	}

	result := key
	for old, new := range replacements {
		result = strings.ReplaceAll(result, old, new)
	}
	return result
}

// AllCommands returns all defined commands sorted alphabetically
func AllCommands() []Command {
	cmds := []Command{
		CmdQuit, CmdToggleHelp, CmdRefresh,
		CmdNextPanel, CmdPrevPanel,
		CmdCursorDown, CmdCursorUp, CmdCursorTop, CmdCursorBottom,
		CmdHalfPageDown, CmdHalfPageUp, CmdFullPageDown, CmdFullPageUp,
		CmdScrollDown, CmdScrollUp, CmdSelect, CmdBack, CmdClose,
		CmdNavigatePrev, CmdNavigateNext,
		CmdOpenDetails, CmdOpenStats, CmdOpenHandoffs, CmdSearch, CmdToggleClosed, CmdCycleSortMode, CmdCycleTypeFilter,
		CmdTaskActions, CmdStartIssue, CmdBlockIssue, CmdUnblockIssue, CmdRejectIssue, CmdTogglePanelZoom,
		CmdMarkForReview, CmdApprove, CmdRecordReview, CmdDelete, CmdConfirm, CmdCancel,
		CmdSearchConfirm, CmdSearchCancel, CmdSearchClear, CmdSearchBackspace, CmdSearchInput,
		CmdFocusTaskSection, CmdOpenEpicTask, CmdOpenParentEpic, CmdCopyToClipboard, CmdCopyIDToClipboard,
		CmdNewIssue, CmdEditIssue, CmdFormSubmit, CmdFormCancel, CmdFormToggleExtend, CmdFormOpenEditor,
		CmdCloseIssue, CmdReopenIssue,
		// Board commands
		CmdOpenBoardPicker, CmdSelectBoard, CmdCloseBoardPicker,
		CmdMoveIssueUp, CmdMoveIssueDown, CmdMoveIssueToTop, CmdMoveIssueToBottom,
		CmdExitBoardMode, CmdToggleBoardClosed, CmdCycleBoardStatusFilter, CmdToggleBoardView,
		// Getting started commands
		CmdOpenGettingStarted, CmdInstallInstructions,
	}

	sort.Slice(cmds, func(i, j int) bool {
		return cmds[i] < cmds[j]
	})

	return cmds
}
