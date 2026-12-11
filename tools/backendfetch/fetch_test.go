package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fetchOK(t *testing.T, s *scenario) *Report {
	t.Helper()
	r, err := Fetch(context.Background(), s.options())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return r
}

// wantCheck asserts that Fetch failed with the named check and wrote nothing.
func wantCheck(t *testing.T, s *scenario, check string, before string) {
	t.Helper()
	r, err := Fetch(context.Background(), s.options())
	if err == nil {
		t.Fatalf("Fetch succeeded, want check %q to fail: %+v", check, r)
	}
	if r != nil {
		t.Fatalf("a failed Fetch must not return a report, got %+v", r)
	}
	var ce *CheckError
	if !errors.As(err, &ce) || ce.Check != check {
		t.Fatalf("error %v, want check %q", err, check)
	}
	if !strings.Contains(err.Error(), check) {
		t.Fatalf("the message must name the failed check %q: %v", check, err)
	}
	if after := snapshot(t, s.target); after != before {
		t.Fatalf("a failed Fetch changed the target:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestLinuxArchiveInstallsTheMemberOnly(t *testing.T) {
	s := newLinux(t)
	r := fetchOK(t, s)
	got, err := os.ReadFile(s.dest())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, linuxBinary) {
		t.Fatalf("installed bytes differ from the member")
	}
	if r.Path != s.dest() || r.Asset != linuxAsset || r.ArchiveSHA256 != sum(s.archive) || r.BinarySHA256 != sum(linuxBinary) {
		t.Fatalf("report: %+v", r)
	}
	if !r.ChecksumsChecked {
		t.Fatalf("checksums.txt was reachable and should have been checked: %+v", r)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(s.dest())
		if info.Mode().Perm() != 0o755 {
			t.Fatalf("mode %v, want 0755", info.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(s.dest()))
	if len(entries) != 1 || entries[0].Name() != "proton" {
		t.Fatalf("only the member may be written (no completions, LICENSE or temp files), got %v", entries)
	}
	if _, err := os.Stat(filepath.Join(s.target, "LICENSE")); err == nil {
		t.Fatal("LICENSE must not be extracted")
	}
}

func TestRealWindowsLayoutInstallsProtonExeAndNeverTouchesTheLauncher(t *testing.T) {
	s := newWindows(t)
	// The launcher entry has a CRC that cannot match: reading it would fail.
	// The fetch succeeding therefore proves the launcher was never read.
	r := fetchOK(t, s)
	got, err := os.ReadFile(s.dest())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, windowsBinary) || r.BinarySHA256 != sum(windowsBinary) {
		t.Fatal("installed bytes differ from proton.exe")
	}
	entries, _ := os.ReadDir(filepath.Join(s.target, "backend"))
	if len(entries) != 1 || entries[0].Name() != "proton.exe" {
		t.Fatalf("only proton.exe may be written, got %v", entries)
	}
	all := snapshot(t, s.target)
	if strings.Contains(all, "proton-cli") || strings.Contains(all, sum(launcherBytes)) {
		t.Fatalf("the launcher must not appear in the target:\n%s", all)
	}
}

func TestURLsAreBuiltFromTheLockOnly(t *testing.T) {
	s := newLinux(t)
	fetchOK(t, s)
	if got, want := s.rel.paths(), []string{releasePath + linuxAsset, releasePath + "checksums.txt"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("requests %v, want %v", got, want)
	}
	for _, h := range s.rel.requestHosts() {
		if h != "https://github.com" {
			t.Fatalf("every request must go to https://github.com, got %s", h)
		}
	}
}

func TestSelectsTheRequestedPlatformFromTheLock(t *testing.T) {
	s := newWindows(t)
	s.lock.Platforms["linux/amd64"] = s.lock.Platforms["windows/amd64"] // a decoy entry must not be used
	s.platform = "windows/amd64"
	fetchOK(t, s)
	if _, err := os.Stat(s.dest()); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownPlatformFailsBeforeAnyRequest(t *testing.T) {
	s := newLinux(t)
	s.platform = "freebsd/amd64"
	wantCheck(t, s, CheckPlatform, "<absent>")
	if n := len(s.rel.paths()); n != 0 {
		t.Fatalf("no request expected, got %d", n)
	}
}

func TestMisuseIsAnErrorBeforeAnyRequest(t *testing.T) {
	s := newLinux(t)
	for name, o := range map[string]Options{
		"no lock":   {Platform: s.platform, Target: s.target, Client: s.rel.client()},
		"no target": {Lock: s.lock, Platform: s.platform, Client: s.rel.client()},
	} {
		if r, err := Fetch(context.Background(), o); err == nil || r != nil {
			t.Errorf("%s: want an error, got %+v %v", name, r, err)
		}
	}
	if n := len(s.rel.paths()); n != 0 {
		t.Fatalf("no request expected, got %d", n)
	}
}

func TestTamperedArchiveWritesNothing(t *testing.T) {
	s := newLinux(t)
	tampered := append([]byte(nil), s.archive...)
	tampered[len(tampered)/2] ^= 0xff
	s.rel.put(s.asset, tampered)
	wantCheck(t, s, CheckArchiveSHA, "<absent>")
}

func TestWrongMemberHashWritesNothing(t *testing.T) {
	s := newLinux(t)
	p := s.lock.Platforms[s.platform]
	p.BinarySHA256 = sum([]byte("some other binary"))
	s.lock.Platforms[s.platform] = p
	wantCheck(t, s, CheckBinarySHA, "<absent>")
}

func TestMissingNamedMemberWritesNothing(t *testing.T) {
	t.Run("tar without the member", func(t *testing.T) {
		s := newLinux(t)
		arch := tarGz(t, []entry{{name: "LICENSE", data: []byte("MIT\n")}, {name: "completions/proton.bash", data: []byte("x")}})
		s.rel.put(s.asset, arch)
		p := s.lock.Platforms[s.platform]
		p.ArchiveSHA256 = sum(arch)
		s.lock.Platforms[s.platform] = p
		s.rel.put("checksums.txt", []byte(checksums(s.asset, sum(arch))))
		wantCheck(t, s, CheckMember, "<absent>")
	})
	t.Run("zip with only the launcher", func(t *testing.T) {
		s := newWindows(t)
		arch := zipBytes(t, []entry{{name: "LICENSE", data: []byte("MIT\n")}, {name: "proton-cli.exe", data: launcherBytes}})
		s.rel.put(s.asset, arch)
		p := s.lock.Platforms[s.platform]
		p.ArchiveSHA256 = sum(arch)
		s.lock.Platforms[s.platform] = p
		s.rel.put("checksums.txt", []byte(checksums(s.asset, sum(arch))))
		wantCheck(t, s, CheckMember, "<absent>")
	})
	t.Run("member only under a directory", func(t *testing.T) {
		s := newLinux(t)
		arch := tarGz(t, []entry{{name: "bin/proton", data: linuxBinary}})
		s.rel.put(s.asset, arch)
		p := s.lock.Platforms[s.platform]
		p.ArchiveSHA256 = sum(arch)
		s.lock.Platforms[s.platform] = p
		s.rel.put("checksums.txt", []byte(checksums(s.asset, sum(arch))))
		wantCheck(t, s, CheckMember, "<absent>")
	})
}

func TestExistingDestinationIsReplacedAtomicallyOnSuccess(t *testing.T) {
	s := newLinux(t)
	if err := os.MkdirAll(filepath.Dir(s.dest()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.dest(), []byte("OLD backend"), 0o700); err != nil {
		t.Fatal(err)
	}
	fetchOK(t, s)
	got, _ := os.ReadFile(s.dest())
	if !bytes.Equal(got, linuxBinary) {
		t.Fatal("the destination was not replaced")
	}
	entries, _ := os.ReadDir(filepath.Dir(s.dest()))
	if len(entries) != 1 {
		t.Fatalf("no temp file may remain, got %v", entries)
	}
}

func TestExistingDestinationSurvivesEveryFailure(t *testing.T) {
	failures := map[string]struct {
		check string
		setup func(s *scenario)
	}{
		"tampered archive": {CheckArchiveSHA, func(s *scenario) {
			b := append([]byte(nil), s.archive...)
			b[10] ^= 0xff
			s.rel.put(s.asset, b)
		}},
		"wrong member hash": {CheckBinarySHA, func(s *scenario) {
			p := s.lock.Platforms[s.platform]
			p.BinarySHA256 = sum([]byte("other"))
			s.lock.Platforms[s.platform] = p
		}},
		"checksums.txt disagrees": {CheckChecksums, func(s *scenario) {
			s.rel.put("checksums.txt", []byte(checksums(s.asset, strings.Repeat("a", 64))))
		}},
		"download refused": {CheckDownload, func(s *scenario) { s.rel.status[releasePath+s.asset] = 500 }},
	}
	for name, f := range failures {
		t.Run(name, func(t *testing.T) {
			s := newLinux(t)
			if err := os.MkdirAll(filepath.Dir(s.dest()), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(s.dest(), []byte("OLD backend"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(filepath.Dir(s.dest()), "keep.txt"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			f.setup(s)
			wantCheck(t, s, f.check, snapshot(t, s.target))
		})
	}
}

func TestDestinationThatIsADirectoryFailsAndIsLeftAlone(t *testing.T) {
	s := newLinux(t)
	if err := os.MkdirAll(filepath.Join(s.dest(), "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantCheck(t, s, CheckInstall, snapshot(t, s.target))
}

func TestPathIsNeverConsultedAndCannotBeClobbered(t *testing.T) {
	decoyDir := t.TempDir()
	decoy := filepath.Join(decoyDir, "proton")
	if err := os.WriteFile(decoy, []byte("the operator's Upstream proton"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", decoyDir)
	before := snapshot(t, decoyDir)
	s := newLinux(t)
	r := fetchOK(t, s)
	if filepath.Dir(filepath.Dir(r.Path)) != s.target {
		t.Fatalf("installed outside the target: %s", r.Path)
	}
	if after := snapshot(t, decoyDir); after != before {
		t.Fatalf("a proton on PATH changed:\n%s\n%s", before, after)
	}
}

// The tool cannot start any process: os/exec is not among its dependencies.
// (The test itself uses go list; the package under test does not.)
func TestPackageCannotStartAProcess(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if dep == "os/exec" {
			t.Fatal("tools/backendfetch must not depend on os/exec")
		}
	}
}
