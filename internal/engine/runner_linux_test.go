//go:build linux && arm64

package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixtureEngine = `#!/bin/sh
if [ "$1" = i ]; then
    printf '7-Zip (z) %s (arm64)\n' "$TEST_ENGINE_VERSION"
    exit 0
fi
if [ "$1" = l ]; then
    case "$TEST_ENGINE_LISTING" in
      malformed) printf 'Path = fixture\nSize = invalid\n'; exit 0 ;;
      over-limit) head -c 16777217 /dev/zero; exit 0 ;;
    esac
fi
for arg in "$@"; do
    case "$arg" in
      -p*)
        if [ "$1" = l ]; then
            printf 'Path = %s\n' "${arg#-p}"
            exit 0
        fi
        printf 'arg %s\nvalue %s\n' "$arg" "${arg#-p}"
        printf 'diagnostic %s' "$arg" >&2
        ;;
    esac
done
exit "$TEST_ENGINE_EXIT"
`

func TestVersionAndExitCodes(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenBundle(t.Context(), dir); !errors.Is(err, ErrBundle) {
		t.Fatalf("missing engine: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "7zz"), []byte(fixtureEngine), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"26.05", "26.060", "26.06.1", "unrecognized"} {
		t.Setenv("TEST_ENGINE_VERSION", version)
		if _, err := OpenBundle(t.Context(), dir); !errors.Is(err, ErrVersion) {
			t.Errorf("version %s: %v", version, err)
		}
	}
	t.Setenv("TEST_ENGINE_VERSION", Version)
	engine, err := OpenBundle(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	example := NewPassword("示例 value 42")
	for code, status := range map[int]Status{
		0: StatusSuccess, 1: StatusWarning, 2: StatusFatal, 7: StatusInvalidArguments,
		8: StatusOutOfMemory, 255: StatusCanceled, 17: StatusFailed,
	} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			t.Setenv("TEST_ENGINE_EXIT", fmt.Sprint(code))
			result, err := engine.Test(t.Context(), "unused.7z", example, nil)
			if code == 0 && err != nil {
				t.Fatal("exit 0 returned an error")
			}
			if code != 0 {
				var exit *ExitError
				if !errors.As(err, &exit) || exit.Code != code || exit.Status != status {
					t.Fatalf("exit %d did not map to %v", code, status)
				}
			}
			if result.ExitCode != code || result.Status != status {
				t.Fatalf("exit %d returned %v", code, result.Status)
			}
			for _, text := range []string{result.Output, result.Diagnostics, fmt.Sprint(err)} {
				if strings.Contains(text, example.value) || strings.Contains(text, "-p") {
					t.Fatal("result exposed the example password or its argument")
				}
			}
			if !strings.Contains(result.Output, "[REDACTED]") || !strings.Contains(result.Diagnostics, "[REDACTED]") {
				t.Fatal("expected redaction in both output streams")
			}
		})
	}
	entries, result, err := engine.List(t.Context(), "unused.7z", example)
	requireSuccess(t, result, err)
	if len(entries) != 1 || entries[0].Path != example.value ||
		strings.Contains(result.Output, example.value) || !strings.Contains(result.Output, "[REDACTED]") {
		t.Fatal("listing did not preserve the exact path and redact console text")
	}
	for mode, expected := range map[string]error{"malformed": ErrListing, "over-limit": ErrListingLimit} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("TEST_ENGINE_LISTING", mode)
			entries, result, err := engine.List(t.Context(), "unused.7z", example)
			if entries != nil || !errors.Is(err, expected) || result.ExitCode != 0 || result.Status != StatusFailed {
				t.Fatalf("expected listing failure with child exit 0, got status %s, exit %d, error %v", result.Status, result.ExitCode, err)
			}
		})
	}
}

