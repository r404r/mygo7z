package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrArchiveChanged = errors.New("archive snapshot could not be verified")
	ErrNoSpace        = errors.New("insufficient space on the output volume")
)

// Snapshot binds listing and extraction to the same private input bytes.
type Snapshot struct {
	Path  string
	files []snapshotFile
}

type snapshotFile struct {
	name string
	info os.FileInfo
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
	return w.snapshot(ctx, original, AvailableBytes)
}

func (w *Workspace) snapshot(ctx context.Context, original string, available func(string) (uint64, error)) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if w.owned() != nil {
		return Snapshot{}, ErrStaging
	}
	base := filepath.Base(original)
	split := strings.HasSuffix(strings.ToLower(base), ".7z.001")
	if !split {
		// Preserve the single-file entry point for user-selected symbolic links.
		resolved, err := filepath.EvalSymlinks(original)
		if err != nil {
			return Snapshot{}, ErrArchiveChanged
		}
		original = resolved
	}
	src, err := os.OpenRoot(filepath.Dir(original))
	if err != nil {
		return Snapshot{}, ErrArchiveChanged
	}
	defer src.Close()
	names := []string{filepath.Base(original)}
	if split {
		names, err = splitVolumeNames(ctx, src, base)
		if err != nil {
			return Snapshot{}, err
		}
	}
	var total uint64
	sources := make([]os.FileInfo, len(names))
	for i, name := range names {
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		info, err := src.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || (split && info.Size() == 0) {
			return Snapshot{}, ErrArchiveChanged
		}
		if math.MaxUint64-total < uint64(info.Size()) {
			return Snapshot{}, ErrArchiveChanged
		}
		total += uint64(info.Size())
		sources[i] = info
	}
	space, err := available(w.record.Parent)
	if err != nil {
		return Snapshot{}, ErrStaging
	}
	if space < total {
		return Snapshot{}, ErrNoSpace
	}
	dir, err := w.newSnapshotDir("input")
	if err != nil {
		return Snapshot{}, err
	}
	result := Snapshot{Path: filepath.Join(dir, base), files: make([]snapshotFile, 0, len(names))}
	for i, name := range names {
		target := name
		if !split {
			target = base
		}
		file, err := copySnapshotFile(ctx, src, name, sources[i], dir, target)
		if err != nil {
			return Snapshot{}, err
		}
		result.files = append(result.files, file)
	}
	if split {
		if err := verifySplitSet(ctx, src, names, sources, result, total); err != nil {
			return Snapshot{}, err
		}
	}
	return result, nil
}

func (w *Workspace) newSnapshotDir(name string) (string, error) {
	dir := filepath.Join(w.Path(), name)
	if w.owned() != nil {
		return "", ErrStaging
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", ErrStaging
	}
	return dir, nil
}

func sameSnapshotFile(first, second os.FileInfo) bool {
	return second.Mode().IsRegular() && os.SameFile(first, second) &&
		first.Size() == second.Size() && first.ModTime().Equal(second.ModTime())
}

func copySnapshotFile(ctx context.Context, root *os.Root, name string, info os.FileInfo, dir, target string) (snapshotFile, error) {
	src, err := openSnapshotFile(root, name)
	if err != nil {
		return snapshotFile{}, ErrArchiveChanged
	}
	defer src.Close()
	opened, err := src.Stat()
	if err != nil || !sameSnapshotFile(info, opened) {
		return snapshotFile{}, ErrArchiveChanged
	}
	path := filepath.Join(dir, target)
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return snapshotFile{}, stagingError(err)
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(dst, h), contextReader{ctx, io.LimitReader(src, info.Size())})
	written, statErr := dst.Stat()
	closeErr := dst.Close()
	if ctx.Err() != nil {
		return snapshotFile{}, ctx.Err()
	}
	if isDiskFull(copyErr) || isDiskFull(closeErr) {
		return snapshotFile{}, ErrNoSpace
	}
	if statErr != nil || closeErr != nil || written.Size() != n {
		return snapshotFile{}, ErrStaging
	}
	after, infoErr := src.Stat()
	if copyErr != nil || infoErr != nil || n != info.Size() || !sameSnapshotFile(info, after) {
		return snapshotFile{}, ErrArchiveChanged
	}
	return finishedSnapshotFile(path, written, [sha256.Size]byte(h.Sum(nil)))
}

func finishedSnapshotFile(path string, written os.FileInfo, sum [sha256.Size]byte) (snapshotFile, error) {
	// Windows may update the last-write time when the write handle closes.
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(written, info) || written.Size() != info.Size() {
		return snapshotFile{}, ErrArchiveChanged
	}
	return snapshotFile{name: filepath.Base(path), info: info, sum: sum}, nil
}

func stagingError(err error) error {
	if isDiskFull(err) {
		return ErrNoSpace
	}
	return ErrStaging
}

func (s Snapshot) Verify(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Dir(s.Path)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || len(s.files) == 0 {
		return ErrArchiveChanged
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ErrArchiveChanged
	}
	defer root.Close()
	listing, err := root.Open(".")
	if err != nil {
		return ErrArchiveChanged
	}
	// A private snapshot directory contains exactly its captured files. In
	// particular, an added adjacent volume must never be read by 7-Zip.
	names, err := listing.Readdirnames(len(s.files) + 1)
	listing.Close()
	if err != nil || len(names) != len(s.files) {
		return ErrArchiveChanged
	}
	for _, file := range s.files {
		if err := file.verify(ctx, root); err != nil {
			return err
		}
	}
	return nil
}

func (f snapshotFile) verify(ctx context.Context, root *os.Root) error {
	info, err := root.Lstat(f.name)
	if err != nil || !sameSnapshotFile(f.info, info) {
		return ErrArchiveChanged
	}
	src, err := openSnapshotFile(root, f.name)
	if err != nil {
		return ErrArchiveChanged
	}
	defer src.Close()
	opened, err := src.Stat()
	if err != nil || !sameSnapshotFile(f.info, opened) {
		return ErrArchiveChanged
	}
	h := sha256.New()
	n, err := io.Copy(h, contextReader{ctx, io.LimitReader(src, f.info.Size())})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	after, statErr := src.Stat()
	if err != nil || statErr != nil || n != f.info.Size() || !sameSnapshotFile(f.info, after) ||
		[sha256.Size]byte(h.Sum(nil)) != f.sum {
		return ErrArchiveChanged
	}
	return nil
}
