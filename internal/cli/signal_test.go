package cli

import (
	"bytes"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bborbe/git-ai-sync/internal/launchd"
)

var (
	buildOnce sync.Once
	builtBin  string
	buildErr  error
)

// cliBinary builds the git-ai-sync binary once per test run so the signal
// tests exercise the real process entry point (signal trap and exit status).
func cliBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "git-ai-sync-signal-bin-*")
		if err != nil {
			buildErr = err
			return
		}
		builtBin = filepath.Join(dir, "git-ai-sync")
		cmd := exec.Command("go", "build", "-o", builtBin, "github.com/bborbe/git-ai-sync/cmd/git-ai-sync")
		out, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("go build: %v\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatalf("build git-ai-sync binary: %v", buildErr)
	}
	return builtBin
}

type signalRun struct {
	exitCode int
	elapsed  time.Duration
	stdout   string
	stderr   string
}

// syncBuffer is a goroutine-safe output buffer the test can poll while the
// process is still running.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type proveBlocked func(t *testing.T, stdout, stderr *syncBuffer)

// waitForFile returns a proof that waits until the pid file a stub writes
// exists and is non-empty: the stub child is running, so the signal handler is
// installed and the process is blocked on it.
func waitForFile(path string) proveBlocked {
	return func(t *testing.T, _, _ *syncBuffer) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if info, err := os.Stat(path); err == nil && info.Size() > 0 {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("pid file %s did not appear within 15s", path)
	}
}

// waitForOutput returns a proof that waits until the process logs the given
// line: it started and installed its signal handler.
func waitForOutput(needle string) proveBlocked {
	return func(t *testing.T, _, stderr *syncBuffer) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(stderr.String(), needle) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("output did not contain %q within 15s; stderr: %s", needle, stderr.String())
	}
}

// runUntilSignal starts the binary with stdin left open, waits for proveBlocked
// to confirm it reached the blocked state (never a bare sleep: a signal sent
// before the handler is installed kills the process by default and reads as a
// false pass), sends sig and waits for exit.
func runUntilSignal(
	t *testing.T, sig syscall.Signal, env []string, prove proveBlocked, args ...string,
) signalRun {
	t.Helper()
	cmd := exec.Command(cliBinary(t), args...)
	cmd.Env = env
	stdout := &syncBuffer{}
	stderr := &syncBuffer{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	defer func() { _ = stdin.Close() }()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	prove(t, stdout, stderr)
	select {
	case err := <-done:
		t.Fatalf("process exited before signal (%v):\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	default:
	}

	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatalf("send %s: %v", sig, err)
	}
	start := time.Now()
	select {
	case err := <-done:
		elapsed := time.Since(start)
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if !stderrors.As(err, &exitErr) {
				t.Fatalf("wait: %v", err)
			}
			code = exitErr.ExitCode()
		}
		return signalRun{exitCode: code, elapsed: elapsed, stdout: stdout.String(), stderr: stderr.String()}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("process still running 5s after %s:\nstdout: %s\nstderr: %s", sig, stdout.String(), stderr.String())
		return signalRun{}
	}
}

// runSignalled retries when the process died from the default signal action
// (exit code -1, handler not installed yet) so that race can never pass and
// does not flake. reset runs before every attempt and clears the pid file the
// proof waits for, so a retry never reads the previous attempt's stale file.
func runSignalled(
	t *testing.T, sig syscall.Signal, env []string, reset func(), prove proveBlocked, args ...string,
) signalRun {
	t.Helper()
	var result signalRun
	for attempt := 0; attempt < 3; attempt++ {
		if reset != nil {
			reset()
		}
		result = runUntilSignal(t, sig, env, prove, args...)
		if result.exitCode != -1 {
			return result
		}
	}
	return result
}

// resetPidFile kills the stub recorded in the pid file and removes the file,
// so the next attempt's waitForFile sees only a freshly written pid.
func resetPidFile(pidFile string) func() {
	return func() {
		killPidFile(pidFile)
		_ = os.Remove(pidFile)
	}
}

func signalEnv(overrides map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := overrides[name]; ok {
			continue
		}
		env = append(env, kv)
	}
	for name, value := range overrides {
		env = append(env, name+"="+value)
	}
	return env
}

func requireNonZeroWithin(t *testing.T, result signalRun, sig syscall.Signal) {
	t.Helper()
	// Exit code -1 is a signal-killed process, not the fix's non-zero exit.
	if result.exitCode <= 0 {
		t.Errorf("exit status = %d after %s, want a positive exit code\nstdout: %s\nstderr: %s", result.exitCode, sig, result.stdout, result.stderr)
	}
	if result.elapsed >= time.Second {
		t.Errorf("exit took %v after %s, want under 1s", result.elapsed, sig)
	}
}

func requireZeroWithin(t *testing.T, result signalRun, sig syscall.Signal) {
	t.Helper()
	if result.exitCode != 0 {
		t.Errorf("exit status = %d after %s, want 0\nstdout: %s\nstderr: %s", result.exitCode, sig, result.stdout, result.stderr)
	}
	if result.elapsed >= time.Second {
		t.Errorf("exit took %v after %s, want under 1s", result.elapsed, sig)
	}
}

