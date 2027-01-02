//go:build !windows

package main

import (
	"os"
	"syscall"
)

// openCaptureFile opens the HTTP capture file without following a symlink
// and without blocking if the path is a FIFO. Both flags are POSIX-only, so
// the Windows build has its own version.
func openCaptureFile(path string) (*os.File, error) {
	return os.OpenFile(
		path,
		os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK,
		trafficCaptureFilePermissions,
	)
}
