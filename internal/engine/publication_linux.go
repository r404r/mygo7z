package engine

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func renameExclusive(from *os.File, source string, to *os.File, target string) error {
	return unix.Renameat2(int(from.Fd()), source, int(to.Fd()), target, unix.RENAME_NOREPLACE)
}

func unsupportedHardLink(err error) bool {
	return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOSYS)
}
