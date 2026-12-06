package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r404r/mygo7z/internal/core"
	"github.com/r404r/mygo7z/internal/engine"
)

type fakeEngine struct {
	list    func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error)
	add     func(context.Context, string, engine.AddOptions, engine.ProgressFunc) (engine.Result, error)
	extract func(context.Context, string, engine.ExtractOptions, engine.ProgressFunc) (engine.Result, error)
	test    func(context.Context, string, engine.Password, engine.ProgressFunc) (engine.Result, error)
	verify  func(context.Context, string, engine.Password, []engine.Selection) (engine.Result, error)
}

func (f fakeEngine) List(ctx context.Context, name string, password engine.Password) ([]engine.Entry, engine.Result, error) {
	if f.list != nil {
		return f.list(ctx, name, password)
	}
	return nil, okResult(), nil
}

func (f fakeEngine) Add(ctx context.Context, archive string, options engine.AddOptions, progress engine.ProgressFunc) (engine.Result, error) {
	if f.add != nil {
		return f.add(ctx, archive, options, progress)
	}
	return okResult(), os.WriteFile(archive, []byte("archive"), 0o600)
}

func (f fakeEngine) Extract(ctx context.Context, archive string, options engine.ExtractOptions, progress engine.ProgressFunc) (engine.Result, error) {
	if f.extract != nil {
		return f.extract(ctx, archive, options, progress)
	}
	return okResult(), nil
}

func (f fakeEngine) Test(ctx context.Context, archive string, password engine.Password, progress engine.ProgressFunc) (engine.Result, error) {
	if f.test != nil {
		return f.test(ctx, archive, password, progress)
	}
	return okResult(), nil
}

func (f fakeEngine) VerifySelection(ctx context.Context, archive string, password engine.Password, selection []engine.Selection) (engine.Result, error) {
	if f.verify != nil {
		return f.verify(ctx, archive, password, selection)
	}
	return okResult(), nil
}

func okResult() engine.Result {
	return engine.Result{Status: engine.StatusSuccess, ExitCode: 0}
}

func fileEntry(name string, size uint64) engine.Entry {
	n := size
	packed := size / 2
	return engine.Entry{
		Path: name, Size: &n, PackedSize: &packed,
		Properties: map[string]string{"Folder": "-", "Modified": "2024-05-06 07:08:09"},
	}
}

func openDesk(t *testing.T, runner core.Engine, limits core.Limits) (*Desktop, string) {
	t.Helper()
	dir := t.TempDir()
	service, recovery, err := core.NewService(runner, filepath.Join(dir, "state"), limits)
	if err != nil {
		t.Fatal(err)
	}
	desk := NewDesktop(service, recovery, nil)
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for desk.View().Busy && time.Now().Before(deadline) {
			desk.Cancel()
			time.Sleep(20 * time.Millisecond)
		}
		if err := desk.Shutdown(); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	return desk, dir
}

