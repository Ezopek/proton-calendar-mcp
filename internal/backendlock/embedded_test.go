package backendlock

import (
	"strings"
	"testing"

	lockdata "github.com/Ezopek/proton-calendar-manager"
)

// evidence is typed from the verified fork record for v5.1.0-ezop.1; the lock
// must match it exactly.
type evidenceRow struct{ asset, archive, member, binary string }

var evidence = map[string]evidenceRow{
	"linux/amd64": {
		asset:   "proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz",
		archive: "59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14",
		member:  "proton",
		binary:  "f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33a4",
	},
	"windows/amd64": {
		asset:   "proton-cli_5.1.0-ezop.1_windows_amd64.zip",
		archive: "6c6e2b2437912e6f4125409b764f4ffa62b181ca74095d2f748d99ca6bc15628",
		member:  "proton.exe",
		binary:  "c282bbccde435e1d3a5463da7925d62b44b5eb6ad3e5f871ccf6854c4bc3810f",
	},
}

func TestEmbeddedLockMatchesTheEvidence(t *testing.T) {
	l, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if l.Fork != "Ezopek/proton-cli" || l.Tag != "v5.1.0-ezop.1" || l.Version != "5.1.0-ezop.1" {
		t.Fatalf("header: fork %q tag %q version %q", l.Fork, l.Tag, l.Version)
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

func TestEmbeddedLockNamesNoLauncherAndNoOtherPlatform(t *testing.T) {
	raw := string(lockdata.Data)
	for _, banned := range []string{"proton-cli.exe", "arm64", "darwin", "proton-cli_linux_amd64", "proton-cli_windows_amd64.exe"} {
		if strings.Contains(raw, banned) {
			t.Errorf("backend.lock.json must not mention %q", banned)
		}
	}
}
