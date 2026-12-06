package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"unicode/utf8"
)

type extractPublication struct {
	Base  string            `json:"destination"`
	Dirs  []publicationDir  `json:"directories"`
	Files []publicationFile `json:"files"`
}

type publicationDir struct {
	Target string `json:"target"`
	ID     string `json:"id"`
	Slot   string `json:"slot,omitempty"`
}

type publicationFile struct {
	Target string       `json:"target"`
	Backup string       `json:"backup,omitempty"`
	New    fileEvidence `json:"incoming"`
	Old    fileEvidence `json:"original,omitzero"`
}

type fileEvidence struct {
	ID     string      `json:"id"`
	Size   int64       `json:"size"`
	Mode   fs.FileMode `json:"mode"`
	Mtime  int64       `json:"mtime_ns"`
	SHA256 string      `json:"sha256"`
}

func readFileEvidence(root *os.Root, name string, expected ...fileEvidence) (fileEvidence, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return fileEvidence{}, err
	}
	if !info.Mode().IsRegular() {
		return fileEvidence{}, ErrRecovery
	}
	file, err := root.Open(name)
	if err != nil {
		return fileEvidence{}, err
	}
	defer file.Close()
	id, err := workObjectID(file)
	initial, statErr := file.Stat()
	if err != nil || statErr != nil || !os.SameFile(info, initial) || initial.Size() == math.MaxInt64 {
		return fileEvidence{}, ErrRecovery
	}
	evidence := fileEvidence{ID: id, Size: initial.Size(), Mode: initial.Mode(), Mtime: initial.ModTime().UnixNano()}
	if len(expected) != 0 && !slices.ContainsFunc(expected, func(want fileEvidence) bool {
		want.SHA256 = ""
		return want == evidence
	}) {
		return fileEvidence{}, ErrRecovery
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(file, initial.Size()+1))
	after, statErr := file.Stat()
	if err != nil || statErr != nil || n != initial.Size() ||
		after.Size() != initial.Size() || after.Mode() != initial.Mode() ||
		!after.ModTime().Equal(initial.ModTime()) || !isSame(root, name, initial) {
		return fileEvidence{}, ErrRecovery
	}
	evidence.SHA256 = hex.EncodeToString(digest.Sum(nil))
	return evidence, nil
}

func publicationFileSlot(id string, index int) string {
	return filepath.Join(workName(id), fmt.Sprintf("incoming-%d", index))
}

func publicationDirSlot(id string, index int) string {
	return filepath.Join(workName(id), fmt.Sprintf("directory-%d", index))
}

func publicationLink(root *os.Root, from, to string) error {
	err := root.Link(from, to)
	if unsupportedHardLink(err) {
		return errors.Join(ErrPublish, ErrHardLinksUnsupported)
	}
	return err
}

func classifyInstallError(err error) error {
	switch {
	case errors.Is(err, fs.ErrExist):
		return ErrTargetExists
	case errors.Is(err, ErrHardLinksUnsupported):
		return err
	default:
		return ErrPublish
	}
}

// preparePublication pins incoming file identities and allocates private
// directory slots. An atomic, no-replace move consumes each slot. Its presence
// distinguishes an uninstalled or reverted item from a later user deletion.
func (p *ExtractionPlan) preparePublication() (*extractPublication, error) {
	w, root := p.work, p.work.parent
	if w.record.Phase != writing || w.owned() != nil || !utf8.ValidString(w.record.Parent) {
		return nil, ErrPublish
	}
	if p.old != nil && !isSame(root, p.base, p.old) {
		return nil, ErrTargetExists
	}
	txn := &extractPublication{Base: p.base}
	dirs := map[string]bool{p.base: false}
	for _, target := range p.dirs {
		dirs[target] = true
	}
	for _, move := range p.files {
		for dir := filepath.Dir(move.target); dir != p.base && dir != "."; dir = filepath.Dir(dir) {
			if _, exists := dirs[dir]; !exists {
				dirs[dir] = false
			}
		}
	}
	names := make([]string, 0, len(dirs))
	for name := range dirs {
		names = append(names, name)
	}
	slices.Sort(names) // Ancestors precede their descendants.
	for _, target := range names {
		d := publicationDir{Target: target}
		source := target
		if dirs[target] {
			d.Slot = publicationDirSlot(w.record.ID, len(txn.Dirs))
			source = d.Slot
			if err := root.Mkdir(source, 0o755); err != nil {
				return nil, ErrPublish
			}
		} else if !plainParents(root, target) {
			return nil, ErrTargetExists
		}
		var err error
		d.ID, err = directoryID(root, source)
		if err != nil {
			return nil, ErrTargetExists
		}
		txn.Dirs = append(txn.Dirs, d)
	}
	for index, move := range p.files {
		item := publicationFile{Target: move.target, Backup: move.backup}
		var err error
		item.New, err = readFileEvidence(root, move.source)
		if err != nil {
			return nil, ErrPublish
		}
		if move.old != nil {
			if !plainParents(root, move.target) || !isSame(root, move.target, move.old) {
				return nil, ErrTargetExists
			}
			item.Old, err = readFileEvidence(root, move.target)
			if err != nil || !isSame(root, move.target, move.old) {
				return nil, ErrPublish
			}
		}
		if err := publicationLink(root, move.source, publicationFileSlot(w.record.ID, index)); err != nil {
			return nil, classifyInstallError(err)
		}
		txn.Files = append(txn.Files, item)
	}
	if !txn.valid(w.record.ID) {
		return nil, ErrPublish
	}
	stage, err := root.OpenRoot(workName(w.record.ID))
	if err != nil {
		return nil, ErrPublish
	}
	err = errors.Join(syncWorkDirectory(stage), stage.Close())
	if err != nil {
		return nil, ErrPublish
	}
	record := w.record
	record.Phase, record.Extraction = publishing, txn
	if err := w.checkpoint(record); err != nil {
		return nil, err
	}
	// The full record remains sufficient if the app stops before the pending
	// record is saved. Installation must wait until both records are durable.
	if err := w.savePending(txn.Base); err != nil {
		return nil, err
	}
	return txn, nil
}

