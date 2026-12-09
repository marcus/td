package monitor

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marcus/td/internal/config"
	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/pkg/monitor/keymap"
)

// collectCmdMsgs executes a Bubble Tea command (or batch of commands) and
// returns all non-TickMsg messages produced.
func collectCmdMsgs(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, sub := range batch {
			out = append(out, collectCmdMsgs(t, sub)...)
		}
		return out
	}
	if _, isTick := msg.(TickMsg); isTick {
		return nil
	}
	if msg == nil {
		return nil
	}
	return []tea.Msg{msg}
}

func findRefreshMsg(msgs []tea.Msg) (RefreshDataMsg, bool) {
	for _, msg := range msgs {
		if rm, ok := msg.(RefreshDataMsg); ok {
			return rm, true
		}
	}
	return RefreshDataMsg{}, false
}

func newIdleTickTestModel(t *testing.T) (Model, *db.DB, string) {
	t.Helper()
	baseDir := t.TempDir()
	database, err := db.Initialize(baseDir)
	if err != nil {
		t.Fatalf("db.Initialize: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	// Short refresh interval so executing scheduleTick() in tests never blocks.
	m := NewModel(database, "ses-test", time.Millisecond, "", baseDir)
	m.syncRuntime = nil // isolate tick behavior from background sync

	// Perform initial refresh like Init() does so the baseline fingerprint is cached.
	initialMsg, ok := m.fetchData()().(RefreshDataMsg)
	if !ok {
		t.Fatal("initial fetchData did not return RefreshDataMsg")
	}
	updated, _ := m.Update(initialMsg)
	m = updated.(Model)
	if !m.hasRefreshFingerprint {
		t.Fatal("expected initial RefreshDataMsg to cache refresh fingerprint")
	}
	return m, database, baseDir
}

func TestTickSkipsRedundantFetchesWhenIdle(t *testing.T) {
	m, _, _ := newIdleTickTestModel(t)
	baseTime := m.lastFullRefreshAt

	for i := 1; i <= 5; i++ {
		updated, cmd := m.Update(TickMsg(baseTime.Add(time.Duration(i*2) * time.Second)))
		m = updated.(Model)
		if cmd == nil {
			t.Fatalf("idle tick %d returned nil cmd; poll chain would break", i)
		}
		msgs := collectCmdMsgs(t, cmd)
		if len(msgs) != 0 {
			t.Fatalf("idle tick %d unexpectedly ran refresh cmds producing %d msgs: %#v", i, len(msgs), msgs)
		}
	}
}

func TestTickRefreshesImmediatelyOnExternalDBWrite(t *testing.T) {
	m, _, baseDir := newIdleTickTestModel(t)
	baseTime := m.lastFullRefreshAt

	// Verify idle tick skips first.
	updated, cmd := m.Update(TickMsg(baseTime.Add(2 * time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected idle tick to skip, got %#v", msgs)
	}

	// Simulate another process (separate SQLite connection) writing an issue.
	extDB, err := db.Open(baseDir)
	if err != nil {
		t.Fatalf("external db.Open: %v", err)
	}
	defer func() { _ = extDB.Close() }()

	extIssue := &models.Issue{
		Title:    "Created by external process",
		Status:   models.StatusOpen,
		Type:     models.TypeTask,
		Priority: models.PriorityP1,
	}
	if err := extDB.CreateIssue(extIssue); err != nil {
		t.Fatalf("external CreateIssue: %v", err)
	}

	// Next tick must refresh immediately even though fallback interval hasn't elapsed.
	updated, cmd = m.Update(TickMsg(baseTime.Add(4 * time.Second)))
	m = updated.(Model)
	msgs := collectCmdMsgs(t, cmd)
	refreshMsg, ok := findRefreshMsg(msgs)
	if !ok {
		t.Fatalf("expected RefreshDataMsg after external DB write, got %#v", msgs)
	}
	updated, _ = m.Update(refreshMsg)
	m = updated.(Model)

	if len(m.TaskList.Ready) != 1 || m.TaskList.Ready[0].ID != extIssue.ID {
		t.Fatalf("expected refreshed task list to contain %s, got %+v", extIssue.ID, m.TaskList.Ready)
	}

	// Subsequent idle tick should skip again.
	updated, cmd = m.Update(TickMsg(m.lastFullRefreshAt.Add(2 * time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected idle tick after refresh to skip, got %#v", msgs)
	}
}

func TestTickRefreshesImmediatelyOnSameConnectionDBWrite(t *testing.T) {
	m, database, _ := newIdleTickTestModel(t)
	baseTime := m.lastFullRefreshAt

	// Write directly through the monitor's own DB connection (PRAGMA data_version
	// does NOT increment for same-connection writes; total_changes() detects it).
	issue := &models.Issue{
		Title:    "Same-connection mutation",
		Status:   models.StatusOpen,
		Type:     models.TypeBug,
		Priority: models.PriorityP2,
	}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}

	updated, cmd := m.Update(TickMsg(baseTime.Add(2 * time.Second)))
	m = updated.(Model)
	msgs := collectCmdMsgs(t, cmd)
	refreshMsg, ok := findRefreshMsg(msgs)
	if !ok {
		t.Fatalf("expected RefreshDataMsg after same-connection DB write, got %#v", msgs)
	}
	updated, _ = m.Update(refreshMsg)
	m = updated.(Model)

	if len(m.TaskList.Ready) != 1 || m.TaskList.Ready[0].ID != issue.ID {
		t.Fatalf("expected refreshed task list to contain %s, got %+v", issue.ID, m.TaskList.Ready)
	}
}

func TestTickRefreshesImmediatelyOnExternalConfigChange(t *testing.T) {
	m, database, baseDir := newIdleTickTestModel(t)

	// Create an issue, refresh so it's in the baseline, then verify idle skips.
	issue := &models.Issue{
		Title:    "Focus target issue",
		Status:   models.StatusInProgress,
		Type:     models.TypeTask,
		Priority: models.PriorityP1,
	}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	updated, _ := m.Update(m.fetchData()())
	m = updated.(Model)

	baseTime := m.lastFullRefreshAt
	updated, cmd := m.Update(TickMsg(baseTime.Add(2 * time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected idle tick to skip before config change, got %#v", msgs)
	}

	// Simulate `td focus <id>` from another terminal updating .todos/config.json.
	if err := config.SetFocus(baseDir, issue.ID); err != nil {
		t.Fatalf("config.SetFocus: %v", err)
	}

	updated, cmd = m.Update(TickMsg(baseTime.Add(4 * time.Second)))
	m = updated.(Model)
	msgs := collectCmdMsgs(t, cmd)
	refreshMsg, ok := findRefreshMsg(msgs)
	if !ok {
		t.Fatalf("expected RefreshDataMsg after external config.json focus change, got %#v", msgs)
	}
	updated, _ = m.Update(refreshMsg)
	m = updated.(Model)

	if m.FocusedIssue == nil || m.FocusedIssue.ID != issue.ID {
		t.Fatalf("expected FocusedIssue=%s after config refresh, got %+v", issue.ID, m.FocusedIssue)
	}
}

func TestTickTriggersFallbackRefreshAfterInterval(t *testing.T) {
	m, _, _ := newIdleTickTestModel(t)
	baseTime := m.lastFullRefreshAt

	// Just before fallback interval: must still skip.
	updated, cmd := m.Update(TickMsg(baseTime.Add(defaultFallbackRefreshInterval - time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected skip before fallback interval, got %#v", msgs)
	}

	// At/after fallback interval: must refresh even with zero writes.
	updated, cmd = m.Update(TickMsg(baseTime.Add(defaultFallbackRefreshInterval)))
	m = updated.(Model)
	msgs := collectCmdMsgs(t, cmd)
	refreshMsg, ok := findRefreshMsg(msgs)
	if !ok {
		t.Fatalf("expected periodic fallback RefreshDataMsg after %v, got %#v", defaultFallbackRefreshInterval, msgs)
	}
	updated, _ = m.Update(refreshMsg)
	m = updated.(Model)

	// Immediately after the fallback refresh completes, idle ticks skip again.
	updated, cmd = m.Update(TickMsg(m.lastFullRefreshAt.Add(2 * time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected idle tick after fallback refresh to skip, got %#v", msgs)
	}
}

func TestExplicitRefreshAlwaysRunsWhenFingerprintUnchanged(t *testing.T) {
	m, _, _ := newIdleTickTestModel(t)
	baseTime := m.lastFullRefreshAt

	// Confirm an idle tick would skip.
	updated, cmd := m.Update(TickMsg(baseTime.Add(2 * time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected idle tick to skip, got %#v", msgs)
	}

	// Explicit CmdRefresh ('r') must ALWAYS fetch data even with unchanged fingerprint.
	updated, cmd = m.executeCommand(keymap.CmdRefresh)
	m = updated.(Model)
	msgs := collectCmdMsgs(t, cmd)
	refreshMsg, ok := findRefreshMsg(msgs)
	if !ok {
		t.Fatalf("expected CmdRefresh to always return RefreshDataMsg, got %#v", msgs)
	}
	updated, _ = m.Update(refreshMsg)
	m = updated.(Model)

	// And subsequent idle tick skips using the refreshed fingerprint.
	updated, cmd = m.Update(TickMsg(m.lastFullRefreshAt.Add(2 * time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected idle tick after explicit refresh to skip, got %#v", msgs)
	}
}

func TestTickFallsBackSafelyOnNilOrClosedDB(t *testing.T) {
	// Nil DB: must not panic and must fall back to refreshing.
	mNil := Model{
		RefreshInterval:       time.Millisecond,
		hasRefreshFingerprint: true,
		lastFullRefreshAt:     time.Now(),
	}
	if !mNil.shouldRefreshOnTick(time.Now().Add(time.Second)) {
		t.Fatal("expected nil DB to fall back to refreshing")
	}

	// Closed DB: ChangeToken returns error -> must fall back to refreshing.
	m, database, _ := newIdleTickTestModel(t)
	baseTime := m.lastFullRefreshAt
	if err := database.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !m.shouldRefreshOnTick(baseTime.Add(2 * time.Second)) {
		t.Fatal("expected closed DB error to fall back to refreshing")
	}
}

func TestTickDetectsViewStateChanges(t *testing.T) {
	m, _, _ := newIdleTickTestModel(t)
	baseTime := m.lastFullRefreshAt

	// Changing search/sort/includeClosed/board/modal state invalidates the fingerprint.
	cases := []struct {
		name   string
		mutate func(*Model)
	}{
		{"search query", func(m *Model) { m.SearchQuery = "bug" }},
		{"include closed", func(m *Model) { m.IncludeClosed = true }},
		{"sort mode", func(m *Model) { m.SortMode = SortByCreatedDesc }},
		{"active board", func(m *Model) {
			m.TaskListMode = TaskListModeBoard
			m.BoardMode.Board = &models.Board{ID: "bd-1", Name: "Sprint"}
		}},
		{"open modal", func(m *Model) {
			m.ModalStack = []ModalEntry{{IssueID: "td-123", Loading: false}}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clone := m
			tc.mutate(&clone)
			if !clone.shouldRefreshOnTick(baseTime.Add(2 * time.Second)) {
				t.Fatalf("expected %s change to trigger tick refresh", tc.name)
			}
		})
	}
}

func TestTickSkipsAndRefreshesBoardAndOpenModal(t *testing.T) {
	m, database, baseDir := newIdleTickTestModel(t)

	issue := &models.Issue{
		Title:    "Modal and board issue",
		Status:   models.StatusOpen,
		Type:     models.TypeTask,
		Priority: models.PriorityP1,
	}
	if err := database.CreateIssue(issue); err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	board, err := database.CreateBoard("Sprint", "")
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}

	m.TaskListMode = TaskListModeBoard
	m.BoardMode.Board = board
	m.BoardMode.StatusFilter = DefaultBoardStatusFilter()
	m.ModalStack = []ModalEntry{{IssueID: issue.ID, Loading: false}}

	// Refresh baseline with board + modal active.
	updated, _ := m.Update(m.fetchData()())
	m = updated.(Model)
	baseTime := m.lastFullRefreshAt

	// Idle tick must skip fetchData, fetchBoardIssues, and fetchModalDataIfOpen.
	updated, cmd := m.Update(TickMsg(baseTime.Add(2 * time.Second)))
	m = updated.(Model)
	if msgs := collectCmdMsgs(t, cmd); len(msgs) != 0 {
		t.Fatalf("expected idle tick with board+modal to skip all fetches, got %#v", msgs)
	}

	// External DB write must trigger all three fetches.
	extDB, err := db.Open(baseDir)
	if err != nil {
		t.Fatalf("external db.Open: %v", err)
	}
	defer func() { _ = extDB.Close() }()
	if err := extDB.CreateIssue(&models.Issue{
		Title:    "Second external issue",
		Status:   models.StatusOpen,
		Type:     models.TypeTask,
		Priority: models.PriorityP2,
	}); err != nil {
		t.Fatalf("external CreateIssue: %v", err)
	}

	updated, cmd = m.Update(TickMsg(baseTime.Add(4 * time.Second)))
	m = updated.(Model)
	msgs := collectCmdMsgs(t, cmd)

	var gotRefresh, gotBoard, gotModal bool
	for _, msg := range msgs {
		switch msg.(type) {
		case RefreshDataMsg:
			gotRefresh = true
		case BoardIssuesMsg:
			gotBoard = true
		case IssueDetailsMsg:
			gotModal = true
		}
	}
	if !gotRefresh || !gotBoard || !gotModal {
		t.Fatalf("expected RefreshDataMsg+BoardIssuesMsg+IssueDetailsMsg after external write, got refresh=%v board=%v modal=%v", gotRefresh, gotBoard, gotModal)
	}
}
