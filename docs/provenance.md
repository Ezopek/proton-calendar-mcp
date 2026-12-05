# Provenance

The server source in this repository was imported from commit
`9341f6d6e262e86479409931d7bbf32e5f8ef474` of the repository
`Ezopek/ezop-proton-calendar-mcp`.

Only selected files were imported, as a fresh commit on this repository. No
history, merge or subtree of the source repository is part of this one.

Imported: `cmd/`, `internal/`, `tools/backendfetch/`, `tools/fixturerecord/`,
`test/`, `testdata/`, `contract/`, `scripts/capture-help.sh`,
`docs/configuration.md`, `go.mod`, `go.sum`, `lockdata.go`, `backend.lock.json`.

Changes made on import:

- the module path, the binary, the configuration and state directory name and
  the environment-variable prefix now derive from `proton-calendar-manager`
  (`PROTON_CALENDAR_MANAGER_*`); the project was later renamed to
  `proton-calendar-mcp` (`PROTON_CALENDAR_MCP_*`);
- references to the source repository's planning documents were removed from
  comments and documentation;
- the one test that read such a planning document, and the layering-test entry
  for a package that was not imported (`tools/contractgen`), were dropped;
- example user names in tests and the client-smoke instructions were made
  generic.

Behaviour is otherwise as in the source, except that the backend lock was
later moved from the source's fork release to an official `roman-16/proton-cli`
release; see `docs/backend.md`.
