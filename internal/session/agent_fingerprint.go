package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// AgentType identifies the type of AI agent
type AgentType string

const (
	AgentClaudeCode  AgentType = "claude-code"
	AgentCursor      AgentType = "cursor"
	AgentCodex       AgentType = "codex"
	AgentWindsurf    AgentType = "windsurf"
	AgentZed         AgentType = "zed"
	AgentAider       AgentType = "aider"
	AgentCopilot     AgentType = "copilot"
	AgentGemini      AgentType = "gemini"
	AgentAntigravity AgentType = "antigravity"
	AgentOpenCode    AgentType = "opencode"
	AgentAmp         AgentType = "amp"
	AgentPi          AgentType = "pi"
	AgentClaraUI     AgentType = "clara-ui"
	AgentUnknown     AgentType = "unknown"
	AgentTerminal    AgentType = "terminal"
)

// AgentFingerprint identifies a specific agent session
type AgentFingerprint struct {
	Type       AgentType
	PID        int
	ExplicitID string // set when TD_SESSION_ID is used
}

// String returns a filesystem-safe string representation
func (af AgentFingerprint) String() string {
	if af.ExplicitID != "" {
		// Use hash of explicit ID for filesystem-safe name
		return fmt.Sprintf("explicit_%s", sanitizeForFilename(af.ExplicitID))
	}
	if af.PID > 0 {
		return fmt.Sprintf("%s_%d", af.Type, af.PID)
	}
	return string(af.Type)
}

// sanitizeForFilename makes a string safe for use in filenames
func sanitizeForFilename(s string) string {
	// Replace problematic characters
	result := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
	// Limit length
	if len(result) > 32 {
		result = result[:32]
	}
	return result
}

// agentPatterns maps process name substrings to agent types. Patterns are
// tried longest first so the match is deterministic.
var agentPatterns = map[string]AgentType{
	"claude":      AgentClaudeCode,
	"cursor":      AgentCursor,
	"codex":       AgentCodex,
	"windsurf":    AgentWindsurf,
	"zed":         AgentZed,
	"aider":       AgentAider,
	"copilot":     AgentCopilot,
	"gemini":      AgentGemini,
	"antigravity": AgentAntigravity,
	"opencode":    AgentOpenCode,
	"clara-ui":    AgentClaraUI,
}

// agentExactNames maps process basenames that are too short to match as
// substrings ("pi" is inside "pip", "amp" inside "camp") to agent types.
var agentExactNames = map[string]AgentType{
	"agy": AgentAntigravity,
	"amp": AgentAmp,
	"pi":  AgentPi,
}

// agentAliases normalizes TD_AGENT values to agent types.
var agentAliases = map[string]AgentType{
	"claude":      AgentClaudeCode,
	"claude-code": AgentClaudeCode,
	"cursor":      AgentCursor,
	"codex":       AgentCodex,
	"windsurf":    AgentWindsurf,
	"zed":         AgentZed,
	"aider":       AgentAider,
	"copilot":     AgentCopilot,
	"gemini":      AgentGemini,
	"antigravity": AgentAntigravity,
	"agy":         AgentAntigravity,
	"opencode":    AgentOpenCode,
	"amp":         AgentAmp,
	"pi":          AgentPi,
	"clara-ui":    AgentClaraUI,
	"clara":       AgentClaraUI,
}

var sortedAgentPatterns = func() []string {
	keys := make([]string, 0, len(agentPatterns))
	for k := range agentPatterns {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return keys
}()

// matchAgentProcess classifies one process name (ps comm, which may be a
// full path). It returns AgentUnknown when nothing matches.
func matchAgentProcess(name string) AgentType {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	if t, ok := agentExactNames[base]; ok {
		return t
	}
	nameLower := strings.ToLower(name)
	for _, pattern := range sortedAgentPatterns {
		if strings.Contains(nameLower, pattern) {
			return agentPatterns[pattern]
		}
	}
	return AgentUnknown
}

// agentTypeFromTDAgent normalizes an explicit TD_AGENT value. Unknown values
// are kept (sanitized) so new harnesses work before td learns their names.
func agentTypeFromTDAgent(v string) AgentType {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return ""
	}
	if t, ok := agentAliases[v]; ok {
		return t
	}
	return AgentType(sanitizeForFilename(v))
}

