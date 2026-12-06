package backendlock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"time"
)

// Probe asks the Backend at path for the version it reports. The real probe
// (a later change) runs `proton version` under the runner's gate_version
// invocation kind and returns the version token; this package never starts a
// process. The gate compares the returned string with the lock's version by
// exact equality, so extracting the token from the command output (trimming a
// newline, say) is the probe's job.
type Probe interface {
	Version(ctx context.Context, path string) (string, error)
}

// ProbeFunc adapts a function to Probe.
type ProbeFunc func(ctx context.Context, path string) (string, error)

// Version calls f.
func (f ProbeFunc) Version(ctx context.Context, path string) (string, error) { return f(ctx, path) }

// isNilProbeFunc reports a nil function wrapped in ProbeFunc. Such a value is
// a non-nil Probe interface, so the plain nil check misses it, yet calling it
// would panic. Other nil implementations of Probe are not detected.
func isNilProbeFunc(p Probe) bool {
	f, ok := p.(ProbeFunc)
	return ok && f == nil
}

// Reason says why a Result is not a pass. The values are the closed set the
// error detail `reason` will carry; only backend_missing is named by
// the architecture, the others are narrow choices made here.
type Reason string

const (
	ReasonBackendMissing      Reason = "backend_missing"      // no file at the path
	ReasonBackendUnreadable   Reason = "backend_unreadable"   // not a regular file, or it could not be read
	ReasonPlatformUnsupported Reason = "platform_unsupported" // the lock has no entry for this platform
	ReasonChecksumMismatch    Reason = "checksum_mismatch"    // SHA-256 differs and no override applies
	ReasonVersionMismatch     Reason = "version_mismatch"     // the probe did not report exactly the locked version
	ReasonProbeFailed         Reason = "probe_failed"         // the probe could not answer
	ReasonBinaryChanged       Reason = "binary_changed"       // Recheck: the file is not the one that was accepted
	ReasonOverrideExpired     Reason = "override_expired"     // Recheck: the override that accepted the file has lapsed
	ReasonNotVerified         Reason = "not_verified"         // Recheck: there is no accepted result to hold the file to
)

// Override is the checksum-only relaxation `allow_unlocked_backend_until`.
// The zero Override is "not configured". It relaxes only the
// checksum, never the version, and is valid through the whole UTC day it
// names.
type Override struct {
	day time.Time // midnight UTC of the last valid day
}

const dateLayout = "2006-01-02"

// ParseOverrideDate reads an override date. Only the exact form YYYY-MM-DD of
// a valid calendar date is accepted: no padding, no time, no other layout.
func ParseOverrideDate(s string) (Override, error) {
	t, err := time.Parse(dateLayout, s)
	if err != nil || t.Format(dateLayout) != s {
		return Override{}, fmt.Errorf("allow_unlocked_backend_until: want a date as YYYY-MM-DD, got %s", show(s))
	}
	return Override{day: t}, nil
}

// Date returns the configured date as YYYY-MM-DD, or "" when none is set.
func (o Override) Date() string {
	if o.day.IsZero() {
		return ""
	}
	return o.day.Format(dateLayout)
}

// activeAt reports whether the override is configured and its UTC day has not
// yet ended at now.
func (o Override) activeAt(now time.Time) bool {
	return !o.day.IsZero() && now.UTC().Before(o.day.AddDate(0, 0, 1))
}

// Result is the outcome of a gate decision. The zero Result is not a pass.
// Expected and actual values are filled in as far as they were established.
type Result struct {
	OK     bool
	Reason Reason // empty when OK

	ExpectedVersion string // the lock's version
	ActualVersion   string // what the probe reported (capped and printable); empty if not probed
	ExpectedSHA256  string // the lock's checksum for the platform
	ActualSHA256    string // the checksum of the file that was read

	OverrideDate   string // the configured date, or ""
	OverrideActive bool   // the date was still valid at the time of the decision
	OverrideUsed   bool   // the override let a different checksum pass; only ever true when OK
}

// Gate decides whether a file is exactly the locked Backend. Lock and
// Probe are required. Platform defaults to the running one. Now defaults to
// time.Now. A Gate holds no state and starts no process.
type Gate struct {
	Lock     *Lock
	Platform string // "os/arch" key of Lock.Platforms
	Probe    Probe
	Override Override
	Now      func() time.Time

	open func(path string) (readFile, error) // test seam; nil means os.Open
}

// readFile is what the gate needs from an opened binary.
type readFile interface {
	io.Reader
	io.Closer
	Stat() (fs.FileInfo, error)
}

