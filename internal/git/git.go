// Package git runs the git commands a sync cycle needs.
package git

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// Strategy selects how a pull integrates remote commits.
type Strategy string

const (
	// StrategyMerge integrates with a merge commit (git pull --no-rebase).
	StrategyMerge Strategy = "merge"
	// StrategyRebase replays local commits on top of the remote (git pull --rebase).
	StrategyRebase Strategy = "rebase"
)

// ErrConflict reports that a pull stopped in a merge or rebase conflict state.
var ErrConflict = stderrors.New("pull conflict")

// FindRepo resolves path and walks up until it finds a directory containing .git.
func FindRepo(ctx context.Context, path string) (string, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resolve path %s", path)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, ".git")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.Errorf(ctx, "not a git repository: %s", path)
}

// StatusPorcelain returns the raw output of `git status --porcelain`, which
// reports tracked changes and untracked files (respecting .gitignore).
// --no-optional-locks keeps the poller from taking .git/index.lock, which would
// otherwise race the sync loop's git add/commit on the same repo.
func StatusPorcelain(ctx context.Context, repo string) (string, error) {
	return runGit(ctx, repo, "--no-optional-locks", "status", "--porcelain")
}

// HasChanges reports whether the worktree or index has uncommitted changes.
func HasChanges(ctx context.Context, repo string) (bool, error) {
	out, err := StatusPorcelain(ctx, repo)
	if err != nil {
		return false, err
	}
	return len(strings.TrimSpace(out)) > 0, nil
}

// StageAll stages every change in the worktree.
func StageAll(ctx context.Context, repo string) error {
	_, err := runGit(ctx, repo, "add", ".")
	return err
}

// Commit creates a commit with the given message. Any non-zero exit is returned
// as an error; there are no special refusal classes.
func Commit(ctx context.Context, repo string, message string) error {
	_, err := runGit(ctx, repo, "commit", "-m", message)
	return err
}

// Pull integrates remote commits with the given strategy. A pull that stops in a
// merge or rebase conflict state returns an error wrapping ErrConflict.
func Pull(ctx context.Context, repo string, strategy Strategy) error {
	args := []string{"pull", "--no-rebase"}
	if strategy == StrategyRebase {
		args = []string{"pull", "--rebase"}
	}
	out, err := runGit(ctx, repo, args...)
	if err == nil {
		return nil
	}
	if inConflictState(repo, strategy) {
		return errors.Wrapf(ctx, ErrConflict, "pull conflict: %s", out)
	}
	return err
}

// PullWithAutostash integrates remote commits with the given strategy, stashing
// and restoring local changes around the merge (git pull --autostash). It lets a
// pull proceed while a blocked path is still staged.
func PullWithAutostash(ctx context.Context, repo string, strategy Strategy) error {
	args := []string{"pull", "--no-rebase", "--autostash"}
	if strategy == StrategyRebase {
		args = []string{"pull", "--rebase", "--autostash"}
	}
	out, err := runGit(ctx, repo, args...)
	if err == nil {
		// git pull --autostash exits 0 even when reapplying the stash conflicts:
		// the path is left unmerged in the worktree and no MERGE_HEAD exists, so
		// inConflictState cannot see it. Detect it here or the failure is silent.
		return autostashConflict(ctx, repo)
	}
	if inConflictState(repo, strategy) {
		return errors.Wrapf(ctx, ErrConflict, "pull conflict: %s", out)
	}
	return err
}

// autostashConflict reports an error wrapping ErrConflict when the pull
// succeeded but left unmerged paths behind, which happens when the stashed
// changes conflict with the merged result.
func autostashConflict(ctx context.Context, repo string) error {
	files, err := ConflictedFiles(ctx, repo)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	return errors.Wrapf(
		ctx,
		ErrConflict,
		"autostash pop conflict: unmerged paths: %s; the autostash is retained — resolve the conflict and run git stash drop, because git-ai-sync resolve requires MERGE_HEAD or a rebase directory and cannot clear this state",
		strings.Join(files, ", "),
	)
}

func inConflictState(repo string, strategy Strategy) bool {
	if strategy == StrategyRebase {
		if _, err := os.Stat(filepath.Join(repo, ".git", "rebase-merge")); err == nil {
			return true
		}
		_, err := os.Stat(filepath.Join(repo, ".git", "rebase-apply"))
		return err == nil
	}
	_, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD"))
	return err == nil
}

// IsInMerge reports whether repo is in a merge state (.git/MERGE_HEAD exists).
func IsInMerge(repo string) bool {
	_, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD"))
	return err == nil
}

// IsInRebase reports whether repo is in a rebase state
// (.git/rebase-merge or .git/rebase-apply exists).
func IsInRebase(repo string) bool {
	if _, err := os.Stat(filepath.Join(repo, ".git", "rebase-merge")); err == nil {
		return true
	}
	_, err := os.Stat(filepath.Join(repo, ".git", "rebase-apply"))
	return err == nil
}

