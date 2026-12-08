# koma - rootless container management for containerd stack


## What is it

Koma (COntainer MAnager) is a CLI tool to act as an orchestrator for containerd based tools (`containerd`, `ctr`, `nerdctl`, etc.) in non-Admin ("rootless") mode, because running them without Admin is way more annoying than it should be, especially on Windows.

## Why Windows non-Admin `containerd` is painful (and how `koma` solves it)

1. **`MkdirAllWithACL` self-lockout**: On Windows, `containerd` creates missing `root`, `state`, and `temp` directories with an Admins+SYSTEM-only Protected DACL (`D:P(A;OICI;GA;;;BA)(A;OICI;GA;;;SY)`), locking out the very non-Admin user that started it. `koma` pre-creates and write-probes every storage directory before launching `containerd`, triggering its existing-directory fast path so normal user ACLs are preserved.
2. **Named-pipe & `version = 4` TTRPC isolation**: `koma` binds user-scoped pipes (`\\.\pipe\koma-containerd-<user>` and `.ttrpc`) so your user daemon never collides with the LocalSystem service (`\\.\pipe\containerd-containerd`) and explicitly wires both gRPC and TTRPC for `containerd` v2.4+ (`version = 4`) as well as `v2.0–2.3` (`version = 3`) and `v1.x` (`version = 2`).
3. **Admin-only default plugin paths & `cimfs` startup cascade**: `koma` redirects `opt`, `image-verifier`, `imports` (`conf.d\*.toml`), `certs.d`, CNI paths, and `nerdctl` `data_root` into user-owned directories under `%APPDATA%\koma` and `%LOCALAPPDATA%\koma` (leaving any existing `%APPDATA%\nerdctl\nerdctl.toml` untouched via `$NERDCTL_TOML`). It also disables `io.containerd.snapshotter.v1.cimfs` by default on Windows (`disable_cimfs = true`) because `cimfs` attempts to format a scratch VHD at startup, which fails without Admin privileges and cascades to break `bolt` metadata and all core containerd services.
4. **No Windows Services required**: `koma daemon start|stop|restart|status|logs` runs `containerd` in a detached hidden console process group with PID-reuse-safe tracking (`run\daemon.json`), log rotation, and clean `CTRL_BREAK_EVENT` graceful shutdown.

> **Note on Windows container execution privileges**: Daemon management, image/registry pulls, content/metadata/lease operations, and `ctr`/`nerdctl` orchestration run completely non-Admin. Starting native Windows containers (WCOW/HCS) or reimporting Windows layers (`SeBackupPrivilege`/`SeRestorePrivilege`) remains subject to Windows host security policy — `koma doctor` surfaces these clearly.

## Build from source

Requires Go 1.27+:

```powershell
go build -o koma.exe ./cmd/koma
```

## Quickstart (Windows, non-Admin PowerShell)

```powershell
# 1. Optional: download & verify containerd (+ ctr + containerd-shim-runhcs-v1) and nerdctl into user space
.\koma.exe install

# 2. Initialize user-space directories, koma.toml, containerd.toml, and nerdctl.toml
.\koma.exe init

# 3. Verify binaries, directory ACLs, configs, and Windows host status
.\koma.exe doctor

# 4. Start the user-space containerd daemon (or let any proxied command auto-start it)
.\koma.exe daemon start
.\koma.exe daemon status

# 5. Use koma directly as a top-level nerdctl proxy, or invoke ctr explicitly
.\koma.exe info
.\koma.exe images
.\koma.exe ps -a
.\koma.exe ctr version

# 6. Wire plain `ctr` and `nerdctl` in your current PowerShell session
.\koma.exe env | Invoke-Expression
ctr version
nerdctl info

# 7. View logs or stop cleanly
.\koma.exe daemon logs -n 50
.\koma.exe daemon stop
```

## Command Reference

### koma Management Commands

| Command | Description |
| --- | --- |
| `koma init` | Pre-create user-owned dirs, write `koma.toml`, and render `containerd.toml` + `nerdctl.toml` |
| `koma daemon start\|stop\|restart\|status\|logs\|run` | Manage the background (or foreground) user-space `containerd` daemon (alias: `koma d`) |
| `koma ctr [args...]` | Run `ctr` with `CONTAINERD_ADDRESS` and `CONTAINERD_NAMESPACE` wired up |
| `koma nerdctl [args...]` | Run `nerdctl` with `NERDCTL_TOML`, `CONTAINERD_ADDRESS`, `CNI_PATH`, and `NETCONFPATH` wired up |
| `koma env [--shell powershell\|cmd\|bash\|fish] [--unset]` | Print shell export commands so plain `ctr`/`nerdctl` talk to `koma` |
| `koma config show\|path\|render\|validate` | Inspect effective config/paths, regenerate TOMLs, or validate via `containerd config dump` |
| `koma install [containerd\|nerdctl\|cni\|all]` | Download official GitHub releases with SHA-256 verification into user-local `bin/` |
| `koma doctor [--json]` | Run non-Admin diagnostics (binaries, ACL probes, configs, daemon/pipe, host advisories) |
| `koma version [--json]` | Display `koma` and detected `containerd`/`ctr`/`nerdctl`/daemon versions |

### Top-Level `nerdctl` Proxy

Any unrecognized subcommand (such as `run`, `ps`, `images`, `pull`, `start`, `stop`, `logs`, `info`, `compose`) or leading `nerdctl` flag (such as `koma -n k8s.io ps`) forwards verbatim to `nerdctl` with `koma`'s isolated environment and exit code.

### Prefix Flags

Prefix flags must precede the subcommand so they never collide with `nerdctl` flags:

- `--koma-home <dir>` (or `$KOMA_HOME`): Root all config/data/bin/logs under one portable directory.
- `--koma-config <file>`: Use an alternate `koma.toml`.
- `--no-auto-start`: Skip auto-starting `containerd` before `ctr`/`nerdctl` commands.

## Default Directory Layout (Windows)

- **Config (`%APPDATA%\koma\`)**: `koma.toml`, `containerd.toml`, `nerdctl.toml`, `conf.d\` (user drop-in containerd TOML overrides), `certs.d\`, `cni\conf\`
- **Data (`%LOCALAPPDATA%\koma\`)**: `bin\` (+ `bin\cni\`, `bin\manifest.json`), `containerd\{root,state,temp,opt}`, `nerdctl\`, `run\daemon.json`, `logs\containerd.log`
