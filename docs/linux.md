# Installing on Linux

You need `git`, Go 1.27.3 or newer (the version in `go.mod`), and a Claude Code that can run stdio MCP servers.

The Server and the Backend must sit side by side: the Server looks for the Backend at `backend/proton` next to its own executable. Pick the two locations once; the examples below use them.

```sh
export PCM_DIR="$HOME/.local/opt/proton-calendar-mcp"
export PCM_CONFIG="${XDG_CONFIG_HOME:-$HOME/.config}/proton-calendar-mcp/config.toml"
```

**1. Fresh clone and build**

```sh
git clone https://github.com/Ezopek/proton-calendar-mcp.git
cd proton-calendar-mcp
mkdir -p "$PCM_DIR"
go build -mod=readonly -o "$PCM_DIR/proton-calendar-mcp" ./cmd/proton-calendar-mcp
"$PCM_DIR/proton-calendar-mcp" version
```

`version` prints `proton-calendar-mcp 0.0.0-dev` unless you build with `-ldflags "-X main.version=<version>"`.

**2. Fetch the Backend**

`backend.lock.json` pins one official `proton-cli` release (v5.6.0) and the SHA-256 of its archive and executable. `tools/backendfetch` downloads exactly that release, verifies it against the lock and installs the executable as `$PCM_DIR/backend/proton`. It never runs the file.

```sh
go run -mod=readonly ./tools/backendfetch --target "$PCM_DIR"
"$PCM_DIR/proton-calendar-mcp" doctor --gate-only
```

`doctor --gate-only` reads no configuration and no network: it checks the installed Backend against the lock and exits 0 only if it matches. The Server runs the same check at every start and refuses a Backend of another version, and one whose checksum differs from the lock unless the dated override in the configuration is set. See [docs/backend.md](backend.md) for what was verified about the pinned release and how to move the pin.

**3. Configure**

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

Use the zone you want times shown in, and the name or ID of a Calendar of the account you will sign in with. `profile` and `default_zone` are required; every key is described in [docs/configuration.md](configuration.md). An unknown key stops the Server from starting and says which one.

**4. Sign in the Backend profile**

Run this yourself, in a terminal. The Backend asks for what it needs there; nothing you type passes through this program, and there is no option to pass a password or code on the command line.

```sh
"$PCM_DIR/proton-calendar-mcp" login
```

The session is kept in the Server's own state directory (`~/.local/state/proton-calendar-mcp` by default), separate from any `proton` login you may already have. To end it:

```sh
"$PCM_DIR/proton-calendar-mcp" logout
```

With the pinned Backend, `logout` ends the session at Proton and removes it from this machine. If Proton cannot be reached the session stays, and you run `logout` again. Both commands accept `--config <path>` like `serve`.

Acceptance is live use, so sign in the profile `calendar-dev` with a dedicated test Proton account, never your personal one.

**5. Add the Server to Claude Code**

```sh
cd /path/to/the/project/that/should/see/it
claude mcp add --transport stdio --scope project proton-calendar -- "$PCM_DIR/proton-calendar-mcp" serve
```

This writes a `.mcp.json` with the command `serve` (add `--config <path>` after it if the file is not at the default location). Claude Code asks you to approve a project-scoped server the first time you start `claude` there. `--scope user` and `--scope local` register it in your own Claude Code settings instead; the command is otherwise the same. Use the absolute path to the executable.

If you raise `tool_deadline_s`, raise Claude Code's own MCP tool timeout with it.

**Updating**

After a pin move, replace the Server executable and the Backend together: build the Server again (step 1) and fetch the Backend again (step 2), then restart the Server in each client.

A running Server checks the Backend when it starts and again, by checksum, before every run of it. If the file at `$PCM_DIR/backend/proton` changes while a Server is running (the Backend alone, or `$PCM_DIR` as a whole), that Server refuses every Tool call that needs the Backend with `backend_version_mismatch` and `details.reason` `binary_changed` until it is started again. The Server does not read the Backend again on its own, so the new file is not picked up until then, and the error's `details.expected` and `details.actual` still show the pinned version the running Server was built for and the version it found at start (for example both `5.5.0` after an update to v5.6.0), not the new file's.

To start the Server again:

- Claude Code: reconnect it with `/mcp`, or start a new conversation;
- Hermes: restart Hermes, and stop any gateway process that is still running, as it keeps its Server ([Hermes](hermes.md#choose-read-only-or-read-write)).
