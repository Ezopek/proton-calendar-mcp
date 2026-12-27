# Architecture

This page records the adopted design in one page. It describes what the repository is meant to be; [docs/tools.md](docs/tools.md) says what works today.

## Shape

One Go MCP server, `proton-calendar-mcp`, speaking MCP over stdio. A thin Hermes Agent package lives in this repository as well (`hermes/`: `plugin.json`, `mcp.json` and one skill, no code and no binary). It only has Hermes start that same Server through Hermes' built-in MCP client and tells the model what the Tools do; it does not reimplement any Calendar logic, and the read-only or read-write choice is the Server's `mode`, set in the host's configuration file. There is one place that decides what a Tool does. See [docs/hermes.md](docs/hermes.md).

## Backend

The Server does not speak Proton's protocols. It runs the community `proton-cli` (`roman-16/proton-cli`, version 5.2 or later) as a child process and reads its JSON output. `backend.lock.json` pins one release and its checksums; the Server checks the installed Backend against the lock at every start and refuses another version, and another checksum unless a dated, explicit override is set. A fork of `proton-cli` is acceptable only for a patch that is shown to be missing upstream; there is none today. Moving the pin is a reviewed change ([docs/backend.md](docs/backend.md)).

Layers, from the outside in, each importing only inward (enforced by `test/layering`): `cmd` (commands, configuration, state directory) and `internal/mcp` (the MCP wrapper and its redacting transport) over `internal/registry` (the one declaration of each Tool) and `internal/app` (the use cases), over `internal/domain` (Calendars, Events, references, errors) and the `internal/backend` port, whose one implementation is `internal/backend/protoncli`, which starts the Backend through `internal/runner`.

## Mode

`mode` in the configuration is `read-only` (the default) or `read-write`. There is no preview, confirmation or approval step in either mode, with one exception: `event_update` of a repeating Event with `scope` `series` or `following` is the one exception: if it would drop changes made to single Occurrences, it is refused, with nothing written, until the call carries `drop_occurrence_changes: true`. The Server finds what would be dropped by one dry run of the same change (`--dry-run`) right before the write, reads its `removed_exceptions`, and refuses with `validation` (field `drop_occurrence_changes`, reason `required`) listing the changes; the client sends the flag only after a refusal and after the user agreed. In `read-only` no Tool that changes anything is registered, and the runner refuses every Backend command that is not a read before it starts the Backend; a second check, not a convention. `read-write` is where the write Tools are served. So far there are three, `event_create`, `event_update` and `event_delete`; both modes serve the same five read Tools.

A write is one Backend invocation of its own kind. The runner runs it only in `read-write` mode, adds the flags that stop the Backend asking anything, and never repeats it. A failure says either that nothing was created, changed or deleted (a refusal before the process starts, and the exit statuses the Backend raises before it sends anything) or `outcome_unknown`, never retryable, telling the client to check with `events_list` before trying again. That covers a deadline, a stopped process, too much output, an exit status the Server does not know and an answer it cannot read. The Server claims no idempotency.

## Calendars

A Tool that acts on a Calendar takes an explicit `calendar` argument (an ID, or else an exact name). When the call names none, the configured `default_calendar` is used. The explicit argument always wins and is never replaced by the default; with neither, a Tool answers `validation` rather than choosing a Calendar. `events_list` is the one Tool that can span all Calendars, and only when no default is set. Details: [docs/configuration.md](docs/configuration.md).

## Sessions and secrets

`login` and `logout` are the operator's own commands, run in a terminal, and nothing a Tool does can start them. The Backend asks for credentials itself; this program never reads, keeps or prints them. Each profile has its own Backend home under the Server's state directory, guarded by a lock so that concurrent refreshes cannot invalidate the session. Everything the Server prints passes through one redactor.

## Testing

Unit and integration tests use a fake Backend and recorded, scrubbed fixtures (`testdata/`); CI runs them on Linux and on Windows, and on macOS as a separate non-gating check (see [docs/development.md](docs/development.md)). Anything that touches a real Proton account uses only a dedicated test Calendar of a dedicated test account (the `calendar-dev` profile for `test/live`), never a personal account or a shared Calendar, and is opt-in. The writes have a live acceptance there that drives the Server over MCP as a client would, in `read-write` mode, on Events it creates itself with recognisable titles and always deletes again; it also checks that `read-only` mode serves only the read Tools. It never runs in CI. The Hermes package has its own tests (`test/hermesplugin`): its files against the Server's Tools, and install, enable and removal against a throwaway Hermes home when a `hermes` executable is present; they skip without one. Neither exercises a live Hermes conversation; that was done by hand and is recorded with its limits in [docs/hermes.md](docs/hermes.md#live-check).

## Deferred

- Reads report more than writes offer. `event_get` reports an Event's video call (its `provider` and link, or that there is none), and `event_get` and `events_list` report each attendee's `answer`; `events_list` marks the call `not_reported`, because the Backend's listing does not carry it. Changing attendees, adding a Meet link and answering an invitation are not offered as writes.
- Respond (answering an invitation) is not delivered. When it is, it will be a write Tool in `read-write` mode like `event_create`, `event_update` and `event_delete`.
- Moving an Event to another Calendar is deferred.
- A reminder at a clock time on an all-day Event is deferred. An offset before 00:00 of the first day works (`P1D`, `PT15H`) and reads back as written.
- Publication is not delivered yet. The Hermes package is delivered as files, a guide and tests only: this repository does not switch any host to it and does not retire or replace another calendar integration.
