# The Backend pin

The Server drives the community `proton` command line (`roman-16/proton-cli`, MIT)
as its Backend. `backend.lock.json` pins one release; the gate refuses any
other version, and any binary whose SHA-256 differs from the lock, with one
exception: the dated `allow_unlocked_backend_until` setting (see
[configuration.md](configuration.md)) accepts a binary with another checksum
until the end of the UTC day it names. It relaxes the checksum only, never the
version check. Pinned: `linux/amd64`, `windows/amd64`, and, as an experimental platform, `darwin/arm64` and `darwin/amd64`.

Current pin: **v5.6.0** (published 2026-11-23). It replaced v5.5.0 (published 2026-11-13); the fixtures recorded on v5.5.0 stay under `testdata/backend/v5.5.0/`.

The macOS entries were added at v5.6.0 without moving the pin: `checksums.txt.sig`
verifies against the same key, both macOS archives and the raw
`proton-cli_darwin_*` binaries match `checksums.txt`, and the archive members
(`proton`) hash to the lock. The macOS backend is pinned and unit-tested on a
GitHub-hosted macOS runner; the maintainers do not run it live.

## What was verified before pinning v5.6.0

- The release exists upstream, is not a draft or pre-release, and its tag
  `v5.6.0` is an annotated tag on commit `d1de5377e973a2d686c638bfba3693a2b13029f5`.
  The Linux binary reports `Revision: d1de5377e973` in `proton version`.
- Both archives hash to the values in `checksums.txt` and in the lock; the
  executables inside (`proton`, `proton.exe`) hash to the values listed for the
  raw `proton-cli_linux_amd64` and `proton-cli_windows_amd64.exe` binaries in
  `checksums.txt`, and to the lock. `go test` with
  `PROTON_CALENDAR_MCP_RELEASE_CHECK=1` repeats this against the public
  release (`internal/backendlock`, `tools/backendfetch`).
- `checksums.txt.sig` is a detached OpenPGP signature over `checksums.txt`. It
  verifies (`gpg --verify checksums.txt.sig checksums.txt`) against the RSA-4096
  key with fingerprint `90AD 153D B419 0D93 5361 6387 8B01 EDD0 48C0 91D0`. That
  key was taken from two upstream locations that are byte-identical:
  `internal/selfmanage/release-key.asc` at the `v5.6.0` tag, and the project's
  published `gpg.key` (the one used to sign its APT repository). No other
  party certifies the key, so this proves the files came from whoever holds
  that key, not who that is. The key is unchanged since v5.5.0: the file at the
  `v5.6.0` tag is byte-identical to the one at `v5.5.0`. The Windows executable was verified by checksum
  only; it was never run.
- The help text of every `calendar` command was captured with
  `scripts/capture-help.sh` into `testdata/backend/v5.6.0/help/` and compared
  with the v5.5.0 capture: 49 command paths, and the only difference is
  `version.txt` (the version and the revision). Every command and flag the read path uses
  (`calendar settings calendars list|get`, `calendar events list|get`, the
  global flags `--profile --config --output --quiet --no-input --no-log --zone
  --confirm`) is present with the same meaning.
- The three commands the write Tools use (`calendar events create`, `calendar events update` and `calendar events delete`) were run against a dedicated test account on v5.5.0 and their output recorded (`testdata/backend/v5.5.0/create`, `update` and `delete`). On v5.6.0 the read and write recordings were repeated into a scratch directory and compared with those: the JSON key sets and shapes of the create, update and delete recordings are identical, and the read recordings differ only where the account's own Events differ (the optional `rrule` of a reminder). The fixtures stay under `testdata/backend/v5.5.0/` as confirmed unchanged. The Server's write Tools were then run end to end over MCP on the dedicated test account, in the "MCP Test" Calendar, by the opt-in live acceptance (`test/live`, read-write and read-only), against the v5.6.0 Backend: it passed, and left the account's Events as it found them.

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
