package backendlock

import (
	"strings"
	"testing"

	lockdata "github.com/Ezopek/proton-calendar-mcp"
)

// evidence is typed from the verified official release record for v5.10.1; the lock
// must match it exactly.
type evidenceRow struct{ asset, archive, member, binary string }

var evidence = map[string]evidenceRow{
	"darwin/arm64": {
		asset:   "proton-cli_5.10.1_darwin_arm64.tar.gz",
		archive: "db4c7144b50058eb36b7346bb0d625b40ec698c105783499b504553474cc44e8",
		member:  "proton",
		binary:  "688bda8586f175419f83abe412d9e26abf0712d761a7779350ca14514f1b6478",
	},
	"darwin/amd64": {
		asset:   "proton-cli_5.10.1_darwin_amd64.tar.gz",
		archive: "1e47d9219baee02fc90d09268f6823849e13e2ad3c438959aa495fddfeed0503",
		member:  "proton",
		binary:  "f83edec17c35dbd8e19fd69470a7d663c6338af75b2eda4c84d23a269b65334a",
	},
	"linux/amd64": {
		asset:   "proton-cli_5.10.1_linux_amd64.tar.gz",
		archive: "8f99873cc97515a0edbe05bb619b91f985e6a39123a89315df8ef4795dbe88d8",
		member:  "proton",
		binary:  "ec514b6b7c21a914c6aac585732d619cd0b51796a79fb76283d67a948254c49b",
	},
	"windows/amd64": {
		asset:   "proton-cli_5.10.1_windows_amd64.zip",
		archive: "f3cda6ecf447d5f012c8f3ef3df6397d87a852c8f794d0dfc94f508373f38a30",
		member:  "proton.exe",
		binary:  "81d1b355b1418764bc298604dffe56ad1afd0fcd7b5b067917599b730f8254f5",
	},
}

func TestEmbeddedLockMatchesTheEvidence(t *testing.T) {
	l, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if l.Repo != "roman-16/proton-cli" || l.Tag != "v5.10.1" || l.Version != "5.10.1" {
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
