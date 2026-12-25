// Package sync performs one stage, commit, pull, push cycle.
package sync

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/git-ai-sync/internal/clock"
	"github.com/bborbe/git-ai-sync/internal/git"
)

// Options controls one sync cycle.
type Options struct {
	Strategy      git.Strategy
	CommitPrefix  string
	PullWhenClean bool
	Clock         clock.Clock
	Logger        *slog.Logger
}

// Result reports what a cycle did. CommitErr is set when the commit was refused;
// the cycle still ran the pull, and the caller logs CommitErr.
type Result struct {
	HadChanges bool
	Committed  bool
	CommitErr  error
	// Blocked names the paths that could not be committed in this cycle: refused
	// by the pre-commit hook, or left untried because the attempt budget was
	// exhausted or the cycle was cancelled. They stay staged for the next cycle.
	Blocked   []string
	Pulled    bool
	Pushed    bool
	NoChanges bool
}

// Run performs one sync cycle. A stale .git/index.lock is cleared before the
// cycle starts — including when the repository is mid-merge or mid-rebase, so
// the conflict resolver can stage its resolution — and a cycle that still
// fails on the lock clears it and retries up to indexLockRetries times, so a
// killed git process or a concurrent writer cannot wedge the repository.
func Run(ctx context.Context, repo string, opts Options) (Result, error) {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clk := opts.Clock
	if clk == nil {
		clk = clock.New()
	}
	clearStaleLock(ctx, repo, logger, clk.Now(), git.IndexLockAge)
	// A repository that is still mid-merge or mid-rebase is handed back to the
	// conflict resolver. Staging here would commit conflict markers, and a repo
	// whose conflicts are all resolved and staged still needs its continue step.
	if git.IsInMerge(repo) || git.IsInRebase(repo) {
		return Result{}, errors.Wrapf(ctx, git.ErrConflict, "repository is still in a conflict state")
	}
	result, err := runOnce(ctx, repo, opts, logger)
	for attempt := 1; attempt <= indexLockRetries && err != nil && git.IsIndexLockError(err); attempt++ {
		if !waitForIndexLock(ctx, repo, logger, clk) {
			break
		}
		logger.Warn("index lock released, retrying", "repo", repo, "attempt", attempt)
		result, err = runOnce(ctx, repo, opts, logger)
	}
	return result, err
}

// indexLockRetries bounds how many times a cycle retries after an index.lock
// error. A retry can collide with a fresh lock created by a concurrent writer
// (git-rest, another tool), so the cycle waits for the lock and retries again.
var indexLockRetries = 3

// pushRetries bounds how many times a rejected push pulls the remote branch
// again and retries. A concurrent writer to the same remote (another bot,
// another machine) can move the branch between our pull and push.
var pushRetries = 3

var pushFn = git.Push

// pushWithRetry pushes the current branch; when the push is rejected because
// the remote moved (non-fast-forward, fetch first, cannot lock ref), it pulls
// the remote branch again with the caller's pull variant and strategy and
// retries up to pushRetries times.
func pushWithRetry(
	ctx context.Context,
	repo string,
	pull func(context.Context, string, git.Strategy) error,
	strategy git.Strategy,
	logger *slog.Logger,
) error {
	err := pushFn(ctx, repo)
	for attempt := 1; attempt <= pushRetries && git.IsPushRejectedError(err); attempt++ {
		logger.Warn("push rejected, pulling and retrying", "repo", repo, "attempt", attempt)
		if pullErr := pull(ctx, repo, strategy); pullErr != nil {
			return pullErr
		}
		err = pushFn(ctx, repo)
	}
	return err
}

// heldIndexLockAttempts and heldIndexLockInterval bound how long a sync cycle
// waits for a live .git/index.lock held by a concurrent writer to be released.
var (
	heldIndexLockAttempts = 10
	heldIndexLockInterval = 3 * time.Second
)

// waitForIndexLock polls until a live .git/index.lock held by a concurrent
// writer is released (or turns stale and is cleared), up to
// heldIndexLockAttempts × heldIndexLockInterval. It reports whether a retry
// may proceed. A held lock is a transient collision, so the retry logs a WARN,
// never an ERROR.
func waitForIndexLock(ctx context.Context, repo string, logger *slog.Logger, clk clock.Clock) bool {
	for attempt := 1; attempt <= heldIndexLockAttempts; attempt++ {
		if !git.IndexLockPresent(repo) {
			return true
		}
		removed, err := git.ClearStaleIndexLock(ctx, repo, clk.Now(), 0)
		if err != nil {
			logger.Warn("stale index lock check failed", "repo", repo, "error", err)
		} else if removed {
			logger.Warn("removed stale index lock after lock error", "repo", repo)
			return true
		}
		if attempt == heldIndexLockAttempts {
			break
		}
		logger.Warn("index lock held, retrying", "repo", repo, "attempt", attempt)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(heldIndexLockInterval):
		}
	}
	return false
}

