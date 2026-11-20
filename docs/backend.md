# The Backend pin

The Server drives the official `proton` command line (`roman-16/proton-cli`, MIT)
as its Backend. `backend.lock.json` pins one release; the gate refuses any
other version, and any binary whose SHA-256 differs from the lock, with one
exception: the dated `allow_unlocked_backend_until` setting (see
[configuration.md](configuration.md)) accepts a binary with another checksum
until the end of the UTC day it names. It relaxes the checksum only, never the
version check. Only `linux/amd64` and `windows/amd64` are pinned.

Current pin: **v5.5.0** (published 2026-11-13).

## What was verified before pinning v5.5.0

- The release exists upstream, is not a draft or pre-release, and its tag
  `v5.5.0` is an annotated tag on commit `191035f79e7e600dd0122e6e8f23a56616b53966`.
  The Linux binary reports `Revision: 191035f79e7e` in `proton version`.
- Both archives hash to the values in `checksums.txt` and in the lock; the
  executables inside (`proton`, `proton.exe`) hash to the values listed for the
  raw `proton-cli_linux_amd64` and `proton-cli_windows_amd64.exe` binaries in
  `checksums.txt`, and to the lock. `go test` with
  `PROTON_CALENDAR_MANAGER_RELEASE_CHECK=1` repeats this against the public
  release (`internal/backendlock`, `tools/backendfetch`).
- `checksums.txt.sig` is a detached OpenPGP signature over `checksums.txt`. It
  verifies (`gpg --verify checksums.txt.sig checksums.txt`) against the RSA-4096
  key with fingerprint `90AD 153D B419 0D93 5361 6387 8B01 EDD0 48C0 91D0`. That
  key was taken from two upstream locations that are byte-identical:
  `internal/selfmanage/release-key.asc` at the `v5.5.0` tag, and the project's
  published `gpg.key` (the one used to sign its APT repository). No other
  party certifies the key, so this proves the files came from whoever holds
  that key, not who that is. The Windows executable was verified by checksum
  only; it was never run.
- The help text of every `calendar` command was captured with
  `scripts/capture-help.sh` into `testdata/backend/v5.5.0/help/` and compared
  with the previous capture. Every command and flag the read path uses
  (`calendar settings calendars list|get`, `calendar events list|get`, the
  global flags `--profile --config --output --quiet --no-input --no-log --zone
  --confirm`) is present with the same meaning.
- The three commands the write Tools use (`calendar events create`, `calendar events update` and `calendar events delete`) were run against a development account and their output recorded (`testdata/backend/v5.5.0/create`, `update` and `delete`), and the Server's write Tools were run end to end over MCP on that account by the opt-in live acceptance (`test/live`).

## Moving the pin

1. Download the archives and `checksums.txt` and `checksums.txt.sig` of the new
   release into empty directories; verify the signature and every checksum.
2. Update `backend.lock.json` (archive and executable hashes), then
   `scripts/capture-help.sh PATH/TO/proton testdata/backend/<tag>/help`, and
   review the diff of the help and of the Backend's JSON for the read path.
3. Run the tests, including the opt-in release check.
