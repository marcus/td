package vcs

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func (j *jjProvider) run(ctx context.Context, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "jj", append([]string{"--color=never", "--no-pager"}, args...)...)
	cmd.Dir = j.dir
	cmd.WaitDelay = 100 * time.Millisecond
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("jj: %w: %s", err, stderr.String())
	}
	return out.String(), nil
}
func (j *jjProvider) State() (*State, error) { return j.state(context.Background()) }
func (j *jjProvider) state(ctx context.Context) (*State, error) {
	out, err := j.run(ctx, "log", "-r", "@", "--no-graph", "-T", `commit_id ++ "\n" ++ change_id ++ "\n" ++ bookmarks.join(" ")`)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(strings.TrimSpace(out), "\n", 3)
	if len(parts) < 2 {
		return nil, fmt.Errorf("jj: incomplete state")
	}
	s := &State{CommitSHA: parts[0], ChangeID: parts[1], Branch: parts[1]}
	if len(parts) > 2 && parts[2] != "" {
		s.Branch = strings.Fields(parts[2])[0]
	}
	status, err := j.status(ctx)
	if err != nil {
		return nil, err
	}
	modified, _, _ := dirtyPaths(status)
	s.Modified, s.DirtyFiles = len(modified), len(modified)
	s.IsClean = s.DirtyFiles == 0
	return s, nil
}
func (j *jjProvider) CommitsSince(id string) (int, error) { return j.commits(context.Background(), id) }
func (j *jjProvider) commits(ctx context.Context, id string) (int, error) {
	out, err := j.run(ctx, "log", "-r", id+"..@", "--no-graph", "-T", `commit_id ++ "\n"`)
	if err != nil {
		return 0, err
	}
	return len(strings.Fields(out)), nil
}
func (j *jjProvider) ChangedFilesSince(id string) ([]FileChange, error) {
	return j.changes(context.Background(), id)
}
func (j *jjProvider) changes(ctx context.Context, id string) ([]FileChange, error) {
	// Read paths separately from the Git-format patch so spaces are preserved
	// and line counts do not depend on histogram scaling.
	out, err := j.run(ctx, "diff", "--from", id, "--to", "@", "-T", `path ++ "\t" ++ status ++ "\n"`)
	if err != nil {
		return nil, err
	}
	var changes []FileChange
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 2 {
			return nil, fmt.Errorf("jj: invalid diff entry %q", line)
		}
		changes = append(changes, FileChange{Path: fields[0], IsNew: fields[1] == "added"})
	}
	patch, err := j.run(ctx, "diff", "--from", id, "--to", "@", "--git", "--context", "0")
	if err != nil {
		return nil, err
	}
	index := -1
	inHunk := false
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			index++
			inHunk = false
			continue
		}
		if index < 0 || index >= len(changes) {
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			inHunk = true
			continue
		}
		if !inHunk {
			continue
		}
		if strings.HasPrefix(line, "+") {
			changes[index].Additions++
		}
		if strings.HasPrefix(line, "-") {
			changes[index].Deletions++
		}
	}
	if index+1 != len(changes) {
		return nil, fmt.Errorf("jj: diff changed while collecting stats")
	}
	return changes, nil
}
func (j *jjProvider) DiffStatsSince(id string) (*DiffStats, error) {
	return j.stats(context.Background(), id)
}
func (j *jjProvider) stats(ctx context.Context, id string) (*DiffStats, error) {
	changes, err := j.changes(ctx, id)
	if err != nil {
		return nil, err
	}
	s := &DiffStats{FilesChanged: len(changes)}
	for _, c := range changes {
		s.Additions += c.Additions
		s.Deletions += c.Deletions
	}
	return s, nil
}
func (j *jjProvider) SummarySince(ctx context.Context, id string) (*Summary, error) {
	state, err := j.state(ctx)
	if err != nil {
		return nil, err
	}
	count, err := j.commits(ctx, id)
	if err != nil {
		return nil, err
	}
	stats, err := j.stats(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Summary{State: state, CommitsSinceStart: count, DiffStats: stats}, nil
}
func (j *jjProvider) IsRepo() bool { _, err := j.RootDir(); return err == nil }
func (j *jjProvider) RootDir() (string, error) {
	out, err := j.run(context.Background(), "root")
	return strings.TrimSpace(out), err
}
func (j *jjProvider) MainWorktreeRoot() (string, error) {
	root, err := j.RootDir()
	if err != nil {
		return "", err
	}
	// Additional jj workspaces store a pointer to the shared repository.
	data, err := os.ReadFile(filepath.Join(root, ".jj", "repo"))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		if info, e := os.Stat(filepath.Join(root, ".jj", "repo")); e == nil && info.IsDir() {
			return "", nil
		}
		return "", err
	}
	repo := strings.TrimSpace(string(data))
	if !filepath.IsAbs(repo) {
		repo = filepath.Join(root, ".jj", repo)
	}
	main := filepath.Dir(filepath.Dir(filepath.Clean(repo)))
	if main == root {
		return "", nil
	}
	return main, nil
}
func (j *jjProvider) status(ctx context.Context) (string, error) {
	out, err := j.run(ctx, "diff", "-r", "@", "-T", `status ++ " " ++ path ++ "\n"`)
	if err != nil {
		return "", err
	}
	var status strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		kind, path, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		code := "M"
		if kind == "added" {
			code = "A"
		}
		if kind == "removed" {
			code = "D"
		}
		fmt.Fprintf(&status, " %s %s\n", code, path)
	}
	return status.String(), nil
}
func (j *jjProvider) StatusPorcelain() (string, error) { return j.status(context.Background()) }
func (j *jjProvider) DirtyPaths() ([]string, []string, error) {
	out, err := j.StatusPorcelain()
	if err != nil {
		return nil, nil, err
	}
	return dirtyPaths(out)
}
