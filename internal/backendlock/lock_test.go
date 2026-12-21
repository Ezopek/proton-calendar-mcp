package backendlock

import (
	"strings"
	"testing"
)

// good is a complete, valid lock in the exact on-disk shape.
const good = `{
  "schema": 1,
  "repo": "roman-16/proton-cli",
  "tag": "v5.10.1",
  "version": "5.10.1",
  "platforms": {
    "linux/amd64": {
      "asset": "proton-cli_5.10.1_linux_amd64.tar.gz",
      "archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton",
      "binary_sha256": "3daf0a60c6a9f00073e9a42021d79df47eb3ab19864e6c06618f45e8b38d1dab"
    },
    "windows/amd64": {
      "asset": "proton-cli_5.10.1_windows_amd64.zip",
      "archive_sha256": "d30ad756da67fed6ceb9e01175f8db9dde2e4434acbaaaf60cf96dbcb08d7b36",
      "member": "proton.exe",
      "binary_sha256": "afeebd92d37b52d01b3c8b09ad80d2036d37e42970e774f22c573edc2f2eb467"
    },
    "darwin/arm64": {
      "asset": "proton-cli_5.10.1_darwin_arm64.tar.gz",
      "archive_sha256": "db4c7144b50058eb36b7346bb0d625b40ec698c105783499b504553474cc44e8",
      "member": "proton",
      "binary_sha256": "688bda8586f175419f83abe412d9e26abf0712d761a7779350ca14514f1b6478"
    },
    "darwin/amd64": {
      "asset": "proton-cli_5.10.1_darwin_amd64.tar.gz",
      "archive_sha256": "1e47d9219baee02fc90d09268f6823849e13e2ad3c438959aa495fddfeed0503",
      "member": "proton",
      "binary_sha256": "f83edec17c35dbd8e19fd69470a7d663c6338af75b2eda4c84d23a269b65334a"
    }
  }
}`

// edit returns good with one exact substring replaced; it fails the test if
// the substring is absent, so a table row can never silently test nothing.
func edit(t *testing.T, old, new string) string {
	t.Helper()
	if strings.Count(good, old) != 1 {
		t.Fatalf("test bug: %q occurs %d times in the good lock", old, strings.Count(good, old))
	}
	return strings.Replace(good, old, new, 1)
}

// cut returns good without the platform entry that starts at from, up to but
// not including the entry that starts at next.
func cut(t *testing.T, from, next string) string {
	t.Helper()
	i, j := strings.Index(good, from), strings.Index(good, next)
	if i < 0 || j < i {
		t.Fatalf("test bug: cannot cut %q before %q", from, next)
	}
	return good[:i] + good[j:]
}

func TestParseAcceptsTheGoodLock(t *testing.T) {
	l, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if l.Schema != 1 || l.Repo != "roman-16/proton-cli" || l.Tag != "v5.10.1" || l.Version != "5.10.1" {
		t.Fatalf("header: %+v", l)
	}
	if len(l.Platforms) != 4 {
		t.Fatalf("want exactly 4 platforms, got %d", len(l.Platforms))
	}
	lin, win := l.Platforms["linux/amd64"], l.Platforms["windows/amd64"]
	if lin.Member != "proton" || win.Member != "proton.exe" {
		t.Fatalf("members: %q %q", lin.Member, win.Member)
	}
	if lin.BinarySHA256 != "3daf0a60c6a9f00073e9a42021d79df47eb3ab19864e6c06618f45e8b38d1dab" {
		t.Fatalf("linux binary hash: %q", lin.BinarySHA256)
	}
}

func TestParseAcceptsOtherWellFormedVersions(t *testing.T) {
	// Positive controls for the version rule: numbers other than the current
	// release are fine as long as the form is X.Y.Z and tag/assets agree.
	s := strings.NewReplacer("5.10.1", "12.0.3").Replace(good)
	l, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if l.Version != "12.0.3" || l.Tag != "v12.0.3" {
		t.Fatalf("%+v", l)
	}
}

