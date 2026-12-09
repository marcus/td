package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScrubCredentialShapes(t *testing.T) {
	cases := []struct {
		name, secret, kind string
	}{
		{"openai", "sk-proj-0123456789abcdefghijklmnop", "api-key"},
		{"anthropic", "sk-ant-api03-0123456789abcdefghijklmnop", "api-key"},
		{"github-personal", "ghp_0123456789abcdefghijklmnopqrstuv012345", "github-token"},
		{"github-oauth", "gho_0123456789abcdefghijklmnopqrstuv012345", "github-token"},
		{"github-fine-grained", "github_pat_0123456789abcdefghijklmnop_0123456789", "github-token"},
		{"aws", "AKIA0123456789ABCDEF", "aws-access-key"},
		{"aws-temporary", "ASIA0123456789ABCDEF", "aws-access-key"},
		{"slack", "xoxb-123456789012-123456789012-abcdef", "slack-token"},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dGVzdHNpZ25hdHVyZQ", "jwt"},
		{"bearer", "Bearer abcd0123456789_opaque-token", "bearer-token"},
		{"authorization", "Authorization: Bearer abcdefghijklmnop", "bearer-token"},
		{"private-key", "-----BEGIN RSA PRIVATE KEY-----\nQUJDREVG\n-----END RSA PRIVATE KEY-----", "private-key"},
		{"private-key-truncated", "-----BEGIN OPENSSH PRIVATE KEY-----\nQUJDREVG", "private-key"},
		{"env", "API_KEY=not-a-real-credential", "env"},
		{"env-lower", "key=secret", "env"},
		{"env-quoted", "DB_PASSWORD='a long pass phrase'", "env"},
		{"env-colon", "SIGNING_SECRET: a-long-secret-value", "env"},
		{"env-cookie", "SESSION_COOKIE=abcde12345", "env"},
		{"env-dsn", "DATABASE_DSN=postgres://user:password@host/db", "env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := "before\n" + tc.secret + "\nafter"
			if tc.name == "private-key-truncated" {
				input = "before\n" + tc.secret
			}
			clean, findings := Scrub(input)
			if len(findings) != 1 || findings[0].Kind != tc.kind {
				t.Fatalf("expected one %s finding; got %+v", tc.kind, findings)
			}
			f := findings[0]
			if f.Start < 0 || f.End > len(input) || f.Length != f.End-f.Start {
				t.Fatalf("invalid offsets: %+v", f)
			}
			if strings.Contains(clean, input[f.Start:f.End]) || !strings.Contains(clean, "[REDACTED:"+tc.kind+"]") {
				t.Fatal("secret was not replaced with a typed marker")
			}
			if again, remaining := Scrub(clean); again != clean || len(remaining) != 0 {
				t.Fatalf("scrubbing must be idempotent; remaining findings: %+v", remaining)
			}
			metadata, err := json.Marshal(findings)
			if err != nil || strings.Contains(string(metadata), input[f.Start:f.End]) {
				t.Fatal("finding metadata leaked match content")
			}
		})
	}
}

func TestScrubPreservesNormalProseAndCode(t *testing.T) {
	for _, input := range []string{
		"Decided to use the API key from the environment; never print it.",
		"The Bearer authentication scheme supports access tokens.",
		"sk-... ghp_... AKIA... github_pat_... are examples of token prefixes.",
		"const key = os.Getenv(\"API_KEY\")\nTOKEN = os.Getenv(\"TOKEN\")",
		"export API_KEY=$API_KEY\nTOKEN=${TOKEN}\nPASSWORD=<your-password>",
		"API_KEY=example TOKEN=placeholder PASSWORD=changeme",
		"MONKEY=banana KEYBOARD=keyboard SHORTCUT_KEY=F1",
		"key=value; token=x; password: xxx",
		"token: parser consumes a token; key: lookup uses an index",
		"AUTH_ENABLED=true AUTH_REQUIRED=false SESSION_ID=ses_123",
		"func sign(key []byte) { return jwt.New(key) }",
		"const key = secretValue",
		"let token = tokenValue; var password = passwordValue",
		"key := someValue",
		"TOKEN := someValue",
		"token = process.env.TOKEN",
		"key = cacheKey; token: config.token",
	} {
		clean, findings := Scrub(input)
		if clean != input || len(findings) != 0 {
			t.Errorf("ordinary text changed: %q -> %q (%+v)", input, clean, findings)
		}
	}
}

func TestScrubMultipleOverlappingMatchesAndOffsets(t *testing.T) {
	input := "π API_KEY=sk-proj-0123456789abcdefghijklmnop\nnext: ghp_0123456789abcdefghijklmnopqrstuv012345"
	clean, findings := Scrub(input)
	if len(findings) != 2 || findings[0].Name != "API_KEY" || findings[0].Start != len("π API_KEY=") {
		t.Fatalf("expected env+token findings with byte offsets: %+v", findings)
	}
	if clean != "π API_KEY=[REDACTED:env]\nnext: [REDACTED:github-token]" {
		t.Fatalf("unexpected scrubbed text: %s", clean)
	}
}