func waitView(t *testing.T, desk *Desktop, ready func(Model) bool) Model {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last Model
	for time.Now().Before(deadline) {
		last = desk.View()
		if ready(last) {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out: status=%q busy=%v prompt=%v rows=%d canAct=%v", last.Status, last.Busy, last.Prompt, len(last.Rows), last.CanAct)
	return last
}

func noLeak(t *testing.T, model Model, banned ...string) {
	t.Helper()
	blob := model.Status + "\n" + strings.Join(model.Lines, "\n") + "\n" + strings.Join(model.Recovery, "\n")
	for _, item := range banned {
		if item != "" && strings.Contains(blob, item) {
			t.Fatalf("status leaked %q in %q", item, blob)
		}
	}
}

func noWork(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".mygo7z-work-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("staging remains: %v (%v)", matches, err)
	}
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestDesktopListsNamesSizesAndTime(t *testing.T) {
	secret := "list-secret"
	desk, dir := openDesk(t, fakeEngine{list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
		return []engine.Entry{
			fileEntry("文档 文件.txt", 1234),
			fileEntry("my file.txt", 8),
			fileEntry("📦.txt", 2),
		}, okResult(), nil
	}}, core.Limits{})
	archive := filepath.Join(dir, "归档 📦.7z")
	if desk.List(archive, secret, 0) != actionSubmitted {
		t.Fatal("list was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && len(m.Rows) == 3 })
	if !model.ClearPassword || !model.CanExtract || !model.CanAct || model.CanCancel {
		t.Fatalf("idle list: %+v", model)
	}
	if model.Rows[0].Name != "文档 文件.txt" || model.Rows[0].Size != "1,234" || model.Rows[0].Modified != "2024-05-06 07:08:09" {
		t.Fatalf("first row: %+v", model.Rows[0])
	}
	if model.Rows[2].Name != "📦.txt" || !strings.Contains(model.Status, "List succeeded") {
		t.Fatalf("status %q row %+v", model.Status, model.Rows[2])
	}
	noLeak(t, model, secret, "7-Zip", "-slt")
}

func TestDesktopCreatePublishesThenLists(t *testing.T) {
	desk, dir := openDesk(t, fakeEngine{
		add: func(_ context.Context, archive string, _ engine.AddOptions, progress engine.ProgressFunc) (engine.Result, error) {
			progress(40)
			return okResult(), os.WriteFile(archive, []byte("new-archive"), 0o600)
		},
		list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
			return []engine.Entry{fileEntry("笔记.txt", 4)}, okResult(), nil
		},
	}, core.Limits{})
	source := filepath.Join(dir, "笔记.txt")
	archive := filepath.Join(dir, "out.7z")
	writeFixture(t, source, "note")
	if desk.Create(CreateSpec{
		Sources: []string{source}, Archive: archive, Format: core.SevenZip, Level: 5, Password: "hidden-pass",
	}) != actionSubmitted {
		t.Fatal("create was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && len(m.Rows) == 1 })
	if readFixture(t, archive) != "new-archive" || model.Rows[0].Name != "笔记.txt" || !model.ClearPassword {
		t.Fatalf("published %q status %q clear %v", readFixture(t, archive), model.Status, model.ClearPassword)
	}
	noLeak(t, model, "hidden-pass")
	noWork(t, dir)
}

func TestDesktopReplaceArchiveWaitsForAccept(t *testing.T) {
	var added atomic.Int32
	desk, dir := openDesk(t, fakeEngine{add: func(_ context.Context, archive string, _ engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
		added.Add(1)
		return okResult(), os.WriteFile(archive, []byte("new"), 0o600)
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	archive := filepath.Join(dir, "out.7z")
	writeFixture(t, source, "one")
	writeFixture(t, archive, "old")
	spec := CreateSpec{Sources: []string{source}, Archive: archive, Format: core.SevenZip, Level: 5, Replace: true}
	if desk.Create(spec) != actionPrompt || added.Load() != 0 {
		t.Fatal("replace started before confirmation")
	}
	if desk.View().PromptConfirm != "Replace" {
		t.Fatal(desk.View().PromptConfirm)
	}
	desk.DismissPrompt()
	if added.Load() != 0 || readFixture(t, archive) != "old" || desk.View().Status != "Nothing was changed." {
		t.Fatal("dismiss changed the archive")
	}
	if desk.Create(spec) != actionPrompt || desk.AcceptPrompt() != actionSubmitted {
		t.Fatal("accepted replace was not submitted")
	}
	waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "succeeded") })
	if added.Load() != 1 || readFixture(t, archive) != "new" {
		t.Fatalf("added %d body %q", added.Load(), readFixture(t, archive))
	}
}

func TestDesktopSkipKeepsExistingFile(t *testing.T) {
	var extracted atomic.Int32
	desk, dir := openDesk(t, fakeEngine{
		list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
			return []engine.Entry{fileEntry("a.txt", 3)}, okResult(), nil
		},
		extract: func(_ context.Context, _ string, options engine.ExtractOptions, _ engine.ProgressFunc) (engine.Result, error) {
			extracted.Add(1)
			return okResult(), os.WriteFile(filepath.Join(options.Destination, "a.txt"), []byte("new"), 0o600)
		},
	}, core.Limits{})
	archive := filepath.Join(dir, "in.7z")
	dest := filepath.Join(dir, "dest")
	writeFixture(t, archive, "fixture")
	writeFixture(t, filepath.Join(dest, "a.txt"), "old")
	result := desk.Extract(ExtractSpec{Archive: archive, Destination: dest, Overwrite: core.SkipExisting})
	if result != actionSubmitted || desk.View().Prompt != promptNone {
		t.Fatal("keeping existing files asked for confirmation")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "Extract succeeded") })
	if extracted.Load() != 1 || readFixture(t, filepath.Join(dest, "a.txt")) != "old" || !model.ClearPassword {
		t.Fatalf("skip failed: calls %d body %q status %q", extracted.Load(), readFixture(t, filepath.Join(dest, "a.txt")), model.Status)
	}
	noWork(t, dir)
}

func TestDesktopReplaceExtractWaitsForAccept(t *testing.T) {
	var extracted atomic.Int32
	desk, dir := openDesk(t, fakeEngine{
		list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
			return []engine.Entry{fileEntry("a.txt", 3)}, okResult(), nil
		},
		extract: func(_ context.Context, _ string, options engine.ExtractOptions, _ engine.ProgressFunc) (engine.Result, error) {
			extracted.Add(1)
			return okResult(), os.WriteFile(filepath.Join(options.Destination, "a.txt"), []byte("new"), 0o600)
		},
	}, core.Limits{})
	archive := filepath.Join(dir, "in.7z")
	dest := filepath.Join(dir, "dest")
	writeFixture(t, archive, "fixture")
	writeFixture(t, filepath.Join(dest, "a.txt"), "old")
	spec := ExtractSpec{Archive: archive, Destination: dest, Overwrite: core.Replace}
	if desk.Extract(spec) != actionPrompt || extracted.Load() != 0 {
		t.Fatal("replace extract started before confirmation")
	}
	if desk.AcceptPrompt() != actionSubmitted {
		t.Fatal("accept did not submit")
	}
	waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "Extract succeeded") })
	if extracted.Load() != 1 || readFixture(t, filepath.Join(dest, "a.txt")) != "new" {
		t.Fatalf("replace result calls %d body %q", extracted.Load(), readFixture(t, filepath.Join(dest, "a.txt")))
	}
}

