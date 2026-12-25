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
// Claude CLI, continues the merge or rebase, and pushes, pulling with the
// merge strategy when a rejected push is retried. It stops at the first
// failure. A stale .git/index.lock is cleared before staging so a killed git
// process cannot block the resolver, and an index.lock error clears the lock
// and retries once. The caller must already hold the repository lock.
func ResolveConflicts(ctx context.Context, repo string) error {
	return ResolveConflictsWithStrategy(ctx, repo, git.StrategyMerge)
}

// ResolveConflictsWithStrategy is ResolveConflicts with the configured pull
// strategy used when a rejected push pulls the remote branch again.
func ResolveConflictsWithStrategy(ctx context.Context, repo string, strategy git.Strategy) error {
	logger := slog.Default()
	clk := clock.New()
	clearStaleLock(ctx, repo, logger, clk.Now(), git.IndexLockAge)
	err := resolveConflictsOnce(ctx, repo, logger, strategy)
	if err != nil && git.IsIndexLockError(err) {
		if waitForIndexLock(ctx, repo, logger, clk) {
			logger.Warn("index lock released, retrying", "repo", repo)
			return resolveConflictsOnce(ctx, repo, logger, strategy)
		}
	}
	return err
}

func resolveConflictsOnce(ctx context.Context, repo string, logger *slog.Logger, strategy git.Strategy) error {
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

	if err := pushWithRetry(ctx, repo, git.Pull, strategy, logger); err != nil {
		return errors.Wrapf(ctx, err, "push after resolving conflicts")
	}
	return nil
}
