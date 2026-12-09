package session

import "testing"

func TestMatchAgentProcess2026Harnesses(t *testing.T) {
	cases := map[string]AgentType{
		"/Users/m/.local/share/mise/installs/claude/latest/claude": AgentClaudeCode,
		"antigravity": AgentAntigravity,
		"/Applications/Antigravity.app/Contents/MacOS/Antigravity": AgentAntigravity,
		"agy":                     AgentAntigravity,
		"/usr/local/bin/opencode": AgentOpenCode,
		"/opt/homebrew/bin/amp":   AgentAmp,
		"pi":                      AgentPi,
		"/Users/m/.local/bin/pi":  AgentPi,
		"/Users/m/.local/share/clara-ui/app/bin/clara-ui": AgentClaraUI,
		"codex": AgentCodex,
		// Short names only match exactly, never as substrings.
		"pip":      AgentUnknown,
		"camp":     AgentUnknown,
		"/bin/zsh": AgentUnknown,
		"node":     AgentUnknown,
		"agyle":    AgentUnknown,
	}
	for name, want := range cases {
		if got := matchAgentProcess(name); got != want {
			t.Errorf("matchAgentProcess(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestTDAgentOverridesDetection(t *testing.T) {
	t.Setenv("TD_SESSION_ID", "")
	t.Setenv("CURSOR_AGENT", "1")
	for raw, want := range map[string]AgentType{
		"agy":       AgentAntigravity,
		"OpenCode":  AgentOpenCode,
		"claude":    AgentClaudeCode,
		"clara-ui":  AgentClaraUI,
		"new agent": AgentType("new_agent"),
	} {
		t.Setenv("TD_AGENT", raw)
		if got := GetAgentFingerprint().Type; got != want {
			t.Errorf("TD_AGENT=%q: type %q, want %q", raw, got, want)
		}
	}
}

func TestTDSessionIDStillWinsOverTDAgent(t *testing.T) {
	t.Setenv("TD_SESSION_ID", "explicit-1")
	t.Setenv("TD_AGENT", "amp")
	if got := GetAgentFingerprint(); got.ExplicitID != "explicit-1" {
		t.Errorf("TD_SESSION_ID must stay highest priority, got %+v", got)
	}
}

func TestHarnessEnvHint(t *testing.T) {
	t.Setenv("CLARA_UI_AGENT", "")
	t.Setenv("OPENCODE", "")
	if got := harnessEnvHint(); got != "" {
		t.Errorf("no hints: got %q", got)
	}
	t.Setenv("OPENCODE", "1")
	if got := harnessEnvHint(); got != AgentOpenCode {
		t.Errorf("OPENCODE: got %q", got)
	}
	t.Setenv("CLARA_UI_AGENT", "qc_1")
	if got := harnessEnvHint(); got != AgentClaraUI {
		t.Errorf("CLARA_UI_AGENT: got %q", got)
	}
}
