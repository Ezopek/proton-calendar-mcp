package backendlock

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"
)

// This test is the check that the lock matches the public release. It is the
// only test that uses the network, needs no login and no Proton account, and
// is skipped unless PROTON_CALENDAR_MANAGER_RELEASE_CHECK=1:
//
//	PROTON_CALENDAR_MANAGER_RELEASE_CHECK=1 go test -count=1 -run Release -v ./internal/backendlock/
const releaseCheckEnv = "PROTON_CALENDAR_MANAGER_RELEASE_CHECK"

const maxArchiveBytes = 100 << 20

func TestLockMatchesThePublicRelease(t *testing.T) {
	if os.Getenv(releaseCheckEnv) != "1" {
		t.Skipf("opt-in: set %s=1 to download the two public release archives", releaseCheckEnv)
	}
	l, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	for key, p := range l.Platforms {
		t.Run(key, func(t *testing.T) {
			url := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", l.Fork, l.Tag, p.Asset)
			file := filepath.Join(t.TempDir(), p.Asset)
			got, size, err := download(client, url, file)
			if err != nil {
				t.Fatalf("download %s: %v", url, err)
			}
			t.Logf("archive %s: %d bytes sha256 %s (lock %s)", p.Asset, size, got, p.ArchiveSHA256)
			if got != p.ArchiveSHA256 {
				t.Fatalf("archive hash %s, lock says %s", got, p.ArchiveSHA256)
			}
			member, names, err := memberSHA256(file, p.Asset, p.Member)
			if err != nil {
				t.Fatalf("member %q: %v (archive holds %v)", p.Member, err, names)
			}
			t.Logf("archive members: %v", names)
			t.Logf("member %s sha256 %s (lock %s)", p.Member, member, p.BinarySHA256)
			if member != p.BinarySHA256 {
				t.Fatalf("member hash %s, lock says %s", member, p.BinarySHA256)
			}
		})
	}
}

func download(c *http.Client, url, dest string) (sum string, size int64, err error) {
	resp, err := c.Get(url)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		if cerr := resp.Body.Close(); err == nil {
			err = cerr
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("HTTP %s", resp.Status)
	}
	f, err := os.Create(dest)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxArchiveBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	if n > maxArchiveBytes {
		return "", 0, fmt.Errorf("archive larger than %d bytes", maxArchiveBytes)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// memberSHA256 hashes the one regular file named member inside a .tar.gz or
// .zip, and returns every regular file name in the archive. It fails if the
// member is missing or appears more than once.
func memberSHA256(file, asset, member string) (sum string, names []string, err error) {
	switch path.Ext(asset) {
	case ".gz":
		return tarMemberSHA256(file, member)
	case ".zip":
		return zipMemberSHA256(file, member)
	}
	return "", nil, fmt.Errorf("unsupported archive type %q", path.Ext(asset))
}

func hashReader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(r, maxArchiveBytes+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func tarMemberSHA256(file, member string) (sum string, names []string, err error) {
	f, openErr := os.Open(file)
	if openErr != nil {
		return "", nil, openErr
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	zr, gzErr := gzip.NewReader(f)
	if gzErr != nil {
		return "", nil, gzErr
	}
	tr := tar.NewReader(zr)
	found := 0
	for {
		hd, nextErr := tr.Next()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			return "", names, nextErr
		}
		if hd.Typeflag != tar.TypeReg {
			continue
		}
		names = append(names, hd.Name)
		if path.Clean(hd.Name) == member {
			found++
			var hashErr error
			if sum, hashErr = hashReader(tr); hashErr != nil {
				return "", names, hashErr
			}
		}
	}
	if found != 1 {
		return "", names, fmt.Errorf("member found %d times, want exactly once", found)
	}
	return sum, names, nil
}

func zipMemberSHA256(file, member string) (sum string, names []string, err error) {
	zr, openErr := zip.OpenReader(file)
	if openErr != nil {
		return "", nil, openErr
	}
	defer func() {
		if cerr := zr.Close(); err == nil {
			err = cerr
		}
	}()
	found := 0
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		names = append(names, zf.Name)
		if path.Clean(zf.Name) != member {
			continue
		}
		found++
		rc, entryErr := zf.Open()
		if entryErr != nil {
			return "", names, entryErr
		}
		s, hashErr := hashReader(rc)
		if cerr := rc.Close(); hashErr == nil {
			hashErr = cerr
		}
		if hashErr != nil {
			return "", names, hashErr
		}
		sum = s
	}
	if found != 1 {
		return "", names, fmt.Errorf("member found %d times, want exactly once", found)
	}
	return sum, names, nil
}
