package main

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

// withArchive swaps the scenario's archive for a new one and keeps the lock
// and checksums.txt consistent with it, so that only the archive's content is
// under test.
func (s *scenario) withArchive(archive []byte) {
	s.archive = archive
	s.rel.put(s.asset, archive)
	s.rel.put("checksums.txt", []byte(checksums(s.asset, sum(archive))))
	p := s.lock.Platforms[s.platform]
	p.ArchiveSHA256 = sum(archive)
	s.lock.Platforms[s.platform] = p
}

func TestUnsafeEntryNamesAreRefusedAnywhereInTheArchive(t *testing.T) {
	names := []string{
		"../proton", "a/../proton", "..", "/proton", "/etc/passwd", "..\\proton", "a\\b", "C:\\proton", "C:proton",
		"./proton", "a//b", "a/./b", "proton\x00", "",
	}
	for _, name := range names {
		t.Run("tar "+strings.ReplaceAll(name, "\x00", "NUL"), func(t *testing.T) {
			s := newLinux(t)
			// A valid member is present: an unsafe name elsewhere still refuses the archive.
			arch, err := tarGzErr(append(linuxEntries(), entry{name: name, data: []byte("evil")}))
			if err != nil {
				t.Skipf("the tar format cannot represent this name: %v", err)
			}
			s.withArchive(arch)
			wantCheck(t, s, CheckEntries, "<absent>")
		})
		t.Run("zip "+strings.ReplaceAll(name, "\x00", "NUL"), func(t *testing.T) {
			s := newWindows(t)
			s.withArchive(zipBytes(t, append(windowsEntries(), entry{name: name, data: []byte("evil")})))
			wantCheck(t, s, CheckEntries, "<absent>")
		})
	}
}

func TestDuplicateTargetNamesAreRefused(t *testing.T) {
	t.Run("tar two members", func(t *testing.T) {
		s := newLinux(t)
		s.withArchive(tarGz(t, append(linuxEntries(), entry{name: "proton", data: []byte("second")})))
		wantCheck(t, s, CheckEntries, "<absent>")
	})
	t.Run("zip two members", func(t *testing.T) {
		s := newWindows(t)
		s.withArchive(zipBytes(t, append(windowsEntries(), entry{name: "proton.exe", data: []byte("second")})))
		wantCheck(t, s, CheckEntries, "<absent>")
	})
	t.Run("zip differs only in case", func(t *testing.T) {
		s := newWindows(t)
		s.withArchive(zipBytes(t, append(windowsEntries(), entry{name: "PROTON.EXE", data: []byte("shadow")})))
		wantCheck(t, s, CheckEntries, "<absent>")
	})
	t.Run("tar differs only in case", func(t *testing.T) {
		s := newLinux(t)
		s.withArchive(tarGz(t, append(linuxEntries(), entry{name: "Proton", data: []byte("shadow")})))
		wantCheck(t, s, CheckEntries, "<absent>")
	})
}

func TestMemberThatIsNotARegularFileIsRefused(t *testing.T) {
	for name, typ := range map[string]byte{"symlink": tar.TypeSymlink, "directory": tar.TypeDir} {
		t.Run(name, func(t *testing.T) {
			s := newLinux(t)
			s.withArchive(tarGz(t, []entry{{name: "LICENSE", data: []byte("MIT\n")}, {name: "proton", typ: typ}}))
			wantCheck(t, s, CheckMember, "<absent>")
		})
	}
	t.Run("zip directory", func(t *testing.T) {
		s := newWindows(t)
		s.withArchive(zipBytes(t, []entry{{name: "LICENSE", data: []byte("MIT\n")}, {name: "proton.exe/"}}))
		wantCheck(t, s, CheckMember, "<absent>")
	})
}

func TestCorruptMemberDataIsRefused(t *testing.T) {
	s := newWindows(t)
	// proton.exe itself has a bad CRC: reading it must fail, nothing is installed.
	entries := windowsEntries()
	for i := range entries {
		if entries[i].name == "proton.exe" {
			entries[i].badCRC = true
		}
	}
	s.withArchive(zipBytes(t, entries))
	wantCheck(t, s, CheckMember, "<absent>")
}

func TestNotAnArchiveIsRefused(t *testing.T) {
	for name, junk := range map[string][]byte{"empty": nil, "text": []byte("<html>not found</html>"), "truncated gzip": tarGz(t, linuxEntries())[:40]} {
		t.Run("tar "+name, func(t *testing.T) {
			s := newLinux(t)
			s.withArchive(junk)
			wantCheck(t, s, CheckEntries, "<absent>")
		})
		t.Run("zip "+name, func(t *testing.T) {
			s := newWindows(t)
			s.withArchive(junk)
			wantCheck(t, s, CheckEntries, "<absent>")
		})
	}
}

