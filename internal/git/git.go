// Package git preserves the Git-only API. New callers should use internal/vcs.
package git

import (
	"context"

	"github.com/marcus/td/internal/vcs"
)

type State = vcs.State
type FileChange = vcs.FileChange
type DiffStats = vcs.DiffStats
type Summary = vcs.Summary

func GetState() (*State, error)               { return vcs.Git("").State() }
func GetCommitsSince(sha string) (int, error) { return vcs.Git("").CommitsSince(sha) }
func GetChangedFilesSince(sha string) ([]FileChange, error) {
	return vcs.Git("").ChangedFilesSince(sha)
}
func GetDiffStatsSince(sha string) (*DiffStats, error) { return vcs.Git("").DiffStatsSince(sha) }
func GetSummarySince(ctx context.Context, sha string) (*Summary, error) {
	return vcs.Git("").SummarySince(ctx, sha)
}
func IsRepo() bool                { return vcs.Git("").IsRepo() }
func GetRootDir() (string, error) { return vcs.Git("").RootDir() }