func TestDesktopBudgetConfirmationResubmits(t *testing.T) {
	var extracted atomic.Int32
	desk, dir := openDesk(t, fakeEngine{
		list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
			return []engine.Entry{fileEntry("a.txt", 3)}, okResult(), nil
		},
		extract: func(_ context.Context, _ string, options engine.ExtractOptions, _ engine.ProgressFunc) (engine.Result, error) {
			extracted.Add(1)
			return okResult(), os.WriteFile(filepath.Join(options.Destination, "a.txt"), []byte("new"), 0o600)
		},
	}, core.Limits{SoftBytes: 2, HardBytes: 100})
	archive := filepath.Join(dir, "in.7z")
	dest := filepath.Join(dir, "dest")
	writeFixture(t, archive, "fixture")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if desk.Extract(ExtractSpec{Archive: archive, Destination: dest}) != actionSubmitted {
		t.Fatal("first extract was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool { return m.Prompt == promptBudget && !m.Busy })
	if extracted.Load() != 0 || model.PromptConfirm != "Continue" {
		t.Fatalf("budget prompt calls %d confirm %q", extracted.Load(), model.PromptConfirm)
	}
	if desk.AcceptPrompt() != actionSubmitted {
		t.Fatal("budget confirmation was not submitted")
	}
	waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "Extract succeeded") })
	if extracted.Load() != 1 || readFixture(t, filepath.Join(dest, "a.txt")) != "new" {
		t.Fatal("confirmed extract did not publish")
	}
}

