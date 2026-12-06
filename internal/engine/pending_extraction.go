package engine

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const (
	pendingSuffix    = ".pending"
	maxPendingRecord = 256 << 10
)

// A pending record locates an interrupted extraction if its task log goes
// missing. It deliberately carries no instructions for changing output files.
type pendingExtraction struct {
	ID          string `json:"id"`
	Parent      string `json:"parent"`
	ParentID    string `json:"parent_id"`
	WorkspaceID string `json:"workspace_id"`
	Destination string `json:"destination"`
}

func (w *Workspace) savePending(destination string) error {
	record := pendingExtraction{
		ID: w.record.ID, Parent: w.record.Parent, ParentID: w.record.ParentID,
		WorkspaceID: w.record.ObjectID, Destination: destination,
	}
	buf, err := json.Marshal(record)
	if err != nil || len(buf) > maxPendingRecord {
		return ErrRecovery
	}
	return w.store.writeRecord(record.ID+pendingSuffix, buf)
}

func (s *WorkStore) locatePending(issue *RecoveryIssue) {
	name := issue.ID + pendingSuffix
	info, err := s.root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	file, err := s.root.Open(name)
	if err != nil {
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxPendingRecord+1))
	var pending pendingExtraction
	if err != nil || len(data) > maxPendingRecord || json.Unmarshal(data, &pending) != nil ||
		pending.ID != issue.ID || !filepath.IsAbs(pending.Parent) ||
		pending.ParentID == "" || pending.WorkspaceID == "" || !localBase(pending.Destination) {
		return
	}
	parent, err := os.OpenRoot(pending.Parent)
	if err != nil {
		return
	}
	defer parent.Close()
	w := Workspace{parent: parent, record: workRecord{
		ID: pending.ID, Parent: pending.Parent, ParentID: pending.ParentID, ObjectID: pending.WorkspaceID,
	}}
	if w.owned() == nil {
		issue.Workspace = w.Path()
		issue.Destination = filepath.Join(pending.Parent, pending.Destination)
	}
}

func (w *Workspace) removePending() error {
	name := w.record.ID + pendingSuffix
	info, err := w.store.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	// Retire the pending record only after the workspace is gone. A crash
	// between removing it and the task log leaves the task log discoverable.
	if err != nil || !info.Mode().IsRegular() || syncWorkDirectory(w.parent) != nil {
		return ErrRecovery
	}
	if err := w.store.root.Remove(name); err != nil || syncWorkDirectory(w.store.root) != nil {
		return ErrRecovery
	}
	return nil
}
