package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"
)

const largeSize = 1 << 30

var fixtureTime = time.Date(2025, 3, 4, 5, 6, 8, 0, time.UTC)

type treeEntry struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256,omitempty"`
}

func makeSource(spec caseSpec, root string) error {
	if err := os.Mkdir(root, 0o700); err != nil {
		return err
	}
	for name, kind := range spec.Items {
		if !filepath.IsLocal(filepath.FromSlash(name)) || name == "." {
			return fmt.Errorf("invalid fixture name %q", name)
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if kind == "dir" {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		data, err := fixtureData(spec.ID, name, kind)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return err
		}
	}
	return filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, fixtureTime, fixtureTime)
	})
}

func fixtureData(caseID, name, kind string) ([]byte, error) {
	switch kind {
	case "text":
		line := fmt.Sprintf("MyGo7z interop %s %s — 合成文本\n", caseID, name)
		return bytes.Repeat([]byte(line), 320), nil
	case "binary":
		data := make([]byte, 16384)
		for i := range data {
			data[i] = byte(i*73 + (i>>8)*17)
		}
		return data, nil
	case "zero":
		return make([]byte, 128<<10), nil
	case "empty-file":
		return nil, nil
	case "random":
		seed := sha256.Sum256([]byte("MyGo7z/T5/" + caseID + "/" + name))
		data := make([]byte, 384<<10)
		_, err := rand.NewChaCha8(seed).Read(data)
		return data, err
	case "jpeg":
		img := image.NewRGBA(image.Rect(0, 0, 64, 48))
		for y := range 48 {
			for x := range 64 {
				img.SetRGBA(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), uint8(x*y + x), 255})
			}
		}
		var out bytes.Buffer
		err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 88})
		return out.Bytes(), err
	default:
		return nil, fmt.Errorf("unknown fixture kind %q", kind)
	}
}

func fileHash(path string) (size int64, sum string, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	digest := sha256.New()
	size, err = io.Copy(digest, file)
	return size, hex.EncodeToString(digest.Sum(nil)), err
}

func readTree(root string) ([]treeEntry, error) {
	var entries []treeEntry
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			if !entry.IsDir() {
				return errors.New("tree root is not a directory")
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		row := treeEntry{Path: filepath.ToSlash(rel), Kind: "directory"}
		if !entry.IsDir() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("unexpected non-regular object %q", row.Path)
			}
			row.Kind = "file"
			row.Bytes, row.SHA256, err = fileHash(path)
			if err != nil {
				return err
			}
		}
		entries = append(entries, row)
		return nil
	})
	return entries, err
}

func compareTrees(expected, actual []treeEntry) error {
	left := make(map[string]treeEntry, len(actual))
	for _, row := range actual {
		left[row.Path] = row
	}
	var diff []error
	for _, want := range expected {
		got, found := left[want.Path]
		switch {
		case !found:
			diff = append(diff, fmt.Errorf("missing %s %q", want.Kind, want.Path))
		case got != want:
			diff = append(diff, fmt.Errorf("mismatch %q: expected %v, got %v", want.Path, want, got))
		}
		delete(left, want.Path)
	}
	for _, got := range actual {
		if _, extra := left[got.Path]; extra {
			diff = append(diff, fmt.Errorf("extra %s %q", got.Kind, got.Path))
		}
	}
	return errors.Join(diff...)
}

func verifyTree(root string, expected []treeEntry, manifest string) error {
	actual, scanErr := readTree(root)
	writeErr := writeJSON(manifest, actual)
	if scanErr != nil || writeErr != nil {
		return errors.Join(scanErr, writeErr)
	}
	return compareTrees(expected, actual)
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func generateLarge(path string) (treeEntry, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return treeEntry{}, err
	}
	seed := sha256.Sum256([]byte("MyGo7z/T5/performance/v1"))
	digest := sha256.New()
	size, copyErr := io.CopyBuffer(io.MultiWriter(f, digest),
		io.LimitReader(rand.NewChaCha8(seed), largeSize), make([]byte, 1<<20))
	err = errors.Join(copyErr, f.Close())
	if err != nil || size != largeSize {
		_ = os.Remove(path)
		return treeEntry{}, fmt.Errorf("incomplete 1 GiB fixture (%d bytes): %v", size, err)
	}
	return treeEntry{Path: path, Kind: "file", Bytes: size, SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
}
