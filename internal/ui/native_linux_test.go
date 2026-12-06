//go:build linux && arm64

package ui

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r404r/mygo7z/internal/core"
	"github.com/r404r/mygo7z/internal/engine"
)

type markedRunner struct {
	*engine.Runner
	exited chan time.Time
}

func (m markedRunner) Add(ctx context.Context, archive string, options engine.AddOptions, progress engine.ProgressFunc) (engine.Result, error) {
	result, err := m.Runner.Add(ctx, archive, options, progress)
	select {
	case m.exited <- time.Now():
	default:
	}
	return result, err
}

func openNativeDesk(t *testing.T, runner core.Engine) (*Desktop, string) {
	t.Helper()
	if runner == nil {
		bundle := os.Getenv("MYGO7Z_TEST_BUNDLE")
		if bundle == "" {
			t.Skip("set MYGO7Z_TEST_BUNDLE to run the pinned Linux engine")
		}
		native, err := engine.OpenBundle(t.Context(), bundle)
		if err != nil {
			t.Fatal(err)
		}
		runner = native
	}
	return openDesk(t, runner, core.Limits{})
}

func TestNativeDesktopRoundTrip(t *testing.T) {
	desk, dir := openNativeDesk(t, nil)
	source := filepath.Join(dir, "source")
	folder := filepath.Join(source, "空 目录")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "确认 文件😀.txt"
	body := "archive round trip\n"
	writeFixture(t, filepath.Join(source, name), body)
	archive := filepath.Join(dir, "归档.7z")
	secret := "sample-only-password"
	if desk.Create(CreateSpec{
		Sources: []string{filepath.Join(source, name), folder},
		Archive: archive, Format: core.SevenZip, Level: 5,
		Password: secret, EncryptHeaders: true,
	}) != actionSubmitted {
		t.Fatal("create was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && len(m.Rows) > 0 })
	noLeak(t, model, secret)
	var found bool
	for _, row := range model.Rows {
		if strings.Contains(row.Name, "确认") && strings.Contains(row.Name, "😀") && row.Size != "—" && row.Modified != "—" {
			found = true
		}
	}
	if !found || !strings.Contains(model.Status, "List succeeded") {
		t.Fatalf("list rows %+v status %q", model.Rows, model.Status)
	}
	sum := sha256.Sum256([]byte(body))
	if desk.Test(archive, secret, 0) != actionSubmitted {
		t.Fatal("test was not submitted")
	}
	model = waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "intact") })
	noLeak(t, model, secret)

	dest := filepath.Join(dir, "解压")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if desk.Extract(ExtractSpec{Archive: archive, Destination: dest, Password: secret}) != actionSubmitted {
		t.Fatal("extract was not submitted")
	}
	model = waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "Extract succeeded") })
	noLeak(t, model, secret)
	got, err := os.ReadFile(filepath.Join(dest, name))
	if err != nil || sha256.Sum256(got) != sum {
		t.Fatalf("extracted bytes: %v %q", err, got)
	}
	info, err := os.Stat(folderPath(dest))
	if err != nil || !info.IsDir() {
		t.Fatal("empty directory was not published")
	}

	kept := filepath.Join(dir, "kept")
	writeFixture(t, filepath.Join(kept, name), "old bytes")
	if desk.Extract(ExtractSpec{Archive: archive, Destination: kept, Password: secret, Overwrite: core.SkipExisting}) != actionSubmitted {
		t.Fatal("skip extract was not submitted")
	}
	model = waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "Extract succeeded") })
	if readFixture(t, filepath.Join(kept, name)) != "old bytes" {
		t.Fatal("default keep replaced an existing file")
	}
	noLeak(t, model, secret)

	if desk.Test(archive, "sample-wrong-password", 0) != actionSubmitted {
		t.Fatal("wrong password test was not submitted")
	}
	model = waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "password was not accepted") })
	if model.ClearPassword || strings.Contains(strings.ToLower(model.Status), "succeeded") {
		t.Fatalf("wrong password: %+v", model)
	}
	noLeak(t, model, secret, "sample-wrong-password", "-p")

	missing := filepath.Join(source, "missing-input.txt")
	warningArchive := filepath.Join(dir, "warning.7z")
	if desk.Create(CreateSpec{
		Sources: []string{filepath.Join(source, name), missing},
		Archive: warningArchive, Format: core.SevenZip, Level: 5, Password: secret,
	}) != actionSubmitted {
		t.Fatal("warning create was not submitted")
	}
	model = waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "warnings") })
	listed := false
	for _, line := range model.Lines {
		if strings.Contains(line, "missing-input.txt") {
			listed = true
		}
	}
	incomplete := strings.Contains(model.Status, "not fully reported")
	if !strings.Contains(model.Status, "Nothing was published") || strings.Contains(strings.ToLower(model.Status), "succeeded") || (!listed && !incomplete) {
		t.Fatalf("warning status %q lines %v", model.Status, model.Lines)
	}
	t.Logf("native warning published=false listed=%v incomplete=%v status=%q lines=%v", listed, incomplete, model.Status, model.Lines)
	if _, err := os.Lstat(warningArchive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("warning archive was published")
	}
	noLeak(t, model, secret)
	noWork(t, dir)
}

