package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r404r/mygo7z/internal/engine"
)

type fakeEngine struct {
	list    func(context.Context, string) ([]Entry, engine.Result, error)
	add     func(context.Context, string) (engine.Result, error)
	extract func(context.Context, engine.ExtractOptions) (engine.Result, error)
	test    func(context.Context, string) (engine.Result, error)
	verify  func(string, []engine.Selection) (engine.Result, error)
}

func success() engine.Result { return engine.Result{Status: engine.StatusSuccess, ExitCode: 0} }

func (f fakeEngine) List(ctx context.Context, name string, _ engine.Password) ([]Entry, engine.Result, error) {
	if f.list != nil {
		return f.list(ctx, name)
	}
	return nil, success(), nil
}
func (f fakeEngine) Add(ctx context.Context, name string, _ engine.AddOptions, _ engine.ProgressFunc) (engine.Result, error) {
	if f.add != nil {
		return f.add(ctx, name)
	}
	return success(), nil
}
func (f fakeEngine) Extract(ctx context.Context, _ string, options engine.ExtractOptions, _ engine.ProgressFunc) (engine.Result, error) {
	if f.extract != nil {
		return f.extract(ctx, options)
	}
	return success(), nil
}
func (f fakeEngine) Test(ctx context.Context, name string, _ engine.Password, _ engine.ProgressFunc) (engine.Result, error) {
	if f.test != nil {
		return f.test(ctx, name)
	}
	return success(), nil
}
func (f fakeEngine) VerifySelection(_ context.Context, name string, _ engine.Password, paths []engine.Selection) (engine.Result, error) {
	if f.verify != nil {
		return f.verify(name, paths)
	}
	return success(), nil
}

func openTestService(t *testing.T, runner Engine, limits Limits) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	service, _, err := NewService(runner, filepath.Join(dir, "state"), limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	return service, dir
}

func submit(t *testing.T, s *Service, req Request) *Task {
	t.Helper()
	task, err := s.Submit(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func wait(t *testing.T, task *Task) Outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := task.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func contents(t *testing.T, path string) string {
	t.Helper()
	bytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(bytes)
}

func missing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no output at %s: %v", path, err)
	}
}

func noStaging(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".mygo7z-work-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("staging remains: %v, %v", matches, err)
	}
}

func TestSerialTasksAndQueuedCancel(t *testing.T) {
	started := make(chan string, 3)
	release := make(chan struct{})
	f := fakeEngine{test: func(ctx context.Context, path string) (engine.Result, error) {
		started <- filepath.Base(path)
		select {
		case <-release:
			return success(), nil
		case <-ctx.Done():
			return engine.Result{}, ctx.Err()
		}
	}}
	s, dir := openTestService(t, f, Limits{})
	first := submit(t, s, Request{Operation: Test, Archive: filepath.Join(dir, "first")})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first task did not start")
	}
	second := submit(t, s, Request{Operation: Test, Archive: filepath.Join(dir, "second")})
	third := submit(t, s, Request{Operation: Test, Archive: filepath.Join(dir, "third")})
	if second.Snapshot().State != Queued || third.Snapshot().State != Queued || !second.Cancel() {
		t.Fatal("pending task did not queue and cancel")
	}
	if result := wait(t, second); result.State != Canceled {
		t.Fatal(result.State)
	}
	close(release)
	if wait(t, first).State != Succeeded || wait(t, third).State != Succeeded || <-started != "third" {
		t.Fatal("queue did not complete in order")
	}
}