func TestBounds(t *testing.T) {
	small := Limits{Archive: 1 << 20, Checksums: 1 << 10, Member: 1 << 10, Expanded: 64 << 10, Entries: 8}
	run := func(t *testing.T, s *scenario, check string) {
		t.Helper()
		o := s.options()
		o.Limits = small
		before := snapshot(t, s.target)
		r, err := Fetch(context.Background(), o)
		if err == nil || r != nil {
			t.Fatalf("want check %q to fail, got %+v %v", check, r, err)
		}
		if !strings.Contains(err.Error(), check) {
			t.Fatalf("error %v should name %q", err, check)
		}
		if snapshot(t, s.target) != before {
			t.Fatal("a bounded failure must not write anything")
		}
	}
	t.Run("archive larger than its cap", func(t *testing.T) {
		s := newLinux(t)
		s.withArchive(tarGz(t, append(linuxEntries(), entry{name: "big", data: bytes.Repeat([]byte{0xa5, 0x5a, 0x01, 0x80}, 1<<19)})))
		small := small
		small.Archive = 1 << 10
		o := s.options()
		o.Limits = small
		if _, err := Fetch(context.Background(), o); err == nil || !strings.Contains(err.Error(), CheckDownload) {
			t.Fatalf("want %q, got %v", CheckDownload, err)
		}
		if snapshot(t, s.target) != "<absent>" {
			t.Fatal("nothing may be written")
		}
	})
	t.Run("member larger than its cap", func(t *testing.T) {
		s := newLinux(t)
		s.withArchive(tarGz(t, []entry{{name: "proton", data: bytes.Repeat([]byte("x"), 4<<10)}}))
		run(t, s, CheckMember)
	})
	t.Run("zip member larger than its cap", func(t *testing.T) {
		s := newWindows(t)
		s.withArchive(zipBytes(t, []entry{{name: "proton.exe", data: bytes.Repeat([]byte("x"), 4<<10)}}))
		run(t, s, CheckMember)
	})
	t.Run("tar expands beyond its cap through another entry", func(t *testing.T) {
		s := newLinux(t)
		// Compresses to a few hundred bytes, expands to 1 MiB: a decompression bomb.
		s.withArchive(tarGz(t, []entry{{name: "bomb", data: make([]byte, 1<<20)}, {name: "proton", data: linuxBinary}}))
		run(t, s, CheckEntries)
	})
	t.Run("too many entries", func(t *testing.T) {
		s := newLinux(t)
		es := linuxEntries()
		for i := 0; i < 20; i++ {
			es = append(es, entry{name: "completions/f" + string(rune('a'+i)), data: []byte("x")})
		}
		s.withArchive(tarGz(t, es))
		run(t, s, CheckEntries)
	})
	t.Run("zip with too many entries", func(t *testing.T) {
		s := newWindows(t)
		es := windowsEntries()
		for i := 0; i < 20; i++ {
			es = append(es, entry{name: "completions/f" + string(rune('a'+i)), data: []byte("x")})
		}
		s.withArchive(zipBytes(t, es))
		run(t, s, CheckEntries)
	})
	t.Run("checksums.txt larger than its cap", func(t *testing.T) {
		s := newLinux(t)
		s.rel.put("checksums.txt", bytes.Repeat([]byte("a"), 4<<10))
		run(t, s, CheckChecksums)
	})
}

