//go:build linux && arm64

package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/r404r/mygo7z/internal/engine"
)

const interopFile = "文档.txt"

func interopDestination(t *testing.T, dir string) string {
	t.Helper()
	dest := filepath.Join(dir, "dest")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dest, interopFile), "old")
	return dest
}

func checkInteropFailure(t *testing.T, dir, dest string, out Outcome, state State, problem Problem) {
	t.Helper()
	if out.State != state || out.Problem != problem || out.Published {
		t.Fatalf("expected %s/%s without publication, got %#v", state, problem, out)
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 1 || entries[0].Name() != interopFile ||
		contents(t, filepath.Join(dest, interopFile)) != "old" {
		t.Fatalf("target changed on failure: %v, %v", entries, err)
	}
	noStaging(t, dir)
	journal, err := filepath.Glob(filepath.Join(dir, "state", "*.json"))
	if err != nil || len(journal) != 0 {
		t.Fatalf("stale journals: %v, %v", journal, err)
	}
	t.Logf("%s/%s; target preserved and workspace removed", out.State, out.Problem)
}

type volumeObserver struct {
	*engine.Runner
	afterSelection func(string) error
	afterExtract   func(string) error
}

func (r volumeObserver) VerifySelection(ctx context.Context, path string, password engine.Password, selection []engine.Selection) (engine.Result, error) {
	result, err := r.Runner.VerifySelection(ctx, path, password, selection)
	if err == nil && r.afterSelection != nil {
		err = r.afterSelection(path)
	}
	return result, err
}

func (r volumeObserver) Extract(ctx context.Context, path string, options engine.ExtractOptions, progress engine.ProgressFunc) (engine.Result, error) {
	result, err := r.Runner.Extract(ctx, path, options, progress)
	if err == nil && r.afterExtract != nil {
		err = r.afterExtract(path)
	}
	return result, err
}

func TestNativeT5SplitVolumes(t *testing.T) {
	runner := openNative(t)
	fixture := t.TempDir()
	want := bytes.Repeat([]byte("ordinary fixture\n"), 100)
	writeFile(t, filepath.Join(fixture, interopFile), string(want))
	exe := filepath.Join(os.Getenv("MYGO7Z_TEST_BUNDLE"), "7zz")
	create := exec.CommandContext(t.Context(), exe, "a", "-t7z", "-mx=0", "-v512b", "关联.7z", interopFile)
	create.Dir = fixture
	if log, err := create.CombinedOutput(); err != nil {
		t.Fatalf("produce 7z split fixture: %v\n%s", err, log)
	}
	volumes, err := filepath.Glob(filepath.Join(fixture, "关联.7z.*"))
	if err != nil || len(volumes) < 3 {
		t.Fatalf("split fixture: %v, %v", volumes, err)
	}
	mutate := func(first string) error {
		name := filepath.Join(filepath.Dir(first), "关联.7z.002")
		info, err := os.Stat(name)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		data[0] ^= 1
		if err := os.WriteFile(name, data, 0o600); err != nil {
			return err
		}
		// A hash mismatch must be caught even with unchanged size and mtime.
		return os.Chtimes(name, info.ModTime(), info.ModTime())
	}
	for _, scenario := range []string{
		"unrelated names", "missing middle", "missing last", "truncated last",
		"extra canonical volume", "wrong format", "nonregular companion", "symlink companion",
		"changed private volume", "added private volume", "changed after extraction",
	} {
		t.Run(scenario, func(t *testing.T) {
			var observed volumeObserver
			observed.Runner = runner
			switch scenario {
			case "changed private volume":
				observed.afterSelection = mutate
			case "changed after extraction":
				observed.afterExtract = mutate
			case "added private volume":
				observed.afterSelection = func(first string) error {
					return os.WriteFile(filepath.Join(filepath.Dir(first), "关联.7z.099"), []byte("extra"), 0o600)
				}
			}
			s, dir := openTestService(t, observed, Limits{})
			dest := interopDestination(t, dir)
			for i, volume := range volumes {
				if (scenario == "missing middle" && i == 1) || (scenario == "missing last" && i == len(volumes)-1) {
					continue
				}
				name := filepath.Join(dir, filepath.Base(volume))
				switch {
				case scenario == "nonregular companion" && i == 1:
					if err := os.Mkdir(name, 0o700); err != nil {
						t.Fatal(err)
					}
				case scenario == "symlink companion" && i == 1:
					if err := os.Symlink(volume, name); err != nil {
						t.Fatal(err)
					}
				default:
					data, err := os.ReadFile(volume)
					if err != nil {
						t.Fatal(err)
					}
					if scenario == "truncated last" && i == len(volumes)-1 {
						data = data[:len(data)-1]
					}
					if scenario == "wrong format" && i == 0 {
						copy(data, "ordinary text instead of a 7z header")
					}
					writeFile(t, name, string(data))
				}
			}
			if scenario == "extra canonical volume" {
				name := fmt.Sprintf("关联.7z.%03d", len(volumes)+1)
				writeFile(t, filepath.Join(dir, name), "extra")
			}
			writeFile(t, filepath.Join(dir, "关联.7z.002.bak"), "unrelated")
			writeFile(t, filepath.Join(dir, "关联-other.7z.099"), "unrelated")
			req := Request{Operation: Extract, Archive: filepath.Join(dir, "关联.7z.001"), Destination: dest, Overwrite: Replace}
			out := wait(t, submit(t, s, req))
			if scenario != "unrelated names" {
				checkInteropFailure(t, dir, dest, out, Failed, UnsafeArchive)
				return
			}
			if out.State != Succeeded || !out.Published || contents(t, filepath.Join(dest, interopFile)) != string(want) {
				t.Fatalf("split extraction: %#v", out)
			}
			noStaging(t, dir)
			t.Logf("%d numbered volumes restored %d exact bytes; unrelated files ignored", len(volumes), len(want))
		})
	}
}

func ordinaryTar(t *testing.T, size int64) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "空目录", Mode: 0o700, Typeflag: tar.TypeDir}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: interopFile, Mode: 0o600, Size: size}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(tw, repeatByte('x'), size); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type repeatByte byte

