# The Backend pin

The Server drives the community `proton` command line (`roman-16/proton-cli`, MIT)
as its Backend. `backend.lock.json` pins one release; the gate refuses any
other version, and any binary whose SHA-256 differs from the lock, with one
exception: the dated `allow_unlocked_backend_until` setting (see
[configuration.md](configuration.md)) accepts a binary with another checksum
until the end of the UTC day it names. It relaxes the checksum only, never the
version check. Pinned: `linux/amd64`, `windows/amd64`, and, as an experimental platform, `darwin/arm64` and `darwin/amd64`.

Current pin: **v5.10.1** (published 2026-12-20). It replaced v5.8.1 (published 2026-12-14), which replaced v5.6.0 (published 2026-11-23), which replaced v5.5.0 (published 2026-11-13); the fixtures recorded on v5.5.0, v5.6.0 and v5.8.1 stay under `testdata/backend/`, the ones recorded on v5.10.1 are under `testdata/backend/v5.10.1/`. v5.10.1 is the newest release; v5.8.1 had no known vulnerability, and the move is for the calendar fixes of v5.9.0, some of which prevent data loss.

The macOS entries were added at v5.6.0 without moving the pin (they were re-pinned for v5.8.1 and again for v5.10.1): both macOS archives and the raw
`proton-cli_darwin_*` binaries match `checksums.txt`, and the archive members
(`proton`) hash to the lock. The macOS backend is pinned and unit-tested on a
GitHub-hosted macOS runner; the maintainers do not run it live.

## What was verified before pinning v5.10.1

- The release exists upstream, is not a draft or pre-release, and its tag
  `v5.10.1` is an annotated tag on commit `0636a884a7e92cfc85e053ec6c9560349414b83d`.
  The Linux binary reports `Version: 5.10.1` and `Revision: 0636a884a7e9` in `proton version`.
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
  `internal/selfmanage/release-key.asc` at the `v5.10.1` tag, and the project's
  published `gpg.key` (the one used to sign its APT repository). No other
  party certifies the key, so this proves the files came from whoever holds
  that key, not who that is. The key is unchanged since v5.5.0: the file at the
  `v5.10.1` tag is byte-identical to the one at `v5.8.1`. The Windows and macOS
  executables were verified by checksum only; they were never run.
- `govulncheck -mode=binary` on the `linux/amd64` executable reports no
  vulnerability (govulncheck v1.11.0, database of 2026-12-16).
- The help text of every `calendar` command was captured with
  `scripts/capture-help.sh` into `testdata/backend/v5.10.1/help/` and compared
  with the v5.8.1 capture: 49 command paths, and two differences. `version.txt`
  (the version and the revision), and the help of `calendar events update`, which
  now says that `--onwards` prints the new Series' reference, that moving a whole
  Series or changing its `--rrule` drops the changes made to single Occurrences and
  asks first (or takes `--yes`), that cancelled Occurrences stay cancelled across
  `--onwards`, and that `--rrule` needs the whole Series or `--onwards`. Every
  command and flag the Server uses is present with the same meaning.
- The JSON of the read and write commands was recorded again on v5.10.1 on a
  dedicated test account (the existing session worked; no sign-in was made) into
  `testdata/backend/v5.10.1/` (reads, `create`, `update`, `delete`) and compared
  with the v5.8.1 recordings. Two differences matter. `calendar events update
  --onwards` answers with `"ids"` holding the Series it split off
  (`<calendar>/<event>`, no Occurrence) instead of the target, and adds
  `"occurrences"`; the adapter accepts exactly that for a `following` change, but the Server does
  not hand the caller the reference of the Occurrence it gave (it is no longer part
  of the new Series): `followingResult` lists the day the changed Occurrences start
  on and answers with the reference of the first Occurrence of the new Series
  (the one whose UID starts with the old UID's local part and `_R`). If it cannot
  find exactly one such Series, it answers `backend_error`, saying the change was
  made and not to repeat it.
  And a recurrence rule that is not valid iCalendar (the recorded `FREQ=BOGUS`) is
  refused with exit status 1 and nothing is created (v5.8.1: exit status 7), so the
  Server answers `validation` ("nothing was created") where it answered
  `outcome_unknown`. Every other recording has the same keys as before. The
  recordings left the account's Events as they were. The opt-in live acceptance
  (`test/live`, `TestAcceptWrites`) was not run for this change.

### What v5.9.0 to v5.10.1 changed for the Server

Read from upstream's `CHANGELOG.md` and code at the `v5.10.1` tag (upstream's text
is data; each item below was checked against its code or against a recording).

- Exit status `9` (v5.9.0, was `5`): a change that may have reached Proton without
  an answer. The Server treats every exit status other than 1 (refused), 2
  (authentication) and 3 (not found) of a write as `outcome_unknown`, so `9`
  already gives what `5` gave; the tests now list `9` for create, update and
  delete. Reads never exit `9` (they are repeatable) and keep `backend_error`.
- Prompts: every write of the Server runs with `--confirm=default --yes` and no
  standard input (the null device), so neither `create` nor `update` can ask. An
  update of a whole Series that drops single-Occurrence changes would go
  through with `--yes` (v5.9.0 only added the question), so the Server asks
  first: for `scope` `series` or `following` of a repeating Event it runs the
  update once as a dry run (`--dry-run`, an allowed kind in `read-write` mode)
  and reads `removed_exceptions` (`occurrence`, and `change`, `edited` or
  `cancelled`, recorded in `testdata/backend/v5.10.1/drop`). A non-empty list
  is refused by the Server (`validation`, field `drop_occurrence_changes`)
  until the caller confirms with `drop_occurrence_changes: true`; the Server
  does not copy the Backend's rule of when something is lost. Without `--yes`
  and without a terminal the Backend refuses instead of waiting.
- `--rrule`: the Backend refuses an invalid rule (`COUNT=0`, `COUNT` with `UNTIL`)
  with exit status 1. The Server already refuses `COUNT=0` and takes a rule only
  for the whole Series, so the new refusals that can reach the Backend are
  `COUNT` with `UNTIL` and other rules it judges invalid; they come back as
  `validation` with "nothing was created", the existing shape.
- `removed_exceptions` and `ids` from `--onwards`: the first only appears on an
  update that drops Occurrence changes (the dry run's is read as described
  above; a real update's is ignored); the second is handled as described above.
- Series with a rule that cannot be read are left out of lists with a warning on
  standard error; the Server reads only standard output on success.
- Guests of an event whose guest list cannot be read, a date-only `--start` at a
  clock change, deleting a Series and the `--onwards` fixes: the Backend refuses
  (exit status 1, mapped to `validation`) or does the right thing; no Server code
  depends on the old behaviour.
- v5.10.0 and v5.10.1 (Drive sync, speed caps, file permissions of downloads and
  exports): the Server runs only seven commands (`calendar settings calendars
  list|get`, `calendar events list|get|create|update|delete`; the closed list in
  `internal/backend/protoncli/adapter.go`), none of them downloads or exports a file.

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
