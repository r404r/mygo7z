package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/r404r/mygo7z/internal/engine"
)

// Engine is implemented by the bundled runner. Core can also run against a
// fake that returns the same typed results without spawning a child.
type Engine interface {
	List(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error)
	Add(context.Context, string, engine.AddOptions, engine.ProgressFunc) (engine.Result, error)
	Extract(context.Context, string, engine.ExtractOptions, engine.ProgressFunc) (engine.Result, error)
	Test(context.Context, string, engine.Password, engine.ProgressFunc) (engine.Result, error)
	VerifySelection(context.Context, string, engine.Password, []engine.Selection) (engine.Result, error)
}

var (
	ErrRequest = errors.New("invalid archive task")
	ErrBusy    = errors.New("archive task service is busy")
	ErrClosed  = errors.New("archive task service is closed")

	// Startup errors from Open, for errors.Is checks by application callers.
	ErrEngineUnavailable = engine.ErrBundle
	ErrEngineDigests     = engine.ErrBundleDigests
	ErrEngineIntegrity   = engine.ErrBundleIntegrity
	ErrEngineVersion     = engine.ErrVersion
)

const defaultTaskTimeout = 30 * time.Minute
const maxPending = 64

type job struct {
	task    *Task
	request Request
}

// Service owns one FIFO queue and one recovery store.
type Service struct {
	mu      sync.Mutex
	runner  Engine
	store   *engine.WorkStore
	pending []job
	running bool
	closed  bool
	policy  Limits
	space   func(string) (uint64, error)
}

type Recovery = engine.Recovery

// Open probes the bundled engine and recovers the application's staging records.
func Open(ctx context.Context, stateDir string, limits Limits) (*Service, Recovery, error) {
	runner, err := engine.Open(ctx)
	if err != nil {
		return nil, Recovery{}, err
	}
	return NewService(runner, stateDir, limits)
}

// NewService recovers before accepting work. A blocked recovery returns
// recovery issues with task IDs and any verified recovery locations.
func NewService(runner Engine, stateDir string, limits Limits) (*Service, Recovery, error) {
	if runner == nil || !limits.valid() {
		return nil, Recovery{}, ErrRequest
	}
	store, err := engine.OpenWorkStore(stateDir)
	if err != nil {
		return nil, Recovery{}, err
	}
	recovery, err := store.Recover()
	if err != nil {
		store.Close()
		return nil, recovery, err
	}
	return &Service{runner: runner, store: store, policy: limits.defaults(), space: engine.AvailableBytes}, recovery, nil
}

// Close releases the recovery lock when the queue is idle.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return ErrBusy
	}
	if s.closed {
		return nil
	}
	s.closed = true
	return s.store.Close()
}

func (s *Service) Submit(ctx context.Context, req Request) (*Task, error) {
	if err := resolveRequest(&req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if len(s.pending) >= maxPending {
		return nil, ErrBusy
	}
	task := newTask(ctx, req.Operation)
	s.pending = append(s.pending, job{task, req})
	if !s.running {
		s.running = true
		go s.work()
	}
	return task, nil
}

func resolveRequest(req *Request) error {
	switch req.Operation {
	case List, Compress, Extract, Test:
	default:
		return ErrRequest
	}
	if req.Timeout < 0 {
		return ErrRequest
	}
	if req.Timeout == 0 {
		req.Timeout = defaultTaskTimeout
	}
	if !resolvePath(&req.Archive) {
		return ErrRequest
	}
	switch req.Operation {
	case Compress:
		if !resolvePath(&req.SourceDir) || len(req.Inputs) == 0 {
			return ErrRequest
		}
		req.Inputs = slices.Clone(req.Inputs)
		if req.Level != nil {
			level := *req.Level
			req.Level = &level
		}
	case Extract:
		if !resolvePath(&req.Destination) {
			return ErrRequest
		}
		if req.Overwrite == "" {
			req.Overwrite = SkipExisting
		}
		switch req.Overwrite {
		case SkipExisting, Replace, RenameIncoming, RenameExisting:
		default:
			return ErrRequest
		}
	}
	return nil
}

func resolvePath(path *string) bool {
	if *path == "" || strings.ContainsAny(*path, "\x00\r\n") {
		return false
	}
	resolved, err := filepath.Abs(*path)
	if err != nil {
		return false
	}
	*path = resolved
	return true
}

func (s *Service) work() {
	for {
		s.mu.Lock()
		if len(s.pending) == 0 {
			s.running = false
			s.mu.Unlock()
			return
		}
		next := s.pending[0]
		s.pending[0] = job{}
		s.pending = s.pending[1:]
		s.mu.Unlock()
		if !next.task.start() {
			continue
		}
		out := s.execute(next)
		s.mu.Lock()
		last := len(s.pending) == 0
		if last {
			s.running = false
		}
		next.task.mu.Lock()
		next.task.finishLocked(out)
		next.task.mu.Unlock()
		s.mu.Unlock()
		if last {
			return
		}
	}
}

func (s *Service) execute(job job) Outcome {
	t, req := job.task, job.request
	ctx, cancel := context.WithTimeout(t.ctx, req.Timeout)
	defer cancel()
	out := t.result(Failed)
	if ctx.Err() != nil {
		out.State = interrupted(ctx.Err())
		return out
	}
	switch req.Operation {
	case List:
		entries, result, err := s.runner.List(ctx, req.Archive, req.Password)
		t.finalize()
		out.record("list", result)
		out.classify(ctx, result, err, req.Password)
		if out.State == Succeeded {
			out.Entries = entries
		}
	case Test:
		result, err := s.runner.Test(ctx, req.Archive, req.Password, t.progress)
		t.finalize()
		out.record("test", result)
		out.classify(ctx, result, err, req.Password)
	case Compress:
		s.compress(ctx, t, req, &out)
	case Extract:
		s.extract(ctx, t, req, &out)
	}
	return out
}

func (out *Outcome) record(stage string, result engine.Result) {
	out.Diagnostics = append(out.Diagnostics, Diagnostic{stage, result.ExitCode, result.Diagnostics, result.Truncated})
}

func (out *Outcome) classify(ctx context.Context, result engine.Result, err error, password Password) {
	switch {
	case ctx.Err() != nil:
		out.State = interrupted(ctx.Err())
	case errors.Is(err, context.DeadlineExceeded):
		out.State = TimedOut
	case errors.Is(err, context.Canceled):
		out.State = Canceled
	case result.Status == engine.StatusWarning && result.ExitCode == 1:
		out.State = Warning
		out.UnprocessedFiles, out.UnprocessedFilesComplete = engine.PublicWarningFiles(result, password)
	case result.Status == engine.StatusSuccess && result.ExitCode == 0 && err == nil:
		out.State = Succeeded
	default:
		out.State = Failed
		out.Problem = EngineFailure
		switch result.Failure {
		case engine.FailurePassword:
			out.Problem = PasswordIssue
		case engine.FailureSpace:
			out.Problem = InsufficientSpace
		}
	}
}

func (out *Outcome) fail(problem Problem) {
	out.State, out.Problem = Failed, problem
}