// CurrentPlatform returns the "os/arch" key of the running program.
func CurrentPlatform() string { return runtime.GOOS + "/" + runtime.GOARCH }

// Check decides whether the file at path is the locked Backend. The order is
// fixed: the platform is looked up, the file is opened and hashed once, and
// only then, if the checksum matches (or an active override relaxes it), the
// probe is asked for the version, which must equal the lock's version exactly.
// A file that fails the checksum without an active override is never probed,
// so an unverified binary is not run. Any failure is a Result with OK false
// and a Reason; the error return is only for misuse (no lock, no probe).
func (g Gate) Check(ctx context.Context, path string) (Result, error) {
	if g.Lock == nil {
		return Result{}, errors.New("backend gate: no lock")
	}
	if g.Probe == nil || isNilProbeFunc(g.Probe) {
		return Result{}, errors.New("backend gate: no probe")
	}
	now := g.now()
	res := Result{
		ExpectedVersion: g.Lock.Version,
		OverrideDate:    g.Override.Date(),
		OverrideActive:  g.Override.activeAt(now),
	}
	platform := g.Platform
	if platform == "" {
		platform = CurrentPlatform()
	}
	entry, ok := g.Lock.Platforms[platform]
	if !ok {
		return res.fail(ReasonPlatformUnsupported), nil
	}
	res.ExpectedSHA256 = entry.BinarySHA256

	sha, reason := g.hash(path)
	if reason != "" {
		return res.fail(reason), nil
	}
	res.ActualSHA256 = sha
	relaxed := false
	if sha != entry.BinarySHA256 {
		if !res.OverrideActive {
			return res.fail(ReasonChecksumMismatch), nil
		}
		relaxed = true
	}

	version, err := g.Probe.Version(ctx, path)
	if err != nil {
		return res.fail(ReasonProbeFailed), nil
	}
	res.ActualVersion = safeVersion(version)
	if version != g.Lock.Version {
		return res.fail(ReasonVersionMismatch), nil
	}
	res.OK = true
	res.OverrideUsed = relaxed
	return res, nil
}

// Recheck is what the runner calls before every spawn. It reads the file once
// and holds it to the result Check accepted: the same SHA-256 (so a binary
// swapped after the start, for example by `proton update`, fails even under an
// override), and an override that accepted the file must still be valid. It
// never runs the Backend and cannot turn a failed result into a pass.
func (g Gate) Recheck(path string, accepted Result) Result {
	res := accepted
	res.OK, res.OverrideUsed = false, false
	res.OverrideActive = g.Override.activeAt(g.now())
	if !accepted.OK {
		if res.Reason == "" {
			res.Reason = ReasonNotVerified
		}
		return res
	}
	if accepted.OverrideUsed && !res.OverrideActive {
		return res.fail(ReasonOverrideExpired)
	}
	sha, reason := g.hash(path)
	if reason != "" {
		return res.fail(reason)
	}
	if sha != accepted.ActualSHA256 {
		res.ActualSHA256 = sha
		return res.fail(ReasonBinaryChanged)
	}
	res.OK, res.Reason, res.OverrideUsed = true, "", accepted.OverrideUsed
	return res
}

func (g Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// fail returns r as a failure for reason, never reporting the override as used.
func (r Result) fail(reason Reason) Result {
	r.OK, r.Reason, r.OverrideUsed = false, reason, false
	return r
}

// hash opens the file once, requires a regular file, and reads it once. A
// failure to close the file counts as unreadable: the gate fails closed.
func (g Gate) hash(path string) (sum string, reason Reason) {
	open := g.open
	if open == nil {
		open = openRegular
	}
	f, err := open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ReasonBackendMissing
		}
		return "", ReasonBackendUnreadable
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && reason == "" {
			sum, reason = "", ReasonBackendUnreadable
		}
	}()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", ReasonBackendUnreadable
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", ReasonBackendUnreadable
	}
	return hex.EncodeToString(h.Sum(nil)), ""
}

var errNotRegular = errors.New("not a regular file")

// openRegular opens path for reading, but only if it is a regular file. The
// check before the open matters: opening a FIFO for reading blocks until a
// writer appears, and a device can produce data without end. The handle is
// checked again after the open (hash), so a swap between the two is caught.
func openRegular(path string) (readFile, error) {
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	return os.Open(path)
}

// safeVersion returns what the probe reported if it is short printable ASCII
// and a fixed marker otherwise, so hostile output cannot flood or spoof a
// report.
func safeVersion(s string) string {
	if len(s) > 64 {
		return "(unrecognized)"
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return "(unrecognized)"
		}
	}
	return s
}