func folderPath(dest string) string {
	return filepath.Join(dest, "空 目录")
}

func TestNativeDesktopCancelGiB(t *testing.T) {
	if os.Getenv("MYGO7Z_TEST_CANCEL_GIB") != "1" {
		t.Skip("set MYGO7Z_TEST_CANCEL_GIB=1 for the large native cancellation test")
	}
	bundle := os.Getenv("MYGO7Z_TEST_BUNDLE")
	if bundle == "" {
		t.Skip("set MYGO7Z_TEST_BUNDLE to run the pinned Linux engine")
	}
	native, err := engine.OpenBundle(t.Context(), bundle)
	if err != nil {
		t.Fatal(err)
	}
	marker := markedRunner{Runner: native, exited: make(chan time.Time, 1)}
	desk, dir := openNativeDesk(t, marker)
	input := filepath.Join(dir, "ordinary-1gib.bin")
	file, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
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
	neighbor := filepath.Join(dir, "existing.7z")
	writeFixture(t, neighbor, "keep this existing output")
	archive := filepath.Join(dir, "cancel.7z")
	if desk.Create(CreateSpec{
		Sources: []string{input}, Archive: archive, Format: core.SevenZip, Level: 9,
	}) != actionSubmitted {
		t.Fatal("large compress was not submitted")
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		matches, _ := filepath.Glob(filepath.Join(dir, ".mygo7z-work-*", "archive.partial"))
		model := desk.View()
		if len(matches) > 0 && model.Percent >= 0 {
			break
		}
		if !model.Busy {
			t.Fatal(model.Status)
		}
		if time.Now().After(deadline) {
			desk.Cancel()
			t.Fatal("native compression did not report progress with an active partial archive")
		}
		time.Sleep(time.Millisecond)
	}
	started := time.Now()
	desk.Cancel()
	model := waitView(t, desk, func(m Model) bool {
		return !m.Busy && m.CanAct && strings.Contains(m.Status, "canceled") && strings.Contains(m.Status, "Cleanup is complete")
	})
	uiReady := time.Since(started)
	var engineStopped time.Duration
	select {
	case at := <-marker.exited:
		engineStopped = at.Sub(started)
	case <-time.After(time.Second):
		t.Fatal("native runner did not return")
	}
	if uiReady > time.Second || engineStopped > time.Second {
		t.Fatalf("cancel to engine %s, cancel to usable window %s, status %q", engineStopped, uiReady, model.Status)
	}
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) || readFixture(t, neighbor) != "keep this existing output" {
		t.Fatal("cancellation changed output files")
	}
	noWork(t, dir)
	if desk.Test(neighbor, "", 0) != actionSubmitted {
		t.Fatal("follow-up test was not submitted")
	}
	model = waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "failed") })
	if strings.Contains(strings.ToLower(model.Status), "succeeded") {
		t.Fatal(model.Status)
	}
	t.Logf("logical input 1 GiB; cancel to native runner return %s; cancel to cleanup and usable window %s", engineStopped, uiReady)
}
