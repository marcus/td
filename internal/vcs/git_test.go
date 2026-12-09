package vcs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEnvWithOptionalLocksDisabled(t *testing.T) {
	tests := []struct {
		name string
		base []string
		want []string
	}{
		{
			name: "adds when absent and preserves existing vars",
			base: []string{"PATH=/usr/bin", "HOME=/tmp/home"},
			want: []string{"PATH=/usr/bin", "HOME=/tmp/home", "GIT_OPTIONAL_LOCKS=0"},
		},
		{
			name: "overrides existing value without duplicates",
			base: []string{"FOO=bar", "GIT_OPTIONAL_LOCKS=1", "BAZ=qux"},
			want: []string{"FOO=bar", "BAZ=qux", "GIT_OPTIONAL_LOCKS=0"},
		},
		{
			name: "replaces existing zero value without duplicates",
			base: []string{"GIT_OPTIONAL_LOCKS=0", "FOO=bar"},
			want: []string{"FOO=bar", "GIT_OPTIONAL_LOCKS=0"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := envWithOptionalLocksDisabled(tt.base)
			if len(got) != len(tt.want) {
				t.Fatalf("len(got) = %d (%v), want %d (%v)", len(got), got, len(tt.want), tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("got[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestRunGitContextDisablesOptionalLocks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell shim test requires POSIX sh")
	}

	binDir := t.TempDir()
	fakeGit := filepath.Join(binDir, "git")
	script := "#!/bin/sh\nprintf 'GIT_OPTIONAL_LOCKS=%s\\nSENTINEL=%s\\n' \"$GIT_OPTIONAL_LOCKS\" \"$TD_VCS_ENV_SENTINEL\"\n"
	if err := os.WriteFile(fakeGit, []byte(script), 0700); err != nil {
		t.Fatalf("write fake git: %v", err)
	}

	// Ensure parent env with GIT_OPTIONAL_LOCKS=1 is overridden to 0 while
	// unrelated environment variables remain intact.
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")
	t.Setenv("TD_VCS_ENV_SENTINEL", "preserved")

	g := &gitProvider{dir: t.TempDir()}
	out, err := g.runGitContext(context.Background(), "status", "--porcelain")
	if err != nil {
		t.Fatalf("runGitContext failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected output: %q", out)
	}
	if lines[0] != "GIT_OPTIONAL_LOCKS=0" {
		t.Errorf("got %q, want GIT_OPTIONAL_LOCKS=0", lines[0])
	}
	if lines[1] != "SENTINEL=preserved" {
		t.Errorf("got %q, want SENTINEL=preserved", lines[1])
	}
}
