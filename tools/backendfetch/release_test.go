package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
)

// This is the one test that contacts the network. It needs no login and no
// Proton account, downloads the two public release archives named by the real
// embedded lock into temporary directories (never into a runtime location),
// and is skipped unless PROTON_CALENDAR_MANAGER_RELEASE_CHECK=1:
//
//	PROTON_CALENDAR_MANAGER_RELEASE_CHECK=1 go test -count=1 -run Release -v ./tools/backendfetch/
func TestFetchFromThePublicRelease(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MANAGER_RELEASE_CHECK") != "1" {
		t.Skip("opt-in: set PROTON_CALENDAR_MANAGER_RELEASE_CHECK=1 to download the public release archives")
	}
	lock, err := backendlock.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	for platform, entry := range lock.Platforms {
		t.Run(platform, func(t *testing.T) {
			target := t.TempDir()
			r, err := Fetch(context.Background(), Options{Lock: lock, Platform: platform, Target: target})
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(r.Path)
			if err != nil {
				t.Fatal(err)
			}
			if sum(got) != entry.BinarySHA256 || r.BinarySHA256 != entry.BinarySHA256 || r.ArchiveSHA256 != entry.ArchiveSHA256 {
				t.Fatalf("installed %s, lock %s", sum(got), entry.BinarySHA256)
			}
			if !r.ChecksumsChecked {
				t.Fatalf("the real checksums.txt should be reachable and agree: %+v", r)
			}
			entries, _ := os.ReadDir(filepath.Join(target, "backend"))
			if len(entries) != 1 || entries[0].Name() != entry.Member {
				t.Fatalf("only %s may be written, got %v", entry.Member, entries)
			}
			t.Logf("%s: installed %s (%d bytes) sha256 %s from %s; checksums.txt verified=%v", platform, entry.Member, len(got), r.BinarySHA256, r.Asset, r.ChecksumsChecked)
		})
	}
}
