package ui

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/r404r/mygo7z/internal/core"
)

// Row is one archive entry as the list shows it.
type Row struct {
	Name     string
	Size     string
	Packed   string
	Modified string
}

// Model is a copy of what the window draws. It never carries a password or
// engine diagnostic text.
type Model struct {
	Archive        string
	Rows           []Row
	Status         string
	Lines          []string
	Recovery       []string
	Percent        int
	ShowProgress   bool
	Busy           bool
	CanAct         bool
	CanExtract     bool
	CanCancel      bool
	ClearPassword  bool
	ShouldClose    bool
	StartupBlocked bool
	Prompt         promptKind
	PromptTitle    string
	PromptBody     string
	PromptConfirm  string
}

func (m Model) clone() Model {
	m.Rows = append([]Row(nil), m.Rows...)
	m.Lines = append([]string(nil), m.Lines...)
	m.Recovery = append([]string(nil), m.Recovery...)
	return m
}

// CreateSpec is the compress form after the user leaves the sheet.
type CreateSpec struct {
	Sources        []string
	Archive        string
	Format         core.Format
	Level          int
	Password       string
	EncryptHeaders bool
	Replace        bool
	Timeout        time.Duration
}

// ExtractSpec is the extract form. An empty overwrite keeps existing files.
type ExtractSpec struct {
	Archive     string
	Destination string
	Overwrite   core.Overwrite
	Password    string
	Timeout     time.Duration
}

// Desktop runs one Core task at a time and applies its state on the UI thread.
type Desktop struct {
	mu   sync.Mutex
	svc  *core.Service
	onUI func(func())

	task           *core.Task
	inflight       core.Request
	pending        core.Request
	pendingKind    promptKind
	follow         core.Request
	hasFollow      bool
	closing        bool
	cancelAsked    bool
	cancelAccepted bool
	startupBlocked bool
	model          Model
}

// NewDesktop presents service and the recovery Core reported at startup.
// A nil service, or a non-nil openErr, leaves archive actions unavailable.
func NewDesktop(svc *core.Service, recovery core.Recovery, openErr error) *Desktop {
	status, lines, blocked := startupReport(recovery, openErr)
	if svc == nil {
		blocked = true
		if openErr == nil {
			status = "Archive tasks could not start."
			lines = nil
		}
	}
	d := &Desktop{
		svc:            svc,
		onUI:           func(fn func()) { fn() },
		startupBlocked: blocked,
		model: Model{
			Status:         status,
			Recovery:       lines,
			Percent:        -1,
			StartupBlocked: blocked,
		},
	}
	d.refreshLocked()
	return d
}

// SetUpdater delivers state changes to the UI thread. The window installs
// this before the first task so a background result cannot touch the view
// from the worker.
func (d *Desktop) SetUpdater(fn func(func())) {
	if fn == nil {
		fn = func(update func()) { update() }
	}
	d.mu.Lock()
	d.onUI = fn
	d.mu.Unlock()
}

func (d *Desktop) post(fn func()) {
	d.mu.Lock()
	update := d.onUI
	d.mu.Unlock()
	update(fn)
}

// View returns the current screen. It is safe to call while a task runs.
func (d *Desktop) View() Model {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.model.clone()
}

// PasswordCleared acknowledges that the window dropped the password field.
func (d *Desktop) PasswordCleared() {
	d.mu.Lock()
	d.model.ClearPassword = false
	d.mu.Unlock()
}

// Note replaces the idle status. It does not run a task.
func (d *Desktop) Note(status string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.task != nil || d.pendingKind != promptNone {
		return
	}
	d.model.Status = status
}

func (d *Desktop) List(archive, password string, timeout time.Duration) actionResult {
	if archive == "" {
		d.Note("Choose an archive.")
		return actionRejected
	}
	if !validPassword(password) {
		d.Note("The password must be a single line of text.")
		return actionRejected
	}
	req := core.Request{
		Operation: core.List,
		Archive:   archive,
		Password:  core.NewPassword(password),
		Timeout:   timeout,
	}
	if err := d.submit(req); err != nil {
		return actionRejected
	}
	return actionSubmitted
}

