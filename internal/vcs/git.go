package vcs

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// State is the current checkout identity and working-copy status.
// CommitSHA is an immutable commit ID; ChangeID is populated by jj.
type State struct {
	CommitSHA  string
	ChangeID   string
	Branch     string
	IsClean    bool
	Modified   int
	Untracked  int
	DirtyFiles int
}

// GetState returns the current git state
func (g *gitProvider) State() (*State, error) {
	return g.getState(context.Background())
}

func (g *gitProvider) getState(ctx context.Context) (*State, error) {
	state := &State{}

	// Get current commit SHA
	sha, err := g.runGitContext(ctx, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("read git state: %w", err)
	}
	state.CommitSHA = strings.TrimSpace(sha)

	// Get current branch
	branch, err := g.runGitContext(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("read git branch: %w", err)
	}
	state.Branch = strings.TrimSpace(branch)

	// Get status
	status, err := g.runGitContext(ctx, "status", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("read git status: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(status), "\n")

	if status == "" || (len(lines) == 1 && lines[0] == "") {
		state.IsClean = true
	} else {
		for _, line := range lines {
			if len(line) < 2 {
				continue
			}
			// Check first two characters for status
			if line[0] == '?' && line[1] == '?' {
				state.Untracked++
			} else {
				state.Modified++
			}
		}
		state.DirtyFiles = state.Modified + state.Untracked
	}

	return state, nil
}

// GetCommitsSince returns the number of commits since a given SHA
func (g *gitProvider) CommitsSince(sha string) (int, error) {
	return g.getCommitsSince(context.Background(), sha)
}

func (g *gitProvider) getCommitsSince(ctx context.Context, sha string) (int, error) {
	output, err := g.runGitContext(ctx, "rev-list", "--count", sha+"..HEAD")
	if err != nil {
		return 0, err
	}
	count, err := strconv.Atoi(strings.TrimSpace(output))
	if err != nil {
		return 0, err
	}
	return count, nil
}

// GetChangedFilesSince returns changed files since a given SHA
func (g *gitProvider) ChangedFilesSince(sha string) ([]FileChange, error) {
	output, err := g.runGit("diff", "--stat", sha+"..HEAD")
	if err != nil {
		return nil, err
	}

	return parseStatOutput(output), nil
}

// FileChange represents changes to a file
type FileChange struct {
	Path      string
	Additions int
	Deletions int
	IsNew     bool
}

func parseStatOutput(output string) []FileChange {
	var changes []FileChange
	lines := strings.Split(output, "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, " ") && strings.Contains(line, "changed") {
			continue
		}

		// Parse format: file.go | 10 ++++----
		parts := strings.Split(line, "|")
		if len(parts) != 2 {
			continue
		}

		path := strings.TrimSpace(parts[0])
		stats := strings.TrimSpace(parts[1])

		change := FileChange{Path: path}

		// Count + and -
		for _, c := range stats {
			switch c {
			case '+':
				change.Additions++
			case '-':
				change.Deletions++
			}
		}

		changes = append(changes, change)
	}

	return changes
}

// DiffStats summarizes git diff statistics
type DiffStats struct {
	FilesChanged int
	Additions    int
	Deletions    int
}

// GetDiffStatsSince returns diff statistics since a given SHA
func (g *gitProvider) DiffStatsSince(sha string) (*DiffStats, error) {
	return g.getDiffStatsSince(context.Background(), sha)
}

func (g *gitProvider) getDiffStatsSince(ctx context.Context, sha string) (*DiffStats, error) {
	output, err := g.runGitContext(ctx, "diff", "--no-ext-diff", "--no-textconv", "--shortstat", sha+"..HEAD")
	if err != nil {
		return nil, err
	}

	stats := &DiffStats{}

	// Parse format: "3 files changed, 45 insertions(+), 12 deletions(-)"
	output = strings.TrimSpace(output)
	if output == "" {
		return stats, nil
	}

	parts := strings.Split(output, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		fields := strings.Fields(part)
		if len(fields) < 2 {
			continue
		}

		count, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}

		switch {
		case strings.Contains(part, "file"):
			stats.FilesChanged = count
		case strings.Contains(part, "insertion"):
			stats.Additions = count
		case strings.Contains(part, "deletion"):
			stats.Deletions = count
		}
	}

	return stats, nil
}

// Summary is the current repository state and changes since an issue started.
type Summary struct {
	State             *State
	CommitsSinceStart int
	DiffStats         *DiffStats
}

// GetSummarySince gathers a complete summary within the caller's shared budget.
// A failed or timed-out query returns no summary, so unknown counts never appear as zero.
func (g *gitProvider) SummarySince(ctx context.Context, sha string) (*Summary, error) {
	state, err := g.getState(ctx)
	if err != nil {
		return nil, err
	}
	commits, err := g.getCommitsSince(ctx, sha)
	if err != nil {
		return nil, err
	}
	stats, err := g.getDiffStatsSince(ctx, sha)
	if err != nil {
		return nil, err
	}
	return &Summary{State: state, CommitsSinceStart: commits, DiffStats: stats}, nil
}

// IsRepo checks if we're in a git repository
func (g *gitProvider) IsRepo() bool {
	_, err := g.runGit("rev-parse", "--git-dir")
	return err == nil
}

// GetRootDir returns the git repository root directory
func (g *gitProvider) RootDir() (string, error) {
	output, err := g.runGit("rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(output), nil
}

func (g *gitProvider) runGit(args ...string) (string, error) {
	return g.runGitContext(context.Background(), args...)
}

func envWithOptionalLocksDisabled(base []string) []string {
	env := make([]string, 0, len(base)+1)
	for _, entry := range base {
		if k, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, "GIT_OPTIONAL_LOCKS") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "GIT_OPTIONAL_LOCKS=0")
}

func (g *gitProvider) runGitContext(ctx context.Context, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	// Disable optional index locks so read-only git queries never contend with
	// concurrent git commands in another terminal on .git/index.lock.
	cmd.Env = envWithOptionalLocksDisabled(os.Environ())
	// Bound pipe cleanup even if an external git helper leaves inherited pipes open.
	cmd.Dir = g.dir
	cmd.WaitDelay = 100 * time.Millisecond
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%s: %s", err, stderr.String())
	}

	return stdout.String(), nil
}

// MainWorktreeRoot returns an empty path when already in the main worktree.
func (g *gitProvider) MainWorktreeRoot() (string, error) {
	out, err := g.runGit("rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	common := strings.TrimSpace(out)
	if !filepath.IsAbs(common) {
		common = filepath.Join(g.dir, common)
	}
	root := filepath.Dir(filepath.Clean(common))
	top, err := g.RootDir()
	if err != nil {
		return "", err
	}
	if filepath.Clean(top) == root {
		return "", nil
	}
	return root, nil
}
func (g *gitProvider) StatusPorcelain() (string, error) { return g.runGit("status", "--porcelain") }
func (g *gitProvider) DirtyPaths() ([]string, []string, error) {
	out, err := g.StatusPorcelain()
	if err != nil {
		return nil, nil, err
	}
	return dirtyPaths(out)
}
