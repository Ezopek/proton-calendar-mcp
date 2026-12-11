# Releasing

Releases are published only as GitHub Releases; there is no changelog file.

## Versioning

Versions follow SemVer, with a rule for 0.x. The public contract is: the MCP tool names, parameters and result shapes; the configuration keys
and their meaning, the flags and environment variables, and the default mode (read-only); the archive layout and the paths the install docs
rely on; the list of supported platforms; and the need to sign in again or to migrate state by hand.

| Change | Before 1.0 | From 1.0 |
|---|---|---|
| Bug fix, security fix, Go or dependency bump, documentation fix in the archive; contract unchanged | patch | patch |
| Backend pin move with no user-visible behaviour change | patch | patch |
| New tool, new optional parameter, new platform (also an experimental one), backend pin move with a change in behaviour | minor | minor |
| Breaking the contract: removing or renaming a tool or a configuration key, changing the default mode, dropping a supported platform, requiring a new sign-in | minor, with a **Breaking** section in the notes | major |

When in doubt, pick the higher number. A minor release needs live acceptance ([acceptance.md](acceptance.md)). A patch release needs the gate
and the smoke test; if it moves the backend pin, it also needs live acceptance. Experimental platforms are not part of the contract: removing
one is a minor release.

For a user before 1.0: a patch release is a safe drop-in replacement; for a minor release, read the notes and follow any Breaking steps.

1.0 is decided once per project, when (a) the public contract is documented in `docs/`, (b) every supported platform has passed live
acceptance on the current minor, and (c) no breaking change is planned. Versions are independent per repository. The `ContractVersion` in the
`health` tool is a separate marker of the tool contract, not the release version.

## Steps

1. The maintainer pushes the tag `vX.Y.Z` on a commit of `main` whose gate is green. Pushing the tag starts `.github/workflows/release.yml`,
   and only a tag push does. It refuses any other tag form and any commit that is not on `main`.
2. The binary version comes only from the tag, without the `v` (tag `v0.2.0` gives `0.2.0`): `scripts/release.sh X.Y.Z dist` passes it with
   `-X main.version`. The source default is `0.0.0-dev`.
3. `scripts/release.sh` builds, for `linux/amd64`, `darwin/arm64` and `darwin/amd64` (`tar.gz`) and `windows/amd64` (`zip`), the archive `proton-calendar-mcp_<version>_<os>_<arch>`
   holding one directory of the same name with the server, the locked backend (`tools/backendfetch`), `LICENSE`, `README.md`,
   `THIRD_PARTY_NOTICES` (`tools/notices`) and `docs/`. It writes `SHA256SUMS` beside the archives.
4. The workflow smoke-tests the Linux archive (the macOS archives are unsigned, unsmoked and never run on the release runner): `doctor --gate-only`, then `version`, which must print exactly the tag without `v`. It then
   checks `SHA256SUMS`, attaches a build provenance attestation to every archive and creates a **draft** release. Its notes are a one-line
   placeholder with `TODO`, not generated notes: a generated list holds pull request titles, which can carry internal identifiers.
5. The maintainer replaces the placeholder with hand-written notes in English (template below), runs the checklist and publishes the draft.
   Releases are immutable: a mistake is fixed by the next patch release, not by editing.

## Release notes template

No `#` headings, short.

```text
<One sentence: what this release is.>

**Changes**
- Breaking: ... (only if any; before 1.0 this is a minor release)
- New: ...
- Fixed: ...
- Security: ... (advisory IDs, for example GO-2026-7052)

**Backend:** proton-cli <version as in backend.lock.json> (<unchanged | changed: one line on what users notice>)
**Platforms:** <supported platforms> (supported); <experimental platforms, if any> (experimental)
**Update:** <"Replace the folder" or the manual steps>

**Verify a download**
- `sha256sum --ignore-missing -c SHA256SUMS` (macOS: `shasum -a 256 <file>`; Windows: compare `Get-FileHash -Algorithm SHA256 <file>` with its line)
- `gh attestation verify <archive> -R Ezopek/proton-calendar-mcp`

**Install:** [Linux](https://github.com/Ezopek/proton-calendar-mcp/blob/vX.Y.Z/docs/linux.md) · [Windows](https://github.com/Ezopek/proton-calendar-mcp/blob/vX.Y.Z/docs/windows.md) · [macOS, experimental](https://github.com/Ezopek/proton-calendar-mcp/blob/vX.Y.Z/docs/macos.md)

This is a community project, not affiliated with or endorsed by Proton AG. Proton is a trademark of Proton AG.
```

## Checklist before publishing

- The gate is green on the tagged commit.
- Live acceptance is done, if the release is a minor one or moves the backend pin.
- All assets and attestations are present, and the smoke test passed, version check included.
- The notes hold no `TODO` and no internal names (task identifiers, tool or assistant names, hostnames, private paths; see the Publication
  hygiene rules in [AGENTS.md](../AGENTS.md)).
- The links in the notes point at the tag.
- The number matches the versioning rules above.
- On a minor release, the Versioning section above still matches the maintainer's general standard.

How to install from an archive: [linux.md](linux.md), [windows.md](windows.md), [macos.md](macos.md). Building from source: [development.md](development.md). The
pinned backend of an archive is described in [backend.md](backend.md).
