# proton-calendar-mcp

An unofficial [Model Context Protocol](https://modelcontextprotocol.io) (MCP) server that gives an AI client access to a Proton Calendar. It is not affiliated with Proton. It does not talk to Proton itself: it drives the official [`proton-cli`](https://github.com/roman-16/proton-cli) command line as its *Backend*, pinned to one release and checked at every start.

## Status

The Server is read-only unless you say otherwise. It offers five read Tools, all annotated read-only: `health`, `calendars_list`, `calendar_get`, `events_list` and `event_get`. With `mode = "read-write"` in the configuration it also offers three write Tools: `event_create`, `event_update` and `event_delete`, which create, edit and reschedule, and delete Events, also one Occurrence or a whole Series of a repeating Event. There is no preview or confirmation step: a call that passes its checks is carried out. Answering an invitation (respond) is not offered yet (see [ARCHITECTURE.md](ARCHITECTURE.md)). The Server runs from Claude Code or from Hermes Agent: `hermes/` holds a small Hermes package (a manifest, an MCP launch file and one skill, no code) that starts the same Server; see [Use it from Hermes Agent](#use-it-from-hermes-agent).

The unit tests use a fake Backend and recorded, scrubbed fixtures, among them recordings of the three writes and of the reads that follow them, made on a dedicated test account. The write Tools also have an opt-in live acceptance test (`test/live`, see [Live acceptance test](#live-acceptance-test)) that drives the Server over MCP against a dedicated test account; it never runs in CI, and its evidence is not kept in this repository. The checklists below are how you perform the acceptance yourself.

Only `linux/amd64` and `windows/amd64` are offered; there is no macOS or arm64 build. A platform is *supported* when all three hold: `go test` runs on a GitHub-hosted runner of that OS in the gate; the live acceptance passes on that OS against a dedicated test account before each minor release; and there is an install guide in `docs/`. Anything less is *experimental*.

| Platform | State |
|---|---|
| Linux (amd64) | Supported. Install guide: [Install on Linux](#install-on-linux). |
| Windows (amd64) | Supported. Install guide: [docs/windows.md](docs/windows.md). |

## Install from a release

A release archive holds the Server, the pinned Backend, the licences and a ready layout, so you need neither Go nor a clone. Releases are listed on the repository's Releases page; each has a Linux archive (`proton-calendar-mcp_<version>_linux_amd64.tar.gz`), a Windows archive (`..._windows_amd64.zip`) and `SHA256SUMS`.

```sh
sha256sum --ignore-missing -c SHA256SUMS
gh attestation verify proton-calendar-mcp_<version>_linux_amd64.tar.gz -R Ezopek/proton-calendar-mcp
mkdir -p "$HOME/.local/opt"
tar -xzf proton-calendar-mcp_<version>_linux_amd64.tar.gz -C "$HOME/.local/opt"
export PCM_DIR="$HOME/.local/opt/proton-calendar-mcp_<version>_linux_amd64"
export PCM_CONFIG="${XDG_CONFIG_HOME:-$HOME/.config}/proton-calendar-mcp/config.toml"
"$PCM_DIR/proton-calendar-mcp" doctor --gate-only
```

`doctor --gate-only` exits 0 only if the Backend in `$PCM_DIR/backend/` is the one this Server was built for. Then continue with steps 3 to 5 of [Install on Linux](#install-on-linux) (configure, sign in, add the Server to Claude Code); skip steps 1 and 2. For Windows, follow [docs/windows.md](docs/windows.md), which also covers the Windows archive.

`gh attestation verify` checks the archive's build provenance, which GitHub signed when the release workflow built it; it needs the GitHub CLI and works the same for the Windows archive.

Do not update the Backend yourself (for example with its own `update` command): the Server refuses any other Backend. Take the next release instead; it carries the Server and the Backend that belong together.

## Install on Linux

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

`doctor --gate-only` reads no configuration and no network: it checks the installed Backend against the lock and exits 0 only if it matches. The Server runs the same check at every start and refuses a Backend of another version, and one whose checksum differs from the lock unless the dated override in the configuration is set. See [docs/backend.md](docs/backend.md) for what was verified about the pinned release and how to move the pin.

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

Use the zone you want times shown in, and the name or ID of a Calendar of the account you will sign in with. `profile` and `default_zone` are required; every key is described in [docs/configuration.md](docs/configuration.md). An unknown key stops the Server from starting and says which one.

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
- Hermes: restart Hermes, and stop any gateway process that is still running, as it keeps its Server ([Hermes](docs/hermes.md#choose-read-only-or-read-write)).

## Use it from Hermes Agent

The `hermes/` directory is a thin [Agent Plugins v1](https://agent-plugins.org) package for Hermes Agent: `plugin.json`, `mcp.json` (which starts the installed `proton-calendar-mcp serve`) and one skill that tells the model what the Tools do and the difference between `read-only` and `read-write`. It has no Calendar logic and no binary; Hermes runs the same Server, with the same configuration file and `mode`.

```sh
hermes plugins install https://github.com/Ezopek/proton-calendar-mcp.git#hermes --no-enable
hermes plugins enable proton-calendar-mcp
```

`proton-calendar-mcp` must be on the `PATH` of the Hermes process. [docs/hermes.md](docs/hermes.md) has the prerequisites, choosing the mode, verifying the Tools, limiting Tools on the Hermes side (host configuration, not part of the product), the manual `mcp_servers` entry for a Hermes that cannot install the package, and how to disable, remove and roll back. Claude Code usage (step 5 above) is unchanged.

## Read-only acceptance checklist

Start `claude` in the project from step 5, approve the server, and ask it to call the Tools below. Each line says what you should see. Anything else is a finding.

1. **The server is connected.** In the Claude Code session, `/mcp` shows `proton-calendar` as connected. In `read-only` mode it advertises exactly five Tools, `calendar_get`, `calendars_list`, `event_get`, `events_list` and `health`, each annotated read-only (`readOnlyHint`).
2. **`health`, before signing in** (skip if you already ran `login`). The result has `"ok": true`, `mode` `read-only`, `backend.gate` `ok` and pinned and detected versions both `5.6.0`. `session.usable` is `false` with reason `auth_required` and the `login` command to run. This is a report, not an error.
3. **`health`, after `login`.** Same, with `session.usable` `true`.
4. **`calendars_list`.** Every Calendar of the account with its ID, kind, name and colour. The Calendar you set as `default_calendar` is among them.
5. **`calendar_get` with no arguments.** The `default_calendar`. If the account has a second Calendar, call it once more with `calendar` set to that Calendar's ID: that one is returned. If `default_calendar` names no Calendar, the answer is `not_found` naming the key, never a guess.
6. **`events_list` with no arguments.** (If the `default_calendar` has no Event in the next seven days, widen the range with `from` and `to`, or add one in Proton Calendar first; in `read-write` mode `event_create` adds one, see the write checklist below.) The Events of the `default_calendar` for today and the next six days, in your `default_zone`, ordered by start. Add `calendar`, `from` and `to` (dates `YYYY-MM-DD`, at most 93 days) to look elsewhere; add `keyword` to filter. If `next_cursor` is not null, pass it back as `cursor` with the same other arguments to get the next page.
7. **`event_get`** (needs an Event from step 6) with the `ref` of a row and the `calendar` (that row's `calendar_id`). The same Event as the row. For a repeating Event, one Occurrence.
8. **Nothing changes.** In `read-only` mode no Tool in the list creates, changes or deletes anything: asking Claude to change an Event can only fail because no such Tool exists, and the Backend is never started for a write.

## Creating, changing and deleting Events (read-write mode)

Set `mode = "read-write"` and restart the Server, and `event_create` is listed, not annotated read-only. It creates one Event in a Calendar: a title, a start and an end (or a duration), or an all-day Event with dates only, an optional description and location, reminders as offsets before the start, and a recurrence rule (`FREQ=YEARLY` works, also on an all-day Event, for a birthday). Attendees, Meet links, a colour of its own and moving an Event to another Calendar are not offered. It returns the Event's reference, which `event_get` takes unchanged, with the Calendar's ID.

There is no preview and no confirmation: a call that passes its checks creates the Event. The creation is one attempt that the Server never repeats, and it is not idempotent: a second call makes a second Event. If the answer is `outcome_unknown` (the deadline passed, the Backend was stopped or its answer could not be read), the Event may or may not exist: look for it with `events_list` before creating it again. The Tool's description says the same to the client. 

`event_update` changes one existing Event, one Occurrence of a repeating Event or a whole Series, and is how you edit and reschedule: it takes the Event reference from `events_list` or `event_get`, and only the fields the call names change (title, description, location, reminders, the recurrence rule, start, end or duration, zone, and all-day on or off); everything else stays as it is. An empty description or location takes it away, an empty list of reminders removes them all and an empty `rrule` makes the Event one that does not repeat. A move names `start`, and an `end` or `duration` alone changes the length and keeps the start the Event has; a timed Event keeps the zone it has unless the call names another, an all-day Event that becomes a timed one needs a start with a time and an end or a duration, and a timed Event that becomes an all-day one keeps the date it starts on (in its own zone) unless the call gives `start` as a date, so `all_day` with a date `end` alone is enough. A repeating Event needs an explicit `scope`: `occurrence` (only the Occurrence the reference names), `following` (that Occurrence and every later one; the Backend splits the Series, and the answer is the reference of the first Occurrence of the new one) or `series` (every Occurrence, from the reference of any of them; it takes no change of time from the reference of an Occurrence, because a new start of a Series is the start of its first Occurrence, which that reference does not give, so `start`, `end`, `duration`, `zone` and `all_day` are refused with it). The recurrence rule and an Event's turning into an all-day one, or the other way round, belong to the whole Series, so they need `series`. A call without a scope for a repeating Event is `validation`, and so is a scope that does not fit the reference. Like a creation, a change is one attempt that is never repeated, and `outcome_unknown` means: read the Event with `event_get` before trying again.

`event_delete` deletes one Event per call, by the reference `events_list` or `event_get` returned: the Server never looks an Event up by title, and the Calendar is chosen by the same rule as for the other Tools. A repeating Event needs the same explicit `scope` as for `event_update`: `occurrence` deletes only the Occurrence the reference names and the rest of the Series stays, `following` deletes that Occurrence and every later one (the first Occurrence cannot be deleted this way; the Backend refuses it and nothing is deleted, so use `series`), and `series` deletes every Occurrence, from the reference of the Series or of any Occurrence; an Event that does not repeat takes no scope, or `series`. The Event is read first, so an Event that is gone already, or an Occurrence that was cancelled already, answers `not_found` and not a success: the Backend itself answers a second deletion of a cancelled Occurrence as a success, and the Server does not pass that on as a deletion that happened now. A deletion cannot be undone by this Server. Like the other writes it is one attempt that is never repeated; `outcome_unknown` means: read the Event with `event_get` (a `not_found` then means it is gone) before trying again.

Event titles, descriptions and attendee addresses come from Proton and from other people; the Server returns them inside an `untrusted` field so that a client can treat them as data.

## Write acceptance checklist (read-write mode)

Do this on a dedicated test account only, in a Calendar made for it (named `MCP Test` for the live acceptance), never on your personal one. Use titles you will recognise, and delete what you create. Each line says what you should see; anything else is a finding. Set `mode = "read-write"`, restart `claude` (or the Server) and ask it to call the Tools below.

1. **The Tools.** `/mcp` shows `proton-calendar` with eight Tools: the five read Tools and `event_create`, `event_delete` and `event_update`; the three write Tools are not annotated read-only. `health` reports `mode` `read-write`.
2. **`event_create`, a timed Event.** Give a title, a `start` and an `end` (or a `duration`), a description, a location and `reminders` such as `PT15M` and `P1D` (channel `email`). The result is a `ref` and a `calendar_id`. `event_get` with that `ref` and `calendar` returns the Event with the same fields and reminders; `events_list` for that day has a row with the title, and `event_get` with the row's `ref` returns the same Event.
3. **`event_create`, an all-day Event.** With `all_day` true and dates for `start` and `end`. It reads back as an all-day Event with those dates (`end` is the last day covered) and no zone; a reminder offset counts back from 00:00 of the first day.
4. **`event_create`, a yearly Event.** With `rrule` `FREQ=YEARLY`. `event_get` shows the rule, and `events_list` for the same date in each of the next years shows one Occurrence.
5. **Edit.** `event_update` with the `ref` of an `events_list` row and a new title, description, location or `reminders`: only what the call named changes, and `event_get` and `events_list` agree.
6. **Reschedule.** `event_update` with a new `start` (and an `end` or `duration`): the old day no longer lists the Event, the new day does, and the length is what you gave.
7. **A repeating Event needs a scope.** `event_update` and `event_delete` on a yearly Event without `scope` answer `validation` (field `scope`) and change nothing.
8. **`scope` `occurrence`, change.** `event_update` of one Occurrence (a `ref` from `events_list`): only that Occurrence changes; the other Occurrences and the Series (`event_get` with the reference `event_create` returned) read back as before, with the rule.
9. **`scope` `occurrence`, delete.** `event_delete` of one Occurrence: `event_get` of its `ref` answers `not_found`, `events_list` no longer lists it, and the other Occurrences and the Series are still there.
10. **`scope` `series`, delete.** `event_delete` with `scope` `series`, from the `ref` of any Occurrence: every Occurrence is gone, and `event_get` answers `not_found` for the Series and for an Occurrence.
11. **Delete an Event that does not repeat.** The result has `deleted` `event`; `event_get` answers `not_found` and `events_list` no longer lists it.
12. **Back to read-only.** With `mode = "read-only"` (or the key removed) and a restart, `/mcp` shows exactly the five read Tools, and asking Claude to create, change or delete an Event can only fail because no such Tool exists.
13. **Nothing is left.** No Event with your test titles remains in the Calendar.

## Live acceptance test

`test/live` holds `TestAcceptWrites`, which does steps 1 to 13 above through a real Server process, as a client would, and in read-only mode checks that only the five read Tools are served and that they work. It builds the Server from the working tree into a temporary directory and starts it twice, once per configuration file, over stdio. It runs only with the build tag `live` and two environment variables, and it refuses to start unless the Profile is `calendar-dev`, the configuration is in `read-write` mode with `backend_path` set, and exactly one Calendar of the account is named `MCP Test`.

It creates and changes only Events whose title starts with `pcm-accept-` and a stamp of its own run, in that Calendar, and deletes only such Events that were not in the account before the run. A cleanup that runs even when a step fails sweeps four date windows (October 1 to December 15 of 2027 to 2030) for leftovers of the run, and fails if the Events in them are not what they were before the run. Its log holds step names and outcomes, never an ID or a reference.

Make two configuration files for the test Profile, outside the repository, that differ only in `mode`, and have the same `state_dir` (the one the `login` of that Profile used) and `backend_path` (the installed Backend):

```sh
PROTON_CALENDAR_MCP_LIVE=1 PROTON_CALENDAR_MCP_LIVE_WRITE=1 \
PROTON_CALENDAR_MCP_LIVE_CONFIG=/abs/path/read-write.toml \
PROTON_CALENDAR_MCP_LIVE_CONFIG_RO=/abs/path/read-only.toml \
go test -mod=readonly -tags live -count=1 -v -timeout 40m -run TestAcceptWrites ./test/live
```

The two Servers share the Profile's session and its lock, which is taken per Backend call, so they can run side by side. A run takes about two minutes: each Tool call starts the Backend and takes about a second.

## Known limits of the writes

- Not offered: attendees, Meet links, a colour of its own, moving an Event to another Calendar and respond.
- A write is a single attempt, never repeated and not idempotent. `outcome_unknown` (a deadline, a killed Backend or an unreadable answer) cannot be provoked on a live account, so it is covered by the fake-Backend tests and not by the live acceptance.
- The Backend rewrites a reminder offset that is not in canonical form (`PT60M` reads back as `PT1H`), and lists reminders in an order of its own. The Server takes only canonical offsets, and a client should compare reminders as a set. A reminder at a clock time on an all-day Event is not offered.
- A local time that a daylight-saving change skips or repeats is refused, also with an offset: the Backend stores a zoned time without one.
- A whole Series named by the reference of one Occurrence takes no change of time: the Backend takes a new start of a Series as the start of its first Occurrence. Change Occurrences with `occurrence` or `following`, or use the reference of the Series.
- `following` cannot take the first Occurrence of a Series: the Backend refuses it, so use `series`. The live acceptance covers `occurrence` and `series`; `following` is covered by recorded Backend fixtures and unit tests only.
- The Backend answers a second deletion of a cancelled Occurrence as a success. The Server reads the Event first, so it answers `not_found` and does not claim a deletion that did not happen.
- The live acceptance is run on Linux and on Windows against a dedicated test account.

## Migrating from `proton-calendar-manager`

The project was renamed from `proton-calendar-manager` to `proton-calendar-mcp`. An existing install needs these changes:

- **Executable:** the build output is now `proton-calendar-mcp` (from `./cmd/proton-calendar-mcp`). Rebuild, then point your client registration at the new path. The client-side registration name `proton-calendar` does not change.
- **Config and state directory:** the default directory name changed from `proton-calendar-manager` to `proton-calendar-mcp`, in both the config and the state location. Move the old directories to the new names, or keep them and pass `--config` and set `state_dir` to the old locations.
- **Environment variables:** the prefix changed from `PROTON_CALENDAR_MANAGER_` to `PROTON_CALENDAR_MCP_`. Rename every variable you set.
- **Git remote:** `git remote set-url origin https://github.com/Ezopek/proton-calendar-mcp.git`.
- **Hermes:** the package name is now `proton-calendar-mcp`; reinstall and enable it under that name.

## Development

```sh
go build -mod=readonly ./... && go vet -mod=readonly ./... && gofmt -l .
```

`gofmt -l` must print nothing. The tests (`go test ./...`) run in CI, the gate, on Linux. For Windows the gate runs `GOOS=windows GOARCH=amd64 go build ./...` and `go vet ./...` on Linux, which compiles the Windows build and type-checks the test files but runs no Windows test. While the repository is private, every CI job runs on a self-hosted runner, because GitHub-hosted minutes are not available. Before or at publication, Linux returns to GitHub-hosted runners and the Windows unit tests (including the junction tests of the state directory) return to `windows-latest`, because a self-hosted runner on a public repository with forks is unsafe. `test/hermesplugin` also drives a real `hermes` executable against a throwaway Hermes home where one is on `PATH`, and skips where it is not (the gate has none); its first run in a new home makes Hermes fetch its own Python dependencies, which needs network. See [AGENTS.md](AGENTS.md) for how changes are delivered, [docs/provenance.md](docs/provenance.md) for where the source came from, and [test/smoke/README.md](test/smoke/README.md) for the fake-backed client smoke test.

The repository is MIT licensed; see [LICENSE](LICENSE). Release archives also carry `THIRD_PARTY_NOTICES`: the licences of the modules linked into the Server, of the bundled `proton-cli` Backend and its modules, and of the Go standard library. `scripts/release.sh` generates it with `tools/notices`.
