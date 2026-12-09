package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// initTestRepo creates a test git repository with an initial commit
func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	// Initialize git repo
	if err := runCmd(dir, "git", "init"); err != nil {
		t.Fatalf("Failed to init git repo: %v", err)
	}

	// Configure git for commits
	if err := runCmd(dir, "git", "config", "user.email", "test@test.com"); err != nil {
		t.Fatalf("Failed to configure git email: %v", err)
	}
	if err := runCmd(dir, "git", "config", "user.name", "Test User"); err != nil {
		t.Fatalf("Failed to configure git name: %v", err)
	}

	// Create initial file and commit
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}
	if err := runCmd(dir, "git", "add", "."); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}
	if err := runCmd(dir, "git", "commit", "-m", "Initial commit"); err != nil {
		t.Fatalf("Failed to commit: %v", err)
	}

	return dir
}

func runCmd(dir string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	return cmd.Run()
}

func TestGetStateInRepo(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	state, err := GetState()
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}

	if state.CommitSHA == "" {
		t.Error("CommitSHA should not be empty")
	}
	if len(state.CommitSHA) != 40 {
		t.Errorf("CommitSHA should be 40 chars, got %d", len(state.CommitSHA))
	}
	if state.Branch == "" {
		t.Error("Branch should not be empty")
	}
	if !state.IsClean {
		t.Error("Fresh repo should be clean")
	}
}

// TestGetStateWithModifiedFiles tests GetState with uncommitted changes
func TestGetStateWithModifiedFiles(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	// Modify a file
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Modified"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}

	state, err := GetState()
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}

	if state.IsClean {
		t.Error("Repo with modified files should not be clean")
	}
	if state.Modified != 1 {
		t.Errorf("Expected 1 modified file, got %d", state.Modified)
	}
}

// TestGetStateWithUntrackedFiles tests GetState with untracked files
func TestGetStateWithUntrackedFiles(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	// Create untracked file
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("untracked"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}

	state, err := GetState()
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}

	if state.IsClean {
		t.Error("Repo with untracked files should not be clean")
	}
	if state.Untracked != 1 {
		t.Errorf("Expected 1 untracked file, got %d", state.Untracked)
	}
	if state.DirtyFiles != 1 {
		t.Errorf("Expected 1 dirty file, got %d", state.DirtyFiles)
	}
}

// TestGetStateWithMixedChanges tests GetState with both modified and untracked
func TestGetStateWithMixedChanges(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	// Modify existing and create new
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Modified"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}

	state, err := GetState()
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}

	if state.Modified != 1 {
		t.Errorf("Expected 1 modified, got %d", state.Modified)
	}
	if state.Untracked != 1 {
		t.Errorf("Expected 1 untracked, got %d", state.Untracked)
	}
	if state.DirtyFiles != 2 {
		t.Errorf("Expected 2 dirty files, got %d", state.DirtyFiles)
	}
}

// TestIsRepoTrue tests IsRepo in a git repository
func TestIsRepoTrue(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	if !IsRepo() {
		t.Error("IsRepo should return true in git repo")
	}
}

// TestIsRepoFalse tests IsRepo outside a git repository
func TestIsRepoFalse(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	if IsRepo() {
		t.Error("IsRepo should return false outside git repo")
	}
}

// TestGetRootDir tests getting repository root
func TestGetRootDir(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	root, err := GetRootDir()
	if err != nil {
		t.Fatalf("GetRootDir failed: %v", err)
	}

	// The returned path might be canonical/resolved differently
	if root == "" {
		t.Error("Root dir should not be empty")
	}
}

