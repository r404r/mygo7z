package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func supervisorFixture(args []string) int {
	switch args[0] {
	case "flood":
		fmt.Fprint(os.Stderr, "  1%\b\b\b\b")
		var output sync.WaitGroup
		for _, stream := range []io.Writer{os.Stdout, os.Stderr} {
			output.Go(func() {
				_, _ = io.WriteString(stream, strings.Repeat("ordinary line\n", 20000))
			})
		}
		output.Wait()
	case "parent":
		child := exec.Command(os.Args[0], "--supervisor-fixture", "child", args[1])
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Run(); err != nil {
			return 4
		}
	case "child":
		if err := os.WriteFile(filepath.Join(args[1], "started"), nil, 0o600); err != nil {
			return 4
		}
		time.Sleep(900 * time.Millisecond)
		if err := os.WriteFile(filepath.Join(args[1], "survived"), nil, 0o600); err != nil {
			return 4
		}
	case "sleep":
		time.Sleep(3 * time.Second)
	default:
		return 4
	}
	return 0
}

func fixtureRunner(t *testing.T) *Runner {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return &Runner{path: binary}
}

func TestSupervisorDrainsWhileProgressBlocks(t *testing.T) {
	entered := make(chan struct{})
	unblock := make(chan struct{})
	defer close(unblock)
	r := fixtureRunner(t).WithTimeout(time.Second)
	result, err := r.run(t.Context(), []string{"--supervisor-fixture", "flood"}, "", Password{}, func(int) {
		close(entered)
		<-unblock
	}, nil)
	if err != nil || result.Status != StatusSuccess || !result.Truncated ||
		len(result.Output) > consoleLimit || len(result.Diagnostics) > consoleLimit ||
		result.Output == "" || result.Diagnostics == "" {
		t.Fatalf("bounded dual-stream drain failed: status %s, error %v", result.Status, err)
	}
	select {
	case <-entered:
	default:
		t.Fatal("progress callback was never delivered")
	}
}

func TestSupervisorCancelsDescendant(t *testing.T) {
	dir := t.TempDir()
	r := fixtureRunner(t).WithTimeout(3 * time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := r.run(ctx, []string{"--supervisor-fixture", "parent", dir}, "", Password{}, nil, nil)
		if result.Status != StatusCanceled {
			done <- fmt.Errorf("status %s: %v", result.Status, err)
			return
		}
		done <- err
	}()
	deadline := time.After(2 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("child exited before reaching fixture: %v", err)
		case <-deadline:
			t.Fatal("child did not reach fixture")
		case <-time.After(5 * time.Millisecond):
		}
	}
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("process group cancellation exceeded one second")
	}
	t.Logf("group canceled and drained in %s", time.Since(start))
	time.Sleep(950 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "survived")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("descendant survived cancellation: %v", err)
	}
}

func TestSupervisorDeadline(t *testing.T) {
	r := fixtureRunner(t).WithTimeout(100 * time.Millisecond)
	result, err := r.run(t.Context(), []string{"--supervisor-fixture", "sleep"}, "", Password{}, nil, nil)
	if result.Status != StatusTimedOut || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: status %s, error %v", result.Status, err)
	}
}
