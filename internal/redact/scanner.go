// Package redact detects credential-shaped text without retaining secret values.
package redact

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Finding describes a match by shape and byte offsets, never by value.
type Finding struct {
	Kind   string `json:"kind"`
	Start  int    `json:"offset"`
	End    int    `json:"-"`
	Length int    `json:"length"`
	Name   string `json:"name,omitempty"`
	Path   string `json:"path,omitempty"`
}

var tokenPatterns = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"api-key", regexp.MustCompile(`\bsk-(?:ant-|proj-|svcacct-)?[A-Za-z0-9_-]{16,}\b`)},
	{"github-token", regexp.MustCompile(`\b(?:gh[po]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`)},
	{"aws-access-key", regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)},
	{"slack-token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)},
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)},
}

var (
	privateKeyHeader = regexp.MustCompile(`-----BEGIN ((?:RSA |EC |DSA |OPENSSH |ENCRYPTED )?PRIVATE KEY)-----`)
	bearerPattern    = regexp.MustCompile(`(?i)\bBearer[ \t]+([A-Za-z0-9._~+/-]{8,}={0,2})`)
	assignment       = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)[ \t]*[=:][ \t]*(?:"([^"\r\n]*)"|'([^'\r\n]*)'|([^\s"'` + "`" + `,;(){}<>\[\]]+))`)
	secretName       = regexp.MustCompile(`(?i)(?:^|_)(?:KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIALS?|AUTH|AUTHORIZATION|SESSION|COOKIE|PRIVATE|SIGNING|SALT|DSN)(?:_|$)`)
)

// Find returns non-overlapping matches in source order. Offsets are bytes.
// It intentionally avoids weak signals such as bare words, short example
// tokens, environment variable references, and credential names in prose.
func Find(text string) []Finding {
	var found []Finding
	add := func(kind string, start, end int, name string) {
		found = append(found, Finding{Kind: kind, Start: start, End: end, Length: end - start, Name: name})
	}
	for _, m := range privateKeyHeader.FindAllStringSubmatchIndex(text, -1) {
		end := len(text)
		footer := "-----END " + text[m[2]:m[3]] + "-----"
		if i := strings.Index(text[m[1]:], footer); i >= 0 {
			end = m[1] + i + len(footer)
		}
		add("private-key", m[0], end, "")
	}
	for _, pattern := range tokenPatterns {
		for _, m := range pattern.re.FindAllStringIndex(text, -1) {
			add(pattern.kind, m[0], m[1], "")
		}
	}
	for _, m := range bearerPattern.FindAllStringSubmatchIndex(text, -1) {
		value := text[m[2]:m[3]]
		// An Authorization header is a strong signal. Outside a header,
		// require a token shape so "Bearer authentication" stays prose.
		prefix := strings.ToLower(text[max(0, m[0]-32):m[0]])
		if !strings.HasSuffix(strings.TrimSpace(prefix), "authorization:") && !opaqueBearer(value) {
			continue
		}
		if !placeholder(value) {
			add("bearer-token", m[2], m[3], "")
		}
	}
	for _, m := range assignment.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[2]:m[3]]
		if !secretName.MatchString(name) {
			continue
		}
		start, end := -1, -1
		for i := 4; i < len(m); i += 2 {
			if m[i] >= 0 {
				start, end = m[i], m[i+1]
				break
			}
		}
		if start < 0 || !credentialValue(name, text[start:end]) {
			continue
		}
		value := text[start:end]
		// A lowercase label followed by a word is usually prose. Uppercase
		// environment names, quoted values, and opaque token shapes remain
		// credential signals (for example PASSWORD: ... or token: abc123...).
		if strings.Contains(text[m[3]:start], ":") && name != strings.ToUpper(name) &&
			!strings.Contains(name, "_") && m[4] < 0 && m[6] < 0 && !opaqueBearer(value) {
			continue
		}
		// Go, shell, and JavaScript expressions are not dumped values.
		if end < len(text) && text[end] == '(' || strings.Contains(text[start:end], ".Getenv") {
			continue
		}
		add("env", start, end, name)
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].Start == found[j].Start {
			if found[i].End == found[j].End {
				return found[i].Name != "" && found[j].Name == ""
			}
			return found[i].End > found[j].End
		}
		return found[i].Start < found[j].Start
	})
	var matches []Finding
	for _, f := range found {
		if len(matches) > 0 && f.Start < matches[len(matches)-1].End {
			previous := &matches[len(matches)-1]
			if f.End > previous.End {
				previous.End = f.End
				previous.Length = previous.End - previous.Start
			}
			continue
		}
		matches = append(matches, f)
	}
	return matches
}

