package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/r404r/mygo7z/internal/engine"
)

func (s *Service) compress(ctx context.Context, t *Task, req Request, out *Outcome) {
	original, err := os.Lstat(req.Archive)
	if err == nil && (!req.ReplaceArchive || !original.Mode().IsRegular()) {
		out.fail(TargetExists)
		return
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		out.fail(PublicationFailed)
		return
	}
	work, err := s.store.Begin(t.view.ID, filepath.Dir(req.Archive), engine.ArchiveWork)
	if err != nil {
		out.fail(RecoveryNeeded)
		return
	}
	defer closeWork(work, out)
	stage := filepath.Join(work.Path(), "archive.partial")
	res, err := s.runner.Add(ctx, stage, engine.AddOptions{
		SourceDir: req.SourceDir, Inputs: req.Inputs, Format: req.Format, Level: req.Level,
		Password: req.Password, EncryptHeaders: req.EncryptHeaders,
		ExcludePaths:  work.ArchiveExclusions(req.SourceDir, req.Archive),
		ListDirectory: work.Path(),
		OnProgress:    t.fileProgress(req.Password),
	}, t.progress)
	t.finalize()
	out.record("compress", res)
	out.classify(ctx, res, err, req.Password)
	if out.State != Succeeded {
		return
	}
	if !t.beginPublish(ctx) {
		out.State = interrupted(ctx.Err())
		return
	}
	out.Published, err = work.PublishArchive(filepath.Base(stage), filepath.Base(req.Archive), original)
	if err != nil {
		out.fail(publishProblem(err))
	}
}

func closeWork(work *engine.Workspace, out *Outcome) {
	if err := work.Close(); err != nil {
		out.fail(RecoveryNeeded)
	}
}

func publishProblem(err error) Problem {
	switch {
	case errors.Is(err, engine.ErrTargetExists):
		return TargetExists
	case errors.Is(err, engine.ErrRecovery):
		return RecoveryNeeded
	case errors.Is(err, engine.ErrHardLinksUnsupported):
		return HardLinksUnsupported
	case errors.Is(err, engine.ErrRecoveryRecordLimit):
		return RecoveryRecordTooLarge
	default:
		return PublicationFailed
	}
}