func (d *Desktop) Test(archive, password string, timeout time.Duration) actionResult {
	if archive == "" {
		d.Note("Choose an archive.")
		return actionRejected
	}
	if !validPassword(password) {
		d.Note("The password must be a single line of text.")
		return actionRejected
	}
	req := core.Request{
		Operation: core.Test,
		Archive:   archive,
		Password:  core.NewPassword(password),
		Timeout:   timeout,
	}
	if err := d.submit(req); err != nil {
		return actionRejected
	}
	return actionSubmitted
}

func (d *Desktop) Create(spec CreateSpec) actionResult {
	if !validPassword(spec.Password) {
		d.Note("The password must be a single line of text.")
		return actionRejected
	}
	if spec.Format == "" {
		spec.Format = core.SevenZip
	}
	if spec.Format != core.SevenZip && spec.Format != core.ZIP {
		d.Note("Choose a 7z or ZIP archive.")
		return actionRejected
	}
	if spec.EncryptHeaders && (spec.Format != core.SevenZip || spec.Password == "") {
		d.Note("Header encryption needs a 7z archive and a password.")
		return actionRejected
	}
	if !validLevel(spec.Level) {
		d.Note("Choose a compression level.")
		return actionRejected
	}
	if spec.Archive == "" {
		d.Note("Choose where to save the archive.")
		return actionRejected
	}
	_, _, err := sourceInputs(spec.Sources)
	if err != nil {
		d.Note("Choose at least one file or folder.")
		return actionRejected
	}
	req, err := compressRequest(spec)
	if err != nil {
		d.Note("Choose at least one file or folder.")
		return actionRejected
	}
	if spec.Replace {
		if _, statErr := os.Lstat(spec.Archive); statErr == nil {
			return d.ask(promptOverwrite, req, "Replace the existing archive?", "The archive at the chosen path will be replaced only after the new archive is complete. It stays in place until then.", "Replace")
		}
	}
	if err := d.submit(req); err != nil {
		return actionRejected
	}
	return actionSubmitted
}

func (d *Desktop) Extract(spec ExtractSpec) actionResult {
	if spec.Archive == "" || spec.Destination == "" {
		d.Note("Choose an archive and a folder.")
		return actionRejected
	}
	if !validPassword(spec.Password) {
		d.Note("The password must be a single line of text.")
		return actionRejected
	}
	if spec.Overwrite == "" {
		spec.Overwrite = core.SkipExisting
	}
	switch spec.Overwrite {
	case core.SkipExisting, core.Replace, core.RenameIncoming, core.RenameExisting:
	default:
		d.Note("Choose what to do with existing files.")
		return actionRejected
	}
	req := core.Request{
		Operation:   core.Extract,
		Archive:     spec.Archive,
		Destination: spec.Destination,
		Overwrite:   spec.Overwrite,
		Password:    core.NewPassword(spec.Password),
		Timeout:     spec.Timeout,
	}
	if spec.Overwrite != core.SkipExisting {
		title, body := overwriteBody(spec.Overwrite)
		confirm := "Continue"
		if spec.Overwrite == core.Replace {
			confirm = "Replace"
		}
		return d.ask(promptOverwrite, req, title, body, confirm)
	}
	if err := d.submit(req); err != nil {
		return actionRejected
	}
	return actionSubmitted
}

func compressRequest(spec CreateSpec) (core.Request, error) {
	source, inputs, err := sourceInputs(spec.Sources)
	if err != nil {
		return core.Request{}, err
	}
	level := new(int)
	*level = spec.Level
	return core.Request{
		Operation:      core.Compress,
		Archive:        spec.Archive,
		SourceDir:      source,
		Inputs:         inputs,
		Format:         spec.Format,
		Level:          level,
		Password:       core.NewPassword(spec.Password),
		EncryptHeaders: spec.EncryptHeaders,
		ReplaceArchive: spec.Replace,
		Timeout:        spec.Timeout,
	}, nil
}