// clearStaleLock clears a stale index lock and logs the outcome. It reports
// whether a lock was removed.
func clearStaleLock(ctx context.Context, repo string, logger *slog.Logger, now time.Time, maxAge time.Duration) bool {
	removed, err := git.ClearStaleIndexLock(ctx, repo, now, maxAge)
	if err != nil {
		logger.Warn("stale index lock check failed", "repo", repo, "error", err)
		return false
	}
	if removed {
		logger.Warn("removed stale index lock", "repo", repo)
	}
	return removed
}

func runOnce(ctx context.Context, repo string, opts Options, logger *slog.Logger) (Result, error) {
	dirty, err := git.HasChanges(ctx, repo)
	if err != nil {
		return Result{}, err
	}
	if !dirty {
		return runClean(ctx, repo, opts, logger)
	}
	return runDirty(ctx, repo, opts, logger)
}

func runClean(ctx context.Context, repo string, opts Options, logger *slog.Logger) (Result, error) {
	if !opts.PullWhenClean {
		return Result{NoChanges: true}, nil
	}
	if err := git.Pull(ctx, repo, opts.Strategy); err != nil {
		return Result{}, err
	}
	ahead, err := git.IsAheadOfRemote(ctx, repo)
	if err != nil {
		return Result{Pulled: true}, err
	}
	pushed := false
	if ahead {
		if err := pushWithRetry(ctx, repo, git.Pull, opts.Strategy, logger); err != nil {
			return Result{Pulled: true}, err
		}
		pushed = true
	}
	return Result{Pulled: true, Pushed: pushed}, nil
}

func runDirty(ctx context.Context, repo string, opts Options, logger *slog.Logger) (Result, error) {
	// Check before StageAll: a conflicted autostash leaves unmerged entries in
	// the worktree, and git add . would sweep their conflict markers into the
	// next commit. Stop and name the state instead.
	unmerged, err := git.HasUnmergedPaths(ctx, repo)
	if err != nil {
		return Result{HadChanges: true}, err
	}
	if unmerged {
		return Result{HadChanges: true}, unmergedError(ctx, repo)
	}
	if err := git.StageAll(ctx, repo); err != nil {
		return Result{HadChanges: true}, err
	}
	message := git.GenerateCommitMessage(opts.CommitPrefix, opts.Clock.Now())
	committed, blocked, commitErr := commitDirty(ctx, repo, message)
	pull := git.Pull
	if len(blocked) > 0 {
		pull = git.PullWithAutostash
	}
	if err := pull(ctx, repo, opts.Strategy); err != nil {
		return Result{
			HadChanges: true,
			Committed:  committed,
			CommitErr:  commitErr,
			Blocked:    blocked,
		}, err
	}
	if err := pushWithRetry(ctx, repo, pull, opts.Strategy, logger); err != nil {
		return Result{
			HadChanges: true,
			Committed:  committed,
			CommitErr:  commitErr,
			Blocked:    blocked,
			Pulled:     true,
		}, err
	}
	return Result{
		HadChanges: true,
		Committed:  committed,
		CommitErr:  commitErr,
		Blocked:    blocked,
		Pulled:     true,
		Pushed:     true,
	}, nil
}

// unmergedError reports a pre-existing unmerged state and the recovery that
// matches it. A merge or rebase conflict is handed to git-ai-sync resolve,
// which stages the conflicted files itself, so the advice must not tell the
// operator to stage them first. A retained autostash is recovered by dropping
// the stash. A manual git stash pop conflict has neither state, so resolve
// refuses it and the operator must drop the stash entry that produced it.
func unmergedError(ctx context.Context, repo string) error {
	files, err := git.ConflictedFiles(ctx, repo)
	if err != nil {
		return err
	}
	joined := strings.Join(files, ", ")
	// Run returns before unmergedError whenever MERGE_HEAD or a rebase directory
	// exists, so this branch is reachable only from a direct call. It is kept for
	// the test that exercises the merge state directly, not as a production path.
	if git.IsInMerge(repo) || git.IsInRebase(repo) {
		return errors.Wrapf(
			ctx,
			git.ErrConflict,
			"unmerged paths: %s; this is a merge or rebase conflict — run git-ai-sync resolve, which resolves and stages the conflicted files, continues the merge or rebase and pushes",
			joined,
		)
	}
	autostash, err := git.HasAutostash(ctx, repo)
	if err != nil {
		return errors.Wrapf(
			ctx,
			git.ErrConflict,
			"unmerged paths: %s; could not check for a retained autostash: %v; inspect git stash list to choose the recovery",
			joined, err,
		)
	}
	if autostash {
		return errors.Wrapf(
			ctx,
			git.ErrConflict,
			"unmerged paths: %s; the autostash is retained — resolve the conflict and run git stash drop",
			joined,
		)
	}
	return errors.Wrapf(
		ctx,
		git.ErrConflict,
		"unmerged paths: %s; this is a manual git stash pop conflict — resolve the conflict and drop the stash entry that produced it (stash@{0}, git stash drop); git-ai-sync resolve does not apply here because it refuses outside a merge or rebase state",
		joined,
	)
}

