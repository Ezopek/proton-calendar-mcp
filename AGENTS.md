# AGENTS.md

Onboarding baseline for agents working in this repository. Read `README.md` first, then this file; `ARCHITECTURE.md` records the adopted design.

## Project state

This is an unofficial project and is not affiliated with Proton. The repository holds a Go module (`github.com/Ezopek/proton-calendar-manager`) with the imported server source, its tests, the license and the CI gate. Do not assume features beyond what you see in the tree.

## Local checks

Run the fast checks that are relevant to your change, with `-mod=readonly`:

- `go build ./...`
- `go vet ./...`
- `gofmt -l .` (must print nothing)
- `go test` for the packages you touched

The full gate is CI's job (`.github/workflows/gate.yml`). Do not run it in full on a shared execution host.

## Delivery

- `main` changes only through pull requests. Never push to `main`.
- Required checks: `gate` and `xreview`.
- Merge is rebase-only; keep history linear and commits atomic (Conventional Commits).
- Name branches `<ISSUE-ID>-<slug>`.
- Work in an isolated worktree outside the main checkout. Never switch, rename or reuse a branch that belongs to another workspace.
- Deployment and runtime activation belong to the operator. Do not deploy, restart services or change repository settings.

## Publication hygiene

Treat everything in this repository as if it may be published one day. Code, docs, commits and pull requests must not contain:

- internal proper names (hosts, people, assistants, internal tools or trackers);
- private host addresses;
- private account or runtime data;
- credentials of any kind.

Private values live in local configuration that is not committed. Use portable placeholders such as `<ISSUE-ID>` and generic wording such as "the operator".
