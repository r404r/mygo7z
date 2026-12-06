//go:build linux || darwin

package engine

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"os"
	"syscall"
)

func lockWorkStore(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func openSnapshotFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

func isDiskFull(err error) bool { return errors.Is(err, syscall.ENOSPC) }

func workObjectID(file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", ErrRecovery
	}
	return fmt.Sprintf("%x:%x", stat.Dev, stat.Ino), nil
}

func syncWorkDirectory(root *os.Root) error {
	file, err := root.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

// AvailableBytes returns space available to the current user on the target volume.
func AvailableBytes(path string) (uint64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, err
	}
	if fs.Bavail <= 0 || fs.Bsize <= 0 {
		return 0, nil
	}
	high, low := bits.Mul64(uint64(fs.Bavail), uint64(fs.Bsize))
	if high != 0 {
		return math.MaxUint64, nil
	}
	return low, nil
}
