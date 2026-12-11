package backendlock

import (
	"strings"
	"testing"

	lockdata "github.com/Ezopek/proton-calendar-mcp"
)

// evidence is typed from the verified official release record for v5.6.0; the lock
// must match it exactly.
type evidenceRow struct{ asset, archive, member, binary string }

var evidence = map[string]evidenceRow{
	"darwin/arm64": {
		asset:   "proton-cli_5.6.0_darwin_arm64.tar.gz",
		archive: "b49b2fe26cffb481bef2ae37645a05e38adaa834978e30931c1c41fd92b5f6b8",
		member:  "proton",
		binary:  "9b79881adad241a3ffbc9738c325e019f6558e268ee81e8f7523b08317fd0cf2",
	},
	"darwin/amd64": {
		asset:   "proton-cli_5.6.0_darwin_amd64.tar.gz",
		archive: "5430e9c71098d84ae1f7eb2657119363c2ea1e5adf2369691d1ff39ac7295301",
		member:  "proton",
		binary:  "12f2eff8ad9e8bae6f0793bff05d0fb2b24b62ad21a880b48880bace36530c4b",
	},
	"linux/amd64": {
		asset:   "proton-cli_5.6.0_linux_amd64.tar.gz",
		archive: "023a38050ecc9762dd42bb26bf11e310e1e6d0f3d055430039811955d344f6b8",
		member:  "proton",
		binary:  "81d7c96fde1d6e53245ab420f2c067223a5078a495ec6b297fe442d769f4f4f4",
	},
	"windows/amd64": {
		asset:   "proton-cli_5.6.0_windows_amd64.zip",
		archive: "a8f3b3393597cf46bd9bb585b579713219a53e28f8ec01360b3446e50d6fed99",
		member:  "proton.exe",
		binary:  "4673fc1d102b32e980570ed0840d8e5fd55c82a5fd7698562201c40fc96c4914",
	},
}

func TestEmbeddedLockMatchesTheEvidence(t *testing.T) {
	l, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if l.Repo != "roman-16/proton-cli" || l.Tag != "v5.6.0" || l.Version != "5.6.0" {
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
