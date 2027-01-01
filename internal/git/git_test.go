package git

import (
	"context"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	root   string
	remote string
	clone  string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	f := fixture{
		root:   root,
		remote: filepath.Join(root, "remote.git"),
		clone:  filepath.Join(root, "clone"),
	}
	gitCmd(t, root, "init", "--bare", f.remote)
	gitCmd(t, f.remote, "symbolic-ref", "HEAD", "refs/heads/master")
	gitCmd(t, root, "clone", f.remote, f.clone)
	configure(t, f.clone)
	writeFile(t, f.clone, "note.md", "hello\n")
	writeFile(t, f.clone, ".gitignore", "/.git-ai-sync.lock\n")
	gitCmd(t, f.clone, "add", ".")
	gitCmd(t, f.clone, "commit", "-m", "init")
	gitCmd(t, f.clone, "push", "-u", "origin", "master")
	return f
}

func (f fixture) addRemoteCommit(t *testing.T, name, content string) string {
	t.Helper()
	other := filepath.Join(f.root, "other-"+strings.ReplaceAll(name, "/", "-"))
	gitCmd(t, f.root, "clone", f.remote, other)
	configure(t, other)
	writeFile(t, other, name, content)
	gitCmd(t, other, "add", ".")
	gitCmd(t, other, "commit", "-m", "remote: "+name)
	gitCmd(t, other, "push", "origin", "master")
	return gitCmd(t, f.remote, "rev-parse", "master")
}

func configure(t *testing.T, dir string) {
	t.Helper()
	gitCmd(t, dir, "config", "user.email", "test@example.com")
	gitCmd(t, dir, "config", "user.name", "Test User")
	gitCmd(t, dir, "config", "commit.gpgsign", "false")
	// Pin core.hooksPath to this repository's own hooks directory so a global
	// core.hooksPath on the developer's machine cannot redirect git away from
	// the hooks these tests write. --absolute-git-dir yields <clone>/.git for a
	// clone and <bare> for a bare repository.
	hooksPath := filepath.Join(gitCmd(t, dir, "rev-parse", "--absolute-git-dir"), "hooks")
	gitCmd(t, dir, "config", "--local", "core.hooksPath", hooksPath)
	// Pin core.quotePath so a non-ASCII path test cannot pass only because a
	// global false disabled quoting; StagedFiles must unquote via -z regardless.
	gitCmd(t, dir, "config", "--local", "core.quotePath", "true")
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func isAncestor(t *testing.T, dir, ancestor, descendant string) bool {
	t.Helper()
	cmd := exec.Command("git", "merge-base", "--is-ancestor", ancestor, descendant)
	cmd.Dir = dir
	return cmd.Run() == nil
}

func TestFindRepo(t *testing.T) {
	f := newFixture(t)
	sub := filepath.Join(f.clone, "nested", "dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	got, err := FindRepo(context.Background(), sub)
	if err != nil {
		t.Fatalf("FindRepo: %v", err)
	}
	if got != f.clone {
		t.Errorf("FindRepo = %q, want %q", got, f.clone)
	}

	if _, err := FindRepo(context.Background(), t.TempDir()); err == nil {
		t.Error("FindRepo on a non-repository succeeded, want error")
	}
}

func TestHasChangesAndCommit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	dirty, err := HasChanges(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasChanges: %v", err)
	}
	if dirty {
		t.Error("fresh clone reports changes")
	}

	writeFile(t, f.clone, "note.md", "hello\nedited\n")
	dirty, err = HasChanges(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasChanges: %v", err)
	}
	if !dirty {
		t.Error("edited clone reports no changes")
	}

	if err := StageAll(ctx, f.clone); err != nil {
		t.Fatalf("StageAll: %v", err)
	}
	if err := Commit(ctx, f.clone, "auto: test message"); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if got := gitCmd(t, f.clone, "log", "-1", "--format=%s"); got != "auto: test message" {
		t.Errorf("commit subject = %q, want auto: test message", got)
	}

	dirty, err = HasChanges(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasChanges: %v", err)
	}
	if dirty {
		t.Error("committed clone still reports changes")
	}
}

func TestPullBringsRemoteCommit(t *testing.T) {
	for _, strategy := range []Strategy{StrategyMerge, StrategyRebase} {
		t.Run(string(strategy), func(t *testing.T) {
			f := newFixture(t)
			sha := f.addRemoteCommit(t, "remote.txt", "remote\n")

			if err := Pull(context.Background(), f.clone, strategy); err != nil {
				t.Fatalf("Pull: %v", err)
			}
			if !isAncestor(t, f.clone, sha, "HEAD") {
				t.Errorf("remote commit %s is not an ancestor of HEAD", sha)
			}
		})
	}
}

func TestPullConflictWrapsErrConflict(t *testing.T) {
	for _, strategy := range []Strategy{StrategyMerge, StrategyRebase} {
		t.Run(string(strategy), func(t *testing.T) {
			f := newFixture(t)
			writeFile(t, f.clone, "note.md", "local\n")
			gitCmd(t, f.clone, "add", "note.md")
			gitCmd(t, f.clone, "commit", "-m", "local edit")

			other := filepath.Join(f.root, "other-"+string(strategy))
			gitCmd(t, f.root, "clone", f.remote, other)
			configure(t, other)
			writeFile(t, other, "note.md", "remote\n")
			gitCmd(t, other, "add", "note.md")
			gitCmd(t, other, "commit", "-m", "remote edit")
			gitCmd(t, other, "push", "origin", "master")

			err := Pull(context.Background(), f.clone, strategy)
			if err == nil {
				t.Fatal("Pull succeeded, want conflict")
			}
			if !stderrors.Is(err, ErrConflict) {
				t.Errorf("error does not wrap ErrConflict: %v", err)
			}
		})
	}
}

func TestPushLandsCommit(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.clone, "note.md", "hello\npushed\n")
	gitCmd(t, f.clone, "add", ".")
	gitCmd(t, f.clone, "commit", "-m", "auto: push me")

	if err := Push(context.Background(), f.clone); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if got, want := gitCmd(t, f.remote, "rev-parse", "master"), gitCmd(t, f.clone, "rev-parse", "HEAD"); got != want {
		t.Errorf("remote HEAD = %s, want %s", got, want)
	}
}

