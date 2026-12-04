# Complete MSF Lite CLI Guide

This page documents the user-facing commands provided by the current `msf` binary. A normal installation runs one MSF Lite service, so common commands automatically use the installed instance; users do not need to enter a data-directory path.

Run the bilingual quick reference at any time:

```bash
msf help
```

## Common commands

| Command | Purpose |
|---|---|
| `sudo msf start` | Start MSF Lite through systemd when installed, or start the current binary in the background. |
| `sudo msf status` | Show MSF Lite, systemd, MosDNS, and Mihomo / Sing-Box status. |
| `sudo msf stop` | Gracefully stop MSF Lite and its managed components. |
| `sudo msf restart` | Restart MSF Lite. |
| `sudo msf logs [msf\|mosdns\|mihomo\|singbox]` | Show service logs (`sing-box` alias is also accepted). |
| `sudo msf doctor` | Check directories, components, ports, and required system commands. |
| `sudo msf reset-password` | Securely reset the sole administrator password. |
| `sudo msf update` | Update a Linux tarball/systemd installation. |
| `sudo msf uninstall` | Remove a Linux tarball/systemd installation. |
| `msf version` | Show version and build provenance. |
| `msf help` | Show the bilingual quick guide. |

Use `--lines` to select the log length and `--timeout`/`--force` for a slow shutdown:

```bash
sudo msf logs --lines 200 mihomo
sudo msf logs --lines 200 singbox
sudo msf stop --timeout 30s --force
```

## Forgotten administrator password

MSF Lite uses a single-administrator model. To reset the password, run:

```bash
sudo msf reset-password
```

MSF Lite locates the installed database automatically. The new password is entered twice without terminal echo, must contain at least eight characters, and is never printed after success. The new password is not a command-line argument; enter it at the hidden `New password` and `Confirm password` prompts that follow.

After resetting:

- Existing access JWTs for the administrator are invalidated immediately, and all refresh sessions are revoked.
- Separate API Tokens are automation credentials and are intentionally not revoked silently; revoke them from the API Token page if credential exposure is suspected.
- A disabled account remains disabled.

Platform entry points:

```bash
# Linux tarball/systemd and Unraid
sudo msf reset-password

# Docker (replace msf with the actual container name)
docker exec -it msf msf reset-password
```

None of these commands requires a data-directory argument.

## Why both `start` and `serve` exist

- `msf start` is the user-facing lifecycle command. It uses systemd when a unit is installed and otherwise starts MSF Lite in the background. Repeating it does not create a second process.
- `msf serve` runs the HTTP service in the foreground. systemd, Docker, platform scripts, and developers call it; closing the terminal or sending `SIGTERM` ends the process.
- `msf init` creates the base directory, database, and runtime layout. Installers may call it before the first start.
- `msf migrate` opens the target database (creating it when missing), applies the current schema migrations, and checks the base layout. Startup already runs the same migrations, so this command is mainly for offline maintenance and troubleshooting.

Development example:

```bash
go run ./cmd/msf serve --config ./data --host 127.0.0.1 --port 7777
```

## Linux installation maintenance

These commands apply only to Linux tarball/systemd installations:

```bash
sudo msf update
sudo msf service status
sudo msf service install
sudo msf service uninstall
sudo msf uninstall
```

Optional update sources and explicit uninstall behavior:

```bash
sudo msf update --repo jianonline/msf-lite
sudo msf update --url https://example.invalid/msf-lite-linux-amd64.tar.gz
sudo msf uninstall --keep-data
sudo msf uninstall --purge --yes
```

Docker and Unraid reject the Linux host installer/remover commands. Use the relevant container or plugin manager instead.

## Cloudflare Redirect

```bash
sudo msf cloudflare-redirect status
sudo msf cloudflare-redirect scan
sudo msf cloudflare-redirect apply
sudo msf cloudflare-redirect start
sudo msf cloudflare-redirect stop
```

This is an experimental feature. `start` runs periodic scan/apply work, `scan` performs one scan, `apply` applies the current result, and `stop` also removes the MosDNS injection.

## Version info

```bash
msf version
msf version --json
```

## Platform scope

| Capability | Linux systemd | Docker | Unraid |
|---|---:|---:|---:|
| `start/status/stop/restart/logs/doctor` | Yes | Limited inside the container | Prefer service script |
| `reset-password` | Yes | Run inside container | Yes |
| `update/uninstall/service` | Yes | No | No |

`msf -h` and `msf --help` remain low-level flag references. Use `msf help` and this page for ordinary guidance.
