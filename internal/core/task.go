package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/r404r/mygo7z/internal/engine"
)

type Operation string

const (
	List     Operation = "list"
	Compress Operation = "compress"
	Extract  Operation = "extract"
	Test     Operation = "test"
)

type State string

const (
	Queued     State = "queued"
	Running    State = "running"
	Finalizing State = "finalizing"
	Succeeded  State = "succeeded"
	Warning    State = "warning"
	Failed     State = "failed"
	Canceled   State = "canceled"
	TimedOut   State = "timed_out"
)

type Problem string

const (
	NoProblem              Problem = ""
	InvalidRequest         Problem = "invalid_request"
	EngineFailure          Problem = "engine_failure"
	PasswordIssue          Problem = "password_or_damaged_encryption"
	UnsafeArchive          Problem = "unsafe_archive"
	QuotaExceeded          Problem = "quota_exceeded"
	ConfirmationNeeded     Problem = "confirmation_needed"
	InsufficientSpace      Problem = "insufficient_space"
	TargetExists           Problem = "target_exists"
	PublicationFailed      Problem = "publication_failed"
	HardLinksUnsupported   Problem = "hard_links_unsupported"
	RecoveryRecordTooLarge Problem = "recovery_record_too_large"
	RecoveryNeeded         Problem = "recovery_needed"
)

type Password = engine.Password
type Entry = engine.Entry

func NewPassword(value string) Password { return engine.NewPassword(value) }

type Format = engine.Format

const (
	SevenZip = engine.Format7z
	ZIP      = engine.FormatZIP
)

type Overwrite = engine.Overwrite

const (
	SkipExisting   = engine.OverwriteSkip
	Replace        = engine.OverwriteReplace
	RenameIncoming = engine.OverwriteRenameNew
	RenameExisting = engine.OverwriteRenameOld
)

// Request contains the choices made before the task runs. Compress source
// paths are relative to SourceDir. Timeout starts when the task is dequeued.
type Request struct {
	Operation      Operation
	Archive        string
	Destination    string
	SourceDir      string
	Inputs         []string
	Format         Format
	Level          *int
	Password       Password
	EncryptHeaders bool
	ReplaceArchive bool
	Overwrite      Overwrite
	ConfirmBudget  bool
	Timeout        time.Duration
}

type Diagnostic struct {
	Stage     string
	ExitCode  int
	Text      string
	Truncated bool
}

type Outcome struct {
	ID            string
	Operation     Operation
	State         State
	Problem       Problem
	Published     bool
	EngineVersion string
	Entries       []Entry
	Diagnostics   []Diagnostic

	// UnprocessedFiles lists the known paths behind an engine warning.
	// Complete is true only when the engine accounted for the whole list.
	UnprocessedFiles         []string
	UnprocessedFilesComplete bool
}

type Snapshot struct {
	ID          string
	Operation   Operation
	State       State
	Percent     int    // -1 until an engine progress frame is received
	CurrentFile string // Empty when the engine has not identified the current file.
}

// Task is safe for concurrent polling, waiting and cancellation.
type Task struct {
	mu         sync.Mutex
	view       Snapshot
	outcome    Outcome
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	publishing bool
}

func newTask(ctx context.Context, op Operation) *Task {
	var random [16]byte
	rand.Read(random[:])
	ctx, cancel := context.WithCancel(ctx)
	return &Task{
		view: Snapshot{ID: hex.EncodeToString(random[:]), Operation: op, State: Queued, Percent: -1},
		ctx:  ctx, cancel: cancel, done: make(chan struct{}),
	}
}

func (t *Task) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.view
}

func (t *Task) Done() <-chan struct{} { return t.done }

// Wait uses ctx only for the wait. Cancel explicitly to stop the task.
// Returned archive entries and diagnostic records are read-only.
func (t *Task) Wait(ctx context.Context) (Outcome, error) {
	select {
	case <-t.done:
		out := t.outcome
		out.UnprocessedFiles = slices.Clone(out.UnprocessedFiles)
		return out, nil
	case <-ctx.Done():
		return Outcome{}, ctx.Err()
	}
}

// Cancel reports whether cancellation was accepted. Publication is the commit
// point: after it begins, the task completes the publication or its rollback.
func (t *Task) Cancel() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch t.view.State {
	case Queued, Running, Finalizing:
		if t.publishing {
			return false
		}
		t.cancel()
		t.view.CurrentFile = ""
		if t.view.State == Queued {
			t.finishLocked(t.result(Canceled))
		}
		return true
	default:
		return false
	}
}

func (t *Task) start() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.view.State != Queued {
		return false
	}
	t.view.State = Running
	return true
}

func (t *Task) progress(percent int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.view.State == Running && percent >= 0 && percent <= 100 {
		t.view.Percent = percent
	}
}

func (t *Task) fileProgress(password Password) engine.ProgressUpdateFunc {
	return func(update engine.ProgressUpdate) {
		name := password.PublicFileName(update.CurrentFile)
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.view.State == Running && update.Percent >= 0 && update.Percent <= 100 {
			t.view.Percent = update.Percent
			if t.ctx.Err() == nil {
				t.view.CurrentFile = name
			}
		}
	}
}

func (t *Task) finalize() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.view.State = Finalizing
	t.view.CurrentFile = ""
}

func (t *Task) beginPublish(ctx context.Context) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	t.publishing = true
	return true
}

func (t *Task) result(state State) Outcome {
	return Outcome{ID: t.view.ID, Operation: t.view.Operation, State: state, EngineVersion: engine.Version}
}

func (t *Task) finishLocked(out Outcome) {
	if !t.publishing && t.ctx.Err() != nil && out.Problem != RecoveryNeeded {
		out.State, out.Problem = interrupted(t.ctx.Err()), NoProblem
		out.Entries = nil
	}
	if out.State != Warning {
		out.UnprocessedFiles, out.UnprocessedFilesComplete = nil, false
	}
	t.view.State = out.State
	t.view.CurrentFile = ""
	t.outcome = out
	t.cancel()
	close(t.done)
}

func interrupted(err error) State {
	if errors.Is(err, context.DeadlineExceeded) {
		return TimedOut
	}
	return Canceled
}
