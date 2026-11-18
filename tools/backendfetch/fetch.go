package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

// The checks a fetch can fail on. Every failure is a *CheckError naming one of
// them, so a caller (and the operator reading stderr) sees which check broke.
const (
	CheckOptions    = "options"
	CheckLock       = "lock values"
	CheckPlatform   = "platform"
	CheckDownload   = "download archive"
	CheckArchiveSHA = "archive sha256"
	CheckChecksums  = "checksums.txt"
	CheckEntries    = "archive entries"
	CheckMember     = "member"
	CheckBinarySHA  = "binary sha256"
	CheckInstall    = "install"
)

// CheckError is a failed check.
type CheckError struct {
	Check string
	Err   error
}

func (e *CheckError) Error() string { return "backendfetch: " + e.Check + ": " + e.Err.Error() }
func (e *CheckError) Unwrap() error { return e.Err }

func checkErr(check, format string, args ...any) *CheckError {
	return &CheckError{Check: check, Err: fmt.Errorf(format, args...)}
}

// Limits bound what a fetch will download and decompress. Zero fields take the
// defaults, which are generous for the real release (archives of about 11 MB,
// executables of about 30 MB) and small enough to stop an abusive server or
// archive.
type Limits struct {
	Archive   int64 // bytes of the downloaded archive
	Checksums int64 // bytes of checksums.txt
	Member    int64 // bytes of the extracted executable
	Expanded  int64 // bytes a .tar.gz may expand to while it is read
	Entries   int   // entries in an archive
}

func (l Limits) withDefaults() Limits {
	if l.Archive == 0 {
		l.Archive = 64 << 20
	}
	if l.Checksums == 0 {
		l.Checksums = 1 << 20
	}
	if l.Member == 0 {
		l.Member = 128 << 20
	}
	if l.Expanded == 0 {
		l.Expanded = 256 << 20
	}
	if l.Entries == 0 {
		l.Entries = 1000
	}
	return l
}

// Options configure one fetch.
type Options struct {
	Lock     *backendlock.Lock
	Platform string // "os/arch" key of the lock; empty means the running platform
	Target   string // the Backend is installed as <Target>/backend/<member>
	Client   *http.Client
	Limits   Limits
}

// Report says what a successful fetch installed.
type Report struct {
	Path             string // where the Backend was installed
	Asset            string // the release archive it came from
	ArchiveSHA256    string
	BinarySHA256     string
	ChecksumsChecked bool   // the release's checksums.txt was reachable and agreed
	ChecksumsNote    string // why it was not checked, if it was not
}

const downloadTimeout = 5 * time.Minute

// Values from the lock become parts of a URL and of a file name, so they are
// checked here even though the lock loader checks them too: a Lock built by
// hand must not be able to steer the request or the write.
var (
	forkRE   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	tokenRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	memberOK = map[string]bool{"proton": true, "proton.exe": true}
	hashRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sumLine  = regexp.MustCompile(`^([0-9a-f]{64})  (\S+)$`)
)

// Fetch downloads the locked archive for the platform, verifies it and the
// member the lock names, and installs that member as <Target>/backend/<member>
// through a temporary file in the same directory and a rename. Nothing is
// written to the target unless every check passed, so a failed check leaves an
// existing destination untouched. The final rename replaces an existing
// destination; Go does not guarantee that to be atomic on non-Unix platforms
// (see install). The fetched file is never executed and PATH is never
// consulted. The errors are *CheckError values.
func Fetch(ctx context.Context, o Options) (*Report, error) {
	if o.Lock == nil {
		return nil, checkErr(CheckOptions, "no lock")
	}
	if o.Target == "" {
		return nil, checkErr(CheckOptions, "no target directory")
	}
	platform := o.Platform
	if platform == "" {
		platform = backendlock.CurrentPlatform()
	}
	entry, ok := o.Lock.Platforms[platform]
	if !ok {
		return nil, checkErr(CheckPlatform, "the lock has no entry for %q", platform)
	}
	if !forkRE.MatchString(o.Lock.Repo) || !tokenRE.MatchString(o.Lock.Tag) || !tokenRE.MatchString(entry.Asset) ||
		!memberOK[entry.Member] || !hashRE.MatchString(entry.ArchiveSHA256) || !hashRE.MatchString(entry.BinarySHA256) {
		return nil, checkErr(CheckLock, "the lock entry for %q holds values that cannot be used", platform)
	}
	lim := o.Limits.withDefaults()

	client := &http.Client{Timeout: downloadTimeout}
	if o.Client != nil {
		c := *o.Client
		client = &c
	}
	client.CheckRedirect = httpsRedirectsOnly // the tool's policy, whatever the client brought
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	base := "https://github.com/" + o.Lock.Repo + "/releases/download/" + o.Lock.Tag + "/"

	archive, _, err := get(ctx, client, base+entry.Asset, lim.Archive)
	if err != nil {
		return nil, checkErr(CheckDownload, "%s: %v", entry.Asset, err)
	}
	if got := sha256Hex(archive); got != entry.ArchiveSHA256 {
		return nil, checkErr(CheckArchiveSHA, "%s is %s, the lock says %s", entry.Asset, got, entry.ArchiveSHA256)
	}
	report := &Report{Asset: entry.Asset, ArchiveSHA256: entry.ArchiveSHA256, BinarySHA256: entry.BinarySHA256}
	if err := checkReleaseChecksums(ctx, client, base+"checksums.txt", entry.Asset, entry.ArchiveSHA256, lim.Checksums, report); err != nil {
		return nil, err
	}

	binary, err := extractMember(entry.Asset, archive, entry.Member, lim)
	if err != nil {
		return nil, err
	}
	if got := sha256Hex(binary); got != entry.BinarySHA256 {
		return nil, checkErr(CheckBinarySHA, "%s in %s is %s, the lock says %s", entry.Member, entry.Asset, got, entry.BinarySHA256)
	}
	dest, err := install(o.Target, entry.Member, binary)
	if err != nil {
		return nil, err
	}
	report.Path = dest
	return report, nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// httpsRedirectsOnly allows a few redirects, and only to https URLs.
func httpsRedirectsOnly(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("stopped after 5 redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing a redirect to a non-https URL (%s)", req.URL.Scheme)
	}
	return nil
}