func TestIsAheadOfRemote(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	ahead, err := IsAheadOfRemote(ctx, f.clone)
	if err != nil {
		t.Fatalf("IsAheadOfRemote: %v", err)
	}
	if ahead {
		t.Error("fresh clone is ahead of remote")
	}

	writeFile(t, f.clone, "note.md", "hello\nahead\n")
	gitCmd(t, f.clone, "add", ".")
	gitCmd(t, f.clone, "commit", "-m", "auto: ahead")

	ahead, err = IsAheadOfRemote(ctx, f.clone)
	if err != nil {
		t.Fatalf("IsAheadOfRemote: %v", err)
	}
	if !ahead {
		t.Error("local commit is not reported ahead")
	}

	if err := Push(ctx, f.clone); err != nil {
		t.Fatalf("Push: %v", err)
	}
	ahead, err = IsAheadOfRemote(ctx, f.clone)
	if err != nil {
		t.Fatalf("IsAheadOfRemote: %v", err)
	}
	if ahead {
		t.Error("pushed clone still reports ahead")
	}

	plain := t.TempDir()
	gitCmd(t, plain, "init")
	configure(t, plain)
	writeFile(t, plain, "file.txt", "x")
	gitCmd(t, plain, "add", ".")
	gitCmd(t, plain, "commit", "-m", "init")
	ahead, err = IsAheadOfRemote(ctx, plain)
	if err != nil {
		t.Fatalf("IsAheadOfRemote without upstream: %v", err)
	}
	if ahead {
		t.Error("repository without upstream reports ahead")
	}
}