// ConflictedFiles returns the paths with unresolved conflicts
// (git diff --name-only --diff-filter=U), relative to repo.
func ConflictedFiles(ctx context.Context, repo string) ([]string, error) {
	out, err := runGit(ctx, repo, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list conflicted files")
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

// HasUnmergedPaths reports whether the worktree has unresolved merge entries.
func HasUnmergedPaths(ctx context.Context, repo string) (bool, error) {
	files, err := ConflictedFiles(ctx, repo)
	if err != nil {
		return false, err
	}
	return len(files) > 0, nil
}

// HasAutostash reports whether a retained autostash entry exists. git pull
// --autostash stores its entry with the subject "autostash", which stash list
// renders as "stash@{0}: autostash"; a plain stash renders as
// "stash@{0}: WIP on master: <sha> <subject>". Matching the last colon-separated
// segment therefore finds the autostash and not the operator's own stashes. An
// operator stash created with -m autostash matches too, which is intended: both
// are autostash-shaped and dropping is the right recovery for either.
func HasAutostash(ctx context.Context, repo string) (bool, error) {
	out, err := runGit(ctx, repo, "stash", "list")
	if err != nil {
		return false, errors.Wrapf(ctx, err, "list stashes")
	}
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.LastIndex(line, ": "); idx >= 0 && line[idx+2:] == "autostash" {
			return true, nil
		}
	}
	return false, nil
}

// StagedFiles returns the staged changes as commit units
// (git diff --cached --name-status -z). Each unit holds one path for an add,
// modify, or delete, and both paths for a rename, so a partial commit cannot
// split a rename into an add plus a stale original. -z keeps records
// NUL-separated and unquoted, so a non-ASCII path reaches CommitPaths verbatim
// instead of as a C-quoted literal that git rejects as a pathspec.
func StagedFiles(ctx context.Context, repo string) ([][]string, error) {
	out, err := runGit(ctx, repo, "diff", "--cached", "--name-status", "-z")
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list staged files")
	}
	fields := strings.Split(out, "\x00")
	var units [][]string
	for i := 0; i < len(fields); i++ {
		status := fields[i]
		if status == "" {
			continue
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			if i+2 >= len(fields) {
				break
			}
			units = append(units, []string{fields[i+1], fields[i+2]})
			i += 2
			continue
		}
		if i+1 >= len(fields) {
			break
		}
		units = append(units, []string{fields[i+1]})
		i++
	}
	return units, nil
}

// CommitPaths commits only the named paths
// (git commit --only -m <message> -- <paths>), leaving every other staged path
// in the index.
func CommitPaths(ctx context.Context, repo, message string, paths []string) error {
	args := append([]string{"commit", "--only", "-m", message, "--"}, paths...)
	_, err := runGit(ctx, repo, args...)
	if err != nil {
		return errors.Wrapf(ctx, err, "commit %s", strings.Join(paths, ", "))
	}
	return nil
}

// StageFile stages one path (git add -- <path>).
func StageFile(ctx context.Context, repo string, path string) error {
	_, err := runGit(ctx, repo, "add", "--", path)
	if err != nil {
		return errors.Wrapf(ctx, err, "stage %s", path)
	}
	return nil
}

// ContinueMerge completes a merge after its conflicts are resolved
// (git commit --no-edit).
func ContinueMerge(ctx context.Context, repo string) error {
	_, err := runGit(ctx, repo, "commit", "--no-edit")
	if err != nil {
		return errors.Wrapf(ctx, err, "continue merge")
	}
	return nil
}

// ContinueRebase continues a rebase after its conflicts are resolved
// (git rebase --continue).
func ContinueRebase(ctx context.Context, repo string) error {
	_, err := runGit(ctx, repo, "rebase", "--continue")
	if err != nil {
		return errors.Wrapf(ctx, err, "continue rebase")
	}
	return nil
}

// Push pushes the current branch to its upstream.
func Push(ctx context.Context, repo string) error {
	_, err := runGit(ctx, repo, "push")
	return err
}

// IsAheadOfRemote reports whether HEAD has commits not on its upstream. A missing
// upstream or a failed command is reported as (false, nil), matching the reference
// tool's "not ahead" behaviour.
func IsAheadOfRemote(ctx context.Context, repo string) (bool, error) {
	out, err := runGit(ctx, repo, "rev-list", "--count", "@{upstream}..HEAD")
	if err != nil {
		return false, nil
	}
	count, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return false, nil
	}
	return count > 0, nil
}

// GenerateCommitMessage formats "<prefix>: <RFC3339 timestamp>".
func GenerateCommitMessage(prefix string, now time.Time) string {
	return fmt.Sprintf("%s: %s", prefix, now.Format(time.RFC3339))
}

// RevParse resolves ref to its commit sha (git rev-parse <ref>).
func RevParse(ctx context.Context, repo string, ref string) (string, error) {
	out, err := runGit(ctx, repo, "rev-parse", ref)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "rev-parse %s", ref)
	}
	return strings.TrimSpace(out), nil
}

