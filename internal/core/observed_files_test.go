package core

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/r404r/mygo7z/internal/engine"
)

type fileProgressFixture struct {
	fakeEngine
	progress chan engine.ProgressUpdateFunc
	release  chan struct{}
}

func (f fileProgressFixture) Add(ctx context.Context, _ string, opts engine.AddOptions, legacy engine.ProgressFunc) (engine.Result, error) {
	legacy(10)
	f.progress <- opts.OnProgress
	select {
	case <-ctx.Done():
		return engine.Result{}, ctx.Err()
	case <-f.release:
		return engine.Result{
			ExitCode: 1, Status: engine.StatusWarning,
			UnprocessedFiles:         []string{"遗漏 🧾.txt", "sample-password.txt"},
			UnprocessedFilesComplete: true,
		}, &engine.ExitError{Code: 1, Status: engine.StatusWarning}
	}
}

func TestTaskStructuredProgressAndWarning(t *testing.T) {
	runner := fileProgressFixture{progress: make(chan engine.ProgressUpdateFunc, 1), release: make(chan struct{})}
	s, dir := openTestService(t, runner, Limits{})
	task := submit(t, s, Request{
		Operation: Compress, Archive: filepath.Join(dir, "pending.7z"),
		SourceDir: dir, Inputs: []string{"ordinary.txt"}, Password: NewPassword("sample-password"),
	})
	var update engine.ProgressUpdateFunc
	select {
	case update = <-runner.progress:
	case <-time.After(5 * time.Second):
		t.Fatal("engine did not start")
	}
	if update == nil || task.Snapshot().Percent != 10 {
		t.Fatal("legacy progress or structured callback missing")
	}
	for _, test := range []struct {
		progress engine.ProgressUpdate
		want     string
	}{
		{engine.ProgressUpdate{Percent: 22, CurrentFile: "正在处理 🌱.txt"}, "正在处理 🌱.txt"},
		{engine.ProgressUpdate{Percent: 25}, ""},
		{engine.ProgressUpdate{Percent: 47, CurrentFile: "sample-password.txt"}, ""},
		{engine.ProgressUpdate{Percent: 67, CurrentFile: "另一个文件.txt"}, "另一个文件.txt"},
	} {
		update(test.progress)
		view := task.Snapshot()
		if view.CurrentFile != test.want || view.Percent != test.progress.Percent {
			t.Fatal("unexpected structured snapshot")
		}
	}
	close(runner.release)
	out := wait(t, task)
	if out.State != Warning || out.Published || out.UnprocessedFilesComplete ||
		!slices.Equal(out.UnprocessedFiles, []string{"遗漏 🧾.txt"}) {
		t.Fatal("warning paths, redaction or publication state changed")
	}
	out.UnprocessedFiles[0] = "consumer edit"
	if again := wait(t, task); again.UnprocessedFiles[0] != "遗漏 🧾.txt" {
		t.Fatal("a waiting caller could mutate the task")
	}
	update(engine.ProgressUpdate{Percent: 73, CurrentFile: "late progress.txt"})
	if view := task.Snapshot(); view.CurrentFile != "" || view.Percent != 67 || view.State != Warning {
		t.Fatal("late callback changed the final snapshot")
	}
	missing(t, filepath.Join(dir, "pending.7z"))
}

func TestTaskAbortedWarningHasNoFileList(t *testing.T) {
	task := newTask(t.Context(), Compress)
	task.start()
	observe := task.fileProgress(Password{})
	observe(engine.ProgressUpdate{Percent: 11, CurrentFile: "printed.txt"})
	if !task.Cancel() || task.Snapshot().CurrentFile != "" {
		t.Fatal("cancel must clear current file")
	}
	observe(engine.ProgressUpdate{Percent: 12, CurrentFile: "late.txt"})
	if task.Snapshot().CurrentFile != "" {
		t.Fatal("a canceled task exposed a later filename")
	}
	task.mu.Lock()
	out := task.result(Warning)
	out.UnprocessedFiles, out.UnprocessedFilesComplete = []string{"warning.txt"}, true
	task.finishLocked(out)
	task.mu.Unlock()
	out = wait(t, task)
	if out.State != Canceled || out.UnprocessedFilesComplete || len(out.UnprocessedFiles) != 0 {
		t.Fatal("canceled task kept warning files")
	}
}