func (d *Desktop) ask(kind promptKind, req core.Request, title, body, confirm string) actionResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.startupBlocked || d.svc == nil || d.task != nil || d.pendingKind != promptNone {
		d.model.Status = "Archive tasks are unavailable."
		d.refreshLocked()
		return actionRejected
	}
	d.pending = req
	d.pendingKind = kind
	d.model.PromptTitle = title
	d.model.PromptBody = body
	d.model.PromptConfirm = confirm
	d.model.Status = title
	d.refreshLocked()
	return actionPrompt
}

// AcceptPrompt repeats the stored request. A size confirmation is submitted
// again with ConfirmBudget set, so Core checks the limits once more.
func (d *Desktop) AcceptPrompt() actionResult {
	d.mu.Lock()
	kind := d.pendingKind
	req := d.pending
	d.pending = core.Request{}
	d.pendingKind = promptNone
	d.clearPromptLocked()
	d.mu.Unlock()
	if kind == promptNone {
		return actionRejected
	}
	if kind == promptBudget {
		req.ConfirmBudget = true
	}
	if err := d.submit(req); err != nil {
		return actionRejected
	}
	return actionSubmitted
}

// DismissPrompt drops a request that has not been submitted again.
func (d *Desktop) DismissPrompt() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pending = core.Request{}
	d.pendingKind = promptNone
	d.clearPromptLocked()
	if d.task == nil && !d.startupBlocked {
		d.model.Status = "Nothing was changed."
	}
	d.refreshLocked()
}

// Cancel asks Core to stop the running task. A false answer means publication
// already started, so the window stays on the finishing state until the
// terminal result arrives.
func (d *Desktop) Cancel() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.task == nil {
		return
	}
	d.cancelAsked = true
	d.cancelAccepted = d.task.Cancel()
	d.hasFollow = false
	d.follow = core.Request{}
	d.model.Status = describeTask(d.task.Snapshot(), "", true, d.cancelAccepted)
	d.refreshLocked()
}

// RequestClose cancels a running task and reports whether the window may
// close now. Cleanup stays on screen until Core reaches a terminal state.
func (d *Desktop) RequestClose() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pendingKind != promptNone {
		d.pending = core.Request{}
		d.pendingKind = promptNone
		d.clearPromptLocked()
	}
	if d.task == nil {
		d.model.ShouldClose = true
		d.refreshLocked()
		return true
	}
	d.closing = true
	d.cancelAsked = true
	d.cancelAccepted = d.task.Cancel()
	d.hasFollow = false
	d.follow = core.Request{}
	if d.cancelAccepted {
		d.model.Status = "Canceling. Waiting for cleanup. The window will close after that."
	} else {
		d.model.Status = "Finishing. Cancellation was not accepted. The window stays open until the task ends."
	}
	d.refreshLocked()
	return false
}

// Shutdown releases the service lock. Call it only after the queue is idle.
func (d *Desktop) Shutdown() error {
	d.mu.Lock()
	svc := d.svc
	d.svc = nil
	d.mu.Unlock()
	if svc == nil {
		return nil
	}
	return svc.Close()
}

func (d *Desktop) submit(req core.Request) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.submitLocked(req)
}

func (d *Desktop) submitLocked(req core.Request) error {
	if d.startupBlocked || d.svc == nil {
		d.model.Status = "Archive tasks are unavailable."
		d.refreshLocked()
		return core.ErrClosed
	}
	if d.task != nil || d.pendingKind != promptNone {
		d.model.Status = "An archive task is already running."
		d.refreshLocked()
		return core.ErrBusy
	}
	task, err := d.svc.Submit(context.Background(), req)
	if err != nil {
		d.model.Status = submitStatus(err)
		d.hasFollow = false
		d.follow = core.Request{}
		d.refreshLocked()
		return err
	}
	d.task = task
	d.inflight = req
	d.cancelAsked = false
	d.cancelAccepted = false
	d.model.ClearPassword = false
	d.model.Lines = nil
	d.model.ShowProgress = true
	d.model.Percent = -1
	if req.Operation == core.List {
		d.model.Archive = req.Archive
		d.model.Rows = nil
	}
	if req.Operation == core.Compress {
		d.follow = core.Request{
			Operation: core.List,
			Archive:   req.Archive,
			Password:  req.Password,
			Timeout:   req.Timeout,
		}
		d.hasFollow = true
	}
	d.model.Status = describeTask(task.Snapshot(), "", false, false)
	d.refreshLocked()
	go d.watch(task)
	return nil
}