func TestGenerateCommitMessage(t *testing.T) {
	fixed := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if got, want := GenerateCommitMessage("auto", fixed), "auto: 2026-02-03T04:05:06Z"; got != want {
		t.Errorf("GenerateCommitMessage = %q, want %q", got, want)
	}
}

func TestIsInMerge(t *testing.T) {
	f := newFixture(t)
	if IsInMerge(f.clone) {
		t.Error("fresh clone reports a merge state")
	}
	if err := os.WriteFile(filepath.Join(f.clone, ".git", "MERGE_HEAD"), []byte("deadbeef\n"), 0o644); err != nil {
		t.Fatalf("write MERGE_HEAD: %v", err)
	}
	if !IsInMerge(f.clone) {
		t.Error("clone with MERGE_HEAD does not report a merge state")
	}
}

func TestIsInRebase(t *testing.T) {
	f := newFixture(t)
	if IsInRebase(f.clone) {
		t.Error("fresh clone reports a rebase state")
	}

	rebaseMerge := filepath.Join(f.clone, ".git", "rebase-merge")
	if err := os.Mkdir(rebaseMerge, 0o755); err != nil {
		t.Fatalf("create rebase-merge: %v", err)
	}
	if !IsInRebase(f.clone) {
		t.Error("clone with rebase-merge does not report a rebase state")
	}
	if err := os.Remove(rebaseMerge); err != nil {
		t.Fatalf("remove rebase-merge: %v", err)
	}

	if err := os.Mkdir(filepath.Join(f.clone, ".git", "rebase-apply"), 0o755); err != nil {
		t.Fatalf("create rebase-apply: %v", err)
	}
	if !IsInRebase(f.clone) {
		t.Error("clone with rebase-apply does not report a rebase state")
	}
}

func TestConflictedFiles(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.clone, "note.md", "local\n")
	gitCmd(t, f.clone, "add", "note.md")
	gitCmd(t, f.clone, "commit", "-m", "local edit")

	other := filepath.Join(f.root, "other-conflicted")
	gitCmd(t, f.root, "clone", f.remote, other)
	configure(t, other)
	writeFile(t, other, "note.md", "remote\n")
	gitCmd(t, other, "add", "note.md")
	gitCmd(t, other, "commit", "-m", "remote edit")
	gitCmd(t, other, "push", "origin", "master")

	if err := Pull(context.Background(), f.clone, StrategyMerge); err == nil {
		t.Fatal("Pull succeeded, want conflict")
	}

	files, err := ConflictedFiles(context.Background(), f.clone)
	if err != nil {
		t.Fatalf("ConflictedFiles: %v", err)
	}
	if len(files) != 1 || files[0] != "note.md" {
		t.Errorf("ConflictedFiles = %v, want [note.md]", files)
	}
}

func TestStageFile(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.clone, "new.txt", "x\n")

	if err := StageFile(context.Background(), f.clone, "new.txt"); err != nil {
		t.Fatalf("StageFile: %v", err)
	}
	if got := gitCmd(t, f.clone, "diff", "--cached", "--name-only"); !strings.Contains(got, "new.txt") {
		t.Errorf("staged files = %q, want new.txt", got)
	}
}

