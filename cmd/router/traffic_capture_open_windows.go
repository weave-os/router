//go:build windows

package main

import (
	"fmt"
	"os"
)

// openCaptureFile opens the HTTP capture file for appending. Windows has no
// O_NOFOLLOW, so a link is refused before the open: os.OpenFile would follow a
// symlink or junction and the caller's regular-file check would then describe
// the target, letting captured traffic be appended to an attacker-chosen file.
// os.Lstat reports reparse points as symlinks, so the check below is the
// portable guard; the remaining race (a link created between it and the open)
// is not closable without FILE_FLAG_OPEN_REPARSE_POINT.
func openCaptureFile(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("capture file %s is a symlink, refusing to follow it", path)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return os.OpenFile(
		path,
		os.O_CREATE|os.O_WRONLY|os.O_APPEND,
		trafficCaptureFilePermissions,
	)
}
