package backendlock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const lockedVersion = "5.1.0-ezop.1"

var goodBinary = []byte("pretend this is the locked proton executable\n")

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// lockFor builds a Lock for the fake Backend, as server-tier tests do.
func lockFor(content []byte) *Lock {
	p := Platform{
		Asset:         "proton-cli_" + lockedVersion + "_linux_amd64.tar.gz",
		ArchiveSHA256: strings.Repeat("a", 64),
		Member:        "proton",
		BinarySHA256:  sum(content),
	}
	return &Lock{
		Schema: SchemaVersion, Fork: "Ezopek/proton-cli", Tag: "v" + lockedVersion, Version: lockedVersion,
		Platforms: map[string]Platform{"linux/amd64": p},
	}
}

// writeBinary writes content to a real temp file and returns its path.
func writeBinary(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "proton")
	if err := os.WriteFile(path, content, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeProbe records every call and answers with a fixed version or error.
type fakeProbe struct {
	version string
	err     error
	paths   []string
	ctxErr  []error
}

func (p *fakeProbe) Version(ctx context.Context, path string) (string, error) {
	p.paths = append(p.paths, path)
	p.ctxErr = append(p.ctxErr, ctx.Err())
	return p.version, p.err
}

func at(t *testing.T, rfc3339 string) func() time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, rfc3339)
	if err != nil {
		t.Fatal(err)
	}
	return func() time.Time { return ts }
}

func mustOverride(t *testing.T, date string) Override {
	t.Helper()
	o, err := ParseOverrideDate(date)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func newGate(content []byte, probe Probe) Gate {
	return Gate{Lock: lockFor(content), Platform: "linux/amd64", Probe: probe, Now: func() time.Time {
		return time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	}}
}

func check(t *testing.T, g Gate, path string) Result {
	t.Helper()
	r, err := g.Check(context.Background(), path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return r
}

func wantFail(t *testing.T, r Result, reason Reason) {
	t.Helper()
	if r.OK {
		t.Fatalf("gate passed, want failure %q: %+v", reason, r)
	}
	if r.Reason != reason {
		t.Fatalf("reason %q, want %q: %+v", r.Reason, reason, r)
	}
}

func TestHealthyBinaryPasses(t *testing.T) {
	path := writeBinary(t, goodBinary)
	probe := &fakeProbe{version: lockedVersion}
	r := check(t, newGate(goodBinary, probe), path)
	if !r.OK || r.Reason != "" {
		t.Fatalf("want OK, got %+v", r)
	}
	if r.ExpectedVersion != lockedVersion || r.ActualVersion != lockedVersion {
		t.Fatalf("versions: %+v", r)
	}
	if r.ExpectedSHA256 != sum(goodBinary) || r.ActualSHA256 != sum(goodBinary) {
		t.Fatalf("checksums: %+v", r)
	}
	if r.OverrideActive || r.OverrideUsed || r.OverrideDate != "" {
		t.Fatalf("no override was configured: %+v", r)
	}
	if len(probe.paths) != 1 || probe.paths[0] != path {
		t.Fatalf("the probe must be called once with the binary path, got %v", probe.paths)
	}
}

func TestMissingBinaryReportsBackendMissingWithoutProbing(t *testing.T) {
	for name, path := range map[string]string{
		"absent": filepath.Join(t.TempDir(), "nope"),
		"empty":  "",
	} {
		t.Run(name, func(t *testing.T) {
			probe := &fakeProbe{version: lockedVersion}
			r := check(t, newGate(goodBinary, probe), path)
			wantFail(t, r, ReasonBackendMissing)
			if r.ActualSHA256 != "" || r.ActualVersion != "" {
				t.Fatalf("nothing was observed, got %+v", r)
			}
			if r.ExpectedVersion != lockedVersion || r.ExpectedSHA256 != sum(goodBinary) {
				t.Fatalf("the expectation is still reported: %+v", r)
			}
			if len(probe.paths) != 0 {
				t.Fatalf("a missing binary must not be probed, got %v", probe.paths)
			}
		})
	}
}

func TestMissingBinaryIsNotRescuedByAnOverride(t *testing.T) {
	g := newGate(goodBinary, &fakeProbe{version: lockedVersion})
	g.Override = mustOverride(t, "2026-12-31")
	r := check(t, g, filepath.Join(t.TempDir(), "nope"))
	wantFail(t, r, ReasonBackendMissing)
	if r.OverrideUsed {
		t.Fatal("the override must not be reported as used")
	}
}

func TestUnreadableBinaryReportsBackendUnreadable(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{"a directory": dir}
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		p := filepath.Join(t.TempDir(), "proton")
		if err := os.WriteFile(p, goodBinary, 0o000); err != nil {
			t.Fatal(err)
		}
		cases["no permission"] = p
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			probe := &fakeProbe{version: lockedVersion}
			r := check(t, newGate(goodBinary, probe), path)
			wantFail(t, r, ReasonBackendUnreadable)
			if len(probe.paths) != 0 {
				t.Fatalf("an unreadable binary must not be probed, got %v", probe.paths)
			}
		})
	}
}