func (d *Desktop) watch(task *core.Task) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-task.Done():
			out, err := task.Wait(context.Background())
			d.post(func() { d.complete(task, out, err) })
			return
		case <-tick.C:
			snap := task.Snapshot()
			d.post(func() { d.observe(task, snap) })
		}
	}
}

func (d *Desktop) observe(task *core.Task, snap core.Snapshot) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.task != task || d.closing {
		return
	}
	current, _, _ := progressDetails(snap, nil)
	d.model.Percent = snap.Percent
	d.model.ShowProgress = snap.State == core.Queued || snap.State == core.Running || snap.State == core.Finalizing
	d.model.Status = describeTask(snap, current, d.cancelAsked, d.cancelAccepted)
	d.refreshLocked()
}

func (d *Desktop) complete(task *core.Task, out core.Outcome, waitErr error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.task != task {
		return
	}
	d.task = nil
	d.model.ShowProgress = false
	d.model.Percent = -1
	if waitErr != nil {
		d.model.Status = operationName(d.inflight.Operation) + " failed. The task result was not available."
		d.finishLocked(false)
		return
	}
	if out.Problem != core.PasswordIssue {
		d.model.ClearPassword = true
	}
	if out.State == core.Failed && out.Problem == core.ConfirmationNeeded && !d.closing {
		d.pending = d.inflight
		d.inflight = core.Request{}
		d.pendingKind = promptBudget
		d.hasFollow = false
		d.follow = core.Request{}
		d.model.PromptTitle = "Confirm the archive size"
		d.model.PromptBody = "This archive is larger than the usual limit. Continuing checks the size and free space again."
		d.model.PromptConfirm = "Continue"
		d.model.Status = d.model.PromptTitle
		d.model.Lines = nil
		d.refreshLocked()
		return
	}
	currentSnap := core.Snapshot{Operation: out.Operation, State: out.State, Percent: -1}
	_, files, complete := progressDetails(currentSnap, &out)
	status, lines := describeOutcome(out, files, complete)
	d.model.Status = status
	d.model.Lines = lines
	if out.Operation == core.List && out.State == core.Succeeded {
		d.model.Archive = d.inflight.Archive
		d.model.Rows = rowsFrom(out.Entries)
	}
	follow := d.hasFollow && out.State == core.Succeeded && out.Published && out.Operation == core.Compress && !d.closing
	d.finishLocked(follow)
}

func (d *Desktop) finishLocked(follow bool) {
	next := d.follow
	if !follow {
		next = core.Request{}
	}
	d.inflight = core.Request{}
	d.follow = core.Request{}
	d.hasFollow = false
	d.cancelAsked = false
	if d.closing {
		d.model.ShouldClose = true
		d.refreshLocked()
		return
	}
	if follow {
		_ = d.submitLocked(next)
		return
	}
	d.refreshLocked()
}

func (d *Desktop) clearPromptLocked() {
	d.model.PromptTitle = ""
	d.model.PromptBody = ""
	d.model.PromptConfirm = ""
}

func (d *Desktop) refreshLocked() {
	busy := d.task != nil
	asking := d.pendingKind != promptNone
	d.model.Busy = busy
	d.model.CanCancel = busy
	d.model.CanAct = d.svc != nil && !d.startupBlocked && !busy && !asking
	d.model.CanExtract = d.model.CanAct && d.model.Archive != ""
	d.model.Prompt = d.pendingKind
	d.model.StartupBlocked = d.startupBlocked
}