// IndexLockAge is the minimum age a .git/index.lock must reach before
// ClearStaleIndexLock treats it as stale. A younger lock may belong to a git
// command that is still running, so it is left alone; the holder check is the
// second guard.
const IndexLockAge = 60 * time.Second

// IsIndexLockError reports whether err is git refusing to create
// .git/index.lock because the file already exists.
func IsIndexLockError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "index.lock") && strings.Contains(message, "File exists")
}

// IsPushRejectedError reports whether err is git refusing a push because the
// remote branch moved since the last fetch — a non-fast-forward, a "fetch
// first" rejection or a ref-lock race with a concurrent writer.
func IsPushRejectedError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	if !strings.Contains(message, "failed to push some refs") {
		return false
	}
	return strings.Contains(message, "fetch first") ||
		strings.Contains(message, "non-fast-forward") ||
		strings.Contains(message, "cannot lock ref")
}

// renameFile is os.Rename, swapped in tests to simulate a lock vanishing
// between the stat check and the rename.
var renameFile = os.Rename

// ClearStaleIndexLock removes .git/index.lock when it is stale: older than
// maxAge and not held open by any process (indexLockHeld reports none). A maxAge
// of zero skips the age check and still requires no holder. It reports whether
// a lock was removed.
//
// Removal renames the lock aside before unlinking it: a plain unlink can fail
// with EPERM where a rename succeeds (observed on a vault lock 2026-12-14), and
// the rename already frees the path git needs. A leftover .stale file is
// harmless and is overwritten by the next clear. If the lock disappears before
// the rename (another process cleared it concurrently), the path git needs is
// already free and the call reports the lock as cleared.
func ClearStaleIndexLock(ctx context.Context, repo string, now time.Time, maxAge time.Duration) (bool, error) {
	lockPath := filepath.Join(repo, ".git", "index.lock")
	info, err := os.Stat(lockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, errors.Wrapf(ctx, err, "stat index lock %s", lockPath)
	}
	if maxAge > 0 && now.Sub(info.ModTime()) < maxAge {
		return false, nil
	}
	held, err := indexLockHeld(ctx, lockPath)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "check index lock holder %s", lockPath)
	}
	if held {
		return false, nil
	}
	stalePath := lockPath + ".stale"
	if err := renameFile(lockPath, stalePath); err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, errors.Wrapf(ctx, err, "rename stale index lock %s", lockPath)
	}
	_ = os.Remove(stalePath)
	return true, nil
}

// IndexLockPresent reports whether .git/index.lock exists.
func IndexLockPresent(repo string) bool {
	_, err := os.Stat(filepath.Join(repo, ".git", "index.lock"))
	return err == nil
}

// indexLockHeld reports whether any process holds lockPath open. On Linux it
// scans /proc/<pid>/fd instead of calling lsof: busybox's lsof (alpine) ignores
// -t and the path and lists every open file, so any stale lock would read as
// held. Elsewhere it uses lsof -t, which prints the holding pids and exits 1
// when no process has the file open.
func indexLockHeld(ctx context.Context, lockPath string) (bool, error) {
	if runtime.GOOS == "linux" {
		return procHoldsLock(ctx, lockPath)
	}
	out, err := exec.CommandContext(ctx, "lsof", "-t", lockPath).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if stderrors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, errors.Wrapf(ctx, err, "lsof %s", lockPath)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// procRoot is the process filesystem, swapped in tests to simulate its absence.
var procRoot = "/proc"

// procHoldsLock reports whether any process has lockPath open by comparing the
// files behind /proc/<pid>/fd with the lock itself, so the path a holder used
// does not matter. Processes whose fd directory is unreadable (another uid) are
// skipped. An unreadable /proc is an error, not "no holder": the caller then
// keeps the lock.
func procHoldsLock(ctx context.Context, lockPath string) (bool, error) {
	lock, err := os.Stat(lockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, errors.Wrapf(ctx, err, "stat index lock %s", lockPath)
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "read %s", procRoot)
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return false, errors.Wrapf(ctx, ctx.Err(), "scan /proc")
		}
		if !entry.IsDir() || !isPID(entry.Name()) {
			continue
		}
		fdDir := filepath.Join(procRoot, entry.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			open, err := os.Stat(filepath.Join(fdDir, fd.Name()))
			if err == nil && os.SameFile(lock, open) {
				return true, nil
			}
		}
	}
	return false, nil
}

// isPID reports whether name is a decimal process id directory name.
func isPID(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// gitWaitDelay bounds how long runGit waits on the stdout/stderr pipes after
// the git process has exited or its context is cancelled. A git hook can
// inherit those pipes and outlive git, which would otherwise keep
// CombinedOutput blocked past the cancellation.
const gitWaitDelay = 200 * time.Millisecond

func runGit(ctx context.Context, repo string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repo
	cmd.WaitDelay = gitWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), errors.Wrapf(ctx, err, "git %s: %s", strings.Join(args, " "), string(out))
	}
	return string(out), nil
}
