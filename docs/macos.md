# Installing on macOS (experimental)

**Status: experimental.** The Server and the Backend are built for macOS and the unit tests run on a GitHub-hosted macOS runner in CI, but the maintainers have never run them live on a Mac, and the binaries are not signed or notarised. Bug reports are welcome; anything that behaves differently from what is written here is a finding. Use a dedicated test Proton account.

## 1. Requirements

- macOS on Apple silicon (arm64) or Intel (amd64), in Terminal;
- the GitHub CLI (`gh`), to verify the attestation;
- network access to GitHub and to Proton;
- a Claude Code that can run stdio MCP servers, if you want to use it from a client;
- a dedicated test Proton account, never a personal one.

The archive holds the Server, the pinned Backend, the licences and these docs, so you need neither Go nor a clone. To build from source instead, see [development.md](development.md).

## 2. Download and verify

Download `proton-calendar-mcp_<version>_darwin_arm64.tar.gz` (Apple silicon) or `proton-calendar-mcp_<version>_darwin_amd64.tar.gz` (Intel) and `SHA256SUMS` from the [Releases page](https://github.com/Ezopek/proton-calendar-mcp/releases) into one directory, then verify both the checksum and the attestation:

```sh
shasum -a 256 proton-calendar-mcp_<version>_darwin_arm64.tar.gz
# compare with the matching line of SHA256SUMS
gh attestation verify proton-calendar-mcp_<version>_darwin_arm64.tar.gz -R Ezopek/proton-calendar-mcp
```

Do not go on if either check fails.

## 3. Unpack

Unpack into a directory named after the version, and check the Backend:

```sh
mkdir -p "$HOME/.local/opt"
tar -xzf proton-calendar-mcp_<version>_darwin_arm64.tar.gz -C "$HOME/.local/opt"
export PCM_DIR="$HOME/.local/opt/proton-calendar-mcp_<version>_darwin_arm64"
export PCM_CONFIG="$HOME/Library/Application Support/proton-calendar-mcp/config.toml"
"$PCM_DIR/proton-calendar-mcp" version
"$PCM_DIR/proton-calendar-mcp" doctor --gate-only
```

Use the `darwin_amd64` name throughout on an Intel Mac. If the archive's name or the commands above do not match your Mac, check it with `uname -m` (`arm64` or `x86_64`).

If macOS refuses to start either program, do section 4 first and then repeat this step.

`version` prints the release version. `doctor --gate-only` reads no configuration and no network: it checks the Backend at `$PCM_DIR/backend/proton` against the lock and exits 0 only if it matches. The Server runs the same check at every start and refuses a Backend of another version, and one whose checksum differs from the lock unless the dated override in the configuration is set. Do not replace the Backend yourself (for example with its own `update` command); take the next release. See [backend.md](backend.md) for what was verified about the pinned release.

The later steps use the two variables above; set them again in a new shell.

## 4. Allow the unsigned binaries (Gatekeeper)

The Server and the Backend are not signed with an Apple Developer ID and are not notarised. macOS Gatekeeper may therefore refuse to start them the first time, with "cannot be opened because the developer cannot be verified" or a similar message, or by killing the process without any. This depends on whether the archive was marked as downloaded: an archive fetched with a browser usually is, one fetched with `gh` or `curl` usually is not. The mark is the `com.apple.quarantine` attribute, which `tar` copies to the files it unpacks.

Both programs need this. The Server starts the Backend itself, so a blocked Backend shows up as a failure of the Server and not as a dialog. After you have verified the checksum and the attestation (section 2), allow them in one of two ways:

- Remove the mark from the whole directory, once:

  ```sh
  xattr -dr com.apple.quarantine "$PCM_DIR"
  ```

- Or allow each one in the interface: run `"$PCM_DIR/proton-calendar-mcp" version` and `"$PCM_DIR/backend/proton" version` once, and when macOS refuses, open System Settings, Privacy & Security, scroll to the message about the blocked program and choose Open Anyway; then run the same command again and confirm.

Check that both now start: `"$PCM_DIR/proton-calendar-mcp" version` prints the version and `"$PCM_DIR/backend/proton" version` prints the Backend's. Do not allow a file that failed the checks in section 2.

## 5. Sign in

`login` reads the configuration file, so create it first (section 6). Run `login` yourself, in a terminal. The Backend asks for what it needs there; nothing you type passes through this program, and there is no option to pass a password or code on the command line.

```sh
"$PCM_DIR/proton-calendar-mcp" login
```

The session is kept in the Server's own state directory (`~/.local/state/proton-calendar-mcp` by default), separate from any `proton` login you may already have. To end it:

```sh
"$PCM_DIR/proton-calendar-mcp" logout
```

With the pinned Backend, `logout` ends the session at Proton and removes it from this machine. If Proton cannot be reached the session stays, and you run `logout` again. Both commands accept `--config <path>` like `serve`.

Acceptance is live use, so sign in the profile `calendar-dev` with a dedicated test Proton account, never your personal one.

## 6. Configure

Create the file at `$PCM_CONFIG`:

```toml
# One Server instance serves one Backend profile. Acceptance uses a dedicated test profile.
profile = "calendar-dev"
default_zone = "Europe/Warsaw"

# "read-only" is the default. "read-write" also serves event_create, event_update and event_delete, which create, change and delete Events.
mode = "read-only"

# The Calendar a Tool uses when a call names none: a Calendar ID or its exact name.
default_calendar = "Personal"
```

Use the zone you want times shown in, and the name or ID of a Calendar of the account you will sign in with. `profile` and `default_zone` are required; every key is described in [configuration.md](configuration.md). An unknown key stops the Server from starting and says which one.

## 7. Connect a client

```sh
cd /path/to/the/project/that/should/see/it
claude mcp add --transport stdio --scope project proton-calendar -- "$PCM_DIR/proton-calendar-mcp" serve
```

This writes a `.mcp.json` with the command `serve` (add `--config <path>` after it if the file is not at the default location). Claude Code asks you to approve a project-scoped server the first time you start `claude` there. `--scope user` and `--scope local` register it in your own Claude Code settings instead; the command is otherwise the same. Use the absolute path to the executable.

If you raise `tool_deadline_s`, raise Claude Code's own MCP tool timeout with it. For Hermes, see [hermes.md](hermes.md).

## 8. Update

Install the new archive into its own versioned directory (sections 2 to 4), run `doctor --gate-only` from it, point your client registration at the new executable (section 7) and restart the Server. Remove the old directory yourself once the new one works, after moving out of it any configuration or state directory you kept inside it. The default configuration and state directory lie outside the install directory, so the new version reuses your configuration and signed-in session: skip sections 5 and 6. The notes of each release say whether anything else is needed.

A running Server checks the Backend when it starts and again, by checksum, before every run of it. If the file at `$PCM_DIR/backend/proton` changes while a Server is running (the Backend alone, or `$PCM_DIR` as a whole), that Server refuses every Tool call that needs the Backend with `backend_version_mismatch` and `details.reason` `binary_changed` until it is started again. The Server does not read the Backend again on its own, so the new file is not picked up until then, and the error's `details.expected` and `details.actual` still show the pinned version the running Server was built for and the version it found at start, not the new file's.

To start the Server again:

- Claude Code: reconnect it with `/mcp`, or start a new conversation;
- Hermes: restart Hermes, and stop any gateway process that is still running, as it keeps its Server ([Hermes](hermes.md#choose-read-only-or-read-write)).

## 9. Limits

This is an experimental platform: it is not part of the supported set, and its removal would be a minor release ([releasing.md](releasing.md)). There is no Linux arm64 or Windows arm64 build. The Server serves one Backend profile and one Backend version.