func TestStagedFiles(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.clone, "old.txt", "old\n")
	gitCmd(t, f.clone, "add", ".")
	gitCmd(t, f.clone, "commit", "-m", "add old")

	writeFile(t, f.clone, "added.txt", "a\n")
	writeFile(t, f.clone, "note.md", "hello\nedited\n")
	gitCmd(t, f.clone, "add", "added.txt", "note.md")
	gitCmd(t, f.clone, "mv", "old.txt", "renamed.txt")

	units, err := StagedFiles(context.Background(), f.clone)
	if err != nil {
		t.Fatalf("StagedFiles: %v", err)
	}
	if len(units) != 3 {
		t.Fatalf("StagedFiles = %v, want 3 units", units)
	}

	byPath := make(map[string][]string)
	for _, unit := range units {
		byPath[unit[0]] = unit
	}
	for _, name := range []string{"added.txt", "note.md"} {
		unit, ok := byPath[name]
		if !ok {
			t.Errorf("StagedFiles is missing %s: %v", name, units)
			continue
		}
		if len(unit) != 1 {
			t.Errorf("unit for %s = %v, want a single path", name, unit)
		}
	}

	rename, ok := byPath["old.txt"]
	if !ok {
		t.Fatalf("StagedFiles is missing the rename unit: %v", units)
	}
	if len(rename) != 2 || rename[0] != "old.txt" || rename[1] != "renamed.txt" {
		t.Errorf("rename unit = %v, want [old.txt renamed.txt]", rename)
	}
}

func TestStagedFilesNonASCIIPath(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.clone, "ärger.md", "x\n")
	gitCmd(t, f.clone, "add", "ärger.md")

	units, err := StagedFiles(context.Background(), f.clone)
	if err != nil {
		t.Fatalf("StagedFiles: %v", err)
	}
	if len(units) != 1 || len(units[0]) != 1 || units[0][0] != "ärger.md" {
		t.Fatalf("StagedFiles = %v, want [[ärger.md]]", units)
	}

	// CommitPaths is the only consumer that hands the path back to git; a
	// C-quoted literal would fail here as an unknown pathspec.
	if err := CommitPaths(context.Background(), f.clone, "auto: umlaut", units[0]); err != nil {
		t.Fatalf("CommitPaths: %v", err)
	}
	names := gitCmd(t, f.clone, "-c", "core.quotePath=false", "log", "-1", "--name-only", "--format=")
	if !strings.Contains(names, "ärger.md") {
		t.Errorf("commit does not contain ärger.md: %q", names)
	}
}

func TestHasUnmergedPaths(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	unmerged, err := HasUnmergedPaths(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasUnmergedPaths: %v", err)
	}
	if unmerged {
		t.Error("fresh clone reports unmerged paths")
	}

	writeFile(t, f.clone, "note.md", "local\n")
	gitCmd(t, f.clone, "add", "note.md")
	gitCmd(t, f.clone, "commit", "-m", "local edit")

	other := filepath.Join(f.root, "other-unmerged")
	gitCmd(t, f.root, "clone", f.remote, other)
	configure(t, other)
	writeFile(t, other, "note.md", "remote\n")
	gitCmd(t, other, "add", "note.md")
	gitCmd(t, other, "commit", "-m", "remote edit")
	gitCmd(t, other, "push", "origin", "master")

	cmd := exec.Command("git", "pull", "--no-rebase")
	cmd.Dir = f.clone
	_ = cmd.Run()

	unmerged, err = HasUnmergedPaths(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasUnmergedPaths: %v", err)
	}
	if !unmerged {
		t.Error("conflicted clone reports no unmerged paths")
	}
}

func TestHasAutostash(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	autostash, err := HasAutostash(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasAutostash: %v", err)
	}
	if autostash {
		t.Error("fresh clone reports an autostash")
	}

	// A plain stash has the subject "WIP on master: ...", so it must not match.
	writeFile(t, f.clone, "note.md", "hello\nstashed\n")
	gitCmd(t, f.clone, "stash")
	autostash, err = HasAutostash(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasAutostash after plain stash: %v", err)
	}
	if autostash {
		t.Error("a plain stash was reported as an autostash")
	}

	// git pull --autostash creates the entry with git stash create and stores it
	// with the subject "autostash"; a plain stash cannot produce that subject.
	writeFile(t, f.clone, "note.md", "hello\nautostashed\n")
	sha := gitCmd(t, f.clone, "stash", "create")
	if sha == "" {
		t.Fatal("git stash create returned no commit")
	}
	gitCmd(t, f.clone, "stash", "store", "-m", "autostash", sha)
	autostash, err = HasAutostash(ctx, f.clone)
	if err != nil {
		t.Fatalf("HasAutostash after autostash: %v", err)
	}
	if !autostash {
		t.Error("the stored autostash was not detected")
	}
}

