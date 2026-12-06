package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var ErrPreparationLimit = errors.New("inner TAR exceeds the extraction byte limit")

// PrepareTarGzip streams the gzip payload to a fixed private filename and
// returns a reader that only accepts TAR in the ensuing extraction pipeline.
func (r *Runner) PrepareTarGzip(ctx context.Context, work *Workspace, gzip Snapshot, password Password, hardBytes, available uint64) (Snapshot, *Runner, Result, error) {
	if err := gzip.Verify(ctx); err != nil {
		return Snapshot{}, nil, Result{ExitCode: -1}, err
	}
	dir, err := work.newSnapshotDir("tar-input")
	if err != nil {
		return Snapshot{}, nil, Result{ExitCode: -1}, err
	}
	const name = "payload.tar"
	path := filepath.Join(dir, name)
	args, err := archiveArgs("x", gzip.Path, Password{}, "-tgzip", "-so", "-bso0", "-bse2", "-bsp0")
	if err != nil {
		return Snapshot{}, nil, Result{ExitCode: -1}, err
	}
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return Snapshot{}, nil, Result{ExitCode: -1}, stagingError(err)
	}

	limit, limitErr := hardBytes, ErrPreparationLimit
	if available < limit {
		limit, limitErr = available, ErrNoSpace
	}
	ctxRun, stop := context.WithCancel(ctx)
	defer stop()
	hash := sha256.New()
	output := tarOutput{dst: io.MultiWriter(dst, hash), limit: limit, limitErr: limitErr, stop: stop}
	result, runErr := r.runObserved(ctxRun, args, "", password, nil, nil, runObservation{binaryOutput: &output})
	info, statErr := dst.Stat()
	complete := runErr == nil && output.err == nil && statErr == nil && hasTarEnd(dst, info.Size())
	closeErr := dst.Close()
	switch {
	case ctx.Err() != nil:
		return Snapshot{}, nil, result, ctx.Err()
	case output.err != nil:
		return Snapshot{}, nil, result, output.err
	case closeErr != nil:
		return Snapshot{}, nil, result, stagingError(closeErr)
	case runErr != nil:
		return Snapshot{}, nil, result, runErr
	case statErr != nil || info.Size() < 0 || uint64(info.Size()) != output.size:
		return Snapshot{}, nil, result, ErrStaging
	case !complete:
		return Snapshot{}, nil, result, ErrArchiveChanged
	}
	if err := gzip.Verify(ctx); err != nil {
		return Snapshot{}, nil, result, err
	}
	tar := *r
	tar.tarSize = info.Size()
	file, err := finishedSnapshotFile(path, info, [sha256.Size]byte(hash.Sum(nil)))
	if err != nil {
		return Snapshot{}, nil, result, err
	}
	return Snapshot{Path: path, files: []snapshotFile{file}}, &tar, result, nil
}

func hasTarEnd(file *os.File, size int64) bool {
	// A complete TAR is block-aligned and ends in two zero records (plus
	// optional zero padding). 7-Zip also accepts some shortened TARs.
	var end [1024]byte
	if size < int64(len(end)) || size%512 != 0 {
		return false
	}
	_, err := file.ReadAt(end[:], size-int64(len(end)))
	return err == nil && end == [1024]byte{}
}

func completeTarListing(list []byte, size int64) bool {
	// An engine can list the first TAR successfully even when bytes follow
	// it. Compare the archive extent, not the sum of member sizes.
	_, header, found := bytes.Cut(bytes.ReplaceAll(list, []byte("\r\n"), []byte("\n")), []byte("\n--\n"))
	if !found {
		return false
	}
	header, _, found = bytes.Cut(header, []byte("\n----------\n"))
	if !found {
		return false
	}
	var tar bool
	var physical string
	for line := range strings.SplitSeq(string(header), "\n") {
		if line == "Type = tar" {
			tar = true
		}
		if value, ok := strings.CutPrefix(line, "Physical Size = "); ok {
			if physical != "" {
				return false
			}
			physical = value
		}
	}
	return tar && physical == strconv.FormatInt(size, 10)
}

// tarOutput is called serially by the child stdout copier. Stop the child
// promptly on a limit or write failure instead of draining its remaining data.
type tarOutput struct {
	dst      io.Writer
	limit    uint64
	limitErr error
	stop     context.CancelFunc
	size     uint64
	err      error
}

func (w *tarOutput) Write(p []byte) (int, error) {
	n := 0
	if uint64(len(p)) > w.limit-w.size {
		w.err = w.limitErr
	} else {
		var err error
		n, err = w.dst.Write(p)
		w.size += uint64(n)
		if err != nil {
			w.err = stagingError(err)
		}
	}
	if w.err != nil {
		w.stop()
	}
	return n, w.err
}
