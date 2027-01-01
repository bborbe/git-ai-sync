# Changelog

All notable changes to this project will be documented in this file.

Please choose versions by [Semantic Versioning](http://semver.org/).

* MAJOR version when you make incompatible API changes,
* MINOR version when you add functionality in a backwards-compatible manner, and
* PATCH version when you make backwards-compatible bug fixes.

## Unreleased

- chore: update github.com/bborbe/errors to v1.7.5

## v0.21.9

- fix: detect the holder of `.git/index.lock` through `/proc` on Linux instead of `lsof` — busybox's `lsof` (alpine) ignores the path and lists every open file, so a stale lock was never cleared there

## v0.21.8

- docs: rewrite the systemd guide for one `supervise` service with the Go binary, and drop commands that no longer exist (`doctor`, `setup-launchd`, `remove-launchd`) from the README

## v0.21.7

- fix: when `git push` is rejected because the remote branch moved (fetch first, non-fast-forward, cannot lock ref), pull the remote branch again with the configured strategy (and the autostash pull variant on blocked paths) and retry the push up to 3 times, logging a WARN instead of an ERROR

## v0.21.6

- fix: retry a sync cycle up to 3 times after an index.lock error, waiting for the lock each time, so a fresh lock created by a concurrent writer during the first retry no longer fails with an ERROR

## v0.21.5

- fix: wait up to 30 s (10 × 3 s polls) for a live `.git/index.lock` held by a concurrent writer to be released and retry once, logging a WARN instead of an ERROR
- docs: name the new vaults folder in README, docs and tests

## v0.21.4

- fix: stop `git-ai-sync sync` waiting on the pipes a hook inherited when a signal cancels it (`exec.Cmd.WaitDelay`), and exit non-zero when SIGINT or SIGTERM cancels `sync`, `install` or `uninstall` (`watch` and `supervise` still exit 0)

## v0.21.3

- fix: treat a stale `.git/index.lock` that vanishes between the stat check and the rename as already cleared, instead of failing with `rename … no such file or directory` and logging an index.lock error

## v0.21.2

- fix: clear a stale `.git/index.lock` on the merge-conflict path too — before `Run` returns the conflict error and before `ResolveConflicts` stages files — and retry once after an index.lock error

## v0.21.1

- fix: clear a stale `.git/index.lock` before each sync cycle, and retry once after an index.lock error, when no process holds the lock — a killed git process can no longer wedge a vault's sync

## v0.21.0

## v0.20.4

- chore: update Go to 1.27.5 and github.com/bborbe/errors to v1.7.2

## v0.20.3

- fix: emit the Homebrew cask quarantine strip as `install_steps` using the `{{staged_path}}` token, so `brew install --cask git-ai-sync` stops printing the `postflight` deprecation warning

## v0.20.2

- chore: replace the fsnotify change tracker with a git status --porcelain poller, bounding file-descriptor use

## v0.20.1

- chore: update Go to 1.27.4 and github.com/bborbe/errors to v1.7.0, go.yaml.in/yaml/v3 to v3.0.6

## v0.20.0

- feat: add a `check-task-link` gate that fails a PR whose body carries no `Task: <task_identifier>` line

## v0.19.5

- fix: name the recovery that matches the actual unmerged state, and describe blocked paths honestly when the attempt budget runs out
- fix: bisect every staged unit under an attempt budget instead of sampling three, so a refused unit at a sampled position can no longer leave a committable file behind
- fix: commit the files the pre-commit hook accepts when one staged path is refused, leaving the refused path staged and named, so a single bad file no longer stalls a whole vault
- fix: parse staged paths with git diff --cached --name-status -z so non-ASCII names commit, and stop on an autostash pop conflict instead of committing conflict markers

## v0.19.4

- fix: resolve a merge conflict inside the watch loop instead of stopping, so one conflicted vault no longer halts syncing while every other vault stays healthy

## v0.19.3

- fix: restore the Homebrew cask's quarantine strip so `brew install --cask git-ai-sync` yields a binary that runs — without it macOS records an execution verdict against the Caskroom path and the installed binary hangs in `_dyld_start`

## v0.19.2

- fix: drop the Homebrew cask postflight hook, so `brew install --cask git-ai-sync` stops failing with `undefined local variable or method 'staged_path'` — the install-steps DSL has no `staged_path`, and the quarantine strip was cosmetic

## v0.19.1

- fix: emit a Ruby `system_command` in the generated Homebrew cask's postflight hook, so `brew install --cask git-ai-sync` stops failing with `unknown regexp option - b`

## v0.19.0

- feat: publish darwin/linux Go binary archives via GoReleaser and retire the Python install/test/format/lint targets, so the CLI installs from a release asset instead of a local build

## v0.18.3

- fix: record the launch path of the `git-ai-sync` binary in the launchd plist instead of the symlink target it resolves to, so a package-manager upgrade that replaces the link's target leaves the agent startable instead of naming a deleted directory

## v0.18.2

- fix: make `git-ai-sync install` wait for the booted-out launchd job to disappear and retry a raced bootstrap once, so reinstalling against a loaded agent converges instead of exiting 1 and leaving it stopped; `status` prints `never` when no metrics push is recorded

## v0.18.1

- fix: raise the rendered launchd `NumberOfFiles` limits to 65536 soft / 245760 hard, so the twelve-vault supervisor can watch 64,945 files instead of failing every loop with `too many open files`

## v0.18.0

- feat: push per-vault metrics heartbeats with `POST`, serialise state-file updates through one collector, and post one attention card per stalled vault at the configured threshold, closing it on recovery with a 5 s bound on both calls
- feat: add `internal/launchd` plus `git-ai-sync install`, `uninstall` and `status`, a baseline-compliant single launchd agent for the supervisor, bootout-then-bootstrap loading, an idempotent plist, and a `docs/launchd-service.md` rewrite for the Go path
- test: prove an install plus two supervisor cycles leave the pushgateway password only in the `0600` config file, absent from the plist, the state file, the captured log, and every file under `$HOME/Library` and `$HOME/.local/state`, while the pushgateway still receives the Basic credential
- feat: add `internal/config`'s YAML config-file loader with `flags > file > environment > defaults` precedence, `$HOME`-derived default config and state paths, unknown-key and malformed-value rejection, and a `0600` permission check
- feat: add `internal/supervise` and `git-ai-sync supervise --config`, one goroutine per configured vault over the existing watch loop, with shared shutdown, panic and return recovery, per-vault isolation, and a `push path=… sha=…` line naming the pushed commit

## v0.17.0

- feat: add `internal/conflict`, a fail-closed Claude CLI conflict resolver (JSON envelope with `is_error` / empty / authentication checks, markdown frontmatter guard, code-fence stripping, atomic single-file write and staging) plus the exported `internal/git` conflict helpers it needs
- feat: add `git-ai-sync resolve [repo-path]`, which resolves every conflicted file through the Claude CLI, continues the merge or rebase, and pushes under the same instance lock as `sync`

## v0.16.1

- test: Pin `core.hooksPath` to each repository's own absolute hooks directory in the `internal/sync` fixture, so `TestCommitRefusalStillPulls` and `TestPushRejectedKeepsLocalCommit` no longer depend on the developer's global git config

## v0.16.0

- feat: add a Go `git-ai-sync` binary with `sync` and `watch` subcommands, config, logging, git operations, the decaying quiet-window gate, a filesystem change tracker, and an instance lock, wired into the same poll / debounce / maximum-wait loop as the existing tool
- test: Pin the quiet-window decay (30 s → 15 s → 7.5 s → 3.75 s plus the k = 0..10 halving property), the 300 s maximum-wait boundary, the success reset and the failure no-op, and the "at least" window boundary with an injected clock; cover the change tracker's ignore set (directories, `.git/`, `*~`, `.swp`, `.tmp`, dot-prefixed names) and its ordinary-file reset deterministically
- feat: add the Go git operations (`FindRepo`, `HasChanges`, `StageAll`, `Commit`, `Pull` with merge or rebase, `Push`, `IsAheadOfRemote`, `GenerateCommitMessage`) and the stage → commit → pull → push sync cycle, including the watch-mode clean-worktree pull and the one-shot `sync` "no changes" short circuit, tested against local scratch repositories
- chore: add the `test-go` and `precommit-go` Makefile targets for the Go module and correct the stale "always rebase, never merge" strategy note in `CLAUDE.md`
- feat: add `internal/lock`, an exclusive non-blocking `flock` on `<repo>/.git-ai-sync.lock` that is created or corrected to mode 0600 on every acquisition, records the holder's PID, refuses a second instance with an `ErrLocked` error naming the holder, and leaves no stale lock after a crash; tests cover acquisition, contention, release, a stale file and mode correction

## v0.15.1

- chore: restate the do-not-merge contract in the gate workflow

## v0.15.0

- fix: keep the rootless BuildKit build container startable. `allowPrivilegeEscalation: false` and `capabilities.drop: ["ALL"]` on that container stop `rootlesskit` from installing its uid/gid map (`newuidmap: operation not permitted`), so every cluster build died at startup; both are removed and the reason is recorded in `hack/build-job.yaml`. Also hardened the clone path: the token is scoped to its origin host, deleted on the error path as well as the success path, and refused over a non-https URL; `REF` can no longer be read as a git option; and `__CONTEXT__` is listed in the template's token table
- feat: add `build` / `upload` / `clean` / `buca` targets — the repo shipped a `Dockerfile` but no way to build it from `make`. `make build` builds locally; `make build BUILD_TARGET=<cluster> REF=<sha> VERSION=<tag>` runs the build as a Kubernetes Job via `hack/build-cluster.sh`, vendored with `hack/cluster-alias.sh` and `hack/build-job.yaml` from `bborbe/agent-task-executor`
- fix: pin the CI `python-version` to 3.14 instead of `3.x`. `3.x` began resolving to 3.15, where `librt` (a dev transitive via mypy) has no wheel and fails to compile from source, breaking `make test` on every PR. The project declares `requires-python >=3.14`

## v0.14.0

- feat: Bound the watch debounce — halve the required quiet window on every consecutive skipped cycle and force a sync once `GIT_AI_SYNC_MAX_WAIT` (default 300 s) has elapsed since the last success, so a vault written continuously still commits and pulls within `max_wait + interval`

## v0.13.1

- fix: Refuse a conflict resolution whose Claude call errored or failed to authenticate, or that would drop a markdown file's frontmatter, so a failed resolution can no longer overwrite the conflicted file and get committed as resolved

## v0.13.0

- feat: Post one operator attention card when a vault's watch loop has failed a configurable number of consecutive cycles, and close it on the next success — a best-effort side channel that never breaks a sync cycle
- feat: Add `GIT_AI_SYNC_STALL_THRESHOLD`, `GIT_AI_SYNC_ATTENTION_SCRIPT`, and `ATTENTION_STORE_URL` settings and pass them through `setup-launchd` to the installed agent, so a launchd-managed vault can configure the consecutive-failure alert
- feat: Count consecutive failed watch cycles and post one operator attention card at the threshold, closing it automatically on the next success — a single isolated failure stays silent, a debounce skip is neutral, and a cycle that exits the process is not counted
- docs: Document the stall-alert settings in `README.md`, extend the launchd plist environment list, and add `docs/attention-store.md` describing the attention-store protocol the alert depends on
- fix: Treat a failing push in the watch loop's ahead-of-remote branch as a cycle failure instead of an unhandled error that ends the process and zeroes the consecutive-failure counter before it can reach the threshold

## v0.12.2

- fix: Classify a pre-commit-hook refusal over a staged path that is not safe on Windows — add `UnsafePathRefusalError`, `is_unsafe_path_refusal()`, `get_blocked_paths()`, and `sanitize_path()` so the offending paths can be renamed to Windows-safe names (recovery wiring lands in a later prompt)
- fix: Auto-recover when the pre-commit hook refuses a commit over a path that is not safe on Windows — rename each offending path to a Windows-safe name, re-stage, and retry up to 3 attempts; on exhaustion unstage the offending paths and raise with every still-offending path named
- fix: Never skip the pull when a commit is refused — in watch and sync, a commit failure (unsafe path or conflict marker) no longer suppresses the pull, so the local checkout can no longer silently fall behind `origin`; sync pulls then exits non-zero only when the refusal was unrecoverable, and watch continues to the next interval
- test: Lock the conflict-marker recovery path against the unsafe-path recovery — `test_commit_with_marker_recovery_marker_path_unchanged` drives a marker refusal through `commit_with_marker_recovery` and asserts the AI resolver runs while `_recover_unsafe_paths` and `get_blocked_paths` are never touched, proving the two refusal classes stay disjoint

## v0.12.1

- docs: Remove the dark-factory approval gate from this repo's `CLAUDE.md`. It contradicted the global `execution-phase-no-reask` carve-out and would have stopped every spec and prompt approval.

## v0.12.0

- feat: Ship a `Dockerfile` so `git-ai-sync` runs as a container — a `node:22-slim` base that already carries the Claude Code CLI the conflict resolver drives, with the Python 3.14 tool installed through `uv` into fixed prefixes outside `HOME` so a pod whose `HOME` is an emptyDir still starts with no download. `entrypoint.sh` runs `watch` and, because `watch` exits(1) on a merge conflict instead of resolving it, runs `resolve` and resumes; it also keeps `.git-ai-sync.lock` out of the repository's history via `.git/info/exclude`, since the lock is written to the repo root and `stage_all` is `git add .`

## v0.11.2

- fix: `remove-launchd` bootouts the agent with the single service-target form `launchctl bootout gui/<uid>/com.github.bborbe.git-ai-sync-<label>` instead of the separate-domain two-arg form (`bootout gui/<uid> <label>`), which real launchd rejects with `Boot-out failed: 5: Input/output error` and left the agent running after a successful-looking remove

## v0.11.1

- fix: `setup-launchd`/`remove-launchd` address launchd services by their full label (`com.github.bborbe.git-ai-sync-<label>`) in the already-loaded print probe, kickstart, bootout, and the printed manual fallback commands — the short label form fails on real launchd (`Could not find service`), which made fresh setup exit 1 and the cask postflight's registration fail silently

## v0.11.0

- feat: Add idempotent `git-ai-sync setup-launchd <vault-dir>` and `git-ai-sync remove-launchd <vault-dir>` subcommands that generate and tear down per-vault launchd agents reproducing the frozen live-plist shape (label derived from the last path component, pushgateway env vars passed through only when set, byte-identical re-runs, tolerant of already-loaded jobs)
- test: Add end-to-end tests for `setup-launchd`/`remove-launchd` — a scripted fake `launchctl` shimmed onto PATH and a scratch HOME drive the real CLI through plist write, bootstrap/print/kickstart/bootout argv, idempotence, already-loaded tolerance, and hard-failure exit codes
- feat: Add a tag-triggered release-wheel workflow that builds the wheel with `uv build --wheel` (full git history for hatch-vcs version derivation) and attaches `git_ai_sync-<ver>-py3-none-any.whl` to the GitHub release, creating the release object when the tag alone exists and refreshing the asset with `--clobber` on a re-run
- docs: Document the `setup-launchd` / `remove-launchd` subcommands and the plist shape they produce in docs/launchd-service.md, replacing the hand-written plist ritual, and point README's background section at the new flow

## v0.10.1

- fix: git-ai-sync Claude conflict resolver skips the SDK's informational rate_limit_event stream message (and any unrecognized message type) instead of aborting resolution with a parse error, so conflict resolution completes and stages the file (claude-code-sdk 0.0.25 has no released fix)

## v0.10.0

- feat: Classify pre-commit-hook refusals in `git_operations` — add `MarkerRefusalError`, `is_marker_refusal()`, and `get_marker_flagged_files()` so commits refused over conflict-marker content are distinguishable from ordinary commit failures (recovery wiring lands in a later prompt)
- feat: Add marker-aware commit recovery to `conflict_resolver` — `resolve_marker_flagged_files()` resolves and re-stages files flagged by the pre-commit hook (stopping early on failure), and `commit_with_marker_recovery()` retries a refused commit with bounded recovery (max 3 attempts; non-marker failures propagate unchanged) so auto-sync recovers from marker refusals instead of wedging
- fix: Auto-recover when the global pre-commit hook refuses a commit over conflict-marker content — detect the refusal signature, resolve flagged files via the existing AI conflict resolver, re-stage, and retry the commit up to 3 attempts; on final failure sync and watch both exit non-zero with the still-flagged files and a `git-ai-sync resolve` pointer, so watch mode no longer loops silently forever on this failure

## v0.9.2

- fix: git-ai-sync pushes the last-success timestamp on every watch cycle that completes without error, including idle no-change cycles, so the sync-stall alert measures "last healthy cycle" (matching the /watch probe) instead of "last push" and does not false-fire on quiet-but-healthy vaults

## v0.9.1

- fix: git-ai-sync pushgateway metrics use POST instead of PUT so heartbeat and last-success timestamps coexist on the gateway (PUT replaced the whole group and erased last-success every cycle, which would have kept the sync-stall alert from ever firing)

## v0.9.0

- feat: `git-ai-sync watch` pushes per-vault heartbeat and last-success timestamps to the Prometheus pushgateway (env `GIT_AI_SYNC_PUSHGATEWAY_URL`/`_USERNAME`/`_PASSWORD`; disabled when unconfigured; failed pushes are logged and never break the sync loop) so a wedged vault is alertable via age-of-last-success while laptop-asleep periods stay silent
- feat: Log output can be written to a rotating file (`RotatingFileHandler`, 5 MB x 5 backups) via `GIT_AI_SYNC_LOG_FILE` so long-running watch services cannot grow logs unbounded

## v0.8.0

- feat: Add `--strategy {merge,rebase}` flag to `watch` and `sync` commands (env `GIT_AI_SYNC_STRATEGY`, default `merge`) so the pull strategy is configurable per-vault; merge default avoids the `git pull --rebase` wedge on redundant-commit detection in autocommit + multi-client vaults

## v0.7.0

- feat: Accept `ANTHROPIC_MODEL` env var on `Config.model` via `AliasChoices` so alt-provider routing (e.g. MiniMax) works without setting `GIT_AI_SYNC_MODEL` — avoids the recognized-Anthropic-model-name trap that would otherwise route to api.anthropic.com despite `ANTHROPIC_BASE_URL`
- feat: `doctor` now prints resolved Claude routing (model + base URL + auth-token presence) and asks the backend to self-identify, turning it into a live alt-provider round-trip test
- feat: `doctor` session test has a 30s timeout so invalid token / unreachable base URL fails fast instead of hanging
- chore: Switch to hatch-vcs for dynamic versioning from git tags
- chore: Mount uv cache for faster CI / local installs
- docs: Document local-checkout install (`uv tool install --force --reinstall .`) and MiniMax alt-provider workflow in README

## v0.6.0

- feat: Wire instance lock into cmd_watch, cmd_sync, and cmd_resolve so only one git-ai-sync instance can operate on a repository at a time; add .git-ai-sync.lock to .gitignore

## v0.5.0

- feat: Add instance_lock module with OS-level flock to prevent concurrent git-ai-sync processes

## v0.4.0

- feat: Push unpushed commits in watch mode when local branch is ahead of remote

## v0.3.4

- chore: verify all tests pass, linting succeeds, and project meets Definition of Done criteria

## v0.3.3

- Fix watch mode failing to pull when local changes exist (commit before pull)

## v0.3.2

### Added
- `doctor` command to verify Claude Code CLI setup and dependencies

## v0.3.1

- Remove unnecessary ANTHROPIC_API_KEY check (SDK uses Claude Code auth automatically)

## v0.3.0

- Add merge conflict support (both rebase and merge conflicts now handled)
- Add `is_in_merge()` function to detect merge state
- Add `is_in_conflict_state()` to check for any conflict type
- Add `continue_merge()` for merge continuation
- Update conflict resolver to dispatch to correct continuation method
- Add 8 new tests for merge state detection

## v0.2.7

- Add comprehensive test suites for config, file_watcher, conflict_resolver, and __main__ (55 new tests)
- Add sync dependency to make test target

## v0.2.6

- Catch specific ClaudeSDKError instead of bare Exception in conflict resolver
- Add How It Works, Prerequisites, and Troubleshooting sections to README
- Update model default in README configuration docs
- Link LICENSE file from README license section

## v0.2.5

- Fix bare except in conflict_resolver catching GitError as resolve failure
- Fix tracker thread leak on non-keyboard exit paths in watch mode
- Fix outdated "not implemented yet" message in pull_rebase error
- Update default Claude model to claude-sonnet-4-5-20250929
- Make continue_rebase sync (was needlessly async)
- Remove dead _last_event field from file watcher

## v0.2.4

- Extract subprocess calls from __main__.py and conflict_resolver into git_operations
- Add git_operations functions: get_head_commit, get_commit_count, get_commit_log, get_changed_files_short, stage_file, get_conflicted_files, continue_rebase
- Add comprehensive git_operations test suite (36 tests)
- Remove remaining emojis from conflict_resolver log messages

## v0.2.3

- Replace all print() with structured logging via logging module
- Extract logging_setup.py module following python-skeleton pattern
- Add AST-based test to prevent print() in production code
- Add logging configuration tests (5 tests)
- Remove emojis from log messages
- Remove duplicate print+logger pairs

## v0.2.2

- Enhance watch mode output with detailed status at each iteration
- Show pulled commits from remote with messages
- Show local file changes with git status
- Always pull from remote even when no local changes

## v0.2.1

- Update README with uvx usage examples from GitHub
- Add Features section explaining auto-sync and debounce-gating
- Add local development usage with --refresh flag

## v0.2.0

- Add full sync command implementation (stage, commit, pull --rebase, push)
- Add AI-powered conflict resolution using Claude SDK
- Add watch mode with filesystem monitoring and debounce-gating
- Add git operations module with all core git functions
- Add configuration management with environment variables
- Add watchdog dependency for filesystem watching
- Improve watch mode logging visibility

## v0.1.0

- Add minimal Python project structure with src/ layout
- Add CLI framework with argparse subcommands (watch, sync, resolve, status, config, version)
- Add pyproject.toml with setuptools build backend
- Add Makefile with sync, test, check, precommit targets
- Add basic test suite with pytest
- Add README, LICENSE (BSD-2-Clause), .gitignore

## v0.0.1

- Initial commit