func TestCompressNoPublishOnWarningOrFailure(t *testing.T) {
	for _, code := range []int{0, 1, 2} {
		result := engine.Result{Status: []engine.Status{engine.StatusSuccess, engine.StatusWarning, engine.StatusFatal}[code],
			ExitCode: code, Diagnostics: "fixture diagnostic"}
		f := fakeEngine{add: func(_ context.Context, staged string) (engine.Result, error) {
			if err := os.WriteFile(staged, []byte("new"), 0o600); err != nil {
				return engine.Result{}, err
			}
			if code != 0 {
				return result, &engine.ExitError{Code: code, Status: result.Status}
			}
			return result, nil
		}}
		s, dir := openTestService(t, f, Limits{})
		final := filepath.Join(dir, "final.7z")
		writeFile(t, final, "old")
		request := Request{Operation: Compress, Archive: final, SourceDir: dir, Inputs: []string{"fixture"}, ReplaceArchive: true}
		out := wait(t, submit(t, s, request))
		expectedContent := "old"
		if code == 0 {
			expectedContent = "new"
		}
		if out.State != []State{Succeeded, Warning, Failed}[code] || out.Published != (code == 0) ||
			contents(t, final) != expectedContent || len(out.Diagnostics) != 1 || out.Diagnostics[0].ExitCode != code {
			t.Fatalf("wrong compression outcome: %#v", out)
		}
		noStaging(t, dir)
	}
}

func ordinaryListing(names ...string) func(context.Context, string) ([]Entry, engine.Result, error) {
	return func(context.Context, string) ([]Entry, engine.Result, error) {
		n := uint64(3)
		var entries []Entry
		for _, name := range names {
			entries = append(entries, Entry{Path: name, Size: &n, Properties: map[string]string{"Folder": "-"}})
		}
		return entries, success(), nil
	}
}

func TestExtractOverwritePolicies(t *testing.T) {
	for _, tc := range []struct {
		overwrite        Overwrite
		final, alternate string
	}{
		{SkipExisting, "old", ""}, {Replace, "new", ""},
		{RenameIncoming, "old", "new"}, {RenameExisting, "new", "old"},
	} {
		t.Run(string(tc.overwrite), func(t *testing.T) {
			f := fakeEngine{list: ordinaryListing("a.txt"), extract: func(_ context.Context, options engine.ExtractOptions) (engine.Result, error) {
				return success(), os.WriteFile(filepath.Join(options.Destination, "a.txt"), []byte("new"), 0o600)
			}}
			s, dir := openTestService(t, f, Limits{SoftBytes: 2})
			archive, dest := filepath.Join(dir, "input.7z"), filepath.Join(dir, "dest")
			writeFile(t, archive, "fixture")
			if err := os.Mkdir(dest, 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dest, "a.txt"), "old")
			out := wait(t, submit(t, s, Request{Operation: Extract, Archive: archive, Destination: dest, Overwrite: tc.overwrite, ConfirmBudget: true}))
			if out.State != Succeeded || !out.Published || contents(t, filepath.Join(dest, "a.txt")) != tc.final {
				t.Fatalf("unexpected extraction outcome: %#v", out)
			}
			alternate := filepath.Join(dest, "a_1.txt")
			if tc.alternate == "" {
				missing(t, alternate)
			} else if got := contents(t, alternate); got != tc.alternate {
				t.Errorf("alternate output = %q", got)
			}
			noStaging(t, dir)
		})
	}
}

func TestExtractChecksBeforeStartingTheEngine(t *testing.T) {
	for _, tc := range []struct {
		name      string
		problem   Problem
		paths     []string
		limits    Limits
		available uint64
		alter     bool
	}{
		{"unsafe", UnsafeArchive, []string{"../outside"}, Limits{}, 100, false},
		{"hard bytes", QuotaExceeded, []string{"file"}, Limits{HardBytes: 2}, 100, false},
		{"hard entries", QuotaExceeded, []string{"file", "next"}, Limits{HardEntries: 1}, 100, false},
		{"soft", ConfirmationNeeded, []string{"file"}, Limits{SoftBytes: 2}, 100, false},
		{"space", InsufficientSpace, []string{"file"}, Limits{}, 2, false},
		{"snapshot changed", UnsafeArchive, []string{"file"}, Limits{}, 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			f := fakeEngine{list: ordinaryListing(tc.paths...), extract: func(context.Context, engine.ExtractOptions) (engine.Result, error) {
				called = true
				return success(), nil
			}, verify: func(name string, _ []engine.Selection) (engine.Result, error) {
				if tc.alter {
					return success(), os.WriteFile(name, []byte("changed"), 0o600)
				}
				return success(), nil
			}}
			s, dir := openTestService(t, f, tc.limits)
			s.space = func(string) (uint64, error) { return tc.available, nil }
			archive, dest := filepath.Join(dir, "source"), filepath.Join(dir, "dest")
			writeFile(t, archive, "fixture")
			out := wait(t, submit(t, s, Request{Operation: Extract, Archive: archive, Destination: dest}))
			if out.State != Failed || out.Problem != tc.problem || called || out.Published {
				t.Fatalf("preflight outcome %#v, extraction called %t", out, called)
			}
			missing(t, dest)
			noStaging(t, dir)
		})
	}
}

