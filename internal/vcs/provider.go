// Package vcs provides the repository operations used by td. Detection prefers
// Jujutsu workspaces (including colocated repositories), then Git, then none.
package vcs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Provider describes a checkout. All paths and commands are scoped to its directory.
// SummarySince shares the caller's cancellation budget across all queries.
type Provider interface {
	State() (*State, error)
	CommitsSince(string) (int, error)
	ChangedFilesSince(string) ([]FileChange, error)
	DiffStatsSince(string) (*DiffStats, error)
	SummarySince(context.Context, string) (*Summary, error)
	IsRepo() bool
	RootDir() (string, error)
	MainWorktreeRoot() (string, error)
	StatusPorcelain() (string, error)
	DirtyPaths() (modified, untracked []string, err error)
}

type gitProvider struct{ dir string }
type jjProvider struct{ dir string }
type noneProvider struct{ dir string }

// Git selects Git explicitly, for the legacy internal/git facade.
func Git(dir string) Provider { return &gitProvider{dir: directory(dir)} }
func directory(dir string) string {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	abs, err := filepath.Abs(dir)
	if err == nil {
		return abs
	}
	return dir
}

// Current detects the provider for the current working directory.
func Current() Provider { return Detect("") }

// Detect requires no configuration. If jj is unavailable, a colocated workspace
// falls back to Git and a standalone workspace to the no-op provider.
func Detect(dir string) Provider {
	dir = directory(dir)
	for parent := dir; ; parent = filepath.Dir(parent) {
		if _, err := os.Stat(filepath.Join(parent, ".jj")); err == nil {
			if _, err := exec.LookPath("jj"); err == nil {
				return &jjProvider{dir: dir}
			}
			break
		}
		// A nested Git checkout is its own repository, even inside a jj workspace.
		if _, err := os.Stat(filepath.Join(parent, ".git")); err == nil {
			return &gitProvider{dir: dir}
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
	g := &gitProvider{dir: dir}
	if g.IsRepo() {
		return g
	}
	return &noneProvider{dir: dir}
}

func dirtyPaths(out string) (modified, untracked []string, err error) {
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if len(line) < 3 {
			continue
		}
		path := strings.TrimSpace(line[3:])
		if _, after, ok := strings.Cut(path, " -> "); ok {
			path = after
		}
		if line[:2] == "??" {
			untracked = append(untracked, path)
		} else {
			modified = append(modified, path)
		}
	}
	return
}

func (n *noneProvider) State() (*State, error)                         { return &State{Branch: "default", IsClean: true}, nil }
func (n *noneProvider) CommitsSince(string) (int, error)               { return 0, nil }
func (n *noneProvider) ChangedFilesSince(string) ([]FileChange, error) { return nil, nil }
func (n *noneProvider) DiffStatsSince(string) (*DiffStats, error)      { return &DiffStats{}, nil }
func (n *noneProvider) SummarySince(ctx context.Context, _ string) (*Summary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	state, _ := n.State()
	return &Summary{State: state, DiffStats: &DiffStats{}}, nil
}
func (n *noneProvider) IsRepo() bool                            { return false }
func (n *noneProvider) RootDir() (string, error)                { return n.dir, nil }
func (n *noneProvider) MainWorktreeRoot() (string, error)       { return "", nil }
func (n *noneProvider) StatusPorcelain() (string, error)        { return "", nil }
func (n *noneProvider) DirtyPaths() ([]string, []string, error) { return nil, nil, nil }

var _ Provider = (*gitProvider)(nil)
var _ Provider = (*jjProvider)(nil)
var _ Provider = (*noneProvider)(nil)