func (b repeatByte) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

func gzipFixture(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Name = "unrelated-header-name.txt"
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipFixture(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	entry, err := w.Create(interopFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("ordinary ZIP content")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNativeT5TarGzip(t *testing.T) {
	runner := openNative(t)
	data := ordinaryTar(t, 64)
	gzipData := gzipFixture(t, data)
	badCRC := slices.Clone(gzipData)
	badCRC[len(badCRC)-8] ^= 1
	extraTAR := append(slices.Clone(data), ordinaryTar(t, 16)...)
	for _, tc := range []struct {
		name    string
		suffix  string
		data    []byte
		limits  Limits
		space   uint64
		problem Problem
	}{
		{name: "tar.gz", suffix: ".tar.gz", data: gzipData},
		{name: "tgz exact cap", suffix: ".TGZ", data: gzipData, limits: Limits{HardBytes: uint64(len(data))}, space: uint64(len(data))},
		{name: "wrong outer", suffix: ".tgz", data: data, problem: UnsafeArchive},
		{name: "wrong inner", suffix: ".tgz", data: gzipFixture(t, zipFixture(t)), problem: UnsafeArchive},
		{name: "plain gzip retains existing rejection", suffix: ".gz", data: gzipData, problem: UnsafeArchive},
		{name: "cut gzip trailer", suffix: ".tgz", data: gzipData[:len(gzipData)-5], problem: UnsafeArchive},
		{name: "bad gzip CRC", suffix: ".tgz", data: badCRC, problem: UnsafeArchive},
		{name: "cut TAR terminator", suffix: ".tgz", data: gzipFixture(t, data[:len(data)-512]), problem: UnsafeArchive},
		{name: "cut TAR payload", suffix: ".tgz", data: gzipFixture(t, data[:1024+20]), problem: UnsafeArchive},
		{name: "extra TAR after first", suffix: ".tgz", data: gzipFixture(t, extraTAR), problem: UnsafeArchive},
		{name: "one byte over preparation quota", suffix: ".tgz", data: gzipData, limits: Limits{HardBytes: uint64(len(data) - 1)}, problem: QuotaExceeded},
		{name: "one byte over free space", suffix: ".tgz", data: gzipData, space: uint64(len(data) - 1), problem: InsufficientSpace},
		{name: "inner entry quota", suffix: ".tgz", data: gzipData, limits: Limits{HardEntries: 1}, problem: QuotaExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := openTestService(t, runner, tc.limits)
			if tc.space != 0 {
				s.space = func(string) (uint64, error) { return tc.space, nil }
			}
			dest := interopDestination(t, dir)
			archive := filepath.Join(dir, "input"+tc.suffix)
			writeFile(t, archive, string(tc.data))
			req := Request{Operation: Extract, Archive: archive, Destination: dest, Overwrite: Replace}
			out := wait(t, submit(t, s, req))
			if tc.problem != NoProblem {
				checkInteropFailure(t, dir, dest, out, Failed, tc.problem)
				return
			}
			if out.State != Succeeded || !out.Published || contents(t, filepath.Join(dest, interopFile)) != string(bytes.Repeat([]byte("x"), 64)) {
				t.Fatalf("tar.gz extract: %#v", out)
			}
			if info, err := os.Stat(filepath.Join(dest, "空目录")); err != nil || !info.IsDir() {
				t.Fatalf("empty directory not restored: %v", err)
			}
			missing(t, filepath.Join(dest, "payload.tar"))
			missing(t, filepath.Join(dest, "unrelated-header-name.txt"))
			noStaging(t, dir)
			t.Logf("restored TAR tree; stream size %d bytes", len(data))
		})
	}
}

func TestNativeT5CancelTarPreparation(t *testing.T) {
	runner := openNative(t)
	s, dir := openTestService(t, runner, Limits{})
	dest := interopDestination(t, dir)
	archive := filepath.Join(dir, "cancel.tar.gz")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	const size = 64 << 20
	if err := tw.WriteHeader(&tar.Header{Name: interopFile, Mode: 0o600, Size: size}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(tw, repeatByte('x'), size); err != nil {
		t.Fatal(err)
	}
	for _, closer := range []io.Closer{tw, gz, file} {
		if err := closer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	task := submit(t, s, Request{Operation: Extract, Archive: archive, Destination: dest, Overwrite: Replace})
	path := filepath.Join(dir, ".mygo7z-work-"+task.Snapshot().ID, "tar-input", "payload.tar")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		info, err := os.Stat(path)
		if err == nil && info.Size() > 0 && info.Size() < size {
			started := time.Now()
			if !task.Cancel() {
				t.Fatal("cancel was rejected during preparation")
			}
			out := wait(t, task)
			if len(out.Diagnostics) != 1 || out.Diagnostics[0].Stage != "prepare-tar" {
				t.Fatalf("cancellation missed the gzip layer: %#v", out)
			}
			checkInteropFailure(t, dir, dest, out, Canceled, NoProblem)
			t.Logf("canceled with %d staged bytes of a %d byte member; cleanup and terminal outcome in %s", info.Size(), size, time.Since(started))
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("did not observe TAR preparation: %#v", wait(t, task))
}