func TestCommitPaths(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.clone, "a.txt", "a\n")
	writeFile(t, f.clone, "b.txt", "b\n")
	gitCmd(t, f.clone, "add", "a.txt", "b.txt")

	if err := CommitPaths(context.Background(), f.clone, "auto: only a", []string{"a.txt"}); err != nil {
		t.Fatalf("CommitPaths: %v", err)
	}
	names := gitCmd(t, f.clone, "log", "-1", "--name-only", "--format=")
	if !strings.Contains(names, "a.txt") {
		t.Errorf("commit does not contain a.txt: %q", names)
	}
	if strings.Contains(names, "b.txt") {
		t.Errorf("commit unexpectedly contains b.txt: %q", names)
	}
	if got := gitCmd(t, f.clone, "status", "--porcelain"); !strings.Contains(got, "b.txt") {
		t.Errorf("b.txt is no longer staged: %q", got)
	}
}

func TestCommitPathsHookRefusal(t *testing.T) {
	f := newFixture(t)
	hooksDir := filepath.Join(gitCmd(t, f.clone, "rev-parse", "--absolute-git-dir"), "hooks")
	hook := filepath.Join(hooksDir, "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write pre-commit hook: %v", err)
	}
	writeFile(t, f.clone, "c.txt", "c\n")
	gitCmd(t, f.clone, "add", "c.txt")

	if err := CommitPaths(context.Background(), f.clone, "auto: c", []string{"c.txt"}); err == nil {
		t.Fatal("CommitPaths succeeded, want the hook refusal")
	}
	if got := gitCmd(t, f.clone, "status", "--porcelain"); !strings.Contains(got, "c.txt") {
		t.Errorf("refused path is no longer staged: %q", got)
	}
}