var errTooLarge = errors.New("larger than its size cap")

// get downloads url into memory. Only status 200 counts; the body is capped.
func get(ctx context.Context, c *http.Client, url string, limit int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "proton-calendar-manager-backendfetch")
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }() // the body was read (or abandoned) above; nothing depends on this error
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, resp.StatusCode, errTooLarge
	}
	b, tooBig, err := readCapped(resp.Body, limit)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if tooBig {
		return nil, resp.StatusCode, errTooLarge
	}
	return b, resp.StatusCode, nil
}

// checkReleaseChecksums compares the lock's archive hash with the release's
// own checksums.txt. A checksums.txt that cannot be fetched (transport error
// or any status other than 200) is not an error: the lock already pins the
// archive, so the file is a second witness, and the report says it was not
// checked. A checksums.txt that is fetched must be well formed, list the
// asset exactly once and agree; anything else fails the fetch.
func checkReleaseChecksums(ctx context.Context, c *http.Client, url, asset, want string, limit int64, r *Report) error {
	body, _, err := get(ctx, c, url, limit)
	switch {
	case errors.Is(err, errTooLarge):
		return checkErr(CheckChecksums, "larger than %d bytes", limit)
	case err != nil:
		r.ChecksumsNote = err.Error()
		return nil
	}
	var listed []string
	text := strings.TrimSuffix(string(body), "\n")
	if text != "" || len(body) > 0 {
		for i, line := range strings.Split(text, "\n") {
			m := sumLine.FindStringSubmatch(line)
			if m == nil {
				return checkErr(CheckChecksums, "line %d is not '<sha256>  <name>'", i+1)
			}
			if m[2] == asset {
				listed = append(listed, m[1])
			}
		}
	}
	switch {
	case len(listed) == 0:
		return checkErr(CheckChecksums, "does not list %s", asset)
	case len(listed) > 1:
		return checkErr(CheckChecksums, "lists %s %d times", asset, len(listed))
	case listed[0] != want:
		return checkErr(CheckChecksums, "lists %s as %s, the lock says %s", asset, listed[0], want)
	}
	r.ChecksumsChecked = true
	return nil
}

// install writes data to <target>/backend/<member> with the executable bit,
// through a temporary file in the same directory followed by a rename onto the
// destination. It runs only after every check has passed. The rename replaces
// an existing file, but the Go documentation for os.Rename says: "Even within
// the same directory, on non-Unix platforms Rename is not an atomic
// operation." So no atomic replacement is claimed here, and a crash or a
// failure at the rename can leave the temporary file behind. Ordinary failures
// remove it.
func install(target, member string, data []byte) (string, error) {
	dir := filepath.Join(target, "backend")
	dest := filepath.Join(dir, member)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", checkErr(CheckInstall, "%v", err)
	}
	tmp, err := os.CreateTemp(dir, ".fetch-*")
	if err != nil {
		return "", checkErr(CheckInstall, "%v", err)
	}
	name := tmp.Name()
	done := false
	defer func() {
		if !done {
			_ = os.Remove(name) // best effort: the temp file is ours and the original error is returned
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", checkErr(CheckInstall, "%v", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", checkErr(CheckInstall, "%v", err)
	}
	if err := tmp.Close(); err != nil {
		return "", checkErr(CheckInstall, "%v", err)
	}
	if err := os.Chmod(name, 0o755); err != nil {
		return "", checkErr(CheckInstall, "%v", err)
	}
	if err := os.Rename(name, dest); err != nil {
		return "", checkErr(CheckInstall, "%v", err)
	}
	done = true
	return dest, nil
}
