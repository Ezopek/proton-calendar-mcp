package backendlock

import (
	"strings"
	"testing"

	lockdata "github.com/Ezopek/proton-calendar-mcp"
)

// evidence is typed from the verified official release record for v5.8.1; the lock
// must match it exactly.
type evidenceRow struct{ asset, archive, member, binary string }

var evidence = map[string]evidenceRow{
	"darwin/arm64": {
		asset:   "proton-cli_5.8.1_darwin_arm64.tar.gz",
		archive: "2ea1233d4143c2a6f47da38041204d934d1374f8e5da6b10e7566ef8ecf0b782",
		member:  "proton",
		binary:  "f796983a95acff62266a5e0588d2bfaedbbd9a82a69fa285c37e42fae2659997",
	},
	"darwin/amd64": {
		asset:   "proton-cli_5.8.1_darwin_amd64.tar.gz",
		archive: "6e430e32fdaeec789adc3c5d9d560e2c9e81fbc892ef960898b2036d1632dcae",
		member:  "proton",
		binary:  "3a4db53787c4004f8199dc7f3602a2481fe88c7f57810e155e7445eb7484c9ca",
	},
	"linux/amd64": {
		asset:   "proton-cli_5.8.1_linux_amd64.tar.gz",
		archive: "5a4c820da0bbb69233a057a8c3acc52ffa5110ed3950d35b4d0f7dd0cbfc311b",
		member:  "proton",
		binary:  "84f208e5c978e30bb2c39f1bd4d5a350615cedfd37f16bc466eb66c340c3c3aa",
	},
	"windows/amd64": {
		asset:   "proton-cli_5.8.1_windows_amd64.zip",
		archive: "a983e0fa9cd0de41cfd2431a628f57ff66daf3bf1e1d4ecf2dca671d3910d002",
		member:  "proton.exe",
		binary:  "3f4a0e4a604a19f069874929d64b3c8049f32ed9497ee4f8000c5ff8d8301a29",
	},
}

func TestEmbeddedLockMatchesTheEvidence(t *testing.T) {
	l, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if l.Repo != "roman-16/proton-cli" || l.Tag != "v5.8.1" || l.Version != "5.8.1" {
		t.Fatalf("header: repo %q tag %q version %q", l.Repo, l.Tag, l.Version)
	}
	if len(l.Platforms) != len(evidence) {
		t.Fatalf("want %d platforms, got %d", len(evidence), len(l.Platforms))
	}
	for key, want := range evidence {
		got, ok := l.Platforms[key]
		if !ok {
			t.Errorf("%s: missing", key)
			continue
		}
		if got.Asset != want.asset || got.ArchiveSHA256 != want.archive || got.Member != want.member || got.BinarySHA256 != want.binary {
			t.Errorf("%s: lock %+v differs from the evidence %+v", key, got, want)
		}
	}
}

func TestEmbeddedLockNamesNoLauncherAndNoUnsupportedPlatform(t *testing.T) {
	raw := string(lockdata.Data)
	for _, banned := range []string{"proton-cli.exe", "linux_arm64", "windows_arm64", "proton-cli_linux_amd64", "proton-cli_windows_amd64.exe"} {
		if strings.Contains(raw, banned) {
			t.Errorf("backend.lock.json must not mention %q", banned)
		}
	}
}