func TestDesktopInsufficientSpacePublishesNothing(t *testing.T) {
	var extracted atomic.Int32
	dir := t.TempDir()
	free, err := engine.AvailableBytes(dir)
	if err != nil || free == ^uint64(0) {
		t.Skip("available space cannot be expressed as a listing size")
	}
	service, _, err := core.NewService(fakeEngine{
		list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
			return []engine.Entry{fileEntry("a.txt", free+1)}, okResult(), nil
		},
		extract: func(context.Context, string, engine.ExtractOptions, engine.ProgressFunc) (engine.Result, error) {
			extracted.Add(1)
			return okResult(), nil
		},
	}, filepath.Join(dir, "state"), core.Limits{HardBytes: free + 1, SoftBytes: free + 1})
	if err != nil {
		t.Fatal(err)
	}
	desk := NewDesktop(service, core.Recovery{}, nil)
	t.Cleanup(func() {
		if err := desk.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	archive := filepath.Join(dir, "in.7z")
	dest := filepath.Join(dir, "dest")
	writeFixture(t, archive, "fixture")
	writeFixture(t, filepath.Join(dest, "a.txt"), "old")
	if desk.Extract(ExtractSpec{Archive: archive, Destination: dest}) != actionSubmitted {
		t.Fatal("extract was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "not enough free space") })
	if extracted.Load() != 0 || readFixture(t, filepath.Join(dest, "a.txt")) != "old" || strings.Contains(model.Status, "succeeded") {
		t.Fatalf("space failure published: calls %d status %q", extracted.Load(), model.Status)
	}
	noWork(t, dir)
}

func TestDesktopPasswordFailureStaysRedacted(t *testing.T) {
	secret := "desktop-secret-password"
	desk, dir := openDesk(t, fakeEngine{list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
		return nil, engine.Result{
			Status: engine.StatusFatal, ExitCode: 2, Failure: engine.FailurePassword,
			Diagnostics: "Wrong password? " + secret + " -slt",
		}, errors.New("engine failure")
	}}, core.Limits{})
	archive := filepath.Join(dir, "secret.7z")
	if desk.List(archive, secret, time.Second) != actionSubmitted {
		t.Fatal("list was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "password was not accepted") })
	if model.ClearPassword || model.CanCancel || strings.Contains(model.Status, "succeeded") {
		t.Fatalf("password result: %+v", model)
	}
	noLeak(t, model, secret, "-slt", "Wrong password", "7-Zip")
}

func TestDesktopShowsCurrentFileThenClearsIt(t *testing.T) {
	secret := "desktop-secret-password"
	seen := make(chan struct{})
	release := make(chan struct{})
	desk, dir := openDesk(t, fakeEngine{add: func(ctx context.Context, archive string, options engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
		if options.OnProgress == nil {
			t.Error("compress did not request file progress")
			return engine.Result{}, errors.New("missing progress")
		}
		options.OnProgress(engine.ProgressUpdate{Percent: 40, CurrentFile: "文档 🌱.txt"})
		select {
		case <-seen:
		case <-ctx.Done():
			return engine.Result{}, ctx.Err()
		}
		options.OnProgress(engine.ProgressUpdate{Percent: 41, CurrentFile: secret})
		select {
		case <-release:
		case <-ctx.Done():
			return engine.Result{}, ctx.Err()
		}
		return okResult(), os.WriteFile(archive, []byte("archive"), 0o600)
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	writeFixture(t, source, "one")
	if desk.Create(CreateSpec{
		Sources: []string{source}, Archive: filepath.Join(dir, "out.7z"),
		Format: core.SevenZip, Level: 5, Password: secret,
	}) != actionSubmitted {
		t.Fatal("named compress was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool {
		return strings.Contains(m.Status, "文档 🌱.txt") && strings.Contains(m.Status, "40%")
	})
	noLeak(t, model, secret, "7-Zip")
	close(seen)
	model = waitView(t, desk, func(m Model) bool {
		return strings.Contains(m.Status, "41%") && !strings.Contains(m.Status, "文档")
	})
	noLeak(t, model, secret)
	close(release)
	model = waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "succeeded") })
	if strings.Contains(model.Status, "文档") || !model.ClearPassword {
		t.Fatalf("terminal status kept the file or password: %+v", model)
	}
	noLeak(t, model, secret)
}

func TestDesktopPartialWarningListsKnownFiles(t *testing.T) {
	secret := "warning-secret"
	desk, dir := openDesk(t, fakeEngine{add: func(_ context.Context, archive string, _ engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
		if err := os.WriteFile(archive, []byte("partial"), 0o600); err != nil {
			return engine.Result{}, err
		}
		return engine.Result{
			Status: engine.StatusWarning, ExitCode: 1, Diagnostics: secret + " -mx=9",
			UnprocessedFiles:         []string{"遗漏 🧾.txt", secret, "other.txt"},
			UnprocessedFilesComplete: true,
		}, &engine.ExitError{Code: 1, Status: engine.StatusWarning}
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	archive := filepath.Join(dir, "out.7z")
	writeFixture(t, source, "one")
	writeFixture(t, archive, "old")
	spec := CreateSpec{Sources: []string{source}, Archive: archive, Format: core.SevenZip, Level: 5, Replace: true, Password: secret}
	if desk.Create(spec) != actionPrompt || desk.AcceptPrompt() != actionSubmitted {
		t.Fatal("partial warning was not confirmed")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "warnings") })
	joined := strings.Join(model.Lines, "\n")
	if !strings.Contains(model.Status, "Nothing was published") || !strings.Contains(model.Status, "not fully reported") ||
		!strings.Contains(joined, "遗漏 🧾.txt") || !strings.Contains(joined, "other.txt") || strings.Contains(strings.ToLower(model.Status), "succeeded") {
		t.Fatalf("partial warning: %q lines %v", model.Status, model.Lines)
	}
	if readFixture(t, archive) != "old" {
		t.Fatal("partial warning replaced the archive")
	}
	noLeak(t, model, secret, "-mx")
	noWork(t, dir)

	complete, completeDir := openDesk(t, fakeEngine{add: func(_ context.Context, archive string, _ engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
		if err := os.WriteFile(archive, []byte("partial"), 0o600); err != nil {
			return engine.Result{}, err
		}
		return engine.Result{
			Status: engine.StatusWarning, ExitCode: 1,
			UnprocessedFiles:         []string{"missing-a.txt", "missing-b.txt"},
			UnprocessedFilesComplete: true,
		}, &engine.ExitError{Code: 1, Status: engine.StatusWarning}
	}}, core.Limits{})
	source = filepath.Join(completeDir, "one.txt")
	archive = filepath.Join(completeDir, "out.7z")
	writeFixture(t, source, "one")
	writeFixture(t, archive, "old")
	if complete.Create(CreateSpec{Sources: []string{source}, Archive: archive, Format: core.SevenZip, Level: 5, Replace: true}) != actionPrompt || complete.AcceptPrompt() != actionSubmitted {
		t.Fatal("complete warning was not confirmed")
	}
	model = waitView(t, complete, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "2 files were not processed") })
	joined = strings.Join(model.Lines, "\n")
	if strings.Contains(model.Status, "not fully reported") || !strings.Contains(model.Status, "Nothing was published") ||
		!strings.Contains(joined, "missing-a.txt") || !strings.Contains(joined, "missing-b.txt") {
		t.Fatalf("complete warning: %q lines %v", model.Status, model.Lines)
	}
	if readFixture(t, archive) != "old" {
		t.Fatal("complete warning replaced the archive")
	}
	noWork(t, completeDir)
}

func TestDesktopWarningDoesNotClaimSuccess(t *testing.T) {
	secret := "warning-secret"
	desk, dir := openDesk(t, fakeEngine{add: func(_ context.Context, archive string, _ engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
		if err := os.WriteFile(archive, []byte("partial"), 0o600); err != nil {
			return engine.Result{}, err
		}
		return engine.Result{
			Status: engine.StatusWarning, ExitCode: 1, Diagnostics: secret + " -mx=9",
		}, &engine.ExitError{Code: 1, Status: engine.StatusWarning}
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	archive := filepath.Join(dir, "out.7z")
	writeFixture(t, source, "one")
	writeFixture(t, archive, "old")
	spec := CreateSpec{Sources: []string{source}, Archive: archive, Format: core.SevenZip, Level: 5, Replace: true, Password: secret}
	if desk.Create(spec) != actionPrompt || desk.AcceptPrompt() != actionSubmitted {
		t.Fatal("warning compress was not confirmed")
	}
	model := waitView(t, desk, func(m Model) bool {
		return !m.Busy && strings.Contains(m.Status, "warnings")
	})
	if !strings.Contains(model.Status, "Nothing was published") || !strings.Contains(model.Status, "not fully reported") {
		t.Fatal(model.Status)
	}
	if strings.Contains(strings.ToLower(model.Status), "succeeded") || readFixture(t, archive) != "old" {
		t.Fatalf("warning published: %q body %q", model.Status, readFixture(t, archive))
	}
	noLeak(t, model, secret, "-mx")
	noWork(t, dir)
}

func TestDesktopCancelWaitsUntilIdle(t *testing.T) {
	started := make(chan struct{})
	desk, dir := openDesk(t, fakeEngine{add: func(ctx context.Context, archive string, _ engine.AddOptions, progress engine.ProgressFunc) (engine.Result, error) {
		progress(15)
		close(started)
		<-ctx.Done()
		return engine.Result{}, ctx.Err()
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	archive := filepath.Join(dir, "out.7z")
	neighbor := filepath.Join(dir, "keep.txt")
	writeFixture(t, source, "one")
	writeFixture(t, neighbor, "keep")
	if desk.Create(CreateSpec{Sources: []string{source}, Archive: archive, Format: core.SevenZip, Level: 5}) != actionSubmitted {
		t.Fatal("compress was not submitted")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("compress did not start")
	}
	waitView(t, desk, func(m Model) bool { return m.CanCancel && strings.Contains(m.Status, "15%") })
	desk.Cancel()
	model := waitView(t, desk, func(m Model) bool {
		return !m.Busy && strings.Contains(m.Status, "canceled") && strings.Contains(m.Status, "Cleanup is complete")
	})
	if !model.CanAct || model.CanCancel || !model.ClearPassword {
		t.Fatalf("after cancel: %+v", model)
	}
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) || readFixture(t, neighbor) != "keep" {
		t.Fatal("cancel changed output files")
	}
	noWork(t, dir)
}

func TestDesktopCloseWaitsForCleanup(t *testing.T) {
	started := make(chan struct{})
	desk, dir := openDesk(t, fakeEngine{add: func(ctx context.Context, _ string, _ engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
		close(started)
		<-ctx.Done()
		return engine.Result{}, ctx.Err()
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	writeFixture(t, source, "one")
	if desk.Create(CreateSpec{
		Sources: []string{source}, Archive: filepath.Join(dir, "out.7z"), Format: core.SevenZip, Level: 5,
	}) != actionSubmitted {
		t.Fatal("compress was not submitted")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("compress did not start")
	}
	if desk.RequestClose() {
		t.Fatal("window closed while the task was running")
	}
	if !strings.Contains(desk.View().Status, "Canceling") || desk.View().ShouldClose {
		t.Fatal(desk.View().Status)
	}
	model := waitView(t, desk, func(m Model) bool { return m.ShouldClose && !m.Busy })
	if !strings.Contains(model.Status, "canceled") {
		t.Fatal(model.Status)
	}
	noWork(t, dir)
}

func TestDesktopTimeoutReachesTerminalStatus(t *testing.T) {
	desk, dir := openDesk(t, fakeEngine{add: func(ctx context.Context, archive string, _ engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
		if err := os.WriteFile(archive, []byte("partial"), 0o600); err != nil {
			return engine.Result{}, err
		}
		<-ctx.Done()
		return engine.Result{Status: engine.StatusTimedOut, ExitCode: -1}, ctx.Err()
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	archive := filepath.Join(dir, "out.7z")
	writeFixture(t, source, "one")
	if desk.Create(CreateSpec{
		Sources: []string{source}, Archive: archive, Format: core.SevenZip, Level: 5, Timeout: 150 * time.Millisecond,
	}) != actionSubmitted {
		t.Fatal("compress was not submitted")
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && strings.Contains(m.Status, "timed out") })
	if !strings.Contains(model.Status, "Cleanup is complete") || !model.CanAct {
		t.Fatal(model.Status)
	}
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("timed out archive was published")
	}
	noWork(t, dir)
}

func TestDesktopRejectsIncompleteRequests(t *testing.T) {
	var calls atomic.Int32
	desk, dir := openDesk(t, fakeEngine{add: func(context.Context, string, engine.AddOptions, engine.ProgressFunc) (engine.Result, error) {
		calls.Add(1)
		return okResult(), nil
	}}, core.Limits{})
	source := filepath.Join(dir, "one.txt")
	writeFixture(t, source, "one")
	if desk.List("", "", 0) != actionRejected || desk.View().Status != "Choose an archive." {
		t.Fatal("empty archive was accepted")
	}
	if desk.List(filepath.Join(dir, "a.7z"), "bad\nsecret", 0) != actionRejected {
		t.Fatal("multiline password was accepted")
	}
	if strings.Contains(desk.View().Status, "bad") || strings.Contains(desk.View().Status, "secret") {
		t.Fatal(desk.View().Status)
	}
	if desk.Create(CreateSpec{Sources: []string{source}, Archive: filepath.Join(dir, "a.7z"), Level: 2}) != actionRejected {
		t.Fatal("invalid level was accepted")
	}
	if desk.Create(CreateSpec{
		Sources: []string{source}, Archive: filepath.Join(dir, "a.zip"), Format: core.ZIP, Level: 5, EncryptHeaders: true, Password: "pw",
	}) != actionRejected {
		t.Fatal("zip header encryption was accepted")
	}
	if desk.Create(CreateSpec{Archive: filepath.Join(dir, "a.7z"), Level: 5}) != actionRejected || desk.View().Status != "Choose at least one file or folder." {
		t.Fatalf("empty sources: %q", desk.View().Status)
	}
	if desk.Extract(ExtractSpec{Archive: filepath.Join(dir, "a.7z")}) != actionRejected || calls.Load() != 0 {
		t.Fatal("incomplete extract reached the engine")
	}
}

func TestDesktopCloseDropsUnsubmittedPrompt(t *testing.T) {
	var extracted atomic.Int32
	desk, dir := openDesk(t, fakeEngine{
		list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
			return []engine.Entry{fileEntry("a.txt", 3)}, okResult(), nil
		},
		extract: func(context.Context, string, engine.ExtractOptions, engine.ProgressFunc) (engine.Result, error) {
			extracted.Add(1)
			return okResult(), nil
		},
	}, core.Limits{})
	archive := filepath.Join(dir, "in.7z")
	dest := filepath.Join(dir, "dest")
	writeFixture(t, archive, "fixture")
	writeFixture(t, filepath.Join(dest, "a.txt"), "old")
	if desk.Extract(ExtractSpec{Archive: archive, Destination: dest, Overwrite: core.RenameIncoming}) != actionPrompt {
		t.Fatal("rename did not ask")
	}
	if !desk.RequestClose() || extracted.Load() != 0 || readFixture(t, filepath.Join(dest, "a.txt")) != "old" {
		t.Fatal("closing submitted the rename")
	}
	if !desk.View().ShouldClose {
		t.Fatal("idle close did not finish")
	}
}

func TestDesktopStartupDoesNotLeakEngineText(t *testing.T) {
	secret := "startup-secret"
	blocked := NewDesktop(nil, core.Recovery{Issues: []engine.RecoveryIssue{{
		ID: "task-9", State: "rollback_incomplete",
		Destination: "/restore/dest", Workspace: "/restore/workspace",
		Target: "/restore/dest/a.txt", Backup: "/restore/backup/a.txt",
	}}}, errors.New("7-Zip "+secret+" -slt"))
	model := blocked.View()
	blob := model.Status + strings.Join(model.Recovery, "\n")
	if model.CanAct || !model.StartupBlocked || !strings.Contains(blob, "Recovery is blocked") {
		t.Fatalf("blocked startup: %+v", model)
	}
	for _, want := range []string{"Task task-9", "Rollback did not finish.", "/restore/dest", "/restore/workspace", "/restore/dest/a.txt", "/restore/backup/a.txt"} {
		if !strings.Contains(blob, want) {
			t.Fatalf("missing %q in %q", want, blob)
		}
	}
	noLeak(t, model, secret, "7-Zip", "-slt")

	generic := NewDesktop(nil, core.Recovery{}, errors.New("open 7zz failed: 7-Zip 26.06"))
	if generic.View().Status != "Archive tasks could not start." || generic.View().CanAct {
		t.Fatal(generic.View().Status)
	}
	noLeak(t, generic.View(), "7zz", "7-Zip", "26.06")

	recovered := NewDesktop(nil, core.Recovery{Cleaned: []string{"once"}}, nil)
	if recovered.View().CanAct || !strings.Contains(recovered.View().Status, "could not start") {
		t.Fatal("nil service stayed available")
	}
}

func TestLaunchListsWithoutExtracting(t *testing.T) {
	var extracted atomic.Int32
	desk, dir := openDesk(t, fakeEngine{
		list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
			return []engine.Entry{fileEntry("确认 文件😀.txt", 11)}, okResult(), nil
		},
		extract: func(context.Context, string, engine.ExtractOptions, engine.ProgressFunc) (engine.Result, error) {
			extracted.Add(1)
			return okResult(), nil
		},
	}, core.Limits{})
	page := &shell{
		desk: desk, format: "7z", level: "Normal", overwrite: replaceLabel,
		launchArchive: filepath.Join(dir, "归档.7z"), launchExtract: true,
		extractDir: filepath.Join(dir, "out"),
	}
	page.applyLaunch()
	if !page.extractOpen || page.overwrite != keepExistingLabel {
		t.Fatalf("extract sheet open %v rule %q", page.extractOpen, page.overwrite)
	}
	model := waitView(t, desk, func(m Model) bool { return !m.Busy && len(m.Rows) == 1 })
	if extracted.Load() != 0 || model.Rows[0].Name != "确认 文件😀.txt" {
		t.Fatalf("launch wrote files or hid the name: calls %d row %+v", extracted.Load(), model.Rows)
	}

	blocked := &shell{
		desk:          NewDesktop(nil, core.Recovery{}, errors.New("7-Zip down")),
		launchArchive: "/tmp/a.7z", launchExtract: true, extractDir: "/tmp/out",
		overwrite: replaceLabel,
	}
	blocked.applyLaunch()
	if blocked.extractOpen || blocked.desk.View().CanAct {
		t.Fatal("blocked startup opened extract")
	}
	noLeak(t, blocked.desk.View(), "7-Zip")
}