func TestUnsupportedPlatformFailsWithoutTouchingTheFile(t *testing.T) {
	opens := 0
	probe := &fakeProbe{version: lockedVersion}
	g := newGate(goodBinary, probe)
	g.Platform = "linux/arm64"
	g.open = func(string) (readFile, error) { opens++; return nil, errors.New("must not open") }
	r := check(t, g, writeBinary(t, goodBinary))
	wantFail(t, r, ReasonPlatformUnsupported)
	if opens != 0 || len(probe.paths) != 0 {
		t.Fatalf("opens %d probes %d, want none", opens, len(probe.paths))
	}
}

func TestChecksumMismatchFailsWithoutProbing(t *testing.T) {
	other := []byte("a different executable")
	path := writeBinary(t, other)
	probe := &fakeProbe{version: lockedVersion} // even a perfect answer must not matter
	r := check(t, newGate(goodBinary, probe), path)
	wantFail(t, r, ReasonChecksumMismatch)
	if r.ExpectedSHA256 != sum(goodBinary) || r.ActualSHA256 != sum(other) {
		t.Fatalf("both checksums must be reported: %+v", r)
	}
	if len(probe.paths) != 0 {
		t.Fatalf("a binary that fails the checksum must not be run, got %v", probe.paths)
	}
}

func TestExpiredOrAbsentOverrideDoesNotRelaxTheChecksum(t *testing.T) {
	other := []byte("a different executable")
	path := writeBinary(t, other)
	probe := &fakeProbe{version: lockedVersion}
	g := newGate(goodBinary, probe)
	g.Override = mustOverride(t, "2026-11-06") // the day before "now" (2026-11-07)
	r := check(t, g, path)
	wantFail(t, r, ReasonChecksumMismatch)
	if r.OverrideActive || r.OverrideUsed || r.OverrideDate != "2026-11-06" {
		t.Fatalf("an expired override is reported as configured, inactive, unused: %+v", r)
	}
	if len(probe.paths) != 0 {
		t.Fatalf("no probe expected, got %v", probe.paths)
	}
}

func TestActiveOverrideRelaxesOnlyTheChecksum(t *testing.T) {
	other := []byte("a different executable")
	path := writeBinary(t, other)
	probe := &fakeProbe{version: lockedVersion}
	g := newGate(goodBinary, probe)
	g.Override = mustOverride(t, "2026-11-07")
	r := check(t, g, path)
	if !r.OK {
		t.Fatalf("want OK under the override, got %+v", r)
	}
	if !r.OverrideActive || !r.OverrideUsed || r.OverrideDate != "2026-11-07" {
		t.Fatalf("the override must be reported as active and used: %+v", r)
	}
	if r.ActualSHA256 != sum(other) || r.ExpectedSHA256 != sum(goodBinary) {
		t.Fatalf("checksums still reported as they are: %+v", r)
	}
	if len(probe.paths) != 1 {
		t.Fatalf("the version must still be probed once, got %v", probe.paths)
	}
}

func TestOverrideNeverRelaxesTheVersion(t *testing.T) {
	versions := map[string]string{
		"upstream same base":      "5.1.0",
		"another ezop build":      "5.1.0-ezop.2",
		"another base":            "6.0.0-ezop.1",
		"empty":                   "",
		"leading space":           " 5.1.0-ezop.1",
		"trailing newline":        "5.1.0-ezop.1\n",
		"v prefix":                "v5.1.0-ezop.1",
		"longer suffix":           "5.1.0-ezop.1-dirty",
		"prefix of the real one":  "5.1.0-ezop",
		"upper case":              "5.1.0-EZOP.1",
		"snapshot":                "5.1.0-SNAPSHOT-fd3d3ad",
		"two versions":            "5.1.0-ezop.1 5.1.0",
		"locked version, padded":  lockedVersion + "\x00",
		"locked version, doubled": lockedVersion + lockedVersion,
	}
	other := []byte("a different executable")
	for name, v := range versions {
		for _, mismatchedChecksum := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				content := goodBinary // checksum matches: only the version can fail
				if mismatchedChecksum {
					content = other // the override is what lets this one reach the version check
				}
				g := newGate(goodBinary, &fakeProbe{version: v})
				g.Override = mustOverride(t, "2026-12-31")
				r := check(t, g, writeBinary(t, content))
				wantFail(t, r, ReasonVersionMismatch)
				if r.OverrideUsed {
					t.Fatalf("a failed gate must not report the override as used: %+v", r)
				}
				if r.ExpectedVersion != lockedVersion {
					t.Fatalf("expected version: %+v", r)
				}
			})
		}
	}
}