// commitDirty commits the staged changes. When the single commit is refused, it
// isolates the refused units and commits the rest, leaving the refused paths
// staged. It returns whether anything committed, the paths that could not be
// committed, and the error the caller should report.
func commitDirty(ctx context.Context, repo, message string) (bool, []string, error) {
	commitErr := git.Commit(ctx, repo, message)
	if commitErr == nil {
		return true, nil, nil
	}
	units, err := git.StagedFiles(ctx, repo)
	if err != nil {
		return false, nil, commitErr
	}
	committed, blocked := commitUnits(ctx, repo, message, units)
	if committed == 0 {
		return false, nil, commitErr
	}
	if len(blocked) == 0 {
		return true, nil, nil
	}
	return true, blocked, errors.Wrapf(
		ctx, commitErr, "blocked paths: %s", summarizeBlocked(blocked),
	)
}

// maxBlockedInMessage caps how many blocked paths the error names. A budget-
// exhausted cycle can report every pending unit, so the message summarizes the
// remainder instead of printing hundreds of paths. Result.Blocked still holds
// every path so the next cycle sees them staged.
const maxBlockedInMessage = 10

func summarizeBlocked(blocked []string) string {
	if len(blocked) <= maxBlockedInMessage {
		return strings.Join(blocked, ", ")
	}
	return fmt.Sprintf(
		"%s and %d more",
		strings.Join(blocked[:maxBlockedInMessage], ", "),
		len(blocked)-maxBlockedInMessage,
	)
}

// maxCommitAttempts bounds the subprocesses a single cycle spends isolating
// refused paths. A realistic vault stays far under it; a hook that refuses
// everything stops here instead of bisecting every path on every interval.
const maxCommitAttempts = 256

// commitUnits bisects the full unit set. It never splits a unit, so a rename's
// two paths always travel in the same call, and no unit is skipped: a refused
// path at any position is isolated and the rest commit.
func commitUnits(ctx context.Context, repo, message string, units [][]string) (int, []string) {
	if len(units) == 0 {
		return 0, nil
	}
	if ctx.Err() != nil {
		return 0, flattenUnits(units)
	}
	attempts := 0
	return commitBisect(ctx, repo, message, units, &attempts)
}

// commitBisect splits the pending units at unit boundaries, tries each half as
// one commit, and recurses into a half that fails, treating a single failing
// unit as blocked. Units that commit are absent from the returned blocked list;
// blocked paths stay staged. When the attempt budget is exhausted it stops
// recursing and reports every unit still pending in that subtree as blocked, so
// an uncommitted path is never dropped from the blocked list.
func commitBisect(ctx context.Context, repo, message string, units [][]string, attempts *int) (int, []string) {
	if len(units) == 0 {
		return 0, nil
	}
	if ctx.Err() != nil {
		return 0, flattenUnits(units)
	}
	if *attempts >= maxCommitAttempts {
		return 0, flattenUnits(units)
	}
	if len(units) == 1 {
		*attempts++
		if err := git.CommitPaths(ctx, repo, message, units[0]); err != nil {
			return 0, units[0]
		}
		return 1, nil
	}
	mid := len(units) / 2
	committedLeft, blockedLeft := commitHalf(ctx, repo, message, units[:mid], attempts)
	committedRight, blockedRight := commitHalf(ctx, repo, message, units[mid:], attempts)
	return committedLeft + committedRight, append(blockedLeft, blockedRight...)
}

// commitHalf tries a half's units as one commit and recurses into the half when
// the commit fails, so a refused unit is isolated without splitting a unit.
func commitHalf(ctx context.Context, repo, message string, units [][]string, attempts *int) (int, []string) {
	if *attempts >= maxCommitAttempts {
		return 0, flattenUnits(units)
	}
	*attempts++
	if err := git.CommitPaths(ctx, repo, message, flattenUnits(units)); err == nil {
		return len(units), nil
	}
	return commitBisect(ctx, repo, message, units, attempts)
}

func flattenUnits(units [][]string) []string {
	var paths []string
	for _, unit := range units {
		paths = append(paths, unit...)
	}
	return paths
}
