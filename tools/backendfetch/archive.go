package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"
)

// extractMember returns the content of the one regular file named exactly
// member inside a .tar.gz or .zip archive held in memory. Nothing else in the
// archive is extracted, and in a ZIP nothing else is even opened.
//
// Names are checked for every entry, not only for the member: an archive with
// any unsafe name (see unsafeName) is refused whole. The member must appear
// exactly once, and no other entry may differ from it only in letter case
// (they would be the same file on a case-insensitive system). All failures are
// *CheckError values.
func extractMember(asset string, data []byte, member string, lim Limits) ([]byte, error) {
	switch {
	case strings.HasSuffix(asset, ".tar.gz"):
		return extractTar(data, member, lim)
	case strings.HasSuffix(asset, ".zip"):
		return extractZip(data, member, lim)
	}
	return nil, checkErr(CheckEntries, "unsupported archive type for %q", asset)
}

// scan tracks what has been seen while walking an archive's entries.
type scan struct {
	member  string
	entries int
	limit   int
	found   int
}

// see checks one entry name and reports whether it is the member.
func (s *scan) see(name string, isDir bool) (isMember bool, err error) {
	s.entries++
	if s.entries > s.limit {
		return false, checkErr(CheckEntries, "more than %d entries", s.limit)
	}
	n := name
	if isDir {
		n = strings.TrimSuffix(n, "/")
	}
	if why := unsafeName(n); why != "" {
		return false, checkErr(CheckEntries, "unsafe entry name %s: %s", quote(name), why)
	}
	if n == s.member {
		s.found++
		if s.found > 1 {
			return false, checkErr(CheckEntries, "two entries map to the target name %q", s.member)
		}
		return true, nil
	}
	if strings.EqualFold(n, s.member) {
		return false, checkErr(CheckEntries, "entry %s differs from the target name %q only in case", quote(name), s.member)
	}
	return false, nil
}

// unsafeName returns why name cannot be trusted as a plain relative path, or
// "" if it can. Real release archives use plain names such as "proton" and
// "completions/proton.bash", so this is deliberately strict.
func unsafeName(n string) string {
	switch {
	case n == "":
		return "empty"
	case strings.ContainsRune(n, 0):
		return "contains NUL"
	case strings.Contains(n, `\`):
		return "contains a backslash"
	case n[0] == '/':
		return "absolute path"
	case len(n) >= 2 && n[1] == ':':
		return "drive letter"
	}
	for _, el := range strings.Split(n, "/") {
		switch el {
		case "":
			return "empty path element"
		case ".":
			return "'.' path element"
		case "..":
			return "'..' path element"
		}
	}
	return ""
}

func quote(s string) string {
	if len(s) > 60 {
		s = s[:60] + "..."
	}
	return fmt.Sprintf("%q", s)
}

var errExpandedTooLarge = errors.New("expanded size exceeds the cap")

// capReader reads at most left bytes and then fails if more data follows, so a
// small compressed stream cannot expand without bound.
type capReader struct {
	r    io.Reader
	left int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var b [1]byte
		n, err := c.r.Read(b[:])
		if n > 0 {
			return 0, errExpandedTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// readCapped reads all of r and fails if it holds more than limit bytes.
func readCapped(r io.Reader, limit int64) ([]byte, bool, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, err
	}
	return b, int64(len(b)) > limit, nil
}

func extractTar(data []byte, member string, lim Limits) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, checkErr(CheckEntries, "not a gzip stream: %v", err)
	}
	tr := tar.NewReader(&capReader{r: gz, left: lim.Expanded})
	s := scan{member: member, limit: lim.Entries}
	var content []byte
	var nonRegular bool
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			break
		}
		if errors.Is(err, errExpandedTooLarge) {
			return nil, checkErr(CheckEntries, "archive expands beyond %d bytes", lim.Expanded)
		}
		if errors.Is(err, tar.ErrInsecurePath) {
			return nil, checkErr(CheckEntries, "unsafe entry name")
		}
		if err != nil {
			return nil, checkErr(CheckEntries, "unreadable tar stream: %v", err)
		}
		isMember, err := s.see(hd.Name, hd.Typeflag == tar.TypeDir)
		if err != nil {
			return nil, err
		}
		if !isMember {
			continue
		}
		if hd.Typeflag != tar.TypeReg {
			nonRegular = true
			continue
		}
		if hd.Size > lim.Member {
			return nil, checkErr(CheckMember, "%q is larger than %d bytes", member, lim.Member)
		}
		b, tooBig, err := readCapped(tr, lim.Member)
		switch {
		case errors.Is(err, errExpandedTooLarge):
			return nil, checkErr(CheckEntries, "archive expands beyond %d bytes", lim.Expanded)
		case err != nil:
			return nil, checkErr(CheckMember, "cannot read %q: %v", member, err)
		case tooBig:
			return nil, checkErr(CheckMember, "%q is larger than %d bytes", member, lim.Member)
		}
		content = b
	}
	return s.result(member, content, nonRegular)
}

func extractZip(data []byte, member string, lim Limits) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if errors.Is(err, zip.ErrInsecurePath) {
		return nil, checkErr(CheckEntries, "unsafe entry name")
	}
	if err != nil {
		return nil, checkErr(CheckEntries, "not a zip archive: %v", err)
	}
	if len(zr.File) > lim.Entries {
		return nil, checkErr(CheckEntries, "more than %d entries", lim.Entries)
	}
	s := scan{member: member, limit: lim.Entries}
	var target *zip.File
	var nonRegular bool
	for _, f := range zr.File {
		isMember, err := s.see(f.Name, strings.HasSuffix(f.Name, "/"))
		if err != nil {
			return nil, err
		}
		if !isMember {
			continue
		}
		if !f.Mode().IsRegular() || strings.HasSuffix(f.Name, "/") {
			nonRegular = true
			continue
		}
		target = f
	}
	var content []byte
	if target != nil && !nonRegular {
		if target.UncompressedSize64 > uint64(lim.Member) {
			return nil, checkErr(CheckMember, "%q is larger than %d bytes", member, lim.Member)
		}
		rc, err := target.Open()
		if err != nil {
			return nil, checkErr(CheckMember, "cannot open %q: %v", member, err)
		}
		b, tooBig, err := readCapped(rc, lim.Member)
		_ = rc.Close() // a read-only in-memory entry; read errors (including a CRC failure) were returned above
		switch {
		case err != nil:
			return nil, checkErr(CheckMember, "cannot read %q: %v", member, err)
		case tooBig:
			return nil, checkErr(CheckMember, "%q is larger than %d bytes", member, lim.Member)
		}
		content = b
	}
	return s.result(member, content, nonRegular)
}

// result turns what the walk found into the member content or a refusal.
func (s *scan) result(member string, content []byte, nonRegular bool) ([]byte, error) {
	switch {
	case s.found == 0:
		return nil, checkErr(CheckMember, "the archive has no entry named exactly %q", member)
	case nonRegular:
		return nil, checkErr(CheckMember, "%q is not a regular file", member)
	}
	return content, nil
}
