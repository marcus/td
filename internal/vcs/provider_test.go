package vcs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func command(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "JJ_CONFIG=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}
func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func realPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("eval symlinks %q: %v", path, err)
	}
	return resolved
}
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := realPath(t, t.TempDir())
	command(t, dir, "git", "init", "-b", "main")
	command(t, dir, "git", "config", "user.name", "Test")
	command(t, dir, "git", "config", "user.email", "test@example.com")
	write(t, dir, "file.txt", "first\n")
	command(t, dir, "git", "add", ".")
	command(t, dir, "git", "commit", "-m", "initial")
	return dir
}
func checkSummary(t *testing.T, p Provider, id string, files, added int) {
	t.Helper()
	s, err := p.SummarySince(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if s.DiffStats.FilesChanged != files || s.DiffStats.Additions != added {
		t.Fatalf("stats: %+v", s.DiffStats)
	}
	if s.CommitsSinceStart != 1 {
		t.Fatalf("commits: %d", s.CommitsSinceStart)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.SummarySince(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := p.SummarySince(context.Background(), "invalid-revision"); err == nil {
		t.Fatal("expected revision error")
	}
}
func TestGitIntegration(t *testing.T) {
	dir := gitRepo(t)
	p := Detect(dir)
	if _, ok := p.(*gitProvider); !ok {
		t.Fatalf("%T", p)
	}
	s, err := p.State()
	if err != nil || !s.IsClean || s.Branch != "main" {
		t.Fatalf("state %+v %v", s, err)
	}
	write(t, dir, "file.txt", "first\nsecond\n")
	write(t, dir, "new.txt", "new\n")
	modified, untracked, err := p.DirtyPaths()
	if err != nil || len(modified) != 1 || len(untracked) != 1 {
		t.Fatalf("paths %v %v %v", modified, untracked, err)
	}
	command(t, dir, "git", "add", ".")
	command(t, dir, "git", "commit", "-m", "second")
	checkSummary(t, p, s.CommitSHA, 2, 2)
	wt := filepath.Join(t.TempDir(), "worktree")
	command(t, dir, "git", "worktree", "add", "-b", "topic", wt)
	root, err := Detect(wt).MainWorktreeRoot()
	if err != nil || realPath(t, root) != dir {
		t.Fatalf("main root %q (want %q) %v", root, dir, err)
	}
}
func TestJJIntegration(t *testing.T) {
	if _, err := exec.LookPath("jj"); err != nil {
		t.Skip("jj not installed")
	}
	for _, colocated := range []bool{false, true} {
		name := "standalone"
		if colocated {
			name = "colocated"
		}
		t.Run(name, func(t *testing.T) {
			dir := realPath(t, t.TempDir())
			args := []string{"git", "init"}
			if colocated {
				args = append(args, "--colocate")
			} else {
				args = append(args, "--no-colocate")
			}
			command(t, dir, "jj", args...)
			command(t, dir, "jj", "config", "set", "--repo", "user.name", "Test")
			command(t, dir, "jj", "config", "set", "--repo", "user.email", "test@example.com")
			t.Log(command(t, dir, "jj", "--version"))
			p := Detect(dir)
			if _, ok := p.(*jjProvider); !ok {
				t.Fatalf("expected jj, got %T", p)
			}
			s, err := p.State()
			if err != nil || !s.IsClean || s.ChangeID == "" || s.Branch != s.ChangeID {
				t.Fatalf("state %+v %v", s, err)
			}
			// Freeze the original commit so later working-copy snapshots retain the baseline.
			command(t, dir, "jj", "new", "-m", "next")
			write(t, dir, "file with space.txt", "one\ntwo\n")
			state, err := p.State()
			if err != nil || state.IsClean || state.DirtyFiles != 1 {
				t.Fatalf("dirty %+v %v", state, err)
			}
			modified, untracked, err := p.DirtyPaths()
			if err != nil || len(modified) != 1 || modified[0] != "file with space.txt" || len(untracked) != 0 {
				t.Fatalf("paths %v %v %v", modified, untracked, err)
			}
			checkSummary(t, p, s.CommitSHA, 1, 2)
			write(t, dir, "another.txt", "++header-like\n--header-like\n")
			checkSummary(t, p, s.CommitSHA, 2, 4)
			if err := os.Remove(filepath.Join(dir, "another.txt")); err != nil {
				t.Fatal(err)
			}
			changes, err := p.ChangedFilesSince(s.CommitSHA)
			if err != nil || len(changes) != 1 || !changes[0].IsNew {
				t.Fatalf("changes %+v %v", changes, err)
			}
			root, err := p.RootDir()
			if err != nil || realPath(t, root) != dir {
				t.Fatalf("root %q (want %q) %v", root, dir, err)
			}
			command(t, dir, "jj", "bookmark", "create", "topic")
			state, err = p.State()
			if err != nil || state.Branch != "topic" {
				t.Fatalf("bookmark %+v %v", state, err)
			}
			wt := filepath.Join(t.TempDir(), "workspace")
			command(t, dir, "jj", "workspace", "add", wt)
			main, err := Detect(wt).MainWorktreeRoot()
			if err != nil || realPath(t, main) != dir {
				t.Fatalf("main %q (want %q) %v", main, dir, err)
			}
			t.Logf("real jj %s: state, identity, bookmark, dirty paths, history, diff stats, workspace root and cancellation passed", name)
		})
	}
}
func TestNoneIntegration(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "plain.txt", "hello\n")
	p := Detect(dir)
	if p.IsRepo() {
		t.Fatal("plain directory is repo")
	}
	s, err := p.State()
	if err != nil || !s.IsClean || s.Branch != "default" {
		t.Fatalf("state %+v %v", s, err)
	}
	sum, err := p.SummarySince(context.Background(), "anything")
	if err != nil || sum.CommitsSinceStart != 0 || *sum.DiffStats != (DiffStats{}) {
		t.Fatalf("summary %+v %v", sum, err)
	}
	root, err := p.RootDir()
	if err != nil || root != dir {
		t.Fatalf("root %q %v", root, err)
	}
}
func TestMissingJJFallback(t *testing.T) {
	dir := gitRepo(t)
	if err := os.Mkdir(filepath.Join(dir, ".jj"), 0700); err != nil {
		t.Fatal(err)
	}
	// Keep Git accessible while hiding jj.
	bin := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if _, ok := Detect(dir).(*gitProvider); !ok {
		t.Fatal("missing jj should fall back to Git")
	}
	plain := t.TempDir()
	if err := os.Mkdir(filepath.Join(plain, ".jj"), 0700); err != nil {
		t.Fatal(err)
	}
	if Detect(plain).IsRepo() {
		t.Fatal("missing jj should fall back to none")
	}
}
