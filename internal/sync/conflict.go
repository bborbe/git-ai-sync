package sync

import (
	"context"
	"log/slog"

	"github.com/bborbe/errors"

	"github.com/bborbe/git-ai-sync/internal/clock"
	"github.com/bborbe/git-ai-sync/internal/conflict"
	"github.com/bborbe/git-ai-sync/internal/git"
)

// ResolveConflicts resolves the repository's conflicted files through the
// Claude CLI, continues the merge or rebase, and pushes. It stops at the first
// failure. A stale .git/index.lock is cleared before staging so a killed git
// process cannot block the resolver, and an index.lock error clears the lock
// and retries once. The caller must already hold the repository lock.
func ResolveConflicts(ctx context.Context, repo string) error {
	logger := slog.Default()
	clk := clock.New()
	clearStaleLock(ctx, repo, logger, clk.Now(), git.IndexLockAge)
	err := resolveConflictsOnce(ctx, repo)
	if err != nil && git.IsIndexLockError(err) {
		removed, clearErr := git.ClearStaleIndexLock(ctx, repo, clk.Now(), 0)
		if clearErr != nil {
			return errors.Wrapf(ctx, clearErr, "clear index lock after %v", err)
		}
		if removed {
			logger.Warn("removed stale index lock after lock error", "repo", repo)
			return resolveConflictsOnce(ctx, repo)
		}
	}
	return err
}

func resolveConflictsOnce(ctx context.Context, repo string) error {
	files, err := git.ConflictedFiles(ctx, repo)
	if err != nil {
		return errors.Wrapf(ctx, err, "list conflicted files")
	}
	if len(files) == 0 && !git.IsInMerge(repo) && !git.IsInRebase(repo) {
		return errors.Errorf(ctx, "no conflicted files found in %s", repo)
	}

	if len(files) > 0 {
		if err := conflict.ResolveMarkerFlaggedFiles(ctx, repo, files); err != nil {
			return errors.Wrapf(ctx, err, "resolve conflicted files")
		}
	}

	if git.IsInRebase(repo) {
		if err := git.ContinueRebase(ctx, repo); err != nil {
			return errors.Wrapf(ctx, err, "continue rebase")
		}
	} else {
		if err := git.ContinueMerge(ctx, repo); err != nil {
			return errors.Wrapf(ctx, err, "continue merge")
		}
	}

	if err := git.Push(ctx, repo); err != nil {
		return errors.Wrapf(ctx, err, "push after resolving conflicts")
	}
	return nil
}