func TestOverrideWithMatchingChecksumIsActiveButNotUsed(t *testing.T) {
	path := writeBinary(t, goodBinary)
	probe := &fakeProbe{version: lockedVersion}
	g := newGate(goodBinary, probe)
	g.Override = mustOverride(t, "2026-11-07")
	r := check(t, g, path)
	if !r.OK || !r.OverrideActive || r.OverrideUsed || r.OverrideDate != "2026-11-07" {
		t.Fatalf("want OK, active, not used: %+v", r)
	}
}

func TestProbeFailureFailsClosedEvenWithAnOverride(t *testing.T) {
	boom := errors.New("exec: not permitted")
	for _, content := range [][]byte{goodBinary, []byte("a different executable")} {
		probe := &fakeProbe{err: boom, version: lockedVersion} // a version next to an error must be ignored
		g := newGate(goodBinary, probe)
		g.Override = mustOverride(t, "2026-12-31")
		r := check(t, g, writeBinary(t, content))
		wantFail(t, r, ReasonProbeFailed)
		if r.ActualVersion != "" || r.OverrideUsed {
			t.Fatalf("nothing may be partially accepted: %+v", r)
		}
	}
}

func TestProbeSeesTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	probe := &fakeProbe{version: lockedVersion}
	if _, err := newGate(goodBinary, probe).Check(ctx, writeBinary(t, goodBinary)); err != nil {
		t.Fatal(err)
	}
	if len(probe.ctxErr) != 1 || probe.ctxErr[0] == nil {
		t.Fatalf("the probe must receive the caller's context, got %v", probe.ctxErr)
	}
}

func TestHostileVersionTextIsCappedAndPrintable(t *testing.T) {
	for name, v := range map[string]string{
		"very long":     strings.Repeat("9", 1<<20),
		"control chars": "5.1.0\x1b[31m\nINJECTED",
		"non ascii":     "5.1.0-\u202eezop.1",
	} {
		t.Run(name, func(t *testing.T) {
			r := check(t, newGate(goodBinary, &fakeProbe{version: v}), writeBinary(t, goodBinary))
			wantFail(t, r, ReasonVersionMismatch)
			if len(r.ActualVersion) > 64 {
				t.Fatalf("actual version is %d bytes, want at most 64", len(r.ActualVersion))
			}
			for _, c := range []byte(r.ActualVersion) {
				if c < 0x20 || c > 0x7e {
					t.Fatalf("actual version %q contains a non-printable byte", r.ActualVersion)
				}
			}
		})
	}
}

func TestOverrideDateBoundariesAreUTCDays(t *testing.T) {
	other := []byte("a different executable")
	path := writeBinary(t, other)
	cases := []struct {
		name, now string
		active    bool
	}{
		{"start of the day", "2026-11-07T00:00:00Z", true},
		{"last nanosecond of the day", "2026-11-07T23:59:59.999999999Z", true},
		{"first instant of the next day", "2026-11-08T00:00:00Z", false},
		{"day before", "2026-11-06T23:59:59Z", true},
		{"a year later", "2027-11-07T12:00:00Z", false},
		{"+14:00 zone, same instant as last second of the day", "2026-11-08T13:59:59+14:00", true},
		{"+14:00 zone, first instant of the next UTC day", "2026-11-08T14:00:00+14:00", false},
		{"-12:00 zone, first instant of the next UTC day", "2026-11-07T12:00:00-12:00", false},
		{"-12:00 zone, one second earlier", "2026-11-07T11:59:59-12:00", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			probe := &fakeProbe{version: lockedVersion}
			g := newGate(goodBinary, probe)
			g.Now = at(t, c.now)
			g.Override = mustOverride(t, "2026-11-07")
			r := check(t, g, path)
			if r.OverrideActive != c.active || r.OK != c.active || r.OverrideUsed != c.active {
				t.Fatalf("now %s: active=%v ok=%v used=%v, want all %v", c.now, r.OverrideActive, r.OK, r.OverrideUsed, c.active)
			}
			if !c.active && len(probe.paths) != 0 {
				t.Fatalf("expired override must not probe, got %v", probe.paths)
			}
		})
	}
}

