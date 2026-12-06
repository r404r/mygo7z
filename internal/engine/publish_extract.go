package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const extractedDir = "extracted"

type filePublication struct {
	source string
	target string
	backup string
	old    fs.FileInfo
}

// ExtractionPlan holds the target choices made before invoking the engine.
type ExtractionPlan struct {
	work  *Workspace
	base  string
	old   fs.FileInfo
	dirs  []string
	files []filePublication
	items map[string]Item
}

func (w *Workspace) PlanExtraction(base string, inventory Inventory, overwrite Overwrite) (*ExtractionPlan, error) {
	if w.record.Kind != ExtractWork || !localBase(base) || w.owned() != nil {
		return nil, ErrPublish
	}
	root := w.parent
	plan := &ExtractionPlan{work: w, base: base, items: make(map[string]Item, len(inventory.Items))}
	if info, err := root.Lstat(base); errors.Is(err, os.ErrNotExist) {
		plan.dirs = append(plan.dirs, base)
	} else if err != nil || !info.IsDir() {
		return nil, ErrTargetExists
	} else {
		plan.old = info
		id, err := directoryID(root, base)
		parentVolume, _, _ := strings.Cut(w.record.ParentID, ":")
		targetVolume, _, _ := strings.Cut(id, ":")
		if err != nil || parentVolume != targetVolume {
			return nil, ErrPublish
		}
	}

	reserved := make(map[string]bool, len(inventory.Items))
	for _, item := range inventory.Items {
		plan.items[item.Name] = item
		reserved[targetKey(item.Name, runtime.GOOS)] = true
	}
	for _, item := range inventory.Items {
		target := filepath.Join(base, filepath.FromSlash(item.Name))
		info, err := root.Lstat(target)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if item.Directory {
				plan.dirs = append(plan.dirs, target)
				continue
			}
			info = nil
		case err != nil:
			return nil, ErrTargetExists
		case item.Directory && info.IsDir():
			continue
		case item.Directory || !info.Mode().IsRegular():
			return nil, ErrTargetExists
		}
		move := filePublication{
			source: filepath.Join(workName(w.record.ID), extractedDir, filepath.FromSlash(item.Name)),
			target: target, old: info,
		}
		if info != nil {
			switch overwrite {
			case OverwriteSkip:
				continue
			case OverwriteReplace:
				move.backup = filepath.Join(workName(w.record.ID), fmt.Sprintf("backup-%d", len(plan.files)))
			case OverwriteRenameNew, OverwriteRenameOld:
				alternate, err := plan.alternate(item.Name, reserved)
				if err != nil {
					return nil, err
				}
				if overwrite == OverwriteRenameNew {
					move.target, move.old = alternate, nil
				} else {
					move.backup = alternate
				}
			default:
				return nil, ErrRequest
			}
		}
		plan.files = append(plan.files, move)
	}
	return plan, nil
}

func (p *ExtractionPlan) alternate(name string, reserved map[string]bool) (string, error) {
	extension := path.Ext(name)
	if extension == path.Base(name) {
		extension = ""
	}
	stem := strings.TrimSuffix(name, extension)
	for index := 1; index <= len(reserved)+10000; index++ {
		alternate := fmt.Sprintf("%s_%d%s", stem, index, extension)
		key := targetKey(alternate, runtime.GOOS)
		if reserved[key] {
			continue
		}
		target := filepath.Join(p.base, filepath.FromSlash(alternate))
		if _, err := p.work.parent.Lstat(target); errors.Is(err, os.ErrNotExist) {
			reserved[key] = true
			return target, nil
		} else if err != nil {
			return "", ErrPublish
		}
	}
	return "", ErrPublish
}

func (p *ExtractionPlan) Stage() (string, error) {
	name := filepath.Join(workName(p.work.record.ID), extractedDir)
	if p.work.owned() != nil || p.work.parent.Mkdir(name, 0o700) != nil {
		return "", ErrStaging
	}
	return filepath.Join(p.work.Path(), extractedDir), nil
}

// Validate confirms that staged output has the complete, preflighted layout.
func (p *ExtractionPlan) Validate() error {
	root, err := p.work.parent.OpenRoot(filepath.Join(workName(p.work.record.ID), extractedDir))
	if err != nil {
		return ErrUnsafeListing
	}
	defer root.Close()
	found := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, de fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		item, exists := p.items[name]
		if !exists {
			return ErrUnsafeListing
		}
		info, err := de.Info()
		if err != nil || item.Directory != info.IsDir() ||
			(!item.Directory && (!info.Mode().IsRegular() || info.Size() < 0 || uint64(info.Size()) != item.Size)) {
			return ErrUnsafeListing
		}
		found++
		return nil
	})
	if err != nil || found != len(p.items) {
		return ErrUnsafeListing
	}
	return nil
}

// Publish installs the checked output and rolls back completed steps on a
// write failure. If rollback is unsafe, recovery retains the workspace.
func (p *ExtractionPlan) Publish() (bool, bool, error) {
	w := p.work
	transaction, err := p.preparePublication()
	if err != nil {
		// A publication record may already be on disk. Let recovery
		// verify the workspace before removing it.
		return false, errors.Is(err, ErrRecovery), err
	}
	var undo []func() error
	err = transaction.install(w, &undo)
	if err == nil {
		err = transaction.sync(w)
		if err == nil {
			err = w.mark(published)
		}
		return true, err != nil, err
	}
	var rollback error
	for i := len(undo) - 1; i >= 0; i-- {
		rollback = errors.Join(rollback, undo[i]())
	}
	if rollback != nil || errors.Is(err, ErrRecovery) {
		return false, true, errors.Join(ErrRecovery, err)
	}
	if w.mark(rolledBack) != nil {
		return false, true, errors.Join(ErrRecovery, err)
	}
	return false, false, err
}

func plainParents(root *os.Root, file string) bool {
	for dir := filepath.Dir(file); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

func isSame(root *os.Root, name string, expected fs.FileInfo) bool {
	actual, err := root.Lstat(name)
	return err == nil && os.SameFile(actual, expected)
}

func removeSame(root *os.Root, name string, expected fs.FileInfo) error {
	if !plainParents(root, name) || !isSame(root, name, expected) {
		return ErrRecovery
	}
	return root.Remove(name)
}
