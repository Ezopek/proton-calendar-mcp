# proton-calendar-manager

An unofficial [Model Context Protocol](https://modelcontextprotocol.io) (MCP) server that gives an AI client access to a Proton Calendar. It is not affiliated with Proton. It does not talk to Proton itself: it drives the official [`proton-cli`](https://github.com/roman-16/proton-cli) command line as its *Backend*, pinned to one release and checked at every start.

## Status

The Server is read-only unless you say otherwise. It offers five read Tools, all annotated read-only: `health`, `calendars_list`, `calendar_get`, `events_list` and `event_get`. With `mode = "read-write"` in the configuration it also offers three write Tools, `event_create`, `event_update` and `event_delete`; the other write (respond) is not there yet (see [ARCHITECTURE.md](ARCHITECTURE.md)).

Nothing in this repository records a live acceptance run against Proton. The tests use a fake Backend and recorded, scrubbed fixtures, among them recordings of `event_create`, `event_update` and `event_delete` and the reads that follow them, made on a development account. The checklist below is how you perform that acceptance yourself.

| Platform | State |
|---|---|
| Linux (amd64) | Build, unit tests and the install below. Live use is what the checklist tests. |
| Windows (amd64) | Builds and passes the unit tests in CI. Live use is not yet qualified; there is no install guide for it. |

## Install on Linux

You need `git`, Go 1.27.3 or newer (the version in `go.mod`), and a Claude Code that can run stdio MCP servers.

The Server and the Backend must sit side by side: the Server looks for the Backend at `backend/proton` next to its own executable. Pick the two locations once; the examples below use them.

```sh
export PCM_DIR="$HOME/.local/opt/proton-calendar-manager"
export PCM_CONFIG="${XDG_CONFIG_HOME:-$HOME/.config}/proton-calendar-manager/config.toml"
```

**1. Fresh clone and build**

```sh
git clone ssh://git@github.com/Ezopek/proton-calendar-manager.git
cd proton-calendar-manager
mkdir -p "$PCM_DIR"
go build -mod=readonly -o "$PCM_DIR/proton-calendar-manager" ./cmd/proton-calendar-manager
"$PCM_DIR/proton-calendar-manager" version
```

`version` prints `proton-calendar-manager 0.0.0-dev` unless you build with `-ldflags "-X main.version=<version>"`.

**2. Fetch the Backend**

`backend.lock.json` pins one official `proton-cli` release (v5.5.0) and the SHA-256 of its archive and executable. `tools/backendfetch` downloads exactly that release, verifies it against the lock and installs the executable as `$PCM_DIR/backend/proton`. It never runs the file.

```sh
go run -mod=readonly ./tools/backendfetch --target "$PCM_DIR"
"$PCM_DIR/proton-calendar-manager" doctor --gate-only
```

`doctor --gate-only` reads no configuration and no network: it checks the installed Backend against the lock and exits 0 only if it matches. The Server runs the same check at every start and refuses a Backend of another version, and one whose checksum differs from the lock unless the dated override in the configuration is set. See [docs/backend.md](docs/backend.md) for what was verified about the pinned release and how to move the pin.

**3. Configure**

Create the file at `$PCM_CONFIG`:

```toml
# One Server instance serves one Backend profile. Acceptance uses the development profile.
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
"$PCM_DIR/proton-calendar-manager" login
```

The session is kept in the Server's own state directory (`~/.local/state/proton-calendar-manager` by default), separate from any `proton` login you may already have. To end it:

```sh
"$PCM_DIR/proton-calendar-manager" logout
```

With the pinned Backend, `logout` ends the session at Proton and removes it from this machine. If Proton cannot be reached the session stays, and you run `logout` again. Both commands accept `--config <path>` like `serve`.

Acceptance is live use, so sign in the profile `calendar-dev` with a development Proton account, never your personal one.

**5. Add the Server to Claude Code**

```sh
cd /path/to/the/project/that/should/see/it
claude mcp add --transport stdio --scope project proton-calendar -- "$PCM_DIR/proton-calendar-manager" serve
```

This writes a `.mcp.json` with the command `serve` (add `--config <path>` after it if the file is not at the default location). Claude Code asks you to approve a project-scoped server the first time you start `claude` there. `--scope user` and `--scope local` register it in your own Claude Code settings instead; the command is otherwise the same. Use the absolute path to the executable.

If you raise `tool_deadline_s`, raise Claude Code's own MCP tool timeout with it.

## Read-only acceptance checklist

Start `claude` in the project from step 5, approve the server, and ask it to call the Tools below. Each line says what you should see. Anything else is a finding.

1. **The server is connected.** In the Claude Code session, `/mcp` shows `proton-calendar` as connected. In `read-only` mode it advertises exactly five Tools, `calendar_get`, `calendars_list`, `event_get`, `events_list` and `health`, each annotated read-only (`readOnlyHint`).
2. **`health`, before signing in** (skip if you already ran `login`). The result has `"ok": true`, `mode` `read-only`, `backend.gate` `ok` and pinned and detected versions both `5.5.0`. `session.usable` is `false` with reason `auth_required` and the `login` command to run. This is a report, not an error.
3. **`health`, after `login`.** Same, with `session.usable` `true`.
4. **`calendars_list`.** Every Calendar of the account with its ID, kind, name and colour. The Calendar you set as `default_calendar` is among them.
5. **`calendar_get` with no arguments.** The `default_calendar`. If the account has a second Calendar, call it once more with `calendar` set to that Calendar's ID: that one is returned. If `default_calendar` names no Calendar, the answer is `not_found` naming the key, never a guess.
6. **`events_list` with no arguments.** (The Server cannot create Events: if the `default_calendar` has none in the next seven days, add one in Proton Calendar first, or widen the range with `from` and `to`.) The Events of the `default_calendar` for today and the next six days, in your `default_zone`, ordered by start. Add `calendar`, `from` and `to` (dates `YYYY-MM-DD`, at most 93 days) to look elsewhere; add `keyword` to filter. If `next_cursor` is not null, pass it back as `cursor` with the same other arguments to get the next page.
7. **`event_get`** (needs an Event from step 6) with the `ref` of a row and the `calendar` (that row's `calendar_id`). The same Event as the row. For a repeating Event, one Occurrence.
8. **Nothing changes.** In `read-only` mode no Tool in the list creates, changes or deletes anything: asking Claude to change an Event can only fail because no such Tool exists, and the Backend is never started for a write.

## Creating, changing and deleting Events (read-write mode)

Set `mode = "read-write"` and restart the Server, and `event_create` is listed, not annotated read-only. It creates one Event in a Calendar: a title, a start and an end (or a duration), or an all-day Event with dates only, an optional description and location, reminders as offsets before the start, and a recurrence rule (`FREQ=YEARLY` works, also on an all-day Event, for a birthday). Attendees, Meet links, a colour of its own and moving an Event to another Calendar are not offered. It returns the Event's reference, which `event_get` takes unchanged, with the Calendar's ID.

There is no preview and no confirmation: a call that passes its checks creates the Event. The creation is one attempt that the Server never repeats, and it is not idempotent: a second call makes a second Event. If the answer is `outcome_unknown` (the deadline passed, the Backend was stopped or its answer could not be read), the Event may or may not exist: look for it with `events_list` before creating it again. The Tool's description says the same to the client. 

`event_update` changes one existing Event, one Occurrence of a repeating Event or a whole Series, and is how you edit and reschedule: it takes the Event reference from `events_list` or `event_get`, and only the fields the call names change (title, description, location, reminders, the recurrence rule, start, end or duration, zone, and all-day on or off); everything else stays as it is. An empty description or location takes it away, an empty list of reminders removes them all and an empty `rrule` makes the Event one that does not repeat. A move names `start`, and an `end` or `duration` alone changes the length and keeps the start the Event has; a timed Event keeps the zone it has unless the call names another, and an all-day Event that becomes a timed one needs a start with a time and an end or a duration. A repeating Event needs an explicit `scope`: `occurrence` (only the Occurrence the reference names), `following` (that Occurrence and every later one; the Backend splits the Series, and the answer is the reference of the first Occurrence of the new one) or `series` (every Occurrence, from the reference of any of them; it takes no change of time from the reference of an Occurrence, because a new start of a Series is the start of its first Occurrence, which that reference does not give, so `start`, `end`, `duration`, `zone` and `all_day` are refused with it). The recurrence rule and an Event's turning into an all-day one, or the other way round, belong to the whole Series, so they need `series`. A call without a scope for a repeating Event is `validation`, and so is a scope that does not fit the reference. Like a creation, a change is one attempt that is never repeated, and `outcome_unknown` means: read the Event with `event_get` before trying again.

`event_delete` deletes one Event per call, by the reference `events_list` or `event_get` returned: the Server never looks an Event up by title, and the Calendar is chosen by the same rule as for the other Tools. A repeating Event needs the same explicit `scope` as for `event_update`: `occurrence` deletes only the Occurrence the reference names and the rest of the Series stays, `following` deletes that Occurrence and every later one (the first Occurrence cannot be deleted this way; the Backend refuses it and nothing is deleted, so use `series`), and `series` deletes every Occurrence, from the reference of the Series or of any Occurrence; an Event that does not repeat takes no scope, or `series`. The Event is read first, so an Event that is gone already, or an Occurrence that was cancelled already, answers `not_found` and not a success: the Backend itself answers a second deletion of a cancelled Occurrence as a success, and the Server does not pass that on as a deletion that happened now. A deletion cannot be undone by this Server. Like the other writes it is one attempt that is never repeated; `outcome_unknown` means: read the Event with `event_get` (a `not_found` then means it is gone) before trying again. The acceptance checklist for the write Tools comes later.

Event titles, descriptions and attendee addresses come from Proton and from other people; the Server returns them inside an `untrusted` field so that a client can treat them as data.

## Development

```sh
go build -mod=readonly ./... && go vet -mod=readonly ./... && gofmt -l .
```

`gofmt -l` must print nothing. The tests (`go test ./...`) run in CI, the gate, on Linux and Windows. See [AGENTS.md](AGENTS.md) for how changes are delivered, [docs/provenance.md](docs/provenance.md) for where the source came from, and [test/smoke/README.md](test/smoke/README.md) for the fake-backed client smoke test.

The repository is MIT licensed; see [LICENSE](LICENSE).