func TestParseOverrideDate(t *testing.T) {
	for _, ok := range []string{"2026-11-07", "2028-02-29", "2026-01-01", "2026-12-31"} {
		o, err := ParseOverrideDate(ok)
		if err != nil {
			t.Errorf("%q: %v", ok, err)
			continue
		}
		if o.Date() != ok {
			t.Errorf("%q: Date() = %q", ok, o.Date())
		}
	}
	for _, bad := range []string{
		"", " 2026-11-07", "2026-11-07 ", "2026-11-7", "2026-1-07", "2026-13-01", "2026-00-10", "2026-02-30",
		"2027-02-29", "2026/11/07", "2026-11-07T00:00:00Z", "07-11-2026", "20261107", "0000-00-00", "26-11-07",
		"2026-11-07\n", "tomorrow", "+2026-11-07",
	} {
		if o, err := ParseOverrideDate(bad); err == nil {
			t.Errorf("%q should be rejected, got %+v", bad, o)
		}
	}
	if (Override{}).Date() != "" {
		t.Error("the zero Override has no date")
	}
}

func TestMisuseIsAnErrorNotAPass(t *testing.T) {
	path := writeBinary(t, goodBinary)
	if r, err := (Gate{Platform: "linux/amd64", Probe: &fakeProbe{}}).Check(context.Background(), path); err == nil || r.OK {
		t.Fatalf("nil lock: want an error and no pass, got %+v %v", r, err)
	}
	if r, err := (Gate{Lock: lockFor(goodBinary), Platform: "linux/amd64"}).Check(context.Background(), path); err == nil || r.OK {
		t.Fatalf("nil probe: want an error and no pass, got %+v %v", r, err)
	}
	if (Result{}).OK {
		t.Fatal("the zero Result must not be a pass")
	}
}

// A nil function wrapped in ProbeFunc is a non-nil Probe interface value, so
// the plain nil check misses it. Calling it would panic; it is misuse and must
// be the same error as no probe, whatever the file looks like.
func TestNilProbeFuncIsMisuseNotAPanic(t *testing.T) {
	matching := writeBinary(t, goodBinary)
	other := writeBinary(t, []byte("a different executable"))
	missing := filepath.Join(t.TempDir(), "nope")
	for name, path := range map[string]string{"matching checksum": matching, "other checksum": other, "missing file": missing} {
		t.Run(name, func(t *testing.T) {
			g := newGate(goodBinary, ProbeFunc(nil))
			g.Override = mustOverride(t, "2026-12-31")
			var (
				r   Result
				err error
			)
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Fatalf("Check panicked on a nil ProbeFunc: %v", p)
					}
				}()
				r, err = g.Check(context.Background(), path)
			}()
			if err == nil || r != (Result{}) {
				t.Fatalf("want an error and the zero Result, got %+v, %v", r, err)
			}
			if !strings.Contains(err.Error(), "no probe") {
				t.Fatalf("want the same misuse error as a nil probe, got %v", err)
			}
		})
	}
}

func TestNonNilProbeFuncStillWorks(t *testing.T) {
	var calls int
	g := newGate(goodBinary, ProbeFunc(func(ctx context.Context, path string) (string, error) {
		calls++
		return lockedVersion, nil
	}))
	r := check(t, g, writeBinary(t, goodBinary))
	if !r.OK || calls != 1 {
		t.Fatalf("a real ProbeFunc must be called once and pass: ok=%v calls=%d %+v", r.OK, calls, r)
	}
}

func TestPlainNilProbeStillTheSameError(t *testing.T) {
	r, err := (Gate{Lock: lockFor(goodBinary), Platform: "linux/amd64", Probe: nil}).Check(context.Background(), writeBinary(t, goodBinary))
	if err == nil || r != (Result{}) || !strings.Contains(err.Error(), "no probe") {
		t.Fatalf("got %+v, %v", r, err)
	}
}

func TestDefaultPlatformIsTheRunningOne(t *testing.T) {
	if got, want := CurrentPlatform(), runtime.GOOS+"/"+runtime.GOARCH; got != want {
		t.Fatalf("CurrentPlatform() = %q, want %q", got, want)
	}
	g := newGate(goodBinary, &fakeProbe{version: lockedVersion})
	g.Platform = ""
	r := check(t, g, writeBinary(t, goodBinary))
	if CurrentPlatform() == "linux/amd64" {
		if !r.OK {
			t.Fatalf("on linux/amd64 the default platform finds the entry: %+v", r)
		}
	} else {
		wantFail(t, r, ReasonPlatformUnsupported)
	}
}