func TestRealLinuxEngine(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	engine := openRealLinuxEngine(t, ctx)

	root := t.TempDir()
	source := filepath.Join(root, "输入 😀")
	output := filepath.Join(root, "解压 😀")
	listDir := filepath.Join(root, "清单")
	for _, dir := range []string{filepath.Join(source, "子目录"), output, listDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMPDIR", listDir)
	names := []string{"子目录/测试 文件😀.txt", "-literal.txt", "@literal.txt", "star*.txt", "\"quoted\".txt", "trailing.txt "}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(source, name), []byte("fixture "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	example := NewPassword("示例 value 42")
	archive := filepath.Join(root, "@归档😀.partial")
	var progress []int
	result, err := engine.Add(ctx, archive, AddOptions{
		SourceDir: source, Inputs: names, Password: example, EncryptHeaders: true,
	}, func(percent int) {
		progress = append(progress, percent)
	})
	requireSuccess(t, result, err)
	if len(progress) == 0 || strings.Contains(result.Diagnostics, "\b") {
		t.Fatal("expected progress callbacks separate from diagnostics")
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal("7-Zip did not use the requested staging filename")
	}

	entries, result, err := engine.List(ctx, archive, example)
	requireSuccess(t, result, err)
	if len(entries) != len(names) {
		t.Fatalf("listed %d paths, expected %d", len(entries), len(names))
	}
	listed := make(map[string]bool)
	for _, entry := range entries {
		listed[entry.Path] = true
		if entry.Properties["Encrypted"] != "+" {
			t.Error("expected encrypted entry")
		}
	}

	result, err = engine.Test(ctx, archive, example, nil)
	requireSuccess(t, result, err)
	result, err = engine.Extract(ctx, archive, ExtractOptions{
		Destination: output, Overwrite: OverwriteSkip, Password: example,
	}, nil)
	requireSuccess(t, result, err)
	for _, name := range names {
		got, err := os.ReadFile(filepath.Join(output, name))
		if !listed[name] || err != nil || !bytes.Equal(got, []byte("fixture "+name)) {
			t.Errorf("failed Unicode/literal round trip for %q: %v", name, err)
		}
	}

	result, err = engine.Test(ctx, archive, NewPassword("wrong example"), nil)
	if result.Status != StatusFatal || result.ExitCode != 2 || err == nil {
		t.Fatal("incorrect password did not fail with exit 2")
	}
	result, err = engine.Test(ctx, archive, Password{}, nil)
	if result.Status != StatusCanceled || result.ExitCode != 255 || err == nil {
		t.Fatal("password prompt did not stop on the closed input stream")
	}

	zipArchive := filepath.Join(root, "警告.zip")
	level := 0
	result, err = engine.Add(ctx, zipArchive, AddOptions{
		SourceDir: source, Inputs: []string{names[0], "missing-example.txt"}, Format: FormatZIP, Level: &level,
	}, nil)
	var exit *ExitError
	if !errors.As(err, &exit) || result.ExitCode != 1 || result.Status != StatusWarning ||
		!strings.Contains(result.Diagnostics, "missing-example.txt") || strings.Contains(result.Diagnostics, "\b") {
		t.Fatalf("expected warning exit 1 and missing-file diagnostics: %v, %q", err, result.Diagnostics)
	}
	entries, result, err = engine.List(ctx, zipArchive, Password{})
	requireSuccess(t, result, err)
	if len(entries) != 1 || entries[0].Path != names[0] {
		t.Fatal("warning archive did not contain the readable input")
	}
	files, err := os.ReadDir(listDir)
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary input lists were not cleaned: %v, %v", files, err)
	}
	t.Logf("7-Zip %s: l/a/x/t passed, %d paths round-tripped, %d progress events, incorrect password exit 2, closed input at password prompt exit 255, missing file exit 1", Version, len(names), len(progress))
}

func TestRealLinuxListPasswordMetadata(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	engine := openRealLinuxEngine(t, ctx)
	root := t.TempDir()
	const size = 42
	const name = "目录42.txt"
	if err := os.WriteFile(filepath.Join(root, name), bytes.Repeat([]byte("A"), size), 0o600); err != nil {
		t.Fatal(err)
	}
	password := NewPassword(fmt.Sprint(size))
	archive := filepath.Join(root, "encrypted.7z")
	result, err := engine.Add(ctx, archive, AddOptions{
		SourceDir: root, Inputs: []string{name}, Password: password, EncryptHeaders: true,
	}, nil)
	requireSuccess(t, result, err)
	result, err = engine.Test(ctx, archive, password, nil)
	requireSuccess(t, result, err)

	entries, result, err := engine.List(ctx, archive, password)
	requireSuccess(t, result, err)
	if len(entries) != 1 || entries[0].Path != name || entries[0].Size == nil || *entries[0].Size != size ||
		entries[0].Properties["Size"] != fmt.Sprint(size) || entries[0].Properties["Encrypted"] != "+" {
		t.Fatal("listing did not preserve the file's exact path and numeric metadata")
	}
	if strings.Contains(result.Output, password.value) || strings.Contains(result.Diagnostics, password.value) ||
		!strings.Contains(result.Output, "Size = [REDACTED]") {
		t.Fatal("numeric sample password was not redacted from console text")
	}
}

func TestRealLinuxListZIPCRLFComment(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	engine := openRealLinuxEngine(t, ctx)
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	if err := writer.SetComment("archive line 1\r\narchive line 2"); err != nil {
		t.Fatal(err)
	}
	const name = "目录/备注 = 数据.txt"
	const comment = "first line\r\nSize = comment text"
	for _, header := range []*zip.FileHeader{{Name: name, Comment: comment}, {Name: "next.txt"}} {
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte("body\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "comments.zip")
	if err := os.WriteFile(archive, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Test(ctx, archive, Password{}, nil)
	requireSuccess(t, result, err)
	entries, result, err := engine.List(ctx, archive, Password{})
	requireSuccess(t, result, err)
	if len(entries) != 2 || entries[0].Path != name || entries[1].Path != "next.txt" ||
		entries[0].Size == nil || *entries[0].Size != 5 ||
		entries[0].Properties["Comment"] != "first line\r_Size = comment text" {
		t.Fatal("listing did not preserve the ZIP comment, fields and entry boundaries")
	}
}

func openRealLinuxEngine(t *testing.T, ctx context.Context) *Runner {
	t.Helper()
	dir := os.Getenv("MYGO7Z_TEST_BUNDLE")
	if dir == "" {
		t.Skip("set MYGO7Z_TEST_BUNDLE to exercise the pinned Linux ARM64 engine")
	}
	engine, err := OpenBundle(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func requireSuccess(t *testing.T, result Result, err error) {
	t.Helper()
	if err != nil || result.Status != StatusSuccess || result.ExitCode != 0 {
		t.Fatalf("7-Zip result: %v, exit %d, %q", err, result.ExitCode, result.Diagnostics)
	}
}