// harnessEnvHint returns the agent type advertised by a harness through its
// environment, for harnesses that run as a generic process (node, bun) the
// ancestry walk cannot name.
func harnessEnvHint() AgentType {
	if os.Getenv("CLARA_UI_AGENT") != "" {
		return AgentClaraUI
	}
	if os.Getenv("OPENCODE") != "" {
		return AgentOpenCode
	}
	return ""
}

// Cache the expensive process tree walk (won't change during process lifetime)
var (
	cachedAncestor     AgentFingerprint
	cachedAncestorOnce sync.Once
)

// GetAgentFingerprint detects the agent running this process by walking the process tree.
// The expensive process tree walk is cached; env var checks are always re-evaluated.
func GetAgentFingerprint() AgentFingerprint {
	// Priority 1: Explicit override (cheap env check, always re-evaluate)
	if id := os.Getenv("TD_SESSION_ID"); id != "" {
		return AgentFingerprint{Type: AgentType("explicit"), PID: 0, ExplicitID: id}
	}

	// Priority 2: Explicit agent type. The PID comes from the ancestry walk
	// when it finds an agent, so the session key stays stable across
	// commands; otherwise it is 0.
	if t := agentTypeFromTDAgent(os.Getenv("TD_AGENT")); t != "" {
		return AgentFingerprint{Type: t, PID: ancestorAgent().PID}
	}

	// Priority 3: Agent-provided session IDs (cheap env check)
	if os.Getenv("CURSOR_AGENT") != "" {
		return AgentFingerprint{Type: AgentCursor, PID: os.Getppid()}
	}

	// Priority 4: Walk process ancestry (expensive, cached). The nearest
	// named agent process wins, so a harness running under clara-ui is still
	// identified by its own name.
	if a := ancestorAgent(); a.Type != AgentUnknown {
		return a
	}

	// Priority 5: Harness environment hints for harnesses that run as a
	// generic process the ancestry walk cannot name.
	if t := harnessEnvHint(); t != "" {
		return AgentFingerprint{Type: t, PID: 0}
	}

	// Priority 6: Terminal session detection (cheap env check)
	if getTerminalSessionID() != "" {
		return AgentFingerprint{Type: AgentTerminal, PID: 0}
	}

	return AgentFingerprint{Type: AgentUnknown, PID: 0}
}

// ancestorAgent returns the cached result of the process ancestry walk.
func ancestorAgent() AgentFingerprint {
	cachedAncestorOnce.Do(func() {
		cachedAncestor = detectAgentAncestor()
	})
	return cachedAncestor
}

// detectAgentAncestor walks up the process tree looking for known agent processes
func detectAgentAncestor() AgentFingerprint {
	pid := os.Getppid()

	for depth := 0; depth < 15; depth++ {
		name, ppid, err := getProcessInfo(pid)
		if err != nil {
			break
		}

		if agentType := matchAgentProcess(name); agentType != AgentUnknown {
			return AgentFingerprint{Type: agentType, PID: pid}
		}

		if ppid <= 1 {
			break
		}
		pid = ppid
	}

	return AgentFingerprint{Type: AgentUnknown, PID: 0}
}

// getProcessInfo returns process name and parent PID for a given PID
func getProcessInfo(pid int) (name string, ppid int, err error) {
	// Use ps command for cross-platform compatibility
	out, err := exec.Command("ps", "-o", "ppid=,comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", 0, err
	}

	line := strings.TrimSpace(string(out))
	if line == "" {
		return "", 0, fmt.Errorf("process not found: %d", pid)
	}

	parts := strings.Fields(line)
	if len(parts) < 2 {
		return "", 0, fmt.Errorf("unexpected ps output: %s", line)
	}

	ppid, err = strconv.Atoi(parts[0])
	if err != nil {
		return "", 0, err
	}

	// Join remaining parts as command name (may contain spaces)
	name = strings.Join(parts[1:], " ")
	return name, ppid, nil
}

// getTerminalSessionID returns a terminal session identifier if available
func getTerminalSessionID() string {
	for _, env := range []string{
		"TERM_SESSION_ID",
		"TMUX_PANE",
		"STY",
		"WINDOWID",
		"KONSOLE_DBUS_SESSION",
		"GNOME_TERMINAL_SCREEN",
	} {
		if val := os.Getenv(env); val != "" {
			return val
		}
	}
	return ""
}