// TestGetCommitsSince tests counting commits
func TestGetCommitsSince(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	// Get initial commit SHA
	initialState, _ := GetState()
	initialSHA := initialState.CommitSHA

	// Create additional commits
	if err := os.WriteFile(filepath.Join(dir, "file1.txt"), []byte("1"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}
	if err := runCmd(dir, "git", "add", "."); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}
	if err := runCmd(dir, "git", "commit", "-m", "Second commit"); err != nil {
		t.Fatalf("Failed to commit: %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "file2.txt"), []byte("2"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}
	if err := runCmd(dir, "git", "add", "."); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}
	if err := runCmd(dir, "git", "commit", "-m", "Third commit"); err != nil {
		t.Fatalf("Failed to commit: %v", err)
	}

	count, err := GetCommitsSince(initialSHA)
	if err != nil {
		t.Fatalf("GetCommitsSince failed: %v", err)
	}

	if count != 2 {
		t.Errorf("Expected 2 commits since initial, got %d", count)
	}
}

// TestGetCommitsSinceSameCommit tests counting with same SHA (should be 0)
func TestGetCommitsSinceSameCommit(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	state, _ := GetState()
	count, err := GetCommitsSince(state.CommitSHA)
	if err != nil {
		t.Fatalf("GetCommitsSince failed: %v", err)
	}

	if count != 0 {
		t.Errorf("Expected 0 commits since HEAD, got %d", count)
	}
}

// TestGetDiffStatsSince tests diff statistics
func TestGetDiffStatsSince(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	initialState, _ := GetState()
	initialSHA := initialState.CommitSHA

	// Create commit with changes
	if err := os.WriteFile(filepath.Join(dir, "newfile.txt"), []byte("line1\nline2\nline3\n"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}
	if err := runCmd(dir, "git", "add", "."); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}
	if err := runCmd(dir, "git", "commit", "-m", "Add new file"); err != nil {
		t.Fatalf("Failed to commit: %v", err)
	}

	stats, err := GetDiffStatsSince(initialSHA)
	if err != nil {
		t.Fatalf("GetDiffStatsSince failed: %v", err)
	}

	if stats.FilesChanged != 1 {
		t.Errorf("Expected 1 file changed, got %d", stats.FilesChanged)
	}
	if stats.Additions == 0 {
		t.Error("Expected additions > 0")
	}
}

// TestGetDiffStatsSinceNoChanges tests stats with no changes
func TestGetDiffStatsSinceNoChanges(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	state, _ := GetState()
	stats, err := GetDiffStatsSince(state.CommitSHA)
	if err != nil {
		t.Fatalf("GetDiffStatsSince failed: %v", err)
	}

	if stats.FilesChanged != 0 {
		t.Errorf("Expected 0 files changed, got %d", stats.FilesChanged)
	}
	if stats.Additions != 0 {
		t.Errorf("Expected 0 additions, got %d", stats.Additions)
	}
	if stats.Deletions != 0 {
		t.Errorf("Expected 0 deletions, got %d", stats.Deletions)
	}
}

// TestGetChangedFilesSince tests getting list of changed files
func TestGetChangedFilesSince(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	initialState, _ := GetState()
	initialSHA := initialState.CommitSHA

	// Create commit with new file
	if err := os.WriteFile(filepath.Join(dir, "newfile.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}
	if err := runCmd(dir, "git", "add", "."); err != nil {
		t.Fatalf("Failed to git add: %v", err)
	}
	if err := runCmd(dir, "git", "commit", "-m", "Add go file"); err != nil {
		t.Fatalf("Failed to commit: %v", err)
	}

	files, err := GetChangedFilesSince(initialSHA)
	if err != nil {
		t.Fatalf("GetChangedFilesSince failed: %v", err)
	}

	if len(files) != 1 {
		t.Fatalf("Expected 1 changed file, got %d", len(files))
	}
	if files[0].Path != "newfile.go" {
		t.Errorf("Expected 'newfile.go', got %q", files[0].Path)
	}
}

// TestStateBranchName tests that branch name is captured correctly
func TestStateBranchName(t *testing.T) {
	dir := initTestRepo(t)
	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Failed to chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	// Default branch could be main or master
	state, _ := GetState()
	if state.Branch == "" {
		t.Error("Branch should not be empty")
	}
	// The branch should be either 'main', 'master', or some default
	if state.Branch != "main" && state.Branch != "master" && state.Branch != "HEAD" {
		t.Logf("Branch name is %q (expected main/master/HEAD)", state.Branch)
	}
}

func TestGetSummarySinceHonorsDeadline(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nexec /bin/sleep 10\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	started := time.Now()
	summary, err := GetSummarySince(ctx, "abc1234")
	if !errors.Is(err, context.DeadlineExceeded) || summary != nil {
		t.Fatalf("summary=%v, err=%v; want deadline failure", summary, err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("deadline did not bound git: %s", elapsed)
	}
}
