# Run the git-ai-sync supervisor as a Linux systemd user service

One systemd user service runs `git-ai-sync supervise` for every configured vault: one unit, one config file, one log.

## 1. Install the binary

With [Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux):

```bash
brew install --cask bborbe/tap/git-ai-sync
```

The binary is then `/home/linuxbrew/.linuxbrew/bin/git-ai-sync`; use that path in `ExecStart` below.

Without Homebrew, download the latest release archive, verify its checksum and install the binary to `~/.local/bin`:

```bash
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
archive="git-ai-sync_linux_${arch}.tar.gz"
url=https://github.com/bborbe/git-ai-sync/releases/latest/download
cd "$(mktemp -d)"
curl -fsSLO "$url/$archive"
curl -fsSLO "$url/checksums.txt"
grep " $archive\$" checksums.txt | sha256sum -c - &&
  tar -xzf "$archive" git-ai-sync &&
  install -D -m 755 git-ai-sync ~/.local/bin/git-ai-sync
~/.local/bin/git-ai-sync --version
```

## 2. Prepare the vaults

Clone each vault with an SSH remote, so the service can push without a prompt:

```bash
git clone git@github.com:<owner>/<vault>.git ~/vaults/<vault>
```

Add `/.git-ai-sync.lock` to each vault's `.gitignore`. The file holds the process id of the running watcher; if it is tracked, every machine commits its own.

## 3. Write the config

```bash
mkdir -p ~/.config/git-ai-sync ~/.config/systemd/user ~/.local/state/git-ai-sync
```

Create `~/.config/git-ai-sync/config.yaml` with mode `0600`. Vault paths must be absolute:

```yaml
vaults:
  - /home/me/vaults/<vault>
interval: 30
max_wait: 300
strategy: merge
commit_prefix: auto
log_level: INFO
state_file: /home/me/.local/state/git-ai-sync/status.json
```

```bash
chmod 0600 ~/.config/git-ai-sync/config.yaml
```

If the same vault is synced on another machine that pushes metrics, leave the `pushgateway` block out here. The metrics are labelled by vault only, so two machines overwrite each other and can hide a stall.

## 4. Create and start the service

Create `~/.config/systemd/user/git-ai-sync.service`:

```ini
[Unit]
Description=git-ai-sync

[Service]
Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=%h/.local/bin/git-ai-sync supervise --config %h/.config/git-ai-sync/config.yaml
Restart=always
RestartSec=10

[Install]
WantedBy=default.target
```

`PATH` must contain the `claude` CLI, which resolves conflicts. To send it to another provider, add `Environment=` lines for `ANTHROPIC_BASE_URL` and `ANTHROPIC_MODEL`. Never put a token in the unit file.

```bash
systemctl --user daemon-reload
systemctl --user enable --now git-ai-sync.service
```

A user service stops when you log out and does not start at boot until you log in. To keep it running without a login, enable lingering:

```bash
sudo loginctl enable-linger "$USER"
```

## 5. Verify

```bash
systemctl --user status git-ai-sync.service --no-pager
journalctl --user -u git-ai-sync.service -f
```

The log shows `supervise started` with the number of vaults, then one `Starting watch mode` line per vault. To confirm that commits reach the remote, compare after a cycle:

```bash
git -C ~/vaults/<vault> fetch
git -C ~/vaults/<vault> status -sb
```

## Upgrade

Run `brew upgrade --cask git-ai-sync`, or repeat the download from step 1. Then restart:

```bash
systemctl --user restart git-ai-sync.service
```

Restart the service after a config change, too.

## Uninstall

```bash
systemctl --user disable --now git-ai-sync.service
rm ~/.config/systemd/user/git-ai-sync.service
systemctl --user daemon-reload
```

## Troubleshooting

### If `systemctl --user` fails with “Failed to connect to bus: No medium found”

This usually means the current shell is missing the user DBus environment.

Export these variables in the shell before calling `systemctl --user`:

```bash
export XDG_RUNTIME_DIR=/run/user/$(id -u)
export DBUS_SESSION_BUS_ADDRESS=unix:path=$XDG_RUNTIME_DIR/bus
```

Then retry:

```bash
systemctl --user restart git-ai-sync.service
```

To make this available in future shells, add the exports to `~/.bashrc`:

```bash
export XDG_RUNTIME_DIR=/run/user/$(id -u)
export DBUS_SESSION_BUS_ADDRESS=unix:path=$XDG_RUNTIME_DIR/bus
```

Reload your shell:

```bash
source ~/.bashrc
```

### Service runs but nothing syncs

- check the log for errors
- verify that the vault has a remote and an upstream branch: `git status -sb` shows `master...origin/master`
- run `git-ai-sync sync ~/vaults/<vault>` once

## Related

- [README](../README.md)
- [launchd-service.md](launchd-service.md) — macOS equivalent