func TestParseRejects(t *testing.T) {
	hex63 := strings.Repeat("a", 63)
	hex65 := strings.Repeat("a", 65)
	cases := []struct {
		name  string
		input string
		want  string // a substring of the error
	}{
		// Malformed documents.
		{"empty input", ``, "backend lock"},
		{"truncated", good[:len(good)/2], "backend lock"},
		{"not an object", `[]`, "backend lock"},
		{"null", `null`, "backend lock"},
		{"trailing data", good + ` {}`, "backend lock"},
		{"trailing garbage", good + `x`, "backend lock"},

		// Duplicates at every level.
		{"duplicate top-level member", edit(t, `"schema": 1,`, `"schema": 1, "schema": 1,`), "duplicate"},
		{"duplicate platform entry", edit(t, `"windows/amd64": {`, `"linux/amd64": {"asset":"x"}, "windows/amd64": {`), "duplicate"},
		{"duplicate field in an entry", edit(t, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton",`, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton", "member": "proton",`), "duplicate"},

		// Unknown or mis-cased members.
		{"unknown top-level member", edit(t, `"schema": 1,`, `"schema": 1, "extra": true,`), "extra"},
		{"unknown member in an entry", edit(t, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton",`, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton", "launcher": "proton-cli.exe",`), "launcher"},
		{"wrong-case member", edit(t, `"repo":`, `"Repo":`), "Repo"},

		// Missing or empty fields.
		{"missing schema", edit(t, `"schema": 1,`, ``), "schema"},
		{"unsupported schema", edit(t, `"schema": 1,`, `"schema": 2,`), "schema"},
		{"missing repo", edit(t, `"repo": "roman-16/proton-cli",`, ``), "repo"},
		{"empty repo", edit(t, `"roman-16/proton-cli"`, `""`), "repo"},
		{"repo without owner", edit(t, `"roman-16/proton-cli"`, `"proton-cli"`), "repo"},
		{"repo with extra path", edit(t, `"roman-16/proton-cli"`, `"github.com/roman-16/proton-cli"`), "repo"},
		{"missing platforms", edit(t, `"platforms": {`, `"platformz": {`), "platformz"},
		{"null platforms", strings.Replace(good, good[strings.Index(good, `"platforms"`):], `"platforms": null}`, 1), "platforms"},
		{"empty platforms", strings.Replace(good, good[strings.Index(good, `"platforms"`):], `"platforms": {}}`, 1), "platforms"},
		{"wrong type for a string", edit(t, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton",`, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": 7,`), "backend lock"},

		// Version form and tag agreement.
		{"fork build version", strings.NewReplacer(`"version": "5.10.1"`, `"version": "5.10.1-ezop.1"`).Replace(good), "version"},
		{"version with a pre-release suffix", strings.NewReplacer(`"version": "5.10.1"`, `"version": "5.10.1-rc.1"`).Replace(good), "version"},
		{"version missing the patch number", strings.NewReplacer(`"version": "5.10.1"`, `"version": "5.5"`).Replace(good), "version"},
		{"version with four parts", strings.NewReplacer(`"version": "5.10.1"`, `"version": "5.10.1.1"`).Replace(good), "version"},
		{"version leading zero", strings.NewReplacer(`"version": "5.10.1"`, `"version": "05.10.1"`).Replace(good), "version"},
		{"version with v prefix", strings.NewReplacer(`"version": "5.10.1"`, `"version": "v5.10.1"`).Replace(good), "version"},
		{"version with trailing space", strings.NewReplacer(`"version": "5.10.1"`, `"version": "5.10.1 "`).Replace(good), "version"},
		{"missing version", edit(t, `"version": "5.10.1",`, ``), "version"},
		{"tag does not match version", edit(t, `"tag": "v5.10.1"`, `"tag": "v5.6.1"`), "tag"},
		{"tag without v", edit(t, `"tag": "v5.10.1"`, `"tag": "5.10.1"`), "tag"},

		// Platforms.
		{"unknown platform darwin/386", edit(t, `"linux/amd64": {`, `"darwin/386": {`), "darwin/386"},
		{"unknown platform linux/arm64", edit(t, `"linux/amd64": {`, `"linux/arm64": {`), "linux/arm64"},
		{"unknown platform windows/arm64", edit(t, `"windows/amd64": {`, `"windows/arm64": {`), "windows/arm64"},
		{"empty platform key", edit(t, `"linux/amd64": {`, `"": {`), "platform"},
		{"platform without arch", edit(t, `"linux/amd64": {`, `"linux": {`), "linux"},
		{"platform mixed case", edit(t, `"linux/amd64": {`, `"Linux/amd64": {`), "Linux/amd64"},
		{"missing linux platform", strings.Replace(good, good[strings.Index(good, `"linux/amd64"`):strings.Index(good, `"windows/amd64"`)], ``, 1), "linux/amd64"},
		{"missing windows platform", cut(t, `"windows/amd64"`, `"darwin/arm64"`), "windows/amd64"},
		{"missing darwin/arm64 platform", cut(t, `"darwin/arm64"`, `"darwin/amd64"`), "darwin/arm64"},
		{"missing darwin/amd64 platform", strings.Replace(good, good[strings.Index(good, `,
    "darwin/amd64"`):strings.LastIndex(good, "\n  }")], ``, 1), "darwin/amd64"},
		{"darwin/arm64 with a zip asset", edit(t, `proton-cli_5.10.1_darwin_arm64.tar.gz`, `proton-cli_5.10.1_darwin_arm64.zip`), "asset"},

		// Hashes.
		{"short archive hash", edit(t, `2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822`, hex63), "archive_sha256"},
		{"long archive hash", edit(t, `2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822`, hex65), "archive_sha256"},
		{"uppercase archive hash", edit(t, `2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822`, strings.ToUpper(`2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822`)), "archive_sha256"},
		{"non-hex archive hash", edit(t, `2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822`, `g9a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14`), "archive_sha256"},
		{"empty archive hash", edit(t, `"2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822"`, `""`), "archive_sha256"},
		{"short binary hash", edit(t, `afeebd92d37b52d01b3c8b09ad80d2036d37e42970e774f22c573edc2f2eb467`, hex63), "binary_sha256"},
		{"uppercase binary hash", edit(t, `3daf0a60c6a9f00073e9a42021d79df47eb3ab19864e6c06618f45e8b38d1dab`, strings.ToUpper(`3daf0a60c6a9f00073e9a42021d79df47eb3ab19864e6c06618f45e8b38d1dab`)), "binary_sha256"},
		{"hash with prefix", edit(t, `3daf0a60c6a9f00073e9a42021d79df47eb3ab19864e6c06618f45e8b38d1dab`, `sha256:f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33`), "binary_sha256"},
		{"missing binary hash", edit(t, `"binary_sha256": "afeebd92d37b52d01b3c8b09ad80d2036d37e42970e774f22c573edc2f2eb467"`, `"binary_sha256": ""`), "binary_sha256"},

		// Members: only the Backend executable, never the launcher.
		{"windows member is the launcher", edit(t, `"member": "proton.exe"`, `"member": "proton-cli.exe"`), "member"},
		{"linux member is the launcher name", edit(t, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton"`, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton-cli"`), "member"},
		{"windows member without exe", edit(t, `"member": "proton.exe"`, `"member": "proton"`), "member"},
		{"linux member with exe", edit(t, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton"`, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton.exe"`), "member"},
		{"member with path", edit(t, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton"`, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "../proton"`), "member"},
		{"empty member", edit(t, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": "proton"`, `"archive_sha256": "2015827ed6e3f8efc3e8c96cad496ecf273321b19ee335cbeee438f5342d2822",
      "member": ""`), "member"},

		{"darwin member is the launcher name", edit(t, `"member": "proton",
      "binary_sha256": "688bda8586f175419f83abe412d9e26abf0712d761a7779350ca14514f1b6478"`, `"member": "proton-cli",
      "binary_sha256": "688bda8586f175419f83abe412d9e26abf0712d761a7779350ca14514f1b6478"`), "member"},
		{"darwin member with exe", edit(t, `"member": "proton",
      "binary_sha256": "f83edec17c35dbd8e19fd69470a7d663c6338af75b2eda4c84d23a269b65334a"`, `"member": "proton.exe",
      "binary_sha256": "f83edec17c35dbd8e19fd69470a7d663c6338af75b2eda4c84d23a269b65334a"`), "member"},

		// Asset names.
		{"linux asset is a zip", edit(t, `proton-cli_5.10.1_linux_amd64.tar.gz`, `proton-cli_5.10.1_linux_amd64.zip`), "asset"},
		{"windows asset is a tarball", edit(t, `proton-cli_5.10.1_windows_amd64.zip`, `proton-cli_5.10.1_windows_amd64.tar.gz`), "asset"},
		{"asset for another version", edit(t, `proton-cli_5.10.1_linux_amd64.tar.gz`, `proton-cli_5.6.1_linux_amd64.tar.gz`), "asset"},
		{"asset for another platform", edit(t, `proton-cli_5.10.1_linux_amd64.tar.gz`, `proton-cli_5.10.1_linux_arm64.tar.gz`), "asset"},
		{"asset with a path", edit(t, `"asset": "proton-cli_5.10.1_linux_amd64.tar.gz"`, `"asset": "dl/proton-cli_5.10.1_linux_amd64.tar.gz"`), "asset"},
		{"asset is the raw binary name", edit(t, `proton-cli_5.10.1_linux_amd64.tar.gz`, `proton-cli_linux_amd64`), "asset"},
		{"empty asset", edit(t, `"asset": "proton-cli_5.10.1_linux_amd64.tar.gz"`, `"asset": ""`), "asset"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l, err := Parse([]byte(c.input))
			if err == nil {
				t.Fatalf("expected an error, got lock %+v", l)
			}
			if l != nil {
				t.Fatalf("a failed parse must not return a partial lock, got %+v", l)
			}
			if !strings.HasPrefix(err.Error(), "backend lock") {
				t.Fatalf("error must identify itself as a backend lock error, got %q", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

func TestErrorsNameThePlatformAndField(t *testing.T) {
	_, err := Parse([]byte(edit(t, `afeebd92d37b52d01b3c8b09ad80d2036d37e42970e774f22c573edc2f2eb467`, strings.Repeat("a", 63))))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, part := range []string{`platforms["windows/amd64"]`, "binary_sha256", "64", "63"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("error %q should contain %q", err, part)
		}
	}
}
