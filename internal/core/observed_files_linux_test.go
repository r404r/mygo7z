//go:build linux && arm64

package core

import (
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestNativeT4StructuredFiles(t *testing.T) {
	runner := openNative(t)
	service, dir := openTestService(t, runner, Limits{})
	source := filepath.Join(dir, "选中的目录")
	nested := filepath.Join(source, "目录")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	const name = "目录/你好 🌱 = 资料.txt"
	file, err := os.Create(filepath.Join(source, name))
	if err != nil {
		t.Fatal(err)
	}
	generator := rand.NewChaCha8([32]byte{26, 6, 4})
	if _, err := io.Copy(file, io.LimitReader(generator, 16<<20)); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	level := 7
	request := Request{
		Operation: Compress, Archive: filepath.Join(dir, "unicode.7z"), SourceDir: source,
		Inputs: []string{name}, Level: &level,
	}
	task := submit(t, service, request)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(15 * time.Second)
	var named Snapshot
	for named.CurrentFile == "" {
		select {
		case <-task.Done():
			t.Fatal("no Unicode file observed on the running task")
		case <-deadline:
			task.Cancel()
			t.Fatal("timed out waiting for a named progress frame")
		case <-tick.C:
			named = task.Snapshot()
		}
	}
	if named.CurrentFile != name || named.State != Running || named.Percent < 0 {
		t.Fatalf("native progress = %#v", named)
	}
	if out := wait(t, task); out.State != Succeeded || !out.Published || task.Snapshot().CurrentFile != "" {
		t.Fatal("named progress should be cleared at a successful terminal snapshot")
	}
	t.Logf("real 7-Zip 26.06 exposed %d%% and exact Unicode current file %q", named.Percent, name)

	const missingName = "没有 🧾.txt "
	const deniedName = "无权限 🔒.txt"
	denied := filepath.Join(source, deniedName)
	writeFile(t, denied, "ordinary input")
	if err := os.Chmod(denied, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(denied, 0o600) })
	request.Archive = filepath.Join(dir, "warning.7z")
	request.Inputs = []string{missingName, missingName}
	expected := []string{missingName}
	if os.Geteuid() != 0 {
		request.Inputs = append(request.Inputs, deniedName)
		expected = append(expected, deniedName)
	}
	out := wait(t, submit(t, service, request))
	if out.State != Warning || out.Published || !out.UnprocessedFilesComplete ||
		!slices.Equal(out.UnprocessedFiles, expected) || out.Diagnostics[0].ExitCode != 1 {
		t.Fatalf("native exit 1 outcome = %#v", out)
	}
	missing(t, request.Archive)
	t.Logf("real exit 1 reported a complete deduplicated list %q and no published archive", out.UnprocessedFiles)
}
