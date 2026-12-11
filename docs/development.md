# Development

Run the fast checks that are relevant to your change:

```sh
go build -mod=readonly ./... && go vet -mod=readonly ./... && gofmt -l .
```

`gofmt -l` must print nothing. The tests (`go test ./...`) run in CI, the gate, on Linux. The gate also builds, vets and tests on `windows-latest`. A separate, non-gating `unit (macos)` check runs the unit tests on `macos-latest`. Every CI job runs on a GitHub-hosted runner. `test/hermesplugin` also drives a real `hermes` executable against a throwaway Hermes home where one is on `PATH`, and skips where it is not (the gate has none); its first run in a new home makes Hermes fetch its own Python dependencies, which needs network. See [AGENTS.md](../AGENTS.md) for how changes are delivered, [provenance.md](provenance.md) for where the source came from, and [test/smoke/README.md](../test/smoke/README.md) for the fake-backed client smoke test. The live acceptance test is described in [acceptance.md](acceptance.md).

## Release notices

Release archives carry `THIRD_PARTY_NOTICES`: the licences of the modules linked into the Server, of the bundled `proton-cli` Backend and its modules, and of the Go standard library. `scripts/release.sh` generates it with `tools/notices`.

## Build from source

Release archives are the way to install ([Linux](linux.md), [Windows](windows.md), [macOS, experimental](macos.md)). Build from source to develop or to test a change. You need `git` and Go (the version in `go.mod`, or newer). The Server looks for the Backend at `backend/proton` (`backend\proton.exe` on Windows) next to its own executable, so build into a directory of your own and fetch the Backend into the same one. `tools/backendfetch` downloads exactly the release pinned in `backend.lock.json`, verifies it against the lock and installs the executable; it never runs the file.

Linux:

```sh
git clone https://github.com/Ezopek/proton-calendar-mcp.git
cd proton-calendar-mcp
export PCM_DIR="$HOME/.local/opt/proton-calendar-mcp_dev"
mkdir -p "$PCM_DIR"
go build -mod=readonly -o "$PCM_DIR/proton-calendar-mcp" ./cmd/proton-calendar-mcp
go run -mod=readonly ./tools/backendfetch --target "$PCM_DIR"
"$PCM_DIR/proton-calendar-mcp" doctor --gate-only
```

Windows (PowerShell):

```powershell
git clone https://github.com/Ezopek/proton-calendar-mcp.git
cd proton-calendar-mcp
$PCM_DIR = "$env:LOCALAPPDATA\Programs\proton-calendar-mcp_dev"
New-Item -ItemType Directory -Force $PCM_DIR | Out-Null
go build -mod=readonly -o "$PCM_DIR\proton-calendar-mcp.exe" ./cmd/proton-calendar-mcp
go run -mod=readonly ./tools/backendfetch --target $PCM_DIR
& "$PCM_DIR\proton-calendar-mcp.exe" doctor --gate-only
```

`version` prints `proton-calendar-mcp 0.0.0-dev` unless you build with `-ldflags "-X main.version=<version>"`; release builds take the version from the tag. `doctor --gate-only` must exit 0. Then configure, sign in and connect a client as the install guides describe, with this `PCM_DIR`.

## Vulnerability check

The gate scans the Go dependencies with `govulncheck ./...` (the version is `GOVULNCHECK_VERSION` in `.github/workflows/gate.yml`). To run it locally: `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...`. It reads the public vulnerability database over the network. The gate also runs weekly on `main`, so a new advisory shows up within a week; a red run that is not a pull request opens a "gate failed on main" issue. The pinned Backend is checked separately, weekly ([backend.md](backend.md#the-weekly-check)).

## Releases

See [releasing.md](releasing.md) for versioning, the release steps and the notes template.