func validEvidence(e fileEvidence) bool {
	_, err := hex.DecodeString(e.SHA256)
	return e.ID != "" && e.Size >= 0 && e.Mode.IsRegular() && err == nil && len(e.SHA256) == sha256.Size*2
}

func (p *extractPublication) valid(id string) bool {
	if !localBase(p.Base) || targetKey(p.Base, runtime.GOOS) == targetKey(workName(id), runtime.GOOS) ||
		len(p.Dirs) == 0 || p.Dirs[0].Target != p.Base {
		return false
	}
	dirs := make(map[string]bool, len(p.Dirs))
	names := make(map[string]bool, len(p.Dirs)+len(p.Files))
	add := func(name string) bool {
		key := targetKey(name, runtime.GOOS)
		if !utf8.ValidString(name) || !filepath.IsLocal(name) || filepath.Clean(name) != name || names[key] {
			return false
		}
		names[key] = true
		return true
	}
	for i, d := range p.Dirs {
		if !add(d.Target) || d.ID == "" || (i != 0 && !dirs[filepath.Dir(d.Target)]) ||
			(d.Slot != "" && d.Slot != publicationDirSlot(id, i)) {
			return false
		}
		dirs[d.Target] = true
	}
	for i, f := range p.Files {
		parent := filepath.Dir(f.Target)
		if !add(f.Target) || !dirs[parent] || !validEvidence(f.New) {
			return false
		}
		switch {
		case f.Backup == "":
			if f.Old != (fileEvidence{}) {
				return false
			}
		case !validEvidence(f.Old) || f.Old.ID == f.New.ID:
			return false
		case f.Backup == filepath.Join(workName(id), fmt.Sprintf("backup-%d", i)):
		case filepath.Dir(f.Backup) != parent || !add(f.Backup):
			return false
		}
	}
	return true
}

func (d publicationDir) matches(root *os.Root) bool {
	id, err := directoryID(root, d.Target)
	return err == nil && id == d.ID
}

func (p *extractPublication) install(w *Workspace, undo *[]func() error) error {
	root := w.parent
	for _, d := range p.Dirs {
		if !plainParents(root, d.Target) {
			return ErrTargetExists
		}
		if d.Slot == "" {
			if !d.matches(root) {
				return ErrTargetExists
			}
			continue
		}
		if err := moveExclusive(root, d.Slot, d.Target); err != nil {
			return classifyInstallError(err)
		}
		*undo = append(*undo, func() error { return d.revert(root) })
	}
	for i, f := range p.Files {
		if err := f.install(w, i, undo); err != nil {
			return err
		}
	}
	return nil
}

func (f publicationFile) backupOriginal(root *os.Root) error {
	current, err := readFileEvidence(root, f.Target, f.Old)
	if err != nil || current != f.Old {
		return ErrTargetExists
	}
	if err := publicationLink(root, f.Target, f.Backup); err != nil {
		return classifyInstallError(err)
	}
	return nil
}

func samePaths(root *os.Root, first, second string) bool {
	a, err := root.Lstat(first)
	b, otherErr := root.Lstat(second)
	return err == nil && otherErr == nil && os.SameFile(a, b)
}

func (f publicationFile) install(w *Workspace, index int, undo *[]func() error) error {
	root := w.parent
	slot := publicationFileSlot(w.record.ID, index)
	if !plainParents(root, f.Target) {
		return ErrTargetExists
	}
	revert := func() error { return f.revert(root, slot, workName(w.record.ID)) }
	if f.Backup != "" {
		if err := f.backupOriginal(root); err != nil {
			return err
		}
		*undo = append(*undo, revert)
		current, err := readFileEvidence(root, f.Target, f.Old)
		if err != nil || current != f.Old || !samePaths(root, f.Target, f.Backup) {
			return ErrRecovery
		}
		info, err := root.Lstat(f.Backup)
		if err != nil || removeSame(root, f.Target, info) != nil {
			return ErrRecovery
		}
	}
	if err := moveExclusive(root, slot, f.Target); err != nil {
		return classifyInstallError(err)
	}
	if f.Backup == "" {
		*undo = append(*undo, revert)
	}
	return nil
}

func (p *extractPublication) sync(w *Workspace) error {
	for _, d := range p.Dirs {
		dir, err := w.parent.OpenRoot(d.Target)
		if err != nil {
			return ErrRecovery
		}
		if err := errors.Join(syncWorkDirectory(dir), dir.Close()); err != nil {
			return ErrRecovery
		}
	}
	if syncWorkDirectory(w.parent) != nil {
		return ErrRecovery
	}
	return nil
}

func moveExclusive(root *os.Root, source, target string) error {
	if !plainParents(root, source) || !plainParents(root, target) {
		return ErrTargetExists
	}
	from, err := root.Open(filepath.Dir(source))
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := root.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer to.Close()
	return renameExclusive(from, filepath.Base(source), to, filepath.Base(target))
}
