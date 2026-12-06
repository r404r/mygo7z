package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const maxSplitVolumes = 100000

// splitVolumeNames accepts the .001 through .999, .1000, ... naming used by
// 7-Zip. Unrelated files are ignored, including numeric-looking backups.
func splitVolumeNames(ctx context.Context, root *os.Root, first string) ([]string, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, ErrArchiveChanged
	}
	defer dir.Close()
	prefix := strings.TrimSuffix(first, "001")
	var volumes []int
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		names, err := dir.Readdirnames(128)
		for _, name := range names {
			number, matches := strings.CutPrefix(name, prefix)
			if !matches || len(number) < 3 || strings.Trim(number, "0123456789") != "" ||
				(len(number) > 3 && number[0] == '0') {
				continue
			}
			index, err := strconv.Atoi(number)
			if err != nil || index < 1 || index > maxSplitVolumes {
				return nil, ErrArchiveChanged
			}
			volumes = append(volumes, index)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, ErrArchiveChanged
		}
	}
	if len(volumes) == 0 {
		return nil, ErrArchiveChanged
	}
	slices.Sort(volumes)
	names := make([]string, len(volumes))
	for i, index := range volumes {
		if index != i+1 {
			return nil, ErrArchiveChanged
		}
		names[i] = fmt.Sprintf("%s%03d", prefix, index)
	}
	return names, nil
}

func verifySplitSet(ctx context.Context, src *os.Root, names []string, sources []os.FileInfo, snapshot Snapshot, total uint64) error {
	found, err := splitVolumeNames(ctx, src, names[0])
	if err != nil {
		return err
	}
	if !slices.Equal(found, names) {
		return ErrArchiveChanged
	}
	for i, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := src.Lstat(name)
		if err != nil || !sameSnapshotFile(sources[i], info) {
			return ErrArchiveChanged
		}
	}
	// Contiguous names alone cannot detect a missing last volume. Check the
	// 7z signature header and require the next-header extent to match the
	// entire set. The runner still verifies the archive and member data.
	var header [32]byte
	read := 0
	root, err := os.OpenRoot(filepath.Dir(snapshot.Path))
	if err != nil {
		return ErrArchiveChanged
	}
	defer root.Close()
	for _, file := range snapshot.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		volume, err := openSnapshotFile(root, file.name)
		if err != nil {
			return ErrArchiveChanged
		}
		info, err := volume.Stat()
		if err != nil || !sameSnapshotFile(file.info, info) {
			volume.Close()
			return ErrArchiveChanged
		}
		n, err := io.ReadFull(volume, header[read:])
		volume.Close()
		read += n
		if read == len(header) {
			break
		}
		if !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return ErrArchiveChanged
		}
	}
	if read != len(header) || !bytes.Equal(header[:6], []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}) ||
		header[6] != 0 || crc32.ChecksumIEEE(header[12:]) != binary.LittleEndian.Uint32(header[8:12]) {
		return ErrArchiveChanged
	}
	offset := binary.LittleEndian.Uint64(header[12:20])
	size := binary.LittleEndian.Uint64(header[20:28])
	if total < 32 || offset > total-32 || size != total-32-offset {
		return ErrArchiveChanged
	}
	return nil
}