func credentialValue(name, value string) bool {
	// td session identifiers are metadata, not session credentials.
	return len(value) >= 6 && !placeholder(value) &&
		!(strings.EqualFold(name, "SESSION_ID") && strings.HasPrefix(value, "ses_")) &&
		!strings.Contains(value, ".Getenv") && !strings.HasPrefix(value, "process.env.")
}

func opaqueBearer(s string) bool {
	return len(s) >= 32 || len(s) >= 12 && strings.ContainsAny(s, "0123456789._~+/-")
}

func placeholder(s string) bool {
	if strings.HasPrefix(s, "[REDACTED:") || strings.HasPrefix(s, "[redacted ") || strings.HasPrefix(s, "$") || strings.Contains(s, "${") {
		return true
	}
	switch strings.ToLower(s) {
	case "example", "placeholder", "changeme", "redacted", "undefined", "os.environ", "process.env", "true", "false", "bearer", "basic":
		return true
	}
	return false
}

// Scrub replaces matches with typed markers while preserving surrounding text.
func Scrub(text string) (string, []Finding) {
	findings := Find(text)
	if len(findings) == 0 {
		return text, findings
	}
	var out strings.Builder
	last := 0
	for _, f := range findings {
		out.WriteString(text[last:f.Start])
		out.WriteString("[REDACTED:" + f.Kind + "]")
		last = f.End
	}
	out.WriteString(text[last:])
	return out.String(), findings
}

// SelfTest verifies the store-free matcher against a synthetic positive control.
// SQLite callers additionally validate their JSON/JSONB read path with a control
// row before reporting a clean scan.
func SelfTest() error {
	const control = "ghp_0123456789abcdefghijklmnopqrstuv012345"
	findings := Find(control)
	if len(findings) != 1 || findings[0].Start != 0 || findings[0].End != len(control) {
		return fmt.Errorf("scanner unreliable: positive control not found")
	}
	return nil
}

// FindJSON decodes envelopes before matching so JSON escaping cannot hide
// quoted environment dumps. Paths identify the leaf; offsets are relative to
// its decoded string. Handoff columns sometimes contain JSON-array strings,
// which are decoded as well. Invalid JSON is ordinary text and uses Find.
func FindJSON(raw string) []Finding {
	var root any
	if json.Unmarshal([]byte(raw), &root) != nil {
		return Find(raw)
	}
	var matches []Finding
	var walk func(any, string, string)
	walk = func(value any, path, name string) {
		switch value := value.(type) {
		case map[string]any:
			keys := make([]string, 0, len(value))
			for key := range value {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				safeKey, _ := Scrub(key)
				quoted, _ := json.Marshal(safeKey)
				walk(value[key], path+"["+string(quoted)+"]", key)
			}
		case []any:
			for i, item := range value {
				walk(item, fmt.Sprintf("%s[%d]", path, i), "")
			}
		case string:
			trimmed := strings.TrimSpace(value)
			if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
				var nested any
				if json.Unmarshal([]byte(value), &nested) == nil {
					walk(nested, path, "")
					return
				}
			}
			findings := Find(value)
			// Also recognize environment maps such as {"API_KEY":"..."}.
			// Keep reported offsets relative to the value, without serializing
			// its contents back into the finding metadata.
			if secretName.MatchString(name) && credentialValue(name, value) {
				findings = []Finding{{Kind: "env", End: len(value), Length: len(value), Name: name}}
			}
			for _, f := range findings {
				f.Path = path
				matches = append(matches, f)
			}
		}
	}
	walk(root, "$", "")
	return matches
}
