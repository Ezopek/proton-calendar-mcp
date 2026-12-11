package backendlock

import (
	"encoding/json/v2"
	"fmt"
	"regexp"
	"sort"
	"strings"

	lockdata "github.com/Ezopek/proton-calendar-mcp"
)

// SchemaVersion is the only lock file format this code reads.
const SchemaVersion = 1

// Lock is the parsed backend.lock.json: the one official proton-cli release the
// Server trusts as its Backend. A *Lock returned by Parse or Embedded has
// passed every check below; there is no partially valid Lock.
type Lock struct {
	Schema    int                 `json:"schema"`
	Repo      string              `json:"repo"`    // owner/repo that publishes the release
	Tag       string              `json:"tag"`     // "v" + Version
	Version   string              `json:"version"` // X.Y.Z, what `proton version` must report
	Platforms map[string]Platform `json:"platforms"`
}

// Platform is what the lock records for one supported platform ("os/arch").
type Platform struct {
	Asset         string `json:"asset"`          // release archive name
	ArchiveSHA256 string `json:"archive_sha256"` // lowercase hex of the archive
	Member        string `json:"member"`         // the Backend executable inside the archive
	BinarySHA256  string `json:"binary_sha256"`  // lowercase hex of that executable
}

// supported lists the only platforms a lock may name, with the archive
// extension and the executable member the release carries for each.
// macOS is experimental: pinned and tested, but not run live by the maintainers.
// The Windows archive also holds a launcher, proton-cli.exe; it is never the
// Backend and so is never an accepted member.
var supported = map[string]struct{ ext, member string }{
	"darwin/amd64":  {"tar.gz", "proton"},
	"darwin/arm64":  {"tar.gz", "proton"},
	"linux/amd64":   {"tar.gz", "proton"},
	"windows/amd64": {"zip", "proton.exe"},
}

var (
	versionRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	repoRE    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	hexRE     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Embedded returns the lock compiled into the program from backend.lock.json.
func Embedded() (*Lock, error) {
	return Parse(lockdata.Data)
}

// Parse reads and fully validates a lock. It rejects malformed JSON, trailing
// data, duplicate or unknown members, an unsupported schema, a bad repo or
// version, a tag that is not "v"+version, unknown or missing platforms, and
// any platform entry whose asset, member or hashes do not fit. On any error
// it returns a nil Lock.
func Parse(data []byte) (*Lock, error) {
	var l Lock
	if err := json.Unmarshal(data, &l, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("backend lock: %w", err)
	}
	if err := l.validate(); err != nil {
		return nil, fmt.Errorf("backend lock: %w", err)
	}
	return &l, nil
}

func (l *Lock) validate() error {
	if l.Schema != SchemaVersion {
		return fmt.Errorf("schema: want %d, got %d", SchemaVersion, l.Schema)
	}
	if !repoRE.MatchString(l.Repo) {
		return fmt.Errorf("repo: want owner/repo, got %s", show(l.Repo))
	}
	if !versionRE.MatchString(l.Version) {
		return fmt.Errorf("version: want X.Y.Z, got %s", show(l.Version))
	}
	if want := "v" + l.Version; l.Tag != want {
		return fmt.Errorf("tag: want %s, got %s", show(want), show(l.Tag))
	}
	if len(l.Platforms) == 0 {
		return fmt.Errorf("platforms: want at least the supported platforms, got none")
	}
	keys := make([]string, 0, len(l.Platforms))
	for key := range l.Platforms {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, ok := supported[key]; !ok {
			return fmt.Errorf("platforms[%s]: unsupported platform (supported: %s)", show(key), strings.Join(supportedKeys(), ", "))
		}
	}
	for _, key := range keys {
		if err := l.Platforms[key].validate(key, l.Version); err != nil {
			return err
		}
	}
	for _, key := range supportedKeys() {
		if _, ok := l.Platforms[key]; !ok {
			return fmt.Errorf("platforms[%s]: missing", show(key))
		}
	}
	return nil
}

func (p Platform) validate(key, version string) error {
	s := supported[key]
	osName, arch, _ := strings.Cut(key, "/")
	field := func(name string) string { return fmt.Sprintf("platforms[%s].%s", show(key), name) }
	if want := fmt.Sprintf("proton-cli_%s_%s_%s.%s", version, osName, arch, s.ext); p.Asset != want {
		return fmt.Errorf("%s: want %s, got %s", field("asset"), show(want), show(p.Asset))
	}
	if err := checkHash(field("archive_sha256"), p.ArchiveSHA256); err != nil {
		return err
	}
	if p.Member != s.member {
		return fmt.Errorf("%s: want %s, got %s", field("member"), show(s.member), show(p.Member))
	}
	return checkHash(field("binary_sha256"), p.BinarySHA256)
}

func checkHash(field, v string) error {
	switch {
	case len(v) != 64:
		return fmt.Errorf("%s: want 64 lowercase hex characters, got %d characters", field, len(v))
	case !hexRE.MatchString(v):
		return fmt.Errorf("%s: want 64 lowercase hex characters, got characters outside 0-9a-f", field)
	}
	return nil
}

func supportedKeys() []string {
	keys := make([]string, 0, len(supported))
	for k := range supported {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// show quotes a value for an error message, shortened so that a hostile or
// huge input cannot flood a log.
func show(s string) string {
	const max = 80
	if len(s) > max {
		return fmt.Sprintf("%q...", s[:max])
	}
	return fmt.Sprintf("%q", s)
}
