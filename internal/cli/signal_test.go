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

// runUntilSignal starts the binary with stdin left open, waits for it to reach
// its blocking state, confirms it is still running, sends sig and waits for
// exit. A process that already exited before the signal is a test failure.
func runUntilSignal(t *testing.T, sig syscall.Signal, env []string, args ...string) signalRun {
	t.Helper()
	cmd := exec.Command(cliBinary(t), args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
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

	time.Sleep(time.Second)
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
	if result.exitCode == 0 {
		t.Errorf("exit status = 0 after %s, want non-zero\nstdout: %s\nstderr: %s", sig, result.stdout, result.stderr)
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
// sleeps and holds the pipes git inherited. It returns the repo path and a
// cleanup func that kills the still-sleeping hook.
func setupRepoWithHangingHook(t *testing.T) (string, func()) {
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

	return dir, func() { killPidFile(pidFile) }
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
// sleeps, holding the pipes of the caller. It returns the bin directory and a
// cleanup func.
func stubSleepingLaunchctl(t *testing.T) (string, func()) {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "launchctl.pid")
	script := "#!/bin/sh\necho $$ > \"" + pidFile + "\"\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatalf("write launchctl stub: %v", err)
	}
	return dir, func() { killPidFile(pidFile) }
}

func TestSyncStopsOnSignalWhenHookHoldsPipes(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			repo, cleanup := setupRepoWithHangingHook(t)
			defer cleanup()
			env := signalEnv(map[string]string{
				"HOME":                      t.TempDir(),
				"GIT_AI_SYNC_INTERVAL":      "",
				"GIT_AI_SYNC_MAX_WAIT":      "",
				"GIT_AI_SYNC_COMMIT_PREFIX": "",
				"GIT_AI_SYNC_STRATEGY":      "",
				"LOG_LEVEL":                 "",
			})
			result := runUntilSignal(t, sig, env, "sync", repo)
			requireNonZeroWithin(t, result, sig)
		})
	}
}

func TestInstallStopsOnSignalWaitingOnLaunchctl(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			home := t.TempDir()
			stubDir, cleanup := stubSleepingLaunchctl(t)
			defer cleanup()
			vault := t.TempDir()
			writeConfig(t, home, fmt.Sprintf("vaults:\n  - %s\n", vault))
			env := signalEnv(map[string]string{
				"HOME": home,
				"PATH": stubDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			})
			result := runUntilSignal(t, sig, env, "install")
			requireNonZeroWithin(t, result, sig)
		})
	}
}

func TestUninstallStopsOnSignalWaitingOnLaunchctl(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			home := t.TempDir()
			stubDir, cleanup := stubSleepingLaunchctl(t)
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
			result := runUntilSignal(t, sig, env, "uninstall")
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
				result := runUntilSignal(t, sig, env, "watch", repo)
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
				result := runUntilSignal(t, sig, env, "supervise", "--config", configPath)
				requireZeroWithin(t, result, sig)
			})
		})
	}
}
