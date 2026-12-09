package monitor

import (
	tea "charm.land/bubbletea/v2"
	"github.com/marcus/td/pkg/monitor/keymap"
	"testing"
)

func TestPanelZoomAndFocus(t *testing.T) {
	m := Model{Width: 100, Height: 40, ActivePanel: PanelTaskList,
		PaneHeights: defaultPaneHeights(), PanelBounds: make(map[Panel]Rect),
		Cursor: make(map[Panel]int), ScrollOffset: make(map[Panel]int),
		ScrollIndependent: make(map[Panel]bool)}
	m.updatePanelBounds()
	normal := m.PanelBounds[PanelTaskList]
	r := keymap.NewRegistry()
	keymap.RegisterDefaults(r)
	command, ok := r.Lookup(tea.KeyPressMsg{Code: 'z', Text: "z"}, keymap.ContextMain)
	if !ok || command != keymap.CmdTogglePanelZoom {
		t.Fatal("z must toggle zoom")
	}
	updated, _ := m.executeCommand(command)
	m = updated.(Model)
	if !m.PanelZoomed || m.ZoomedPanel != PanelTaskList || m.PanelBounds[PanelTaskList].H != 37 {
		t.Fatalf("zoom on: %+v", m.PanelBounds)
	}
	if len(m.VisibleFocusStops()) != 1 || m.DividerBounds != [2]Rect{} {
		t.Fatal("hidden panels/dividers remain focusable")
	}
	if !m.cycleFocusPanel(1) || m.ActivePanel != PanelActivity || m.ZoomedPanel != PanelActivity || m.PanelBounds[PanelActivity].H != 37 {
		t.Fatalf("zoom did not follow next panel: %+v", m.PanelBounds)
	}
	if !m.cycleFocusPanel(-1) || m.ZoomedPanel != PanelTaskList {
		t.Fatal("reverse cycle did not follow zoom")
	}
	updated, _ = m.executeCommand(command)
	m = updated.(Model)
	if m.PanelZoomed || m.PanelBounds[PanelTaskList] != normal || len(m.VisibleFocusStops()) != 3 {
		t.Fatal("zoom off did not restore layout")
	}
	if !m.cycleFocusPanel(1) || m.PanelZoomed || len(m.VisibleFocusStops()) != 3 {
		t.Fatal("normal panel cycle changed zoom")
	}
}
