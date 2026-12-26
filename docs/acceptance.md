# Acceptance checklists

These are how you perform the acceptance yourself. The unit tests use a fake Backend and recorded, scrubbed fixtures, among them recordings of the three writes and of the reads that follow them, made on a dedicated test account. The write Tools also have an opt-in live acceptance test (see [Live acceptance test](#live-acceptance-test)) that drives the Server over MCP against a dedicated test account; it never runs in CI, and its evidence is not kept in this repository. For the Tools and modes see [tools.md](tools.md).

## Read-only acceptance checklist

Start `claude` in the project where you added the Server (section 6 of [linux.md](linux.md)), approve the server, and ask it to call the Tools below. Each line says what you should see. Anything else is a finding.

1. **The server is connected.** In the Claude Code session, `/mcp` shows `proton-calendar` as connected. In `read-only` mode it advertises exactly five Tools, `calendar_get`, `calendars_list`, `event_get`, `events_list` and `health`, each annotated read-only (`readOnlyHint`).
2. **`health`, before signing in** (skip if you already ran `login`). The result has `"ok": true`, `mode` `read-only`, `backend.gate` `ok` and pinned and detected versions both `5.10.1`. `session.usable` is `false` with reason `auth_required` and the `login` command to run. This is a report, not an error.
3. **`health`, after `login`.** Same, with `session.usable` `true`.
4. **`calendars_list`.** Every Calendar of the account with its ID, kind, name and colour. The Calendar you set as `default_calendar` is among them.
5. **`calendar_get` with no arguments.** The `default_calendar`. If the account has a second Calendar, call it once more with `calendar` set to that Calendar's ID: that one is returned. If `default_calendar` names no Calendar, the answer is `not_found` naming the key, never a guess.
6. **`events_list` with no arguments.** (If the `default_calendar` has no Event in the next seven days, widen the range with `from` and `to`, or add one in Proton Calendar first; in `read-write` mode `event_create` adds one, see the write checklist below.) The Events of the `default_calendar` for today and the next six days, in your `default_zone`, ordered by start. Add `calendar`, `from` and `to` (dates `YYYY-MM-DD`, at most 93 days) to look elsewhere; add `keyword` to filter. If `next_cursor` is not null, pass it back as `cursor` with the same other arguments to get the next page.
7. **`event_get`** (needs an Event from step 6) with the `ref` of a row and the `calendar` (that row's `calendar_id`). The same Event as the row. For a repeating Event, one Occurrence.
8. **Nothing changes.** In `read-only` mode no Tool in the list creates, changes or deletes anything: asking Claude to change an Event can only fail because no such Tool exists, and the Backend is never started for a write.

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
12. **A Series update that drops an Occurrence change needs `drop_occurrence_changes`.** Create a weekly Series of four Occurrences and change the title of the second with `scope` `occurrence`. `event_update` of the Series (the reference `event_create` returned, `scope` `series`) with a new `start` time and no `drop_occurrence_changes` answers `validation` (field `drop_occurrence_changes`, reason `required`), lists the edited Occurrence, and changes nothing: the edited Occurrence is still there. The same call with `drop_occurrence_changes` `true` is made: all four Occurrences are at the new time and the edit is gone. Delete the Series.
13. **Back to read-only.** With `mode = "read-only"` (or the key removed) and a restart, `/mcp` shows exactly the five read Tools, and asking Claude to create, change or delete an Event can only fail because no such Tool exists.
14. **Nothing is left.** No Event with your test titles remains in the Calendar.

## Live acceptance test

`test/live` holds `TestAcceptWrites`, which does steps 1 to 14 above through a real Server process, as a client would, and in read-only mode checks that only the five read Tools are served and that they work. It builds the Server from the working tree into a temporary directory and starts it twice, once per configuration file, over stdio. It runs only with the build tag `live` and two environment variables, and it refuses to start unless the Profile is `calendar-dev`, the configuration is in `read-write` mode with `backend_path` set, and exactly one Calendar of the account is named `MCP Test`.

It creates and changes only Events whose title starts with `pcm-accept-` and a stamp of its own run, in that Calendar, and deletes only such Events that were not in the account before the run. A cleanup that runs even when a step fails sweeps four date windows (October 1 to December 15 of 2027 to 2030) for leftovers of the run, and fails if the Events in them are not what they were before the run. Its log holds step names and outcomes, never an ID or a reference.

Make two configuration files for the test Profile, outside the repository, that differ only in `mode`, and have the same `state_dir` (the one the `login` of that Profile used) and `backend_path` (the installed Backend):

```sh
PROTON_CALENDAR_MCP_LIVE=1 PROTON_CALENDAR_MCP_LIVE_WRITE=1 \
PROTON_CALENDAR_MCP_LIVE_CONFIG=/abs/path/read-write.toml \
PROTON_CALENDAR_MCP_LIVE_CONFIG_RO=/abs/path/read-only.toml \
go test -mod=readonly -tags live -count=1 -v -timeout 40m -run TestAcceptWrites ./test/live
```

The two Servers share the Profile's session and its lock, which is taken per Backend call, so they can run side by side. A run takes about two minutes: each Tool call starts the Backend and takes about a second.