func TestExtractRollsBackPublicationFailure(t *testing.T) {
	// A second file appears after the preflight decision, while staging.
	var dest string
	f := fakeEngine{list: ordinaryListing("a", "b"), extract: func(_ context.Context, options engine.ExtractOptions) (engine.Result, error) {
		for _, path := range []string{filepath.Join(options.Destination, "a"), filepath.Join(options.Destination, "b"), filepath.Join(dest, "b")} {
			if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
				return engine.Result{}, err
			}
		}
		return success(), nil
	}}
	s, dir := openTestService(t, f, Limits{})
	archive := filepath.Join(dir, "source")
	dest = filepath.Join(dir, "dest")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, archive, "fixture")
	writeFile(t, filepath.Join(dest, "a"), "old")
	out := wait(t, submit(t, s, Request{Operation: Extract, Archive: archive, Destination: dest, Overwrite: Replace}))
	if out.State != Failed || out.Problem != TargetExists || out.Published ||
		contents(t, filepath.Join(dest, "a")) != "old" || contents(t, filepath.Join(dest, "b")) != "new" {
		t.Fatalf("failed publication disturbed the target: %#v", out)
	}
	noStaging(t, dir)
}

func TestExtractDiscardedAfterEngineFailure(t *testing.T) {
	f := fakeEngine{list: ordinaryListing("file"), extract: func(_ context.Context, options engine.ExtractOptions) (engine.Result, error) {
		if err := os.WriteFile(filepath.Join(options.Destination, "file"), []byte("part"), 0o600); err != nil {
			return engine.Result{}, err
		}
		return engine.Result{Status: engine.StatusFatal, ExitCode: 2, Failure: engine.FailurePassword, Diagnostics: "[REDACTED]"}, errors.New("engine failure")
	}}
	s, dir := openTestService(t, f, Limits{})
	archive, dest := filepath.Join(dir, "source"), filepath.Join(dir, "dest")
	writeFile(t, archive, "fixture")
	out := wait(t, submit(t, s, Request{Operation: Extract, Archive: archive, Destination: dest, Password: NewPassword("fixture-password")}))
	if out.State != Failed || out.Problem != PasswordIssue || len(out.Diagnostics) != 3 ||
		strings.Contains(out.Diagnostics[2].Text, "fixture-password") {
		t.Fatalf("wrong engine failure: %#v", out)
	}
	missing(t, dest)
	noStaging(t, dir)
}

func TestCompressionTimeoutCleansPartialOutput(t *testing.T) {
	f := fakeEngine{add: func(ctx context.Context, staged string) (engine.Result, error) {
		if err := os.WriteFile(staged, []byte("partial"), 0o600); err != nil {
			return engine.Result{}, err
		}
		<-ctx.Done()
		return engine.Result{Status: engine.StatusTimedOut, ExitCode: -1}, ctx.Err()
	}}
	s, dir := openTestService(t, f, Limits{})
	target := filepath.Join(dir, "timed-out.7z")
	out := wait(t, submit(t, s, Request{Operation: Compress, Archive: target, SourceDir: dir,
		Inputs: []string{"fixture"}, Timeout: 100 * time.Millisecond}))
	if out.State != TimedOut || out.Published {
		t.Fatalf("timeout outcome: %#v", out)
	}
	missing(t, target)
	noStaging(t, dir)
}
