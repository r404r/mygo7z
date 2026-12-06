//go:build linux && arm64

package engine

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const bundleProbeFixture = `#!/bin/sh
printf '%s\n' "$1" >> "$TEST_BUNDLE_PROBES"
printf '7-Zip (z) %s (arm64)\n' "$TEST_BUNDLE_VERSION"
`

func TestBundleProbeAfterVerification(t *testing.T) {
	for _, test := range []struct {
		name     string
		platform string
		change   string
		want     error
		called   bool
	}{
		{"Linux correct", "linux", "", nil, true},
		{"Linux absent", "linux", "remove executable", ErrBundle, false},
		{"Linux invalid directory", "linux", "directory", ErrBundle, false},
		{"Linux modified", "linux", "change executable", ErrBundleIntegrity, false},
		{"Linux missing build metadata", "linux", "blank digests", ErrBundleDigests, false},
		{"Linux malformed build metadata", "linux", "uppercase", ErrBundleDigests, false},
		{"Linux nonregular engine", "linux", "symbolic link", ErrBundle, false},
		{"Linux wrong version", "linux", "version", ErrVersion, true},
		{"Windows correct pair", "windows", "", nil, true},
		{"Windows missing DLL", "windows", "remove DLL", ErrBundle, false},
		{"Windows changed EXE", "windows", "change executable", ErrBundleIntegrity, false},
		{"Windows changed DLL", "windows", "change DLL", ErrBundleIntegrity, false},
		{"Windows swapped digests", "windows", "swap digests", ErrBundleIntegrity, false},
		{"Windows missing DLL digest", "windows", "drop DLL digest", ErrBundleDigests, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			probes := filepath.Join(dir, "probes")
			t.Setenv("TEST_BUNDLE_PROBES", probes)
			t.Setenv("TEST_BUNDLE_VERSION", Version)
			arch := "arm64"
			if test.platform == "windows" {
				arch = "amd64"
			}
			name, err := engineName(test.platform, arch)
			if err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(dir, name)
			dll := filepath.Join(dir, "7z.dll")
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			remove := func(path string) {
				t.Helper()
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			write(exe, bundleProbeFixture)
			exeDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(bundleProbeFixture)))
			digests := exeDigest
			const dllFixture = "ordinary test DLL bytes"
			dllDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(dllFixture)))
			if test.platform == "windows" {
				write(dll, dllFixture)
				digests += "," + dllDigest
			}
			switch test.change {
			case "remove executable":
				remove(exe)
			case "directory":
				dir = filepath.Join(dir, "missing")
			case "change executable":
				write(exe, bundleProbeFixture+"# changed\n")
			case "blank digests":
				digests = ""
			case "uppercase":
				digests = strings.ToUpper(digests)
			case "symbolic link":
				other := exe + ".other"
				if err := os.Rename(exe, other); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, exe); err != nil {
					t.Fatal(err)
				}
			case "version":
				t.Setenv("TEST_BUNDLE_VERSION", "26.05")
			case "remove DLL":
				remove(dll)
			case "change DLL":
				write(dll, dllFixture+"!")
			case "swap digests":
				digests = dllDigest + "," + exeDigest
			case "drop DLL digest":
				digests = exeDigest
			}
			runner, err := openBundle(t.Context(), dir, test.platform, arch, &digests)
			if !errors.Is(err, test.want) || (runner == nil) != (test.want != nil) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
			stamp, readErr := os.ReadFile(probes)
			if test.called {
				if readErr != nil || string(stamp) != "i\n" {
					t.Fatalf("expected exactly one version probe: %q, %v", stamp, readErr)
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				t.Fatalf("engine started before the bundle was verified: %q, %v", stamp, readErr)
			}
			t.Logf("version probe called=%t; outcome=%v", test.called, err)
		})
	}
}
