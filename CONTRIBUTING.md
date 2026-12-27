# Contributing

Thank you for looking at this project. It is a community project, not affiliated with or endorsed by Proton AG.

## How this project is made

Most commits are written and reviewed by AI coding agents, under the maintainer's direction and review rules. The maintainer decides what is built and publishes each release.

## Before you start

- **Open an issue first.** Describe the problem or the change you have in mind, so it can be agreed before anyone writes code. The issue forms are shared by every repository of the account.
- **Small fixes** such as a typo or a broken link may come straight as a pull request.
- The maintainer may carry an agreed change in his own pull request, keeping the contributor's authorship.
- Security problems go through private vulnerability reporting, not through an issue; see the repository's Security tab.

## AI-assisted contributions

They are allowed, with a one-line disclosure in the pull request or issue (for example "written with the help of an AI assistant"). You must understand the change and answer for it. Agents that open issues or pull requests without a person reading each one are not accepted.

## Conduct

Be civil and stay on the subject. The maintainer may hide comments or block accounts that are not.

## Scope

This server gives an MCP client access to a Proton Calendar through the pinned `proton-cli` Backend. It is read-only by default; creating, editing and deleting Events needs `mode = "read-write"`.

It deliberately does not offer:

- attendees, Meet links, a colour of its own for an Event, moving an Event to another Calendar, or answering an invitation as writes (reads do report attendees' answers and the video call);
- a preview or confirmation step for writes;
- a Backend other than the pinned one;
- Linux arm64 or Windows arm64 builds.

The Tools and the limits of the writes are in [docs/tools.md](docs/tools.md). To build and test, see [docs/development.md](docs/development.md); changes are delivered as pull requests, rebased onto `main`, with Conventional Commit messages.
