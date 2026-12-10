# Installing on native Windows

**Status: supported** on Windows (amd64): `go test` runs on a GitHub-hosted Windows runner in the gate, and the live acceptance has passed on Windows against a dedicated test account. Anything that behaves differently from what is written here is a finding. Commands below are PowerShell.

## 1. Requirements

- Windows 10 or 11 on amd64 (the only Windows platform the lock pins), in a normal console: `cmd.exe`, PowerShell or Windows Terminal;
- the GitHub CLI (`gh`), to verify the attestation;
- network access to GitHub and to Proton;
- a Claude Code that runs stdio MCP servers, if you want to use it from a client;
- a dedicated test Proton account, never a personal one.

The archive holds the Server, the pinned Backend, the licences and these docs, so you need neither Go nor Git. To build from source instead, see [development.md](development.md).

## 2. Download and verify

Download `proton-calendar-mcp_<version>_windows_amd64.zip` and `SHA256SUMS` from the [Releases page](https://github.com/Ezopek/proton-calendar-mcp/releases) into one folder, then verify both the checksum and the attestation:

```powershell
(Get-FileHash .\proton-calendar-mcp_<version>_windows_amd64.zip -Algorithm SHA256).Hash
# compare with the matching line of SHA256SUMS
gh attestation verify .\proton-calendar-mcp_<version>_windows_amd64.zip -R Ezopek/proton-calendar-mcp
```

Do not go on if either check fails.

## 3. Unpack

Unpack into a folder named after the version, and check the Backend:

```powershell
New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\Programs" | Out-Null
Expand-Archive .\proton-calendar-mcp_<version>_windows_amd64.zip -DestinationPath "$env:LOCALAPPDATA\Programs"
$PCM_DIR = "$env:LOCALAPPDATA\Programs\proton-calendar-mcp_<version>_windows_amd64"
& "$PCM_DIR\proton-calendar-mcp.exe" version
& "$PCM_DIR\proton-calendar-mcp.exe" doctor --gate-only
```

`version` prints the release version. `doctor --gate-only` must exit 0 (`$LASTEXITCODE`): it checks the Backend in `backend\proton.exe` against the lock. Do not replace the Backend yourself; take the next release. See [backend.md](backend.md). Set `$PCM_DIR` again in a new console.

## 4. Sign in

`login` reads the configuration file, so create it first (section 5). Run `login` yourself in the console, not from a script and not through a client. The Backend asks for what it needs there; nothing you type passes through the Server.

```powershell
& "$PCM_DIR\proton-calendar-mcp.exe" login
```

How it works on Windows:

- the Backend gets your console directly (stdin, stdout, stderr). The Server saves the console mode before and restores it afterwards, so a password prompt that ends abruptly does not leave the console without echo;
- Ctrl-C reaches both programs. The pinned Backend answers the first one only after a second press; the Server prints a reminder;
- the Backend runs in a private home inside the state directory with a minimal environment (`SystemRoot`, `SystemDrive`, `windir`, a private `TEMP`, `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, and `System32` as the only `PATH` entry). Your own `proton` login is neither used nor touched;
- the Profile lock is a Windows file lock and is not inherited by the Backend, so a Server killed during `login` releases the Profile at once.

If a Proton verification (CAPTCHA) page is needed, solve it in your web browser as the prompt says; if it says verification cannot be done from a terminal, sign in to Proton Account in a browser once and run `login` again. `logout` ends the session the same way (`proton-calendar-mcp.exe logout`).

## 5. Configure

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

## 6. Connect a client

```powershell
cd C:\path\to\the\project\that\should\see\it
claude mcp add --transport stdio --scope project proton-calendar -- "$PCM_DIR\proton-calendar-mcp.exe" serve
```

Use the absolute path to the executable. Add `--config <path>` after `serve` if the file is not at the default place. Start `claude` there, approve the server and check `/mcp`; the read-only and write checklists in the [acceptance checklists](acceptance.md) apply unchanged.

## 7. Update

Install the new archive into its own folder the same way (sections 2 and 3), run `doctor --gate-only` from it, point your client registration at the new `proton-calendar-mcp.exe` (section 6) and restart the Server (see "Update" in the [Linux guide](linux.md#7-update)). Remove the old folder yourself once the new one works, after moving out of it any configuration or state directory you kept inside it. The default configuration and state directory lie outside the install folder, so the new version reuses your configuration and signed-in session: skip sections 4 and 5. The notes of each release say whether anything else is needed.

## 8. Limits

Not yet observed on a real Windows console: if the console shows no typed characters after `login` ends, close the window and open a new one (that resets the console), and report it.

Live acceptance (for maintainers; it needs a clone of the repository, see [development.md](development.md)): `test/live` drives the real Server over MCP against a dedicated test account, in a Calendar named exactly `MCP Test`, creating and deleting only Events whose titles start with `pcm-accept-`. It needs two configuration files that differ only in `mode`, both with `profile = "calendar-dev"`, the same `state_dir` that `login` used (leave it unset to use the default), and `backend_path` set to `<PCM_DIR>\backend\proton.exe`. Then, from the repository root:

```powershell
$env:PROTON_CALENDAR_MCP_LIVE = "1"
$env:PROTON_CALENDAR_MCP_LIVE_WRITE = "1"
$env:PROTON_CALENDAR_MCP_LIVE_CONFIG = "C:\path\read-write.toml"
$env:PROTON_CALENDAR_MCP_LIVE_CONFIG_RO = "C:\path\read-only.toml"
go test -mod=readonly -tags live -count=1 -v -timeout 40m -run TestAcceptWrites ./test/live
```

It builds the Server as `proton-calendar-mcp.exe` into a temporary directory. See [acceptance.md](acceptance.md#live-acceptance-test) for what it does and how it cleans up.
