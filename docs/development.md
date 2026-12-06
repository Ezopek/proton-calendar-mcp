# Development

Run the fast checks that are relevant to your change:

```sh
go build -mod=readonly ./... && go vet -mod=readonly ./... && gofmt -l .
```

`gofmt -l` must print nothing. The tests (`go test ./...`) run in CI, the gate, on Linux. The gate also builds, vets and tests on `windows-latest`, and every CI job runs on a GitHub-hosted runner. `test/hermesplugin` also drives a real `hermes` executable against a throwaway Hermes home where one is on `PATH`, and skips where it is not (the gate has none); its first run in a new home makes Hermes fetch its own Python dependencies, which needs network. See [AGENTS.md](../AGENTS.md) for how changes are delivered, [provenance.md](provenance.md) for where the source came from, and [test/smoke/README.md](../test/smoke/README.md) for the fake-backed client smoke test. The live acceptance test is described in [acceptance.md](acceptance.md).

## Release notices

Release archives carry `THIRD_PARTY_NOTICES`: the licences of the modules linked into the Server, of the bundled `proton-cli` Backend and its modules, and of the Go standard library. `scripts/release.sh` generates it with `tools/notices`.
