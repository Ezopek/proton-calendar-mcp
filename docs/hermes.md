# Using the Server from Hermes Agent

The `hermes/` directory of this repository is a small [Agent Plugins v1](https://agent-plugins.org) package for [Hermes Agent](https://hermes-agent.nousresearch.com). It holds three things and nothing else:

- `plugin.json`, the package manifest;
- `mcp.json`, which tells Hermes to start `proton-calendar-manager serve` as an MCP server over stdio;
- `skills/proton-calendar/SKILL.md`, a skill that tells the model what the Tools do.

The package contains no Calendar, Event, reference or permission logic, no Python and no binary. Hermes starts the same Go Server that Claude Code uses, so there is one implementation, one set of Tools and one `mode` setting. Using the Server from Claude Code is unchanged ([README](../README.md#5-add-the-server-to-claude-code)).

## What was checked

| | |
|---|---|
| Hermes Agent documentation | the "Portable Agent Plugins v1 packages" section of the developer guide to plugins and the MCP page of the user guide ([plugins](https://hermes-agent.nousresearch.com/docs/developer-guide/plugins/)) |
| Hermes Agent build | `0.23.2+65.g8cfc4c2` (2026.9.24): a build 65 commits after the v0.23.2 release, read from the installed source and run on Linux with `hermes plugins install`, `enable`, `disable`, `remove`, `list`, `show`, `doctor`, `validate` and `hermes mcp test` |

What those say, and what the test in `test/hermesplugin` relies on:

- `hermes plugins install` takes a Git source with an optional `#subdirectory`, and a portable package is installed **disabled** until `hermes plugins enable <name>`.
- `mcp.json` may hold stdio servers. `command` is one executable token, never run through a shell, and is either a bare name found on `PATH` or a path starting with `./` inside the package. An absolute path is refused, so the package uses the bare name and the Server must be on `PATH` for the Hermes process.
- A server in `config.yaml` under `mcp_servers` with the same name as a package's server wins over the package's entry.
- Hermes gives a stdio server a filtered environment: `PATH`, `HOME`, `USER`, `LANG`, `LC_ALL`, `TERM`, `SHELL` and `TMPDIR`, every `XDG_*` variable of the Hermes process, `HERMES_HOME`, plus what the entry sets. The Server therefore reads its configuration from the default location, which follows `XDG_CONFIG_HOME` when the *Hermes process* has it set, else `~/.config`. A Hermes started by a service manager may not have the `XDG_*` variables of your shell: if the file lives in a non-default place, give the manual entry `--config <path>` below so that the result does not depend on the environment.

**Versions.** The package needs a Hermes that installs Agent Plugins v1 packages (`hermes plugins install` from a Git source, and `plugin.json` / `mcp.json` / `skills/`). That was verified on the build above only. On a Hermes without it, or if the package format changes, the manual entry in [Without the package](#without-the-package) does the same job and needs only the `mcp_servers` block that every Hermes with an MCP client has.

## Prerequisites

1. The Server and its Backend are installed, configured and signed in as the README says (steps 1 to 4 of [Install on Linux](../README.md#install-on-linux)). `proton-calendar-manager doctor --gate-only` exits 0.
2. `proton-calendar-manager` is on the `PATH` of the **Hermes process**. A service manager often starts Hermes with a shorter `PATH` than your shell. A symbolic link is enough; the Server finds the Backend next to the real file, or at `backend_path`:

   ```sh
   ln -s "$PCM_DIR/proton-calendar-manager" "$HOME/.local/bin/proton-calendar-manager"
   ```

3. The configuration file is in the default place (`$XDG_CONFIG_HOME` if the Hermes process has it set, else `~/.config`, plus `/proton-calendar-manager/config.toml`), because Hermes starts the Server as `proton-calendar-manager serve` with no `--config`. The file is per host and is not part of the package. Another place needs the manual entry.

If you cannot meet 2 or 3, you do not have to give up the package: [Keep the package for its skill](#keep-the-package-for-its-skill) describes how to keep it installed and point Hermes at the Server with an absolute path.

## Choose read-only or read-write

`mode` in the configuration file decides, exactly as for Claude Code ([configuration](configuration.md)):

- `mode = "read-only"` (the default): the model gets five Tools, `health`, `calendars_list`, `calendar_get`, `events_list` and `event_get`. Nothing can change the Calendar.
- `mode = "read-write"`: also `event_create`, `event_update` and `event_delete`. A write that passes its checks is carried out at once.

A running Hermes keeps its Server until it stops, so after changing `mode` restart Hermes: a new Hermes process starts a new Server, which reads the file again. A one-off `hermes chat` can leave a background gateway process running; that process keeps its Server and so its `mode` until it is stopped, and a later `hermes chat` reuses it. Claude Code and Hermes that use the same file get the same mode. For different modes or different Proton accounts, use the manual entry with a file of its own.

## Install, enable, verify

```sh
hermes plugins install ssh://git@github.com/Ezopek/proton-calendar-manager.git#hermes --no-enable
hermes plugins enable proton-calendar-manager
```

`owner/repo#hermes` works as well when the repository is reachable over HTTPS. Start a new Hermes session or restart the gateway afterwards.

Verify:

1. `hermes plugins list` shows `proton-calendar-manager` as enabled, and `hermes plugins doctor proton-calendar-manager` passes.
2. In a new session (`hermes mcp list` and `hermes tools list` show only servers from `config.yaml`, not the package's) the model has the Tools `mcp__proton_calendar__health`, `..._calendars_list`, `..._calendar_get`, `..._events_list` and `..._event_get`, plus the three write Tools if (and only if) `mode` is `read-write`. The skill is listed as `proton-calendar-manager:proton-calendar`.
3. Ask for `health`: it reports the `mode` you chose, `backend.gate` `ok` and `session.usable` `true` (see the [acceptance checklists](../README.md#read-only-acceptance-checklist)).

## Limit the Tools on the Hermes side

Which Tools the model may see is also a Hermes setting. It is host configuration and belongs to whoever configures the host; the product has no part in it and does not check it. Hermes filters per server in `config.yaml` with `tools.include` and `tools.exclude` (names as the Server lists them). Because a `config.yaml` server of the same name replaces the package's entry, a filter needs the entry spelled out:

```yaml
mcp_servers:
  proton-calendar:
    command: proton-calendar-manager
    args: [serve]
    tools:
      exclude: [event_delete]
```

## Without the package

This is the supported fallback when the package cannot be installed. Do not install the package for this set-up: with an entry of the same name the `config.yaml` entry wins, but one source is clearer. If you do want the package, for its skill, see [Keep the package for its skill](#keep-the-package-for-its-skill).

```yaml
mcp_servers:
  proton-calendar:
    command: proton-calendar-manager
    args: [serve]
    # args: [serve, --config, /absolute/path/to/hermes.toml]   # a file of its own
```

Restart Hermes. `hermes mcp test proton-calendar` starts the Server and lists its Tools (five or eight). The skill is not installed this way: copy `hermes/skills/proton-calendar` into the Hermes skills directory if you want it.

## Keep the package for its skill

Use this when the package can be installed but its server entry cannot work as shipped: the Server is not on the `PATH` of the Hermes process, or its configuration file is not in the default place. The package's `mcp.json` can only use a bare command name, and Hermes refuses an absolute path there. A `config.yaml` entry has no such limit, so:

- keep the package installed and enabled, for its skill;
- add an entry under `mcp_servers` in `config.yaml` with the **same name** as the package's server (`proton-calendar`), an absolute `command` and `--config <path>`. That entry wins over the package's, so Hermes starts the Server you named, and the package contributes only the skill.

```yaml
mcp_servers:
  proton-calendar:
    command: /absolute/path/to/proton-calendar-manager
    args: [serve, --config, /absolute/path/to/config.toml]
```

Add the entry **before** you enable the package. Until it exists, an enabled package makes Hermes try its own bare `proton-calendar-manager` command from `PATH`, which fails if the Server is not there. If the package is already enabled, add the entry and restart Hermes. Then verify as above: `hermes mcp test proton-calendar` starts the Server and lists its Tools, and the skill is listed as `proton-calendar-manager:proton-calendar`. Tool filters (`tools.exclude`) go into the same entry.

## Disable, remove, roll back

```sh
hermes plugins disable proton-calendar-manager     # keep it installed, stop using it
hermes plugins remove proton-calendar-manager      # take it away
```

Restart Hermes. After `remove`, `config.yaml`, other MCP servers, sessions and credentials of Hermes are as they were before the install, except for the empty `plugins` lists and version marker that Hermes writes on its own; the test below checks this. Hermes keeps a data directory for the package (`plugin-data/agent-plugin-proton-calendar-manager-…`) that holds nothing of the Server's and can be deleted. For the manual entry, delete the `proton-calendar` block and restart. If you kept the package for its skill, delete that block as well as removing the package: the entry would otherwise outlive it.

Nothing here touches the Server's installation, its configuration, its Backend or its signed-in session. To go back to a read-only setup, set `mode = "read-only"` and restart Hermes. `logout` and deleting `$PCM_DIR` are described in the README.

## Test

`go test ./test/hermesplugin` checks the package files against the Server (no `hermes` needed) and, when a `hermes` executable is on `PATH` and `git` is available, runs install, enable, disable and remove, and the manual entry, against a **throwaway Hermes home** it creates in a temporary directory. The home is seeded with other MCP servers, a settings file, a session file and a credentials file, and the test fails if any of them differs after install or after removal. It sets `HOME` and `HERMES_HOME` to that directory, so it never reads or writes an existing Hermes profile, gateway, session or credential. It needs no Proton account: the Server is started without a Backend and only lists its Tools, and the package is installed from a local Git repository the test creates. The one network use is Hermes' own: the first Hermes command in a new Hermes home builds a Python runtime there (about 470 MB, removed with the temporary directory) and fetches its dependencies. Without `hermes` on `PATH` the Hermes tests skip, and the others (the package files against the Server's Tools, and the command of `mcp.json` run as Hermes runs it) need neither.

## Live qualification

The package was run in real Hermes conversations twice, on 2026-11-20, once on a development account and once on an automation account. Each time it used a Hermes home made for the run (nothing of an existing profile, gateway or credential was read or changed), the Server built from the then-current revision, the pinned Backend v5.5.0 and the Hermes build named above, with a model from the operator's existing subscription, a dedicated test Calendar and synthetic Events only. The tool filter was `-t skills,proton-calendar`.

What both runs showed:

- **Read-only:** the model saw exactly the five read Tools, listed the Calendars, listed Events of the test Calendar by naming it, passed a returned reference to `event_get` and got a matching Event, and said it could not create or delete anything (no write Tool).
- **Read-write:** the model saw all eight Tools. In the test Calendar it created a timed Event with a push reminder, edited its title and location, rescheduled it, turned it into an all-day Event with `all_day` and `end` only, created an all-day Event, created an annual Event (`FREQ=YEARLY`) and read back its recurrence and its next occurrence, then deleted everything it had made (the series with `scope: series`). Every step was confirmed by an `event_get` or `events_list` readback, and the Events of the two months touched were identical before and after.
- **Removal:** `hermes plugins remove` took the package out; `config.yaml` kept only the empty `plugins` lists and the version marker, and a new session had no Calendar Tool or skill.

The development-account run used Server `0.0.0-dev+6ed2f2f` and the account's existing session. The automation-account run used Server `0.0.0-dev+a76e169`, a Backend session made for it in a state directory of its own, and a test Calendar that held no Events beforehand. The Server's `login` stopped at an interactive challenge that only a person could complete, so the sign-in was finished by a person; the model login was a separate, isolated one. For the read-only conversation one synthetic Event was created beforehand with a direct Server call (the Calendar was empty), and it was deleted in the read-write conversation with the others. Both runs also checked, with checksums, that the main Hermes configuration and the Server and Backend installed for everyday use were unchanged.

Not qualified, or found on the way:

- Hermes asked for no approval before a write; a stale background gateway kept the previous `mode` (see above).
- `following` scope, a series change of time given by an occurrence reference (a validation error) and `outcome_unknown` handling were not exercised live; `outcome_unknown` is never retried and a write is not idempotent.
- Windows was not exercised live.
- Each run used one model, one Hermes build and short conversations guided by explicit prompts; they show that the package works, not how often a model gets it right.
- The two runs above did not run the existing calendar integration. A third run, on 2026-11-20, did: it ran that integration in a conversation of the same isolated Hermes home, on the automation account's test Calendar, and compared its outcomes with the package's. Reads, timed create, edit and reschedule, all-day create and an annual series behaved comparably; its advance reminder is not available, its delete failed in that run because the Backend CLI wanted an explicit confirmation flag it did not pass, an all-day Event is returned with an exclusive end timestamp instead of inclusive dates, and a yearly Event is a set of separate per-year Events instead of one recurring Event. That run found no operation of the bounded baseline that only the existing integration can do, and it is evidence for a later operator decision, not a decision: nothing here switches a host to the package or retires another integration.