func TestChecksumsFile(t *testing.T) {
	t.Run("unreachable proceeds and says so", func(t *testing.T) {
		for name, setup := range map[string]func(*scenario){
			"404":             func(s *scenario) { delete(s.rel.files, releasePath+"checksums.txt") },
			"500":             func(s *scenario) { s.rel.status[releasePath+"checksums.txt"] = 500 },
			"transport error": func(s *scenario) { s.rel.fail[releasePath+"checksums.txt"] = true },
		} {
			t.Run(name, func(t *testing.T) {
				s := newLinux(t)
				setup(s)
				r := fetchOK(t, s)
				if r.ChecksumsChecked || r.ChecksumsNote == "" {
					t.Fatalf("an unreachable checksums.txt must be reported as not checked: %+v", r)
				}
				if _, err := os.Stat(s.dest()); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
	t.Run("reachable and wrong fails", func(t *testing.T) {
		bad := map[string]string{
			"different hash":       checksums(linuxAsset, strings.Repeat("b", 64)),
			"asset line missing":   strings.Repeat("1", 64) + "  some_other_file\n",
			"empty file":           "",
			"malformed line":       "this is not a checksum line\n",
			"short hash":           strings.Repeat("a", 63) + "  " + linuxAsset + "\n",
			"uppercase hash":       strings.ToUpper(sum(nil)) + "  " + linuxAsset + "\n",
			"one space separator":  sum(nil) + " " + linuxAsset + "\n",
			"duplicate asset line": "", // filled below with the right hash twice
		}
		for name, body := range bad {
			t.Run(name, func(t *testing.T) {
				s := newLinux(t)
				if name == "duplicate asset line" {
					body = sum(s.archive) + "  " + linuxAsset + "\n" + sum(s.archive) + "  " + linuxAsset + "\n"
				}
				s.rel.put("checksums.txt", []byte(body))
				wantCheck(t, s, CheckChecksums, "<absent>")
			})
		}
	})
	t.Run("reachable and right is verified", func(t *testing.T) {
		s := newLinux(t)
		if r := fetchOK(t, s); !r.ChecksumsChecked || r.ChecksumsNote != "" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("checksums.txt cannot override the lock", func(t *testing.T) {
		// The release file agrees with a tampered archive, but the lock does not.
		s := newLinux(t)
		tampered := append([]byte(nil), s.archive...)
		tampered[len(tampered)/3] ^= 0xff
		s.rel.put(s.asset, tampered)
		s.rel.put("checksums.txt", []byte(checksums(s.asset, sum(tampered))))
		wantCheck(t, s, CheckArchiveSHA, "<absent>")
	})
}

func TestDownloadProblems(t *testing.T) {
	t.Run("404", func(t *testing.T) {
		s := newLinux(t)
		delete(s.rel.files, releasePath+s.asset)
		wantCheck(t, s, CheckDownload, "<absent>")
	})
	t.Run("500", func(t *testing.T) {
		s := newLinux(t)
		s.rel.status[releasePath+s.asset] = 500
		wantCheck(t, s, CheckDownload, "<absent>")
	})
	t.Run("redirect to http is refused", func(t *testing.T) {
		s := newLinux(t)
		// The plain-http target would serve the correct archive, so only the
		// refusal of the redirect can make this fail.
		s.rel.redirects[releasePath+s.asset] = "http://downloads.invalid/dl/" + s.asset
		s.rel.files["/dl/"+s.asset] = s.archive
		wantCheck(t, s, CheckDownload, "<absent>")
	})
	t.Run("redirect to https is followed", func(t *testing.T) {
		s := newLinux(t)
		s.rel.redirects[releasePath+s.asset] = "https://objects.example/dl/" + s.asset
		s.rel.files["/dl/"+s.asset] = s.archive
		fetchOK(t, s)
		if hosts := strings.Join(s.rel.requestHosts(), " "); !strings.Contains(hosts, "https://objects.example") {
			t.Fatalf("the redirect target should have been requested: %s", hosts)
		}
	})
	t.Run("redirect loop", func(t *testing.T) {
		s := newLinux(t)
		s.rel.redirects[releasePath+s.asset] = "https://github.com" + releasePath + s.asset
		wantCheck(t, s, CheckDownload, "<absent>")
	})
	t.Run("cancelled context", func(t *testing.T) {
		s := newLinux(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if r, err := Fetch(ctx, s.options()); err == nil || r != nil {
			t.Fatalf("want a download error, got %+v %v", r, err)
		}
		if snapshot(t, s.target) != "<absent>" {
			t.Fatal("nothing may be written")
		}
	})
}

// Lock fields are validated by the lock package, but this tool builds URLs
// from them, so a hand-made Lock with hostile values must not reach the network.
func TestHostileLockValuesNeverBuildAURL(t *testing.T) {
	s := newLinux(t)
	for name, mutate := range map[string]func(*backendlock.Lock, *backendlock.Platform){
		"asset with a path":      func(_ *backendlock.Lock, p *backendlock.Platform) { p.Asset = "../../evil.tar.gz" },
		"asset with a query":     func(_ *backendlock.Lock, p *backendlock.Platform) { p.Asset = "a.tar.gz?token=1" },
		"fork with extra parts":  func(l *backendlock.Lock, _ *backendlock.Platform) { l.Repo = "evil.example/x/y" },
		"fork with a host":       func(l *backendlock.Lock, _ *backendlock.Platform) { l.Repo = "Ezopek@evil.example/x" },
		"tag with a slash":       func(l *backendlock.Lock, _ *backendlock.Platform) { l.Tag = "v1/../../x" },
		"member with a path":     func(_ *backendlock.Lock, p *backendlock.Platform) { p.Member = "../proton" },
		"member is the launcher": func(_ *backendlock.Lock, p *backendlock.Platform) { p.Member = "proton-cli.exe" },
	} {
		t.Run(name, func(t *testing.T) {
			l := *s.lock
			l.Platforms = map[string]backendlock.Platform{s.platform: s.lock.Platforms[s.platform]}
			p := l.Platforms[s.platform]
			mutate(&l, &p)
			l.Platforms[s.platform] = p
			o := s.options()
			o.Lock = &l
			if r, err := Fetch(context.Background(), o); err == nil || r != nil {
				t.Fatalf("want a refusal, got %+v %v", r, err)
			}
			if n := len(s.rel.paths()); n != 0 {
				t.Fatalf("no request may be made for hostile lock values, got %d", n)
			}
		})
	}
}
