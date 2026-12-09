package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/version"
)

func TestEpicCreateRichTextRegression(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Initialize(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	for _, flag := range []string{"", "--desc", "--description", "--body", "--notes", "--description-file"} {
		t.Run(flag, func(t *testing.T) {
			args := []string{"epic", "create", "Epic regression coverage", "--json"}
			description := ""
			if flag != "" {
				description = "Preserve epic description"
				value := description
				if flag == "--description-file" {
					value = filepath.Join(dir, "description.txt")
					if err := os.WriteFile(value, []byte(description), 0600); err != nil {
						t.Fatal(err)
					}
				}
				args = append(args, flag, value)
			}
			stdout, stderr := runTD(t, dir, args...)
			var result struct{ Issue models.Issue }
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("%v: %s; stderr %s", err, stdout, stderr)
			}
			if result.Issue.Type != models.TypeEpic || result.Issue.Description != description {
				t.Fatalf("wrong epic: %s; stderr %s", stdout, stderr)
			}
		})
	}
}

func TestQueryJSONOutputConflict(t *testing.T) {
	for _, format := range []string{"ids", "count", "table"} {
		t.Run(format, func(t *testing.T) {
			child := exec.Command(buildTD(t), "query", "is(open)", "--json", "-o", format)
			child.Dir = t.TempDir()
			child.Env = append(os.Environ(), "HOME="+child.Dir, "TD_FEATURE_SYNC_AUTOSYNC=false", "TD_UPDATE_CHECK_DISABLE=1")
			var stdout bytes.Buffer
			child.Stdout = &stdout
			if err := child.Run(); err == nil {
				t.Fatal("expected validation failure")
			}
			envelope := assertSoleJSONValue(t, "query conflict", stdout.String())
			if !strings.Contains(stdout.String(), "--json cannot be combined") {
				t.Fatalf("wrong error: %v", envelope)
			}
		})
	}
}

func TestInitUsesMainWorktreeRoot(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		t.Run(map[bool]string{false: "todos", true: "td-root"}[redirect], func(t *testing.T) {
			main := initGitRepo(t)
			runGit(t, main, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "initial")
			shared := main
			if redirect {
				shared = t.TempDir()
				if err := os.WriteFile(filepath.Join(main, ".td-root"), []byte(shared+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			database, err := db.Initialize(shared)
			if err != nil {
				t.Fatal(err)
			}
			if err := database.Close(); err != nil {
				t.Fatal(err)
			}
			worktree := filepath.Join(t.TempDir(), "worktree")
			runGit(t, main, "worktree", "add", "-b", "test-worktree", worktree)
			for range 2 {
				stdout, stderr := runTD(t, worktree, "init")
				if !strings.Contains(stderr, shared) {
					t.Fatalf("missing shared root: stdout %s stderr %s", stdout, stderr)
				}
				if _, err := os.Stat(filepath.Join(worktree, ".todos")); !os.IsNotExist(err) {
					t.Fatalf("isolated database created: %v", err)
				}
			}
		})
	}
}

func TestAutomaticUpdateCachedNotice(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := versionStr
	versionStr = "v0.69.0"
	t.Cleanup(func() { versionStr = old })
	if err := version.SaveCache(&version.CacheEntry{CurrentVersion: versionStr, LatestVersion: "v0.70.0", CheckedAt: time.Now(), HasUpdate: true}); err != nil {
		t.Fatal(err)
	}
	// Capture both streams: a cached notice must never contaminate stdout.
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	diagnostics, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = diagnostics.Close() }()
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = out, diagnostics
	automaticUpdateCheck(func() { t.Fatal("valid cache triggered refresh") })
	os.Stdout, os.Stderr = oldOut, oldErr
	data, _ := os.ReadFile(out.Name())
	if len(data) != 0 {
		t.Fatalf("stdout polluted: %s", data)
	}
	data, _ = os.ReadFile(diagnostics.Name())
	if !strings.Contains(string(data), "v0.70.0") {
		t.Fatalf("missing update notice: %s", data)
	}
}

func TestAutomaticUpdateRefreshBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := versionStr
	t.Cleanup(func() { versionStr = old })
	for _, tc := range []struct {
		name    string
		current string
		cache   *version.CacheEntry
		want    bool
	}{
		{"missing", "v0.69.0", nil, true},
		{"expired", "v0.69.0", &version.CacheEntry{CurrentVersion: "v0.69.0", CheckedAt: time.Now().Add(-7 * time.Hour)}, true},
		{"version changed", "v0.70.0", &version.CacheEntry{CurrentVersion: "v0.69.0", CheckedAt: time.Now()}, true},
		{"current", "v0.69.0", &version.CacheEntry{CurrentVersion: "v0.69.0", CheckedAt: time.Now()}, false},
		{"recent failure backoff", "v0.69.0", &version.CacheEntry{CurrentVersion: "v0.69.0", CheckedAt: time.Now(), Failed: true}, false},
		{"expired failure backoff", "v0.69.0", &version.CacheEntry{CurrentVersion: "v0.69.0", CheckedAt: time.Now().Add(-20 * time.Minute), Failed: true}, true},
		{"development", "devel+abcdef", nil, false},
		{"pseudo-version", "v0.69.1-0.20261209161516-fe3b95d7bc4e", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TD_UPDATE_CHECK_DISABLE", "")
			versionStr = tc.current
			if tc.cache != nil {
				if err := version.SaveCache(tc.cache); err != nil {
					t.Fatal(err)
				}
			}
			refreshed := false
			automaticUpdateCheck(func() { refreshed = true })
			if refreshed != tc.want {
				t.Fatalf("refresh = %v, want %v", refreshed, tc.want)
			}
		})
	}
	t.Run("env disabled", func(t *testing.T) {
		t.Setenv("TD_UPDATE_CHECK_DISABLE", "1")
		versionStr = "v0.69.0"
		automaticUpdateCheck(func() { t.Fatal("disabled check triggered refresh") })
	})
}

// Exercise Execute with a release build; ordinary test binaries use a dev
// version and deliberately skip automatic checks.
func TestAutomaticUpdateReleaseJSONPurity(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "td")
	build := exec.Command("go", "build", "-ldflags=-X main.Version=v0.69.0", "-o", bin, ".")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	t.Setenv("HOME", dir)
	if err := version.SaveCache(&version.CacheEntry{
		CurrentVersion: "v0.69.0", LatestVersion: "v0.70.0",
		CheckedAt: time.Now(), HasUpdate: true,
	}); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(bin, "version", "--check=false", "--json")
	child.Dir = dir
	child.Env = append(os.Environ(), "TD_FEATURE_SYNC_AUTOSYNC=false", "TD_UPDATE_CHECK_DISABLE=")
	var stdout, stderr bytes.Buffer
	child.Stdout, child.Stderr = &stdout, &stderr
	if err := child.Run(); err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	assertSoleJSONValue(t, "release version", stdout.String())
	if !strings.Contains(stderr.String(), "Update available: v0.69.0") {
		t.Fatalf("missing automatic notice: %s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	worker := exec.Command(bin, updateCacheArg)
	worker.Dir, worker.Env = dir, child.Env
	worker.Stdout, worker.Stderr = &stdout, &stderr
	if err := worker.Run(); err != nil {
		t.Fatalf("worker: %v", err)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("worker produced output: %s %s", stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, ".todos")); !os.IsNotExist(err) {
		t.Fatalf("worker touched project state: %v", err)
	}
}