// setupRepoWithHangingHook creates a dirty repository whose pre-commit hook
// sleeps and holds the pipes git inherited. It returns the repo path, the hook
// pid file and a cleanup func that kills the still-sleeping hook.
func setupRepoWithHangingHook(t *testing.T) (string, string, func()) {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test User")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	writeRepoFile(t, dir, "note.md", "hello\n")
	writeRepoFile(t, dir, ".gitignore", "/.git-ai-sync.lock\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")

	pidFile := filepath.Join(t.TempDir(), "hook.pid")
	hookPath := filepath.Join(dir, ".git", "hooks", "pre-commit")
	hook := "#!/bin/sh\necho $$ > \"" + pidFile + "\"\nexec sleep 30\n"
	if err := os.WriteFile(hookPath, []byte(hook), 0o755); err != nil {
		t.Fatalf("write pre-commit hook: %v", err)
	}
	writeRepoFile(t, dir, "note.md", "changed\n")

	return dir, pidFile, func() { killPidFile(pidFile) }
}

// killPidFile kills the process whose pid the stub wrote, so a hanging stub
// does not outlive the test.
func killPidFile(pidFile string) {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// stubSleepingLaunchctl writes a launchctl stub that records its pid and
// sleeps, holding the pipes of the caller. It returns the bin directory, the
// stub pid file and a cleanup func.
func stubSleepingLaunchctl(t *testing.T) (string, string, func()) {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "launchctl.pid")
	script := "#!/bin/sh\necho $$ > \"" + pidFile + "\"\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatalf("write launchctl stub: %v", err)
	}
	return dir, pidFile, func() { killPidFile(pidFile) }
}

func TestSyncStopsOnSignalWhenHookHoldsPipes(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			repo, pidFile, cleanup := setupRepoWithHangingHook(t)
			defer cleanup()
			env := signalEnv(map[string]string{
				"HOME":                      t.TempDir(),
				"GIT_AI_SYNC_INTERVAL":      "",
				"GIT_AI_SYNC_MAX_WAIT":      "",
				"GIT_AI_SYNC_COMMIT_PREFIX": "",
				"GIT_AI_SYNC_STRATEGY":      "",
				"LOG_LEVEL":                 "",
			})
			result := runSignalled(t, sig, env, resetPidFile(pidFile), waitForFile(pidFile), "sync", repo)
			requireNonZeroWithin(t, result, sig)
		})
	}
}

func TestInstallStopsOnSignalWaitingOnLaunchctl(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			home := t.TempDir()
			stubDir, pidFile, cleanup := stubSleepingLaunchctl(t)
			defer cleanup()
			vault := t.TempDir()
			writeConfig(t, home, fmt.Sprintf("vaults:\n  - %s\n", vault))
			env := signalEnv(map[string]string{
				"HOME": home,
				"PATH": stubDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			})
			result := runSignalled(t, sig, env, resetPidFile(pidFile), waitForFile(pidFile), "install")
			requireNonZeroWithin(t, result, sig)
		})
	}
}

func TestUninstallStopsOnSignalWaitingOnLaunchctl(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			home := t.TempDir()
			stubDir, pidFile, cleanup := stubSleepingLaunchctl(t)
			defer cleanup()
			vault := t.TempDir()
			writeConfig(t, home, fmt.Sprintf("vaults:\n  - %s\n", vault))
			plistPath := launchd.PlistPath(home)
			if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
				t.Fatalf("create launch agent directory: %v", err)
			}
			if err := os.WriteFile(plistPath, []byte("<plist/>"), 0o644); err != nil {
				t.Fatalf("write plist: %v", err)
			}
			env := signalEnv(map[string]string{
				"HOME": home,
				"PATH": stubDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			})
			result := runSignalled(t, sig, env, resetPidFile(pidFile), waitForFile(pidFile), "uninstall")
			requireNonZeroWithin(t, result, sig)
		})
	}
}

func TestDaemonCommandsExitZeroOnSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Run("watch", func(t *testing.T) {
				repo := t.TempDir()
				runGit(t, repo, "init")
				env := signalEnv(map[string]string{
					"HOME":                 t.TempDir(),
					"GIT_AI_SYNC_INTERVAL": "30",
				})
				result := runSignalled(t, sig, env, nil, waitForOutput("Starting watch mode"), "watch", repo)
				requireZeroWithin(t, result, sig)
			})
			t.Run("supervise", func(t *testing.T) {
				home := t.TempDir()
				vault := t.TempDir()
				runGit(t, vault, "init")
				configPath := writeConfig(t, home, fmt.Sprintf("vaults:\n  - %s\n", vault))
				env := signalEnv(map[string]string{
					"HOME": home,
				})
				result := runSignalled(t, sig, env, nil, waitForOutput("supervise started"), "supervise", "--config", configPath)
				requireZeroWithin(t, result, sig)
			})
		})
	}
}
