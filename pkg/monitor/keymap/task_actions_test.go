package keymap

import (
	tea "charm.land/bubbletea/v2"
	"testing"
)

func TestTaskActionBindingsAndExports(t *testing.T) {
	r := NewRegistry()
	RegisterDefaults(r)
	for _, ctx := range []Context{ContextMain, ContextBoard, ContextModal, ContextEpicTasks, ContextKanban} {
		for _, item := range []struct {
			key     rune
			command Command
		}{{'.', CmdTaskActions}, {'!', CmdRejectIssue}} {
			got, ok := r.Lookup(tea.KeyPressMsg{Code: item.key, Text: string(item.key)}, ctx)
			if !ok || got != item.command {
				t.Fatalf("%s/%c = %s %v", ctx, item.key, got, ok)
			}
		}
	}
	for _, ctx := range []Context{ContextMain, ContextBoard} {
		got, ok := r.Lookup(tea.KeyPressMsg{Code: 's', Text: "s"}, ctx)
		if !ok || got != CmdOpenStats {
			t.Fatal("s:stats was displaced")
		}
	}
	seen := map[string]bool{}
	for _, binding := range r.ExportBindings() {
		if binding.Key != "." && binding.Key != "!" {
			continue
		}
		key := binding.Context + ":" + binding.Key
		if seen[key] {
			t.Fatalf("duplicate task binding: %s", key)
		}
		seen[key] = true
	}
	found := 0
	for _, command := range r.ExportCommands() {
		if command.Context == "td-monitor" && (command.ID == string(CmdTaskActions) || command.ID == string(CmdRejectIssue)) {
			if command.Priority > 2 {
				t.Fatal("task actions not discoverable in footer")
			}
			found++
		}
	}
	if found != 2 {
		t.Fatal("task command metadata missing")
	}
}
