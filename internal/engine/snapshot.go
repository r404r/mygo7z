package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

var (
	ErrArchiveChanged = errors.New("archive snapshot could not be verified")
	ErrNoSpace        = errors.New("insufficient space on the output volume")
)

// Snapshot binds listing and extraction to the same private input bytes.
type Snapshot struct {
	Path string
	sum  [sha256.Size]byte
}

type contextReader struct {
	ctx context.Context
	in  io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.in.Read(p)
}

func (w *Workspace) Snapshot(ctx context.Context, original string) (Snapshot, error) {
	src, err := os.Open(original)
	if err != nil {
		return Snapshot{}, ErrArchiveChanged
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || w.owned() != nil {
		return Snapshot{}, ErrArchiveChanged
	}
	space, err := AvailableBytes(w.record.Parent)
	if err != nil {
		return Snapshot{}, ErrStaging
	}
	if space < uint64(info.Size()) {
		return Snapshot{}, ErrNoSpace
	}
	dir := filepath.Join(w.Path(), "input")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return Snapshot{}, ErrStaging
	}
	file := filepath.Join(dir, filepath.Base(original))
	dst, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Snapshot{}, ErrStaging
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(dst, h), contextReader{ctx, io.LimitReader(src, info.Size())})
	err = errors.Join(copyErr, dst.Close())
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	if errors.Is(err, syscall.ENOSPC) {
		return Snapshot{}, ErrNoSpace
	}
	after, infoErr := src.Stat()
	if err != nil || infoErr != nil || n != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return Snapshot{}, ErrArchiveChanged
	}
	result := Snapshot{Path: file}
	copy(result.sum[:], h.Sum(nil))
	return result, nil
}

func (s Snapshot) Verify(ctx context.Context) error {
	src, err := os.Open(s.Path)
	if err != nil {
		return ErrArchiveChanged
	}
	defer src.Close()
	h := sha256.New()
	if _, err := io.Copy(h, contextReader{ctx, src}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrArchiveChanged
	}
	var got [sha256.Size]byte
	copy(got[:], h.Sum(nil))
	if got != s.sum {
		return ErrArchiveChanged
	}
	return nil
}
