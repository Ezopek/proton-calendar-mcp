//go:build windows

package main

import (
	"golang.org/x/sys/windows"
)

// finalPathFlags is FILE_NAME_NORMALIZED | VOLUME_NAME_DOS, both zero: the
// normalized name with the drive letter.
const finalPathFlags = 0

// realPath is where an existing path really leads. It asks Windows for the final
// path of an opened handle (GetFinalPathNameByHandle), which follows symbolic
// links and directory junctions. filepath.EvalSymlinks does not follow a
// junction: in the pinned Go (1.27.3) os.Lstat gives a mount-point reparse point
// ModeIrregular, and path/filepath only follows ModeSymlink, so a state directory
// reached through a junction would be judged by the junction's own name.
// The handle is opened without FILE_FLAG_OPEN_REPARSE_POINT, so it is the
// target that is opened; a link whose target is missing is an error.
func realPath(p string) (string, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	size := uint32(512)
	for {
		buf := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], size, finalPathFlags)
		if err != nil {
			return "", err
		}
		if n >= size { // too small: n is the size needed
			size = n + 1
			continue
		}
		return fromFinalPath(windows.UTF16ToString(buf[:n])), nil
	}
}
