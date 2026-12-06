package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/r404r/mygo7z/internal/engine"
)

// Limits bound declared extraction bytes and entries. Zero uses the
// corresponding default. Soft limits are inclusive until exceeded.
type Limits struct {
	HardBytes   uint64
	HardEntries uint64
	SoftBytes   uint64
	SoftEntries uint64
}

func (l Limits) defaults() Limits {
	if l.HardBytes == 0 {
		l.HardBytes = 8 << 30
	}
	if l.HardEntries == 0 {
		l.HardEntries = 100000
	}
	if l.SoftBytes == 0 {
		l.SoftBytes = min(l.HardBytes, 2<<30)
	}
	if l.SoftEntries == 0 {
		l.SoftEntries = min(l.HardEntries, 10000)
	}
	return l
}

func (l Limits) valid() bool {
	l = l.defaults()
	return l.SoftBytes <= l.HardBytes && l.SoftEntries <= l.HardEntries
}

func (s *Service) budget(inventory engine.Inventory, targetVolume string, confirmed bool) Problem {
	l := s.policy
	if inventory.Bytes > l.HardBytes || inventory.Count > l.HardEntries {
		return QuotaExceeded
	}
	available, err := s.space(targetVolume)
	if err != nil {
		return PublicationFailed
	}
	if inventory.Bytes > available {
		return InsufficientSpace
	}
	if !confirmed && (inventory.Bytes > l.SoftBytes || inventory.Count > l.SoftEntries) {
		return ConfirmationNeeded
	}
	return NoProblem
}

func (s *Service) extract(ctx context.Context, t *Task, req Request, out *Outcome) {
	parent := filepath.Dir(req.Destination)
	work, err := s.store.Begin(t.view.ID, parent, engine.ExtractWork)
	if err != nil {
		out.fail(RecoveryNeeded)
		return
	}
	preserve := false
	defer func() {
		t.finalize()
		if preserve {
			_ = work.Preserve()
		} else {
			closeWork(work, out)
		}
	}()

	snapshot, err := work.Snapshot(ctx, req.Archive)
	if err != nil {
		snapshotFailure(ctx, out, err)
		return
	}
	runner := s.runner
	name := strings.ToLower(filepath.Base(req.Archive))
	nested := strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")
	if nested {
		var prepared *engine.Runner
		snapshot, prepared = s.prepareTarGzip(ctx, work, snapshot, req.Password, out)
		if prepared == nil {
			return
		}
		runner = prepared
	}
	entries, result, err := runner.List(ctx, snapshot.Path, req.Password)
	out.record("preflight-list", result)
	out.classify(ctx, result, err, req.Password)
	if out.State != Succeeded {
		if out.State == Warning || errors.Is(err, engine.ErrListing) || errors.Is(err, engine.ErrListingLimit) || errors.Is(err, engine.ErrUnsafeListing) ||
			(nested && out.State == Failed && out.Problem == EngineFailure && result.ExitCode >= 0) {
			out.fail(UnsafeArchive)
		}
		return
	}
	inventory, err := engine.InspectEntries(entries)
	if err != nil {
		out.fail(UnsafeArchive)
		return
	}
	if problem := s.budget(inventory, filepath.Dir(work.Path()), req.ConfirmBudget); problem != NoProblem {
		out.fail(problem)
		return
	}
	plan, err := work.PlanExtraction(filepath.Base(req.Destination), inventory, req.Overwrite)
	if err != nil {
		out.fail(publishProblem(err))
		return
	}
	result, err = runner.VerifySelection(ctx, snapshot.Path, req.Password, inventory.Selection)
	out.record("preflight-paths", result)
	out.classify(ctx, result, err, req.Password)
	if out.State != Succeeded {
		if out.State != Canceled && out.State != TimedOut {
			out.fail(UnsafeArchive)
		}
		return
	}
	if err := snapshot.Verify(ctx); err != nil {
		snapshotFailure(ctx, out, err)
		return
	}
	stage, err := plan.Stage()
	if err != nil {
		out.fail(PublicationFailed)
		return
	}
	result, err = runner.Extract(ctx, snapshot.Path, engine.ExtractOptions{
		Destination: stage, Overwrite: engine.OverwriteSkip, Password: req.Password,
		OnProgress: t.fileProgress(req.Password), ProgressFiles: inventory.Selection,
	}, t.progress)
	out.record("extract", result)
	out.classify(ctx, result, err, req.Password)
	if out.State != Succeeded {
		return
	}
	if nested || strings.HasSuffix(name, ".7z.001") {
		if err := snapshot.Verify(ctx); err != nil {
			snapshotFailure(ctx, out, err)
			return
		}
	}
	if err := plan.Validate(); err != nil {
		out.fail(UnsafeArchive)
		return
	}
	t.finalize()
	if !t.beginPublish(ctx) {
		out.State = interrupted(ctx.Err())
		return
	}
	out.Published, preserve, err = plan.Publish()
	if err != nil {
		out.fail(publishProblem(err))
	}
}

func (s *Service) prepareTarGzip(ctx context.Context, work *engine.Workspace, snapshot engine.Snapshot, password Password, out *Outcome) (engine.Snapshot, *engine.Runner) {
	preparer, ok := s.runner.(interface {
		PrepareTarGzip(context.Context, *engine.Workspace, engine.Snapshot, Password, uint64, uint64) (engine.Snapshot, *engine.Runner, engine.Result, error)
	})
	if !ok {
		out.fail(UnsafeArchive)
		return engine.Snapshot{}, nil
	}
	available, err := s.space(filepath.Dir(work.Path()))
	if err != nil {
		out.fail(PublicationFailed)
		return engine.Snapshot{}, nil
	}
	tar, runner, result, err := preparer.PrepareTarGzip(ctx, work, snapshot, password, s.policy.HardBytes, available)
	out.record("prepare-tar", result)
	if err == nil {
		return tar, runner
	}
	var exit *engine.ExitError
	switch {
	case ctx.Err() != nil, errors.Is(err, engine.ErrPreparationLimit), errors.Is(err, engine.ErrStaging),
		errors.Is(err, engine.ErrArchiveChanged), errors.Is(err, engine.ErrNoSpace), errors.As(err, &exit):
		snapshotFailure(ctx, out, err)
	default:
		out.classify(ctx, result, err, password)
	}
	return engine.Snapshot{}, nil
}

func snapshotFailure(ctx context.Context, out *Outcome, err error) {
	if ctx.Err() != nil {
		out.State = interrupted(ctx.Err())
	} else if errors.Is(err, engine.ErrNoSpace) {
		out.fail(InsufficientSpace)
	} else if errors.Is(err, engine.ErrPreparationLimit) {
		out.fail(QuotaExceeded)
	} else if errors.Is(err, engine.ErrStaging) {
		out.fail(PublicationFailed)
	} else {
		out.fail(UnsafeArchive)
	}
}
