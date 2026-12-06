//go:build linux && arm64

package core

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r404r/mygo7z/internal/engine"
)

func openNative(t *testing.T) *engine.Runner {
	t.Helper()
	bundle := os.Getenv("MYGO7Z_TEST_BUNDLE")
	if bundle == "" {
		t.Skip("set MYGO7Z_TEST_BUNDLE to run the pinned Linux engine")
	}
	runner, err := engine.OpenBundle(t.Context(), bundle)
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func TestNativeT3Operations(t *testing.T) {
	runner := openNative(t)
	s, dir := openTestService(t, runner, Limits{})
	source := filepath.Join(dir, "source")
	if err := os.MkdirAll(filepath.Join(source, "目录", "空"), 0o700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join("目录", "确认 = 文件😀.txt")
	writeFile(t, filepath.Join(source, name), "archive round trip")
	archive := filepath.Join(dir, "归档.7z")
	password := NewPassword("sample-only-password")
	compress := Request{Operation: Compress, Archive: archive, SourceDir: source, Inputs: []string{name, filepath.Join("目录", "空")}, Password: password, EncryptHeaders: true}
	if out := wait(t, submit(t, s, compress)); out.State != Succeeded || !out.Published {
		t.Fatalf("native compress: %#v", out)
	}
	out := wait(t, submit(t, s, Request{Operation: List, Archive: archive, Password: password}))
	if out.State != Succeeded || len(out.Entries) != 2 {
		t.Fatalf("native list: %#v", out)
	}
	test := Request{Operation: Test, Archive: archive, Password: password}
	if out := wait(t, submit(t, s, test)); out.State != Succeeded {
		t.Fatalf("native test: %#v", out)
	}
	dest := filepath.Join(dir, "解压")
	extract := Request{Operation: Extract, Archive: archive, Destination: dest, Password: password}
	out = wait(t, submit(t, s, extract))
	if out.State != Succeeded || !out.Published || contents(t, filepath.Join(dest, name)) != "archive round trip" {
		t.Fatalf("native extract: %#v", out)
	}
	if info, err := os.Stat(filepath.Join(dest, "目录", "空")); err != nil || !info.IsDir() {
		t.Fatal("empty directory was not published")
	}
	for _, test := range []struct {
		password Password
		label    string
	}{
		{NewPassword("sample-wrong-password"), "wrong"},
		{Password{}, "missing"},
	} {
		extract.Destination, extract.Password = filepath.Join(dir, "reject-"+test.label), test.password
		out := wait(t, submit(t, s, extract))
		if out.State != Failed || out.Problem != PasswordIssue || out.Published {
			t.Fatalf("native %s password: %#v", test.label, out)
		}
		for _, secret := range []string{"sample-only-password", "sample-wrong-password"} {
			if strings.Contains(fmt.Sprintf("%#v %#v", extract, out), secret) {
				t.Fatal("password leaked to diagnostic or formatted request")
			}
		}
		missing(t, extract.Destination)
	}
	warning := compress
	warning.Archive = filepath.Join(dir, "warning.7z")
	warning.Inputs = []string{name, "missing-input.txt"}
	out = wait(t, submit(t, s, warning))
	if out.State != Warning || out.Published || out.Diagnostics[0].ExitCode != 1 ||
		!strings.Contains(out.Diagnostics[0].Text, "missing-input.txt") {
		t.Fatalf("native compression warning: %#v", out)
	}
	missing(t, warning.Archive)

	// Inject a low-space observation after the native archive has been listed.
	// The test uses the locked engine and does not fill the host filesystem.
	s.space = func(string) (uint64, error) { return 1, nil }
	extract.Destination, extract.Password = filepath.Join(dir, "space-rejected"), password
	out = wait(t, submit(t, s, extract))
	if out.Problem != InsufficientSpace || out.Published || len(out.Diagnostics) != 1 {
		t.Fatalf("native archive with low-space injection: %#v", out)
	}
	missing(t, extract.Destination)
	noStaging(t, dir)
	t.Log("7-Zip 26.06: four operations, Unicode bytes and empty directory, wrong/missing passwords, warning exit 1, and low-space preflight passed")
}

func TestNativeT3RejectsLossyListing(t *testing.T) {
	runner := openNative(t)
	s, dir := openTestService(t, runner, Limits{})
	archive := filepath.Join(dir, "ordinary-name.zip")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create("ordinary\nname.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("ordinary fixture")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	entries, _, err := runner.List(t.Context(), archive, Password{})
	if err != nil || len(entries) != 1 || entries[0].Path != "ordinary_name.txt" {
		t.Fatal("fixture did not reproduce the lossy console listing")
	}
	dest := filepath.Join(dir, "reject")
	out := wait(t, submit(t, s, Request{Operation: Extract, Archive: archive, Destination: dest}))
	if out.State != Failed || out.Problem != UnsafeArchive || len(out.Diagnostics) != 2 || out.Published {
		t.Fatalf("native listing mismatch was not caught before extraction: %#v", out)
	}
	missing(t, dest)
	noStaging(t, dir)
	t.Log("lossy listing of a benign name failed the exact-selection check before extraction")
}

type timedRunner struct {
	*engine.Runner
	exited chan time.Time
}

func (r timedRunner) Add(ctx context.Context, archive string, opts engine.AddOptions, progress engine.ProgressFunc) (engine.Result, error) {
	result, err := r.Runner.Add(ctx, archive, opts, progress)
	r.exited <- time.Now()
	return result, err
}

func TestNativeT3CancelGiB(t *testing.T) {
	if os.Getenv("MYGO7Z_TEST_CANCEL_GIB") != "1" {
		t.Skip("set MYGO7Z_TEST_CANCEL_GIB=1 for the large native cancellation test")
	}
	runner := openNative(t)
	timed := timedRunner{runner, make(chan time.Time, 1)}
	s, dir := openTestService(t, timed, Limits{})
	input := filepath.Join(dir, "ordinary-1gib.bin")
	file, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	// Sixteen MiB of deterministic bytes followed by sparse zeros. The
	// logical size supplied to the native engine is exactly one GiB.
	generator := rand.NewChaCha8([32]byte{26, 6, 3})
	if _, err := io.Copy(file, io.LimitReader(generator, 16<<20)); err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(dir, "existing.7z")
	writeFile(t, first, "keep this existing output")
	dest := filepath.Join(dir, "cancel.7z")
	level := 9
	task := submit(t, s, Request{Operation: Compress, Archive: dest, SourceDir: dir, Inputs: []string{filepath.Base(input)}, Level: &level})
	staging := filepath.Join(dir, ".mygo7z-work-"+task.Snapshot().ID, "archive.partial")
	timer := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(staging); err == nil && task.Snapshot().Percent >= 0 {
			break
		}
		select {
		case <-task.Done():
			t.Fatal("native engine exited before cancellation could be measured")
		case <-timer:
			task.Cancel()
			t.Fatal("native compression did not report progress with an active partial archive")
		case <-time.After(time.Millisecond):
		}
	}
	at := time.Now()
	if !task.Cancel() {
		t.Fatal("native cancellation reached the publication boundary")
	}
	out := wait(t, task)
	stopped := (<-timed.exited).Sub(at)
	elapsed := time.Since(at)
	if out.State != Canceled || out.Published || elapsed > time.Second {
		t.Fatalf("native cancellation: %#v, %s", out, elapsed)
	}
	missing(t, dest)
	noStaging(t, dir)
	if contents(t, first) != "keep this existing output" {
		t.Fatal("cancellation changed another output")
	}
	followUp := submit(t, s, Request{Operation: Test, Archive: first})
	if wait(t, followUp).State != Failed {
		t.Fatal("expected the next test to run and reject the ordinary text fixture")
	}
	t.Logf("logical input 1 GiB and partial archive observed; cancel to native runner return %s, cancel through cleanup and terminal Core state %s; next task ran", stopped, elapsed)
}

func TestNativeT3DoesNotAddOwnStaging(t *testing.T) {
	s, dir := openTestService(t, openNative(t), Limits{})
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(source, "one.txt"), "one")
	archive := filepath.Join(source, "final.7z")
	writeFile(t, archive, "old")
	out := wait(t, submit(t, s, Request{
		Operation: Compress, SourceDir: source, Inputs: []string{"."}, Archive: archive, ReplaceArchive: true,
	}))
	if out.State != Succeeded || !out.Published {
		t.Fatalf("compression inside source: %#v", out)
	}
	out = wait(t, submit(t, s, Request{Operation: List, Archive: archive}))
	if out.State != Succeeded || len(out.Entries) != 1 || out.Entries[0].Path != "one.txt" {
		t.Fatal("archive accidentally contains its own staging data or previous output")
	}
	noStaging(t, source)
}
