# Configuration

The Server reads one TOML file, once, at startup. This page describes what `internal/config` accepts. `serve` loads it at startup; `version` and `doctor --gate-only` read no configuration.

## Where the file is

`--config <path>`, or by default `<user config dir>/proton-calendar-manager/config.toml`:

| Platform | Default |
|---|---|
| Linux | `$XDG_CONFIG_HOME` or `~/.config`, plus `/proton-calendar-manager/config.toml` |
| Windows | `%AppData%\proton-calendar-manager\config.toml` |

The file is read exactly once and is at most 1 MiB. Nothing reloads it.

## Keys

Decoding is strict: an unknown key, a key of the wrong type, an out-of-range value, an invalid zone or a removed key (see below) refuses start. The refusal lists every problem by key name; it never repeats a value.

| Key | Type | Default | Rule |
|---|---|---|---|
| `profile` | string | required | `^[a-z0-9][a-z0-9-]{0,63}$`; one Server instance serves one Profile |
| `default_zone` | string | required | an IANA name such as `Europe/Warsaw`; not empty and not `Local` (the host zone is never the default) |
| `state_dir` | string | Linux `$XDG_STATE_HOME` or `~/.local/state`; Windows `%LOCALAPPDATA%`; plus `/proton-calendar-manager` | absolute path, no `..` |
| `mode` | `read-only`, `read-write` | `read-only` | see below; any other value refuses start |
| `ics_dir` | string | unset | absolute path |
| `debug` | bool | `false` | affects diagnostics only: quoted object names are kept; secrets are still masked |
| `log_file` | string | none (stderr only) | absolute, and under `<state_dir>/log` |
| `tool_deadline_s` | integer | `50` | 10 to 110; raise the client's own tool timeout together with it |
| `backend_path` | string | next to the Server | absolute path; the binary is still checked against the lock |
| `allow_unlocked_backend_until` | date `YYYY-MM-DD` | unset | relaxes only the checksum, never the `-ezop.N` version check; whether the date has passed is decided by the gate |
| `allow_env_overrides` | list of keys | empty | see below |

**Mode.** `read-only` is the default. In it no Tool that changes anything is registered or listed, and the Backend runner refuses every Backend command that is not a read, before it starts the Backend. `read-write` serves the Tools that change Calendar data as well. There is no preview, confirmation or approval step in either mode: a Tool call does what it says, and `health` reports the mode.

**Removed keys.** The earlier design of mutation policies is gone, and so are its keys: `policies` (and `policies.simple`, `.irreversible`, `.bulk`, `.outward`), `allow_loosen_gated_classes`, `write_allowlist`, `global_writes` and `preview_ttl_min`. A file that still has one, an `allow_env_overrides` list that names one, or an environment variable of one (`PROTON_CALENDAR_MANAGER_` plus the key) refuses start with an error that names it as no longer supported. Delete it, and set `mode` if the Server should write.

**The Pinned version and checksums are never configuration.** The lock (`backend.lock.json`) decides them. A key about the version, a checksum, a digest or a pin is refused with that explanation; so is any other unknown key.

## Environment variables

An ambient variable overrides nothing by default. The file opts in per key: `allow_env_overrides = ["tool_deadline_s", "mode"]` lets `PROTON_CALENDAR_MANAGER_TOOL_DEADLINE_S` and `PROTON_CALENDAR_MANAGER_MODE` override those two keys. The variable name is `PROTON_CALENDAR_MANAGER_` plus the key in upper case, dots as underscores. Any key above may be listed except `allow_env_overrides` itself. A listed variable is held to exactly the same rules as the file (ranges, the mode values, the zone check); a bad value is refused naming the variable, never its value. Other `PROTON_CALENDAR_MANAGER_*` variables are ignored, and their names (never values) are reported in the effective configuration.

## What this package does not do

`internal/config` only computes `state_dir`. Creating it and the location checks (mode 0700 / group-and-world-access check on Linux, the rule that a Windows `state_dir` stays inside the user profile, the WSL `drvfs`/`9p` refusal) are done by `serve` before the Backend starts.
