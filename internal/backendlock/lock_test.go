package backendlock

import (
	"strings"
	"testing"
)

// good is a complete, valid lock in the exact on-disk shape.
const good = `{
  "schema": 1,
  "fork": "Ezopek/proton-cli",
  "tag": "v5.1.0-ezop.1",
  "version": "5.1.0-ezop.1",
  "platforms": {
    "linux/amd64": {
      "asset": "proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz",
      "archive_sha256": "59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14",
      "member": "proton",
      "binary_sha256": "f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33a4"
    },
    "windows/amd64": {
      "asset": "proton-cli_5.1.0-ezop.1_windows_amd64.zip",
      "archive_sha256": "6c6e2b2437912e6f4125409b764f4ffa62b181ca74095d2f748d99ca6bc15628",
      "member": "proton.exe",
      "binary_sha256": "c282bbccde435e1d3a5463da7925d62b44b5eb6ad3e5f871ccf6854c4bc3810f"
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

func TestParseAcceptsTheGoodLock(t *testing.T) {
	l, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if l.Schema != 1 || l.Fork != "Ezopek/proton-cli" || l.Tag != "v5.1.0-ezop.1" || l.Version != "5.1.0-ezop.1" {
		t.Fatalf("header: %+v", l)
	}
	if len(l.Platforms) != 2 {
		t.Fatalf("want exactly 2 platforms, got %d", len(l.Platforms))
	}
	lin, win := l.Platforms["linux/amd64"], l.Platforms["windows/amd64"]
	if lin.Member != "proton" || win.Member != "proton.exe" {
		t.Fatalf("members: %q %q", lin.Member, win.Member)
	}
	if lin.BinarySHA256 != "f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33a4" {
		t.Fatalf("linux binary hash: %q", lin.BinarySHA256)
	}
}

func TestParseAcceptsOtherWellFormedVersions(t *testing.T) {
	// Positive controls for the version rule: numbers other than the current
	// release are fine as long as the form is X.Y.Z-ezop.N and tag/assets agree.
	s := strings.NewReplacer("5.1.0-ezop.1", "12.0.3-ezop.14").Replace(good)
	l, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if l.Version != "12.0.3-ezop.14" || l.Tag != "v12.0.3-ezop.14" {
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
		{"duplicate field in an entry", edit(t, `"member": "proton",`, `"member": "proton", "member": "proton",`), "duplicate"},

		// Unknown or mis-cased members.
		{"unknown top-level member", edit(t, `"schema": 1,`, `"schema": 1, "extra": true,`), "extra"},
		{"unknown member in an entry", edit(t, `"member": "proton",`, `"member": "proton", "launcher": "proton-cli.exe",`), "launcher"},
		{"wrong-case member", edit(t, `"fork":`, `"Fork":`), "Fork"},

		// Missing or empty fields.
		{"missing schema", edit(t, `"schema": 1,`, ``), "schema"},
		{"unsupported schema", edit(t, `"schema": 1,`, `"schema": 2,`), "schema"},
		{"missing fork", edit(t, `"fork": "Ezopek/proton-cli",`, ``), "fork"},
		{"empty fork", edit(t, `"Ezopek/proton-cli"`, `""`), "fork"},
		{"fork without owner", edit(t, `"Ezopek/proton-cli"`, `"proton-cli"`), "fork"},
		{"fork with extra path", edit(t, `"Ezopek/proton-cli"`, `"github.com/Ezopek/proton-cli"`), "fork"},
		{"missing platforms", edit(t, `"platforms": {`, `"platformz": {`), "platformz"},
		{"null platforms", strings.Replace(good, good[strings.Index(good, `"platforms"`):], `"platforms": null}`, 1), "platforms"},
		{"empty platforms", strings.Replace(good, good[strings.Index(good, `"platforms"`):], `"platforms": {}}`, 1), "platforms"},
		{"wrong type for a string", edit(t, `"member": "proton",`, `"member": 7,`), "backend lock"},

		// Version form and tag agreement.
		{"version without ezop suffix", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "5.1.0"`).Replace(good), "version"},
		{"version missing build number", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "5.1.0-ezop"`).Replace(good), "version"},
		{"version empty build number", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "5.1.0-ezop."`).Replace(good), "version"},
		{"version leading zero", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "05.1.0-ezop.1"`).Replace(good), "version"},
		{"version leading zero in build", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "5.1.0-ezop.01"`).Replace(good), "version"},
		{"version with v prefix", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "v5.1.0-ezop.1"`).Replace(good), "version"},
		{"version with trailing space", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "5.1.0-ezop.1 "`).Replace(good), "version"},
		{"version other suffix", strings.NewReplacer(`"version": "5.1.0-ezop.1"`, `"version": "5.1.0-rc.1"`).Replace(good), "version"},
		{"missing version", edit(t, `"version": "5.1.0-ezop.1",`, ``), "version"},
		{"tag does not match version", edit(t, `"tag": "v5.1.0-ezop.1"`, `"tag": "v5.1.0-ezop.2"`), "tag"},
		{"tag without v", edit(t, `"tag": "v5.1.0-ezop.1"`, `"tag": "5.1.0-ezop.1"`), "tag"},

		// Platforms.
		{"unknown platform darwin/arm64", edit(t, `"linux/amd64": {`, `"darwin/arm64": {`), "darwin/arm64"},
		{"unknown platform linux/arm64", edit(t, `"linux/amd64": {`, `"linux/arm64": {`), "linux/arm64"},
		{"unknown platform windows/arm64", edit(t, `"windows/amd64": {`, `"windows/arm64": {`), "windows/arm64"},
		{"empty platform key", edit(t, `"linux/amd64": {`, `"": {`), "platform"},
		{"platform without arch", edit(t, `"linux/amd64": {`, `"linux": {`), "linux"},
		{"platform mixed case", edit(t, `"linux/amd64": {`, `"Linux/amd64": {`), "Linux/amd64"},
		{"missing linux platform", strings.Replace(good, good[strings.Index(good, `"linux/amd64"`):strings.Index(good, `"windows/amd64"`)], ``, 1), "linux/amd64"},
		{"missing windows platform", strings.Replace(good, `,
    "windows/amd64": {
      "asset": "proton-cli_5.1.0-ezop.1_windows_amd64.zip",
      "archive_sha256": "6c6e2b2437912e6f4125409b764f4ffa62b181ca74095d2f748d99ca6bc15628",
      "member": "proton.exe",
      "binary_sha256": "c282bbccde435e1d3a5463da7925d62b44b5eb6ad3e5f871ccf6854c4bc3810f"
    }`, ``, 1), "windows/amd64"},

		// Hashes.
		{"short archive hash", edit(t, `59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14`, hex63), "archive_sha256"},
		{"long archive hash", edit(t, `59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14`, hex65), "archive_sha256"},
		{"uppercase archive hash", edit(t, `59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14`, strings.ToUpper(`59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14`)), "archive_sha256"},
		{"non-hex archive hash", edit(t, `59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14`, `g9a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14`), "archive_sha256"},
		{"empty archive hash", edit(t, `"59a6b2fb6b71165aea8b4b0d0197312c2d71f8c720d036591bf5e81001420a14"`, `""`), "archive_sha256"},
		{"short binary hash", edit(t, `c282bbccde435e1d3a5463da7925d62b44b5eb6ad3e5f871ccf6854c4bc3810f`, hex63), "binary_sha256"},
		{"uppercase binary hash", edit(t, `f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33a4`, strings.ToUpper(`f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33a4`)), "binary_sha256"},
		{"hash with prefix", edit(t, `f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33a4`, `sha256:f60158b209cec25bff2c7b25c19306ceb4bf01f54a5b9fc4e6a2c2282ffd33`), "binary_sha256"},
		{"missing binary hash", edit(t, `"binary_sha256": "c282bbccde435e1d3a5463da7925d62b44b5eb6ad3e5f871ccf6854c4bc3810f"`, `"binary_sha256": ""`), "binary_sha256"},

		// Members: only the Backend executable, never the launcher.
		{"windows member is the launcher", edit(t, `"member": "proton.exe"`, `"member": "proton-cli.exe"`), "member"},
		{"linux member is the launcher name", edit(t, `"member": "proton"`, `"member": "proton-cli"`), "member"},
		{"windows member without exe", edit(t, `"member": "proton.exe"`, `"member": "proton"`), "member"},
		{"linux member with exe", edit(t, `"member": "proton"`, `"member": "proton.exe"`), "member"},
		{"member with path", edit(t, `"member": "proton"`, `"member": "../proton"`), "member"},
		{"empty member", edit(t, `"member": "proton"`, `"member": ""`), "member"},

		// Asset names.
		{"linux asset is a zip", edit(t, `proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz`, `proton-cli_5.1.0-ezop.1_linux_amd64.zip`), "asset"},
		{"windows asset is a tarball", edit(t, `proton-cli_5.1.0-ezop.1_windows_amd64.zip`, `proton-cli_5.1.0-ezop.1_windows_amd64.tar.gz`), "asset"},
		{"asset for another version", edit(t, `proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz`, `proton-cli_5.1.0-ezop.2_linux_amd64.tar.gz`), "asset"},
		{"asset for another platform", edit(t, `proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz`, `proton-cli_5.1.0-ezop.1_linux_arm64.tar.gz`), "asset"},
		{"asset with a path", edit(t, `"asset": "proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz"`, `"asset": "dl/proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz"`), "asset"},
		{"asset is the raw binary name", edit(t, `proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz`, `proton-cli_linux_amd64`), "asset"},
		{"empty asset", edit(t, `"asset": "proton-cli_5.1.0-ezop.1_linux_amd64.tar.gz"`, `"asset": ""`), "asset"},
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
	_, err := Parse([]byte(edit(t, `c282bbccde435e1d3a5463da7925d62b44b5eb6ad3e5f871ccf6854c4bc3810f`, strings.Repeat("a", 63))))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, part := range []string{`platforms["windows/amd64"]`, "binary_sha256", "64", "63"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("error %q should contain %q", err, part)
		}
	}
}
