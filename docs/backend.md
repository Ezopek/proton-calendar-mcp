# The Backend pin

The Server drives the community `proton` command line (`roman-16/proton-cli`, MIT)
as its Backend. `backend.lock.json` pins one release; the gate refuses any
other version, and any binary whose SHA-256 differs from the lock, with one
exception: the dated `allow_unlocked_backend_until` setting (see
[configuration.md](configuration.md)) accepts a binary with another checksum
until the end of the UTC day it names. It relaxes the checksum only, never the
version check. Pinned: `linux/amd64`, `windows/amd64`, and, as an experimental platform, `darwin/arm64` and `darwin/amd64`.

Current pin: **v5.8.1** (published 2026-12-14). It replaced v5.6.0 (published 2026-11-23), which replaced v5.5.0 (published 2026-11-13); the fixtures recorded on v5.5.0 stay under `testdata/backend/v5.5.0/`, the ones recorded on v5.8.1 are under `testdata/backend/v5.8.1/`. v5.8.1 removes six Go advisories that `govulncheck -mode=binary` reported on v5.6.0: GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049, GO-2026-7051 and GO-2026-7052.

The macOS entries were added at v5.6.0 without moving the pin (they are re-pinned for v5.8.1 below): `checksums.txt.sig`
verifies against the same key, both macOS archives and the raw
`proton-cli_darwin_*` binaries match `checksums.txt`, and the archive members
(`proton`) hash to the lock. The macOS backend is pinned and unit-tested on a
GitHub-hosted macOS runner; the maintainers do not run it live.

## What was verified before pinning v5.8.1

- The release exists upstream, is not a draft or pre-release, and its tag
  `v5.8.1` is an annotated tag on commit `a63b31df0bb86b1fdac2ff036eb12911abc652d9`.
  The Linux binary reports `Version: 5.8.1` and `Revision: a63b31df0bb8` in `proton version`.
- Both Linux and Windows archives and both macOS archives hash to the values in
  `checksums.txt` and in the lock; the executables inside (`proton`,
  `proton.exe`) hash to the values listed for the raw `proton-cli_linux_amd64`,
  `proton-cli_windows_amd64.exe` and `proton-cli_darwin_*` binaries in
  `checksums.txt`, and to the lock. `go test` with
  `PROTON_CALENDAR_MCP_RELEASE_CHECK=1` repeats this against the public
  release (`internal/backendlock`, `tools/backendfetch`).
- `checksums.txt.sig` is a detached OpenPGP signature over `checksums.txt`. It
  verifies (`gpg --verify checksums.txt.sig checksums.txt`) against the RSA-4096
  key with fingerprint `90AD 153D B419 0D93 5361 6387 8B01 EDD0 48C0 91D0`. That
  key was taken from two upstream locations that are byte-identical:
  `internal/selfmanage/release-key.asc` at the `v5.8.1` tag, and the project's
  published `gpg.key` (the one used to sign its APT repository). No other
  party certifies the key, so this proves the files came from whoever holds
  that key, not who that is. The key is unchanged since v5.5.0: the file at the
  `v5.8.1` tag is byte-identical to the one at `v5.6.0`. The Windows and macOS
  executables were verified by checksum only; they were never run.
- `govulncheck -mode=binary` on the `linux/amd64` executable reports no
  vulnerability. The same check on v5.6.0 reports the six advisories named above.
- The help text of every `calendar` command was captured with
  `scripts/capture-help.sh` into `testdata/backend/v5.8.1/help/` and compared
  with the v5.6.0 capture: 49 command paths, and the only difference is
  `version.txt` (the version, the Go version and the revision). Every command and
  flag the read path uses is present with the same meaning.
- The JSON of the read and write commands was recorded again on v5.8.1 on a
  dedicated test account (the existing session worked; no sign-in was made) into
  `testdata/backend/v5.8.1/` (reads, `create`, `update`, `delete`) and compared
  with the v5.5.0 recordings. One change: every Event now has `event_id`, the bare
  Event ID, and its `id` is `<calendar>/<event>` (with `@<occurrence>` on an
  Occurrence of a Series). The Server reads `event_id` where it read `id`, so the
  Event references clients hold, the Tools' schemas and the error shapes are
  unchanged. The confirmations of `create`, `update` and `delete` have the same
  keys as before. The recordings left the account's Events as they were.
  The opt-in live acceptance (`test/live`, `TestAcceptWrites`) was not run for
  this change.

## The weekly check

Nothing else watches the pinned backend: it is not a Go dependency, so no
dependency updater sees it, and the gate's `govulncheck ./...` covers only the
Server's own Go code and modules, not the Backend executable. The workflow
`.github/workflows/backend-watch.yml` runs every Monday (05:17 UTC) and by hand,
on a GitHub-hosted runner, and always on the default branch. It installs
the `linux/amd64` backend with `tools/backendfetch` (archive and executable
hashes checked), runs `govulncheck -mode=binary` on the installed file, reads
the latest non-draft, non-pre-release upstream release and compares its tag with
the `tag` in `backend.lock.json`. It never changes the pin, pushes or opens a
pull request.

The result is one GitHub issue titled "Pinned backend: newer release or known
vulnerability". A difference of tags or a govulncheck finding creates it, or
updates its body when it is open, and adds a short comment (a notification) when
the latest release or the vulnerability list differs from what the open issue
stated; a clean run closes an open one with a comment
linking the run. If the fetch, a hash check, the release lookup or govulncheck
itself fails, the run fails and the issue is left alone. govulncheck is pinned
to an exact version in the workflow (`GOVULNCHECK_VERSION`); raise it by hand.

By hand: Actions, "backend-watch", "Run workflow". The decision and the text of
the issue are `tools/backendwatch`; it needs no GitHub, so
`go test ./tools/backendwatch` exercises it, and
`go run ./tools/backendwatch --latest-tag TAG --latest-url URL --govulncheck FILE
--issue-open=false --body-file OUT` prints the action (`create`, `update`,
`close` or `none`) for a recorded `govulncheck -mode=binary -format json` file.

When the issue opens, the pin is moved only by the operator:

- a newer release: follow "Moving the pin" below;
- a vulnerability: check whether an upstream release fixes it (the issue links
  each finding on pkg.go.dev) and file the pin move.

## Moving the pin

1. Download the archives and `checksums.txt` and `checksums.txt.sig` of the new
   release into empty directories; verify the signature and every checksum.
2. Update `backend.lock.json` (archive and executable hashes), then
   `scripts/capture-help.sh PATH/TO/proton testdata/backend/<tag>/help`, and
   review the diff of the help and of the Backend's JSON for the read path.
3. Run the tests, including the opt-in release check.
