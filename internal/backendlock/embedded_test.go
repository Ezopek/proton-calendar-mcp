package backendlock

import (
	"strings"
	"testing"

	lockdata "github.com/Ezopek/proton-calendar-manager"
)

// evidence is typed from the verified official release record for v5.5.0; the lock
// must match it exactly.
type evidenceRow struct{ asset, archive, member, binary string }

var evidence = map[string]evidenceRow{
	"linux/amd64": {
		asset:   "proton-cli_5.5.0_linux_amd64.tar.gz",
		archive: "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
		member:  "proton",
		binary:  "3daf0a60c6a9f00073e9a42021d79df47eb3ab19864e6c06618f45e8b38d1dab",
	},
	"windows/amd64": {
		asset:   "proton-cli_5.5.0_windows_amd64.zip",
		archive: "d30ad756da67fed6ceb9e01175f8db9dde2e4434acbaaaf60cf96dbcb08d7b36",
		member:  "proton.exe",
		binary:  "afeebd92d37b52d01b3c8b09ad80d2036d37e42970e774f22c573edc2f2eb467",
	},
}

func TestEmbeddedLockMatchesTheEvidence(t *testing.T) {
	l, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if l.Repo != "roman-16/proton-cli" || l.Tag != "v5.5.0" || l.Version != "5.5.0" {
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

func TestEmbeddedLockNamesNoLauncherAndNoOtherPlatform(t *testing.T) {
	raw := string(lockdata.Data)
	for _, banned := range []string{"proton-cli.exe", "arm64", "darwin", "proton-cli_linux_amd64", "proton-cli_windows_amd64.exe"} {
		if strings.Contains(raw, banned) {
			t.Errorf("backend.lock.json must not mention %q", banned)
		}
	}
}
