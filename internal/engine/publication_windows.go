package engine

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func renameExclusive(from *os.File, source string, to *os.File, target string) error {
	old, err := publicationWindowsPath(from, source)
	if err != nil {
		return err
	}
	next, err := publicationWindowsPath(to, target)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(old, next, 0)
}

func publicationWindowsPath(dir *os.File, base string) (*uint16, error) {
	// Use the path of the open parent directory, with the native path prefix
	// so long names work the same way as the other rooted file operations.
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(dir.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return nil, err
		}
		if int(n) < len(buf) {
			return windows.UTF16PtrFromString(filepath.Join(windows.UTF16ToString(buf[:n]), base))
		}
		buf = make([]uint16, n+1)
	}
}

func unsupportedHardLink(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}
