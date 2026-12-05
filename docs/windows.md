# Installing on native Windows

**Status: not qualified.** The Windows build compiles and is vetted in CI, and the pinned Backend's checksum was verified, but the Server and `proton.exe` have not yet been run against a real account on Windows. This guide is what you follow to do that first run. Anything that behaves differently from what is written here is a finding.

Windows 10 or 11 on amd64 (the only Windows platform the lock pins), in a normal console: `cmd.exe`, PowerShell or Windows Terminal. Commands below are PowerShell.

## What you need

- Git and Go 1.27.3 or newer (the version in `go.mod`), both on `PATH`;
- network access to GitHub (the Backend is fetched from its official release);
- a Claude Code that runs stdio MCP servers, if you want to use it from a client;
- a development Proton account, never a personal one.

## 1. Build the Server

```powershell
$PCM_DIR = "$env:LOCALAPPDATA\Programs\proton-calendar-mcp"
git clone ssh://git@github.com/Ezopek/proton-calendar-mcp.git
cd proton-calendar-mcp
New-Item -ItemType Directory -Force $PCM_DIR | Out-Null
go build -mod=readonly -o "$PCM_DIR\proton-calendar-mcp.exe" ./cmd/proton-calendar-mcp
& "$PCM_DIR\proton-calendar-mcp.exe" version
```

## 2. Fetch the Backend

The Server looks for the Backend at `backend\proton.exe` next to its own executable. `tools/backendfetch` downloads the pinned `proton-cli` release for `windows/amd64`, verifies it against `backend.lock.json` and installs it there. It never runs the file.

```powershell
go run -mod=readonly ./tools/backendfetch --target $PCM_DIR
& "$PCM_DIR\proton-calendar-mcp.exe" doctor --gate-only
```

`doctor --gate-only` must exit 0 (`$LASTEXITCODE`). If you replace the Backend later, restart every running Server (see "Updating" in the [README](../README.md#install-on-linux)).

## 3. Configure

The default file is `%AppData%\proton-calendar-mcp\config.toml`; the default state directory is `%LOCALAPPDATA%\proton-calendar-mcp`. The session of the Backend profile is kept there. The state directory must lie inside your user profile (the Server refuses anything else, and creates it with the inherited, user-only access). All keys are in [configuration.md](configuration.md).

```powershell
New-Item -ItemType Directory -Force "$env:APPDATA\proton-calendar-mcp" | Out-Null
@'
profile = "calendar-dev"
default_zone = "Europe/Warsaw"
mode = "read-only"
default_calendar = "MCP Test"
'@ | Set-Content -Encoding utf8 "$env:APPDATA\proton-calendar-mcp\config.toml"
```

In TOML, write a Windows path in single quotes (`'C:\Users\me\x'`) or with forward slashes; in double quotes a backslash is an escape.

## 4. Sign in

Run this yourself in the console, not from a script and not through a client. The Backend asks for what it needs there; nothing you type passes through the Server.

```powershell
& "$PCM_DIR\proton-calendar-mcp.exe" login
```

How it works on Windows:

- the Backend gets your console directly (stdin, stdout, stderr). The Server saves the console mode before and restores it afterwards, so a password prompt that ends abruptly does not leave the console without echo;
- Ctrl-C reaches both programs. The pinned Backend answers the first one only after a second press; the Server prints a reminder;
- the Backend runs in a private home inside the state directory with a minimal environment (`SystemRoot`, `SystemDrive`, `windir`, a private `TEMP`, `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, and `System32` as the only `PATH` entry). Your own `proton` login is neither used nor touched;
- the Profile lock is a Windows file lock and is not inherited by the Backend, so a Server killed during `login` releases the Profile at once.

If a Proton verification (CAPTCHA) page is needed, solve it in your web browser as the prompt says; if it says verification cannot be done from a terminal, sign in to Proton Account in a browser once and run `login` again.

Limits, not yet observed on a real Windows console: if the console shows no typed characters after `login` ends, close the window and open a new one (that resets the console), and report it. `logout` ends the session the same way (`proton-calendar-mcp.exe logout`).

## 5. Register the Server in Claude Code

```powershell
cd C:\path\to\the\project\that\should\see\it
claude mcp add --transport stdio --scope project proton-calendar -- "$PCM_DIR\proton-calendar-mcp.exe" serve
```

Use the absolute path to the executable. Add `--config <path>` after `serve` if the file is not at the default place. Start `claude` there, approve the server and check `/mcp`; the read-only and write checklists in the [README](../README.md#read-only-acceptance-checklist) apply unchanged.

## 6. Live acceptance

`test/live` drives the real Server over MCP against the development account, in a Calendar named exactly `MCP Test`, creating and deleting only Events whose titles start with `pcm-accept-`. It needs two configuration files that differ only in `mode`, both with `profile = "calendar-dev"`, the same `state_dir` that `login` used (leave it unset to use the default), and `backend_path` set to `<PCM_DIR>\backend\proton.exe`. Then, from the repository root:

```powershell
$env:PROTON_CALENDAR_MCP_LIVE = "1"
$env:PROTON_CALENDAR_MCP_LIVE_WRITE = "1"
$env:PROTON_CALENDAR_MCP_LIVE_CONFIG = "C:\path\read-write.toml"
$env:PROTON_CALENDAR_MCP_LIVE_CONFIG_RO = "C:\path\read-only.toml"
go test -mod=readonly -tags live -count=1 -v -timeout 40m -run TestAcceptWrites ./test/live
```

It builds the Server as `proton-calendar-mcp.exe` into a temporary directory. See the README, "Live acceptance test", for what it does and how it cleans up.