func TestScannerSelfTest(t *testing.T) {
	if err := SelfTest(); err != nil {
		t.Fatal(err)
	}
}

func TestFindJSONDecodesEscapedEnvironmentValues(t *testing.T) {
	const secret = "hunter22"
	handoff, err := json.Marshal([]string{`PASSWORD="` + secret + `"`})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{
		map[string]any{"new_data": map[string]string{"message": `PASSWORD="` + secret + `"`}},
		map[string]any{"previous_data": map[string]string{"done": string(handoff)}},
		map[string]string{"PASSWORD": secret},
	} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		findings := FindJSON(string(encoded))
		if len(findings) != 1 || findings[0].Kind != "env" || findings[0].Length != len(secret) || findings[0].Path == "" {
			t.Fatalf("escaped JSON secret missed: %+v", findings)
		}
		metadata, err := json.Marshal(findings)
		if err != nil || strings.Contains(string(metadata), secret) {
			t.Fatal("finding metadata leaked JSON secret")
		}
	}
	if findings := FindJSON(`{"PASSWORD":"a long password phrase"}`); len(findings) != 1 || findings[0].Length != len("a long password phrase") {
		t.Fatal("credential map values must cover the whole string")
	}
	if findings := FindJSON(`{"session_id":"ses_123abc","message":"normal prose"}`); len(findings) != 0 {
		t.Fatal("JSON metadata produced a false positive")
	}
	if findings := FindJSON("PASSWORD=" + secret); len(findings) != 1 || findings[0].Start != len("PASSWORD=") {
		t.Fatal("invalid JSON should retain ordinary text scanning")
	}
}

func TestScrubTextDecodesJSONEnvironmentDumps(t *testing.T) {
	const secret = "hunter22"
	for _, input := range []string{
		`["PASSWORD=\"hunter22\""]`,
		`{ "PASSWORD": "hunter22" }`,
		`{"PASSWORD":"[\"hunter22\"]"}`,
		`{"done":"[\"PASSWORD=\\\"hunter22\\\"\"]","number":18446744073709551615}`,
	} {
		clean, findings := ScrubText(input)
		if len(findings) != 1 || strings.Contains(clean, secret) || !json.Valid([]byte(clean)) {
			t.Fatalf("JSON environment dump was not scrubbed safely: findings=%+v", findings)
		}
		if len(FindJSON(clean)) != 0 {
			t.Fatal("scrubbed JSON still contains a credential match")
		}
		if again, remaining := ScrubText(clean); again != clean || len(remaining) != 0 {
			t.Fatal("JSON scrubbing must be idempotent")
		}
		if strings.Contains(input, "18446744073709551615") && !strings.Contains(clean, "18446744073709551615") {
			t.Fatal("rewriting JSON changed a large numeric identifier")
		}
	}
}

func TestScrubTextPreservesBytesWithoutFindings(t *testing.T) {
	for _, input := range []string{
		"const key = secretValue\nkey := someValue\ntoken = process.env.TOKEN\n",
		"{\n  \"session_id\": \"ses_123abc\",\n  \"number\": 18446744073709551615\n}\n",
		"[ \"normal prose\", \"const key = secretValue\" ]",
		`{"done":"[ \"normal prose\" ]"}`,
	} {
		clean, findings := ScrubText(input)
		if clean != input || len(findings) != 0 {
			t.Fatal("text without findings was changed")
		}
	}
	if clean, findings := ScrubText("key=secret"); len(findings) != 1 || clean != "key=[REDACTED:env]" {
		t.Fatal("explicit lowercase credential assignment was missed")
	}
}

func TestJSONSessionSnapshotMetadata(t *testing.T) {
	const snapshot = `{
  "session":"ses_123abc", "creator_session":"ses_123abc", "implementer_session":"ses_456def",
  "reviewer_session":"ses_789abc", "review_requested_by_session":"ses_012abc",
  "closed_by_session":"ses_123def", "requested_by_session":"ses_456abc",
  "previous_session_id":"ses_456def", "session_id":"ses_789abc",
  "work_session_id":"ws-0123", "active_work_session":"ws-abcd",
  "active_work_session_id":"ws-4567", "description":"normal task description"
}`
	if findings := FindJSON(snapshot); len(findings) != 0 {
		t.Fatalf("ordinary snapshot session IDs were treated as credentials: %+v", findings)
	}
	if clean, findings := ScrubText(snapshot); clean != snapshot || len(findings) != 0 {
		t.Fatal("ordinary snapshot metadata was changed")
	}
	for _, input := range []string{
		`{"TOKEN":"ses_still_a_secret"}`, `{"SESSION_COOKIE":"ses_still_a_secret"}`,
		`{"SESSION_ID":"real-credential-value"}`, `{"SESSION":"ses_still_a_secret"}`,
	} {
		if findings := FindJSON(input); len(findings) != 1 {
			t.Fatal("session metadata exemption hid a credential")
		}
	}
}