// countingFile counts how much of the binary is read.
type countingFile struct {
	f    *os.File
	read int64
}

func (c *countingFile) Read(p []byte) (int, error) {
	n, err := c.f.Read(p)
	c.read += int64(n)
	return n, err
}
func (c *countingFile) Stat() (fs.FileInfo, error) { return c.f.Stat() }
func (c *countingFile) Close() error               { return c.f.Close() }

func TestTheFileIsOpenedAndReadOnce(t *testing.T) {
	content := []byte(strings.Repeat("x", 3<<20)) // larger than any single read buffer
	path := writeBinary(t, content)
	opens := 0
	var cf *countingFile
	g := newGate(content, &fakeProbe{version: lockedVersion})
	g.open = func(p string) (readFile, error) {
		opens++
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		cf = &countingFile{f: f}
		return cf, nil
	}
	r := check(t, g, path)
	if !r.OK {
		t.Fatalf("%+v", r)
	}
	if opens != 1 || cf.read != int64(len(content)) {
		t.Fatalf("opens %d, bytes read %d of %d: want one open and exactly one pass over the file", opens, cf.read, len(content))
	}
}

func TestRecheckBeforeASpawn(t *testing.T) {
	path := writeBinary(t, goodBinary)
	probe := &fakeProbe{version: lockedVersion}
	g := newGate(goodBinary, probe)
	accepted := check(t, g, path)
	if !accepted.OK {
		t.Fatalf("setup: %+v", accepted)
	}
	probe.paths = nil

	t.Run("same file", func(t *testing.T) {
		if r := g.Recheck(path, accepted); !r.OK {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("never probes", func(t *testing.T) {
		g.Recheck(path, accepted)
		if len(probe.paths) != 0 {
			t.Fatalf("a recheck must not run the binary, got %v", probe.paths)
		}
	})
	t.Run("swapped content", func(t *testing.T) {
		if err := os.WriteFile(path, []byte("swapped by proton update"), 0o755); err != nil {
			t.Fatal(err)
		}
		wantFail(t, g.Recheck(path, accepted), ReasonBinaryChanged)
		if err := os.WriteFile(path, goodBinary, 0o755); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("removed", func(t *testing.T) {
		wantFail(t, g.Recheck(filepath.Join(t.TempDir(), "gone"), accepted), ReasonBackendMissing)
	})
	t.Run("a result that did not pass cannot be rechecked into a pass", func(t *testing.T) {
		failed := check(t, g, filepath.Join(t.TempDir(), "gone"))
		wantFail(t, g.Recheck(path, failed), ReasonBackendMissing)
		wantFail(t, g.Recheck(path, Result{}), ReasonNotVerified)
	})
}

func TestRecheckHoldsAnOverrideToTheApprovedFileAndTheDate(t *testing.T) {
	other := []byte("a different executable")
	path := writeBinary(t, other)
	g := newGate(goodBinary, &fakeProbe{version: lockedVersion})
	g.Override = mustOverride(t, "2026-11-07")
	accepted := check(t, g, path)
	if !accepted.OK || !accepted.OverrideUsed {
		t.Fatalf("setup: %+v", accepted)
	}
	if r := g.Recheck(path, accepted); !r.OK || !r.OverrideUsed {
		t.Fatalf("same file, still within the date: %+v", r)
	}
	// A different file is not what the override approved, even though the
	// override is still valid.
	if err := os.WriteFile(path, []byte("yet another executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantFail(t, g.Recheck(path, accepted), ReasonBinaryChanged)
	if err := os.WriteFile(path, other, 0o755); err != nil {
		t.Fatal(err)
	}
	// The date passes while the server is running.
	g.Now = at(t, "2026-11-08T00:00:00Z")
	wantFail(t, g.Recheck(path, accepted), ReasonOverrideExpired)
}

func TestTheEmbeddedLockIsUsableByTheGate(t *testing.T) {
	lock, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	probe := &fakeProbe{version: lock.Version}
	g := Gate{Lock: lock, Platform: "linux/amd64", Probe: probe}
	r := check(t, g, writeBinary(t, goodBinary)) // not the real binary
	wantFail(t, r, ReasonChecksumMismatch)
	if r.ExpectedSHA256 != lock.Platforms["linux/amd64"].BinarySHA256 || r.ExpectedVersion != "5.1.0-ezop.1" {
		t.Fatalf("expectation from the embedded lock: %+v", r)
	}
	if len(probe.paths) != 0 {
		t.Fatal("not probed")
	}
}

var _ io.Reader = (*countingFile)(nil)
