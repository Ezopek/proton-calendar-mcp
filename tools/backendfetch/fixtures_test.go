package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

const (
	testVersion = "5.1.0-ezop.1"
	testTag     = "v5.1.0-ezop.1"
	releasePath = "/Ezopek/proton-cli/releases/download/" + testTag + "/"
)

var (
	linuxBinary   = []byte("synthetic linux backend executable\n")
	windowsBinary = []byte("synthetic windows backend executable\r\n")
	launcherBytes = []byte("synthetic windows launcher, never the backend\r\n")
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// entry is one archive member. typ is a tar type flag (0 means a regular
// file). badCRC writes a ZIP entry whose stored CRC cannot match its data, so
// that merely reading it fails: a test can then prove an entry is never read.
type entry struct {
	name   string
	data   []byte
	typ    byte
	badCRC bool
}

func tarGz(t *testing.T, entries []entry) []byte {
	t.Helper()
	b, err := tarGzErr(entries)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// tarGzErr builds a .tar.gz, or reports a name or header the tar format
// cannot represent.
func tarGzErr(entries []entry) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hd := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o644, Size: int64(len(e.data))}
		if typ == tar.TypeSymlink {
			hd.Linkname, hd.Size = "/usr/bin/true", 0
		}
		if typ == tar.TypeDir {
			hd.Size = 0
		}
		if err := tw.WriteHeader(hd); err != nil {
			return nil, err
		}
		if hd.Size > 0 {
			if _, err := tw.Write(e.data); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func zipBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		switch {
		case e.badCRC:
			h := &zip.FileHeader{Name: e.name, Method: zip.Store, CRC32: crc32.ChecksumIEEE(e.data) ^ 0xdeadbeef,
				CompressedSize64: uint64(len(e.data)), UncompressedSize64: uint64(len(e.data))}
			w, err := zw.CreateRaw(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(e.data); err != nil {
				t.Fatal(err)
			}
		default:
			w, err := zw.Create(e.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// linuxEntries and windowsEntries mirror the layout of the real release
// archives, as observed with the opt-in release test.
func linuxEntries() []entry {
	return []entry{
		{name: "LICENSE", data: []byte("MIT\n")},
		{name: "completions/proton.bash", data: []byte("# completion\n")},
		{name: "proton", data: linuxBinary},
	}
}

func windowsEntries() []entry {
	return []entry{
		{name: "LICENSE", data: []byte("MIT\n")},
		{name: "completions/proton.bash", data: []byte("# completion\n")},
		{name: "proton-cli.exe", data: launcherBytes, badCRC: true},
		{name: "proton.exe", data: windowsBinary},
	}
}

// release is a fake release host. Requests are served from files; status and
// redirects can be overridden per path.
type release struct {
	t         *testing.T
	mu        sync.Mutex
	files     map[string][]byte
	status    map[string]int
	redirects map[string]string
	fail      map[string]bool // paths whose request fails in the transport
	requests  []string
	hosts     []string // scheme://host of every request as the tool built it
	srv       *httptest.Server
}

func newRelease(t *testing.T) *release {
	r := &release{t: t, files: map[string][]byte{}, status: map[string]int{}, redirects: map[string]string{}, fail: map[string]bool{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.requests = append(r.requests, req.URL.Path)
		code, hasCode := r.status[req.URL.Path]
		to, redirect := r.redirects[req.URL.Path]
		data, ok := r.files[req.URL.Path]
		r.mu.Unlock()
		switch {
		case redirect:
			http.Redirect(w, req, to, http.StatusFound)
		case hasCode:
			http.Error(w, "forced", code)
		case !ok:
			http.NotFound(w, req)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(data)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *release) put(name string, data []byte) { r.files[releasePath+name] = data }

func (r *release) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.requests...)
}

// client returns an HTTP client that sends every request, whatever its host,
// to the fake server. The URL the tool built (host, path) is kept in the
// request, so the test also checks the URL construction.
func (r *release) client() *http.Client {
	u, _ := url.Parse(r.srv.URL)
	base := http.DefaultTransport
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		r.mu.Lock()
		r.hosts = append(r.hosts, req.URL.Scheme+"://"+req.URL.Host)
		failed := r.fail[req.URL.Path]
		r.mu.Unlock()
		if failed {
			return nil, errors.New("simulated transport failure")
		}
		c := req.Clone(req.Context())
		c.URL.Scheme, c.URL.Host = u.Scheme, u.Host
		return base.RoundTrip(c)
	})}
}

func (r *release) requestHosts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hosts...)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// lockFor builds a Lock for the synthetic release: the lock hashes are those
// of the synthetic archive and binary.
func lockFor(platform, asset, member string, archive, binary []byte) *backendlock.Lock {
	return &backendlock.Lock{
		Schema: backendlock.SchemaVersion, Fork: "Ezopek/proton-cli", Tag: testTag, Version: testVersion,
		Platforms: map[string]backendlock.Platform{platform: {
			Asset: asset, ArchiveSHA256: sum(archive), Member: member, BinarySHA256: sum(binary),
		}},
	}
}

const (
	linuxAsset   = "proton-cli_" + testVersion + "_linux_amd64.tar.gz"
	windowsAsset = "proton-cli_" + testVersion + "_windows_amd64.zip"
)

// scenario is a complete fake release for one platform plus a target.
type scenario struct {
	t        *testing.T
	rel      *release
	lock     *backendlock.Lock
	platform string
	asset    string
	archive  []byte
	target   string
}

func newLinux(t *testing.T) *scenario {
	archive := tarGz(t, linuxEntries())
	return newScenario(t, "linux/amd64", linuxAsset, "proton", archive, linuxBinary)
}

func newWindows(t *testing.T) *scenario {
	archive := zipBytes(t, windowsEntries())
	return newScenario(t, "windows/amd64", windowsAsset, "proton.exe", archive, windowsBinary)
}

func newScenario(t *testing.T, platform, asset, member string, archive, binary []byte) *scenario {
	t.Helper()
	rel := newRelease(t)
	rel.put(asset, archive)
	rel.put("checksums.txt", []byte(checksums(asset, sum(archive))))
	return &scenario{t: t, rel: rel, lock: lockFor(platform, asset, member, archive, binary), platform: platform,
		asset: asset, archive: archive, target: filepath.Join(t.TempDir(), "target")}
}

// checksums renders a goreleaser style checksums.txt: "<sha256>  <name>".
func checksums(asset, hash string) string {
	return fmt.Sprintf("%s  other_asset_1\n%s  %s\n%s  other_asset_2\n", strings.Repeat("1", 64), hash, asset, strings.Repeat("2", 64))
}

func (s *scenario) options() Options {
	return Options{Lock: s.lock, Platform: s.platform, Target: s.target, Client: s.rel.client()}
}

func (s *scenario) dest() string {
	member := s.lock.Platforms[s.platform].Member
	return filepath.Join(s.target, "backend", member)
}

// snapshot describes everything under dir (names, modes, sizes, hashes), or
// "<absent>" if it does not exist, so a test can prove nothing changed.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return "<absent>"
	}
	var lines []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		line := fmt.Sprintf("%s mode=%v size=%d", rel, info.Mode(), info.Size())
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			line += " sha=" + sum(b)
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
