package engine

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

type filePublicationState struct {
	installed    bool
	needsRestore bool
	hasBackup    bool
}

func observedFile(root *os.Root, name string, expected ...fileEvidence) (fileEvidence, error) {
	file, err := readFileEvidence(root, name, expected...)
	if errors.Is(err, fs.ErrNotExist) {
		return fileEvidence{}, nil
	}
	return file, err
}

func (f publicationFile) state(root *os.Root, slot string) (filePublicationState, error) {
	var state filePublicationState
	pending, err := observedFile(root, slot, f.New)
	if err != nil || (pending.ID != "" && pending != f.New) {
		return state, ErrRecovery
	}
	target, err := observedFile(root, f.Target, f.New, f.Old)
	if err != nil {
		return state, ErrRecovery
	}
	if f.Backup != "" {
		backup, err := observedFile(root, f.Backup, f.Old)
		if err != nil || (backup.ID != "" && backup != f.Old) {
			return state, ErrRecovery
		}
		state.hasBackup = backup.ID != ""
	}
	switch {
	case pending.ID == "" && target == f.New:
		state.installed = true
		state.needsRestore = f.Backup != ""
	case pending.ID != "" && target.ID == "":
		state.needsRestore = f.Backup != ""
	case pending.ID != "" && f.Backup != "" && target == f.Old:
		// The original was never moved or has already been restored.
	default:
		return state, ErrRecovery
	}
	if state.needsRestore && !state.hasBackup {
		return state, ErrRecovery
	}
	return state, nil
}

func (f publicationFile) revert(root *os.Root, slot, workspace string) error {
	state, err := f.state(root, slot)
	if err != nil || (!state.installed && !state.needsRestore && !state.hasBackup) {
		return err
	}
	if !plainParents(root, f.Target) || (f.Backup != "" && !plainParents(root, f.Backup)) {
		return ErrRecovery
	}
	if state.installed {
		if err := moveExclusive(root, f.Target, slot); err != nil {
			return err
		}
	}
	if state.needsRestore {
		if err := publicationLink(root, f.Backup, f.Target); err != nil {
			return err
		}
	}
	if state.hasBackup && filepath.Dir(f.Backup) != workspace {
		// The rename-old backup is in the visible destination. Remove the
		// extra name only once both names identify the verified original.
		current, err := readFileEvidence(root, f.Target, f.Old)
		if err != nil || current != f.Old || !samePaths(root, f.Target, f.Backup) {
			return ErrRecovery
		}
		return root.Remove(f.Backup)
	}
	return nil
}

func observedDirectory(root *os.Root, name string) (string, error) {
	id, err := directoryID(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return id, err
}

func (d publicationDir) installed(root *os.Root) (bool, error) {
	actual, err := observedDirectory(root, d.Target)
	if err != nil {
		return false, err
	}
	if d.Slot == "" {
		if actual != d.ID {
			return false, ErrRecovery
		}
		return false, nil
	}
	pending, err := observedDirectory(root, d.Slot)
	switch {
	case err != nil:
		return false, err
	case pending == "" && actual == d.ID:
		return true, nil
	case pending == d.ID && actual == "":
		return false, nil
	default:
		return false, ErrRecovery
	}
}

func (d publicationDir) revert(root *os.Root) error {
	if !plainParents(root, d.Target) {
		return ErrRecovery
	}
	installed, err := d.installed(root)
	if err != nil || !installed {
		return err
	}
	dir, err := root.Open(d.Target)
	if err != nil {
		return err
	}
	names, err := dir.Readdirnames(1)
	dir.Close()
	if len(names) != 0 || !errors.Is(err, io.EOF) {
		return ErrRecovery
	}
	return moveExclusive(root, d.Target, d.Slot)
}

// Check the whole transaction before reverting any part of it. A changed
// target, backup or parent leaves the workspace available for inspection.
func (p *extractPublication) inspect(root *os.Root, id string, issue *RecoveryIssue) error {
	paths := make(map[string]bool, len(p.Dirs)+len(p.Files))
	for _, d := range p.Dirs {
		paths[targetKey(d.Target, runtime.GOOS)] = true
	}
	for _, f := range p.Files {
		paths[targetKey(f.Target, runtime.GOOS)] = true
	}
	for _, d := range p.Dirs {
		installed, err := d.installed(root)
		if err != nil || (installed && !knownDirectoryEntries(root, d.Target, paths)) {
			issue.Target = d.Target
			return ErrRecovery
		}
	}
	for i, f := range p.Files {
		if _, err := f.state(root, publicationFileSlot(id, i)); err != nil {
			issue.Target, issue.Backup = f.Target, f.Backup
			return ErrRecovery
		}
	}
	return nil
}

func knownDirectoryEntries(root *os.Root, target string, paths map[string]bool) bool {
	dir, err := root.Open(target)
	if err != nil {
		return false
	}
	defer dir.Close()
	for {
		names, err := dir.Readdirnames(64)
		for _, name := range names {
			if !paths[targetKey(filepath.Join(target, name), runtime.GOOS)] {
				return false
			}
		}
		if err != nil {
			return errors.Is(err, io.EOF)
		}
	}
}

func (w *Workspace) recoverExtraction(issue *RecoveryIssue) error {
	txn, root := w.record.Extraction, w.parent
	err := txn.inspect(root, w.record.ID, issue)
	if err != nil {
		issue.State = RecoveryConflict
	} else {
		issue.State = RecoveryIncomplete
		err = w.revertExtraction()
		var conflict *recoveryPathError
		if errors.As(err, &conflict) {
			issue.Target, issue.Backup = conflict.target, conflict.backup
		}
		if err == nil {
			err = w.mark(rolledBack)
		}
	}
	if issue.Target != "" {
		issue.Target = filepath.Join(w.record.Parent, issue.Target)
	}
	if issue.Backup != "" {
		issue.Backup = filepath.Join(w.record.Parent, issue.Backup)
	}
	return err
}

type recoveryPathError struct{ target, backup string }

func (*recoveryPathError) Error() string { return ErrRecovery.Error() }

func (w *Workspace) revertExtraction() error {
	txn, root := w.record.Extraction, w.parent
	for i := len(txn.Files) - 1; i >= 0; i-- {
		f := txn.Files[i]
		if err := f.revert(root, publicationFileSlot(w.record.ID, i), workName(w.record.ID)); err != nil {
			return &recoveryPathError{f.Target, f.Backup}
		}
	}
	for i := len(txn.Dirs) - 1; i >= 0; i-- {
		d := txn.Dirs[i]
		if d.Slot == "" {
			continue
		}
		installed, err := d.installed(root)
		if err != nil || (installed && d.revert(root) != nil) {
			return &recoveryPathError{target: d.Target}
		}
	}
	return nil
}
