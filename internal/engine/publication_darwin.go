package engine

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func renameExclusive(from *os.File, source string, to *os.File, target string) error {
	return unix.RenameatxNp(int(from.Fd()), source, int(to.Fd()), target, unix.RENAME_EXCL)
}

func unsupportedHardLink(err error) bool {
	return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOSYS)
}
