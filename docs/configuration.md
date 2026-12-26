# Configuration

The Server reads one TOML file, once, at startup. This page describes what `internal/config` accepts. `serve`, `login` and `logout` load it; `version` and `doctor --gate-only` read no configuration.

## Where the file is

`--config <path>`, or by default `<user config dir>/proton-calendar-mcp/config.toml`:

| Platform | Default |
|---|---|
| Linux | `$XDG_CONFIG_HOME` or `~/.config`, plus `/proton-calendar-mcp/config.toml` |
| macOS | `~/Library/Application Support/proton-calendar-mcp/config.toml` |
| Windows | `%AppData%\proton-calendar-mcp\config.toml` |

The file is read exactly once and is at most 1 MiB. Nothing reloads it.

## Keys

Decoding is strict: an unknown key, a key of the wrong type, an out-of-range value, an invalid zone or a removed key (see below) refuses start. The refusal lists every problem by key name; it never repeats a value.

| Key | Type | Default | Rule |
|---|---|---|---|
| `profile` | string | required | `^[a-z0-9][a-z0-9-]{0,63}$`; one Server instance serves one Profile |
| `default_zone` | string | required | an IANA name such as `Europe/Warsaw`; not empty and not `Local` (the host zone is never the default); the zone a call uses when it names none: times are printed in it, and `event_create` reads a start or end given without an offset as wall-clock time in it (the call's `zone` overrides it) |
| `state_dir` | string | Linux and macOS `$XDG_STATE_HOME` or `~/.local/state`; Windows `%LOCALAPPDATA%`; plus `/proton-calendar-mcp` | absolute path, no `..` |
| `mode` | `read-only`, `read-write` | `read-only` | see below; any other value refuses start |
| `default_calendar` | string | unset | a Calendar ID or exact name (case-sensitive), not empty, at most 256 bytes, no control characters; see below |
| `ics_dir` | string | unset | absolute path |
| `debug` | bool | `false` | affects diagnostics only: quoted object names are kept; secrets are still masked |
| `log_file` | string | none (stderr only) | absolute, and under `<state_dir>/log` |
| `tool_deadline_s` | integer | `50` | 10 to 110; raise the client's own tool timeout together with it |
| `backend_path` | string | next to the Server | absolute path; the binary is still checked against the lock |
| `allow_unlocked_backend_until` | date `YYYY-MM-DD` | unset | relaxes only the checksum, never the version check; whether the date has passed is decided by the gate |
| `allow_env_overrides` | list of keys | empty | see below |

**Mode.** `read-only` is the default. In it no Tool that changes anything is registered or listed, and the Backend runner refuses every Backend command that is not a read, before it starts the Backend. `read-write` is where the Tools that change Calendar data are served as well. So far those are `event_create`, which creates one Event, `event_update`, which changes one, and `event_delete`, which deletes one; both modes serve the same read Tools. There is no preview, confirmation or approval step in either mode, except that `event_update` of a repeating Event with `scope` `series` or `following` is refused until the call carries `drop_occurrence_changes: true` when it would drop single-Occurrence changes: a Tool call otherwise does what it says, and `health` reports the mode. A write is a single attempt that the Server never repeats and that is not idempotent; when its outcome is unknown the answer is `outcome_unknown`, and the client checks with `events_list` before trying again. Two configuration files may name the same `profile` and `state_dir`, for instance one `read-only` for everyday use and one `read-write` for the live acceptance in `test/live`; their Servers share the Profile's session and take its lock one Backend call at a time.

**Default Calendar.** `default_calendar` is the Calendar a Tool uses when the call names none. A Calendar is named in a call by its `calendar` argument (an ID, or else an exact name), and that argument always overrides the default. The key is only text: it is not checked at startup, because the Calendars are not known then, but on each call that needs it, against the account's Calendars, by the same rule as `calendar`: an ID that matches wins, otherwise an exact name.

| Tool | Without `calendar` | With `calendar` |
|---|---|---|
| `calendar_get` | the default Calendar | that Calendar |
| `event_get` | looks for the Event in the default Calendar (the Event reference does not say which Calendar holds the Event: pass the `calendar_id` of the row you got the reference from) | looks in that Calendar |
| `events_list` | the default Calendar; every Calendar only when `default_calendar` is not set | that Calendar only |
| `event_create` (read-write mode only) | creates the Event in the default Calendar | creates it in that Calendar |
| `event_update` (read-write mode only) | changes the Event in the default Calendar | changes it in that Calendar |
| `event_delete` (read-write mode only) | deletes the Event in the default Calendar | deletes it in that Calendar |
| `calendars_list`, `health` | take no Calendar | take no Calendar |

While `default_calendar` is set, `events_list` cannot list every Calendar: pass `calendar` once per Calendar instead. When a call names no Calendar and `default_calendar` is not set, `events_list` lists every Calendar, and a Tool that acts on one Calendar, `event_create`, `event_update` and `event_delete` included, answer `validation` on `calendar` (reason `required`); it never picks a Calendar and changes nothing. A `default_calendar` that matches no Calendar answers `not_found`, and one that is the name of several Calendars answers `ambiguous` with the candidates; both name the key `default_calendar` and never its value, and both are fixed by correcting the key (an ID is never ambiguous) or by passing `calendar`. An explicit `calendar` that does not resolve is an error of its own and is never replaced by the default.

**Removed keys.** The earlier design of mutation policies is gone, and so are its keys: `policies` (and `policies.simple`, `.irreversible`, `.bulk`, `.outward`), `allow_loosen_gated_classes`, `write_allowlist`, `global_writes` and `preview_ttl_min`. A file that still has one, an `allow_env_overrides` list that names one, or an environment variable of one (`PROTON_CALENDAR_MCP_` plus the key) refuses start with an error that names it as no longer supported. Delete it, and set `mode` if the Server should write.

**The Pinned version and checksums are never configuration.** The lock (`backend.lock.json`) decides them. A key about the version, a checksum, a digest or a pin is refused with that explanation; so is any other unknown key.

## Environment variables

An ambient variable overrides nothing by default. The file opts in per key: `allow_env_overrides = ["tool_deadline_s", "mode"]` lets `PROTON_CALENDAR_MCP_TOOL_DEADLINE_S` and `PROTON_CALENDAR_MCP_MODE` override those two keys. The variable name is `PROTON_CALENDAR_MCP_` plus the key in upper case, dots as underscores. Any key above may be listed except `allow_env_overrides` itself. A listed variable is held to exactly the same rules as the file (ranges, the mode values, the zone check); a bad value is refused naming the variable, never its value. Other `PROTON_CALENDAR_MCP_*` variables are ignored, and their names (never values) are reported in the effective configuration.

## Hermes Agent

The Hermes package (`hermes/`, see [hermes.md](hermes.md)) starts the same `proton-calendar-mcp serve` with no `--config`, so the file is read from the default place above, per host. Hermes gives a stdio server a filtered environment (`PATH`, `HOME`, `USER`, `LANG`, `LC_ALL`, `TERM`, `SHELL`, `TMPDIR`), and passes on every `XDG_*` variable and `HERMES_HOME` of the Hermes process. So the default file and state directory follow the `XDG_*` variables of the Hermes process, which may differ from those of your shell; for a file elsewhere, give the Hermes entry `--config <path>` (and `state_dir` in that file) so that the result does not depend on the environment. `mode` means the same as for any client: Hermes sees the three write Tools only in `read-write`. Hermes' own per-Tool filters (`tools.include` and `tools.exclude` in its `mcp_servers` entry) are host configuration, not part of this file or of the Server.

## What this package does not do

`internal/config` only computes `state_dir`. Creating it and the location checks (mode 0700 / group-and-world-access check on Linux, the rule that a Windows `state_dir` stays inside the user profile, the WSL `drvfs`/`9p` refusal) are done by `serve` before the Backend starts.

## Migrating from `proton-calendar-manager`

The project was renamed from `proton-calendar-manager` to `proton-calendar-mcp`. An existing install needs these changes:

- **Executable:** the build output is now `proton-calendar-mcp` (from `./cmd/proton-calendar-mcp`). Rebuild, then point your client registration at the new path. The client-side registration name `proton-calendar` does not change.
- **Config and state directory:** the default directory name changed from `proton-calendar-manager` to `proton-calendar-mcp`, in both the config and the state location. Move the old directories to the new names, or keep them and pass `--config` and set `state_dir` to the old locations.
- **Environment variables:** the prefix changed from `PROTON_CALENDAR_MANAGER_` to `PROTON_CALENDAR_MCP_`. Rename every variable you set.
- **Git remote:** `git remote set-url origin https://github.com/Ezopek/proton-calendar-mcp.git`.
- **Hermes:** the package name is now `proton-calendar-mcp`; reinstall and enable it under that name.
