package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// bundleSHA256 is populated by the linker from the final files shipped
// beside the application. It is empty in a plain go build.
var bundleSHA256 string

var (
	ErrBundleDigests   = errors.New("bundled 7-Zip SHA-256 values are missing or invalid")
	ErrBundleIntegrity = errors.New("bundled 7-Zip file verification failed")
)

// Open verifies the files alongside the resolved application executable
// against its linked digests before starting the version probe.
func Open(ctx context.Context) (*Runner, error) {
	app, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("%w: cannot locate the application executable", ErrBundle)
	}
	app, err = filepath.EvalSymlinks(app)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot resolve the application executable", ErrBundle)
	}
	return openBundle(ctx, filepath.Dir(app), runtime.GOOS, runtime.GOARCH, &bundleSHA256)
}

// OpenBundle opens an explicitly selected development or test bundle. It
// checks required files and engine version without using the app's digests.
func OpenBundle(ctx context.Context, directory string) (*Runner, error) {
	return openBundle(ctx, directory, runtime.GOOS, runtime.GOARCH, nil)
}

func openBundle(ctx context.Context, directory, goos, goarch string, digests *string) (*Runner, error) {
	name, err := engineName(goos, goarch)
	if err != nil {
		return nil, err
	}
	directory, err = pathArgument(directory)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid engine directory", ErrBundle)
	}
	names := []string{name}
	if goos == "windows" {
		names = append(names, "7z.dll")
	}
	if digests != nil {
		expected, err := parseBundleDigests(*digests, len(names))
		if err != nil {
			return nil, err
		}
		if err := verifyBundleFiles(ctx, directory, names, expected); err != nil {
			return nil, err
		}
	} else {
		for _, name := range names {
			info, err := os.Stat(filepath.Join(directory, name))
			if err != nil || !info.Mode().IsRegular() {
				return nil, fmt.Errorf("%w: required file %s is missing or unavailable", ErrBundle, name)
			}
		}
	}

	r := &Runner{path: filepath.Join(directory, name)}
	if err := r.probeVersion(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

func engineName(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return "7z.exe", nil
	case "linux/arm64", "darwin/arm64":
		return "7zz", nil
	default:
		return "", fmt.Errorf("%w for %s/%s", ErrBundle, goos, goarch)
	}
}

func parseBundleDigests(value string, count int) ([][sha256.Size]byte, error) {
	parts := strings.Split(value, ",")
	if len(parts) != count {
		return nil, fmt.Errorf("%w: expected %d digests", ErrBundleDigests, count)
	}
	expected := make([][sha256.Size]byte, count)
	for i, part := range parts {
		if len(part) != sha256.Size*2 || strings.ToLower(part) != part {
			return nil, ErrBundleDigests
		}
		if _, err := hex.Decode(expected[i][:], []byte(part)); err != nil {
			return nil, ErrBundleDigests
		}
	}
	return expected, nil
}

func verifyBundleFiles(ctx context.Context, directory string, names []string, expected [][sha256.Size]byte) error {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return fmt.Errorf("%w: cannot open the engine directory", ErrBundle)
	}
	defer root.Close()
	verified := make([]os.FileInfo, len(names))
	for i, name := range names {
		verified[i], err = verifyBundleFile(ctx, root, name, expected[i])
		if err != nil {
			return err
		}
	}
	for i, name := range names {
		info, err := root.Lstat(name)
		if err != nil || !sameSnapshotFile(verified[i], info) {
			return fmt.Errorf("%w: %s changed during verification", ErrBundleIntegrity, name)
		}
	}
	return ctx.Err()
}

func verifyBundleFile(ctx context.Context, root *os.Root, name string, expected [sha256.Size]byte) (os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
		return nil, fmt.Errorf("%w: required regular file %s is missing or unavailable", ErrBundle, name)
	}
	file, err := openSnapshotFile(root, name)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot open %s", ErrBundle, name)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameSnapshotFile(info, opened) {
		return nil, fmt.Errorf("%w: %s changed during verification", ErrBundleIntegrity, name)
	}
	digest := sha256.New()
	size, err := io.Copy(digest, contextReader{ctx, io.LimitReader(file, opened.Size())})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s", ErrBundle, name)
	}
	after, err := file.Stat()
	if err != nil || size != opened.Size() || !sameSnapshotFile(opened, after) {
		return nil, fmt.Errorf("%w: %s changed during verification", ErrBundleIntegrity, name)
	}
	if [sha256.Size]byte(digest.Sum(nil)) != expected {
		return nil, fmt.Errorf("%w: SHA-256 mismatch for %s", ErrBundleIntegrity, name)
	}
	return after, nil
}