func TestClearStaleIndexLockRemovesStale(t *testing.T) {
	f := newFixture(t)
	lock := filepath.Join(f.clone, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatalf("write index.lock: %v", err)
	}
	now := time.Now()
	staleTime := now.Add(-2 * time.Minute)
	if err := os.Chtimes(lock, staleTime, staleTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	removed, err := ClearStaleIndexLock(context.Background(), f.clone, now, IndexLockAge)
	if err != nil {
		t.Fatalf("ClearStaleIndexLock: %v", err)
	}
	if !removed {
		t.Fatal("stale index.lock was not removed")
	}
	if _, statErr := os.Stat(lock); !os.IsNotExist(statErr) {
		t.Errorf("index.lock still exists: %v", statErr)
	}
}

func TestClearStaleIndexLockTreatsVanishedLockAsCleared(t *testing.T) {
	f := newFixture(t)
	lock := filepath.Join(f.clone, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatalf("write index.lock: %v", err)
	}
	now := time.Now()
	staleTime := now.Add(-2 * time.Minute)
	if err := os.Chtimes(lock, staleTime, staleTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	origRename := renameFile
	renameFile = func(oldpath, newpath string) error {
		if err := os.Remove(oldpath); err != nil {
			return err
		}
		return origRename(oldpath, newpath)
	}
	defer func() { renameFile = origRename }()

	removed, err := ClearStaleIndexLock(context.Background(), f.clone, now, IndexLockAge)
	if err != nil {
		t.Fatalf("ClearStaleIndexLock: %v", err)
	}
	if !removed {
		t.Error("vanished index.lock was not treated as cleared")
	}
}

func TestClearStaleIndexLockKeepsFresh(t *testing.T) {
	f := newFixture(t)
	lock := filepath.Join(f.clone, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatalf("write index.lock: %v", err)
	}

	removed, err := ClearStaleIndexLock(context.Background(), f.clone, time.Now(), IndexLockAge)
	if err != nil {
		t.Fatalf("ClearStaleIndexLock: %v", err)
	}
	if removed {
		t.Error("fresh index.lock was removed")
	}
	if _, statErr := os.Stat(lock); statErr != nil {
		t.Errorf("fresh index.lock missing: %v", statErr)
	}
}

func TestClearStaleIndexLockKeepsHeldLock(t *testing.T) {
	f := newFixture(t)
	lock := filepath.Join(f.clone, ".git", "index.lock")
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("open index.lock: %v", err)
	}
	defer func() { _ = file.Close() }()
	now := time.Now()
	staleTime := now.Add(-2 * time.Minute)
	if err := os.Chtimes(lock, staleTime, staleTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	removed, err := ClearStaleIndexLock(context.Background(), f.clone, now, IndexLockAge)
	if err != nil {
		t.Fatalf("ClearStaleIndexLock: %v", err)
	}
	if removed {
		t.Error("held index.lock was removed")
	}
	if _, statErr := os.Stat(lock); statErr != nil {
		t.Errorf("held index.lock missing: %v", statErr)
	}
}

func TestClearStaleIndexLockKeepsHeldLockThroughSymlink(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.clone, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	lock := filepath.Join(f.clone, ".git", "index.lock")
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("open index.lock: %v", err)
	}
	defer func() { _ = file.Close() }()
	now := time.Now()
	staleTime := now.Add(-2 * time.Minute)
	if err := os.Chtimes(lock, staleTime, staleTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	removed, err := ClearStaleIndexLock(context.Background(), link, now, IndexLockAge)
	if err != nil {
		t.Fatalf("ClearStaleIndexLock: %v", err)
	}
	if removed {
		t.Error("held index.lock was removed through a symlinked repo path")
	}
}

func TestProcHoldsLockFailsWithoutProc(t *testing.T) {
	original := procRoot
	defer func() { procRoot = original }()
	procRoot = filepath.Join(t.TempDir(), "missing")
	lock := filepath.Join(t.TempDir(), "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatalf("write index.lock: %v", err)
	}
	if _, err := procHoldsLock(context.Background(), lock); err == nil {
		t.Error("an unreadable process filesystem was reported as no holder")
	}
}

func TestIsIndexLockError(t *testing.T) {
	lockErr := stderrors.New("git add .: fatal: Unable to create '/vault/.git/index.lock': File exists.")
	if !IsIndexLockError(lockErr) {
		t.Error("index.lock error not recognised")
	}
	if IsIndexLockError(stderrors.New("git add .: fatal: something else")) {
		t.Error("unrelated error recognised as index.lock error")
	}
	if IsIndexLockError(nil) {
		t.Error("nil error recognised as index.lock error")
	}
}

func TestIsPushRejectedError(t *testing.T) {
	fetchFirst := stderrors.New("git push: To github.com:bborbe/obsidian-agent.git\n ! [rejected] main -> main (fetch first)\nerror: failed to push some refs to 'github.com:bborbe/obsidian-agent.git'")
	if !IsPushRejectedError(fetchFirst) {
		t.Error("fetch-first rejection not recognised")
	}
	lockRef := stderrors.New("git push: To github.com:bborbe/obsidian-agent.git\n ! [remote rejected] main -> main (cannot lock ref 'refs/heads/main': is at abc but expected def)\nerror: failed to push some refs to 'github.com:bborbe/obsidian-agent.git'")
	if !IsPushRejectedError(lockRef) {
		t.Error("cannot-lock-ref rejection not recognised")
	}
	nonFF := stderrors.New("git push: ! [rejected] main -> main (non-fast-forward)\nerror: failed to push some refs")
	if !IsPushRejectedError(nonFF) {
		t.Error("non-fast-forward rejection not recognised")
	}
	if IsPushRejectedError(stderrors.New("git push: fatal: Authentication failed")) {
		t.Error("auth failure recognised as push rejection")
	}
	if IsPushRejectedError(nil) {
		t.Error("nil error recognised as push rejection")
	}
}
