package engine

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func lockWorkStore(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &windows.Overlapped{})
}

func openSnapshotFile(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}

func isDiskFull(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}

func workObjectID(file *os.File) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x:%x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}

// File records are synced before rename. Directory sync is not available here
// on Windows, so this only claims recovery from an application interruption.
func syncWorkDirectory(*os.Root) error { return nil }

// AvailableBytes returns space available to the current user on the target volume.
func AvailableBytes(path string) (uint64, error) {
	encoded, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available uint64
	err = windows.GetDiskFreeSpaceEx(encoded, &available, nil, nil)
	return available, err
}
