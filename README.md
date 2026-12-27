<p align="center">
  <img src="docs/assets/ezopek-mark.svg" alt="" width="120">
</p>

# proton-calendar-mcp

<p align="center">
An <a href="https://modelcontextprotocol.io">MCP</a> server that lets an AI assistant read, and optionally change, your Proton Calendar.
</p>

<p align="center">
  <a href="https://github.com/Ezopek/proton-calendar-mcp/actions/workflows/gate.yml"><img src="https://github.com/Ezopek/proton-calendar-mcp/actions/workflows/gate.yml/badge.svg?branch=main" alt="tests"></a>
  <a href="https://github.com/Ezopek/proton-calendar-mcp/releases/latest"><img src="https://img.shields.io/github/v/release/Ezopek/proton-calendar-mcp" alt="latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Ezopek/proton-calendar-mcp" alt="MIT licence"></a>
</p>

This is a community project. It is not affiliated with or endorsed by Proton AG. It does not talk to Proton itself: it drives [`proton-cli`](https://github.com/roman-16/proton-cli), a separate community command line by roman-16 under the MIT licence, which it calls its *Backend*. The Backend is pinned to one release and checked at every start.

## What it does

The Server is read-only unless you say otherwise.

- **Read** (the default): list your Calendars and the Events in a date range, and read one Event. These Tools never change anything.
- **Write** (opt in with `mode = "read-write"`): create, edit, reschedule and delete Events, including one Occurrence or a whole Series of a repeating Event. There is no preview or confirmation step, except that a change to a whole Series or to an Occurrence and the later ones that would drop single-Occurrence changes is refused until the call confirms it with `drop_occurrence_changes`; otherwise a call that passes its checks is carried out.

Reads report each attendee's answer to an invitation and, in `event_get`, the link and provider of an Event's video call. It deliberately does not offer attendees, Meet links, colours of its own, moving an Event to another Calendar, or answering an invitation as writes. Event titles, descriptions and call links come from Proton and from other people, so the Server returns them in a field marked `untrusted`, for the client to treat as data.

The Tools, their arguments and the limits of the writes are in [docs/tools.md](docs/tools.md).

## Platforms

| Platform | State |
|---|---|
| Linux (amd64) | Supported. Install guide: [docs/linux.md](docs/linux.md). |
| Windows (amd64) | Supported. Install guide: [docs/windows.md](docs/windows.md). |
| macOS (arm64, amd64) | Experimental. Install guide: [docs/macos.md](docs/macos.md). |

macOS is built and unit-tested on a GitHub-hosted macOS runner, but the maintainers have never run it live, and its binaries are not signed or notarised, so Gatekeeper blocks them on first start until you allow them ([docs/macos.md](docs/macos.md)). Bug reports are welcome. There is no Linux arm64 or Windows arm64 build. A platform is supported when the tests run on a GitHub-hosted runner of that OS in CI, each minor release passes a live acceptance run on that OS against a dedicated test account, and there is an install guide. Anything less is experimental.

## Install

Download the archive for your system and `SHA256SUMS` from the [Releases page](https://github.com/Ezopek/proton-calendar-mcp/releases). Verify the checksum and the build attestation of the archive. Then follow [docs/linux.md](docs/linux.md), [docs/windows.md](docs/windows.md) or [docs/macos.md](docs/macos.md); to build from source, see [docs/development.md](docs/development.md).

Do not update the Backend yourself (for example with its own `update` command): the Server refuses any other Backend. Take the next release instead; it carries the Server and the Backend that belong together.

## Configure and sign in

Create the configuration file first; `login` needs it. The "Configure" section of [docs/linux.md](docs/linux.md) (or [docs/windows.md](docs/windows.md), [docs/macos.md](docs/macos.md)) has a ready example, and [docs/configuration.md](docs/configuration.md) explains the keys.

Then sign in. Run this yourself, in a terminal. The Backend asks for what it needs there; nothing you type passes through this program.

```sh
"$PCM_DIR/proton-calendar-mcp" login
```

The session is kept in the Server's own state directory. `logout` ends it. Try it first with a dedicated test account if you can.

## Connect a client

The Server speaks MCP over stdio, so any MCP client that can start a local command can use it. With Claude Code:

```sh
cd /path/to/the/project/that/should/see/it
claude mcp add --transport stdio --scope project proton-calendar -- "$PCM_DIR/proton-calendar-mcp" serve
```

Start `claude` there, approve the server and check `/mcp`. For another client, register the command `"$PCM_DIR/proton-calendar-mcp" serve` the way that client expects.

Hermes Agent is one option: the `hermes/` directory is a small package that starts the same Server. See [docs/hermes.md](docs/hermes.md).

## Example

Once connected, you ask in plain words, for example:

> What is on my calendar next week? Which day has the most free time?

In `read-write` mode you can also ask:

> Move my dentist appointment on Thursday to the same time on Friday.

## Documentation

- [docs/tools.md](docs/tools.md): Tools, modes and the limits of the writes
- [docs/configuration.md](docs/configuration.md): the configuration file, and migrating from `proton-calendar-manager`
- [docs/linux.md](docs/linux.md), [docs/windows.md](docs/windows.md), [docs/macos.md](docs/macos.md) (experimental): install guides
- [docs/hermes.md](docs/hermes.md): the Hermes Agent package
- [docs/acceptance.md](docs/acceptance.md): the checklists to test an install by hand, and the live acceptance test
- [docs/backend.md](docs/backend.md): how the Backend is pinned and checked
- [docs/development.md](docs/development.md): building from source, tests and what CI checks
- [docs/releasing.md](docs/releasing.md): versioning and how releases are made
- [ARCHITECTURE.md](ARCHITECTURE.md): the design

## Related projects

- [proton-mail-mcp](https://github.com/Ezopek/proton-mail-mcp): an MCP server for Proton Mail.
- [proton-pass-mcp](https://github.com/Ezopek/proton-pass-mcp): an MCP server for Proton Pass.

## How this project is made

Most commits are written and reviewed by AI coding agents, under the maintainer's direction and review rules. The maintainer decides what is built and publishes each release. Each minor release is tested by hand against test accounts on Linux and Windows, not on macOS.

To report a problem or propose a change, see [CONTRIBUTING.md](CONTRIBUTING.md).

## Licence

MIT; see [LICENSE](LICENSE). Release archives also carry the licences of what they bundle in `THIRD_PARTY_NOTICES`.

Proton is a trademark of Proton AG.
