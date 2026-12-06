package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var (
	ErrStaging              = errors.New("could not prepare or clean archive staging")
	ErrRecovery             = errors.New("archive recovery needs attention")
	ErrPublish              = errors.New("could not publish archive output")
	ErrHardLinksUnsupported = errors.New("output filesystem does not support hard links")
	ErrRecoveryRecordLimit  = errors.New("archive publication recovery record is too large")
	ErrTargetExists         = errors.New("output target already exists")
	ErrStoreBusy            = errors.New("archive recovery store is in use")
)

type WorkKind string

const (
	ArchiveWork WorkKind = "archive"
	ExtractWork WorkKind = "extract"
)

type workPhase string

const (
	preparing  workPhase = "preparing"
	writing    workPhase = "writing"
	publishing workPhase = "publishing"
	published  workPhase = "published"
	rolledBack workPhase = "rolled_back"
)

// Limit recovery input and reject a publication that cannot be recorded before
// touching any targets. Long paths can exhaust this bound before the entry quota.
const maxWorkRecord = 128 << 20

type workRecord struct {
	ID         string              `json:"id"`
	Parent     string              `json:"parent"`
	ParentID   string              `json:"parent_id"`
	ObjectID   string              `json:"object_id,omitempty"`
	Kind       WorkKind            `json:"kind"`
	Phase      workPhase           `json:"phase"`
	Extraction *extractPublication `json:"extraction,omitempty"`
}

// WorkStore holds the exclusive lock on the application's recovery directory.
// Its owner serializes recovery and archive operations.
type WorkStore struct {
	root *os.Root
	lock *os.File
}

type Recovery struct {
	Cleaned []string
	Blocked []string
	Issues  []RecoveryIssue
}

// RecoveryIssue locates the evidence kept for a blocked task. Target and Backup
// are populated for individual conflicts that can be attributed to a validated record.
type RecoveryIssue struct {
	ID          string
	State       string
	Destination string
	Workspace   string
	Target      string
	Backup      string
}

const (
	RecoveryUnverified = "unverified_record"
	RecoveryConflict   = "publication_evidence_changed"
	RecoveryIncomplete = "rollback_incomplete"
)

func OpenWorkStore(directory string) (*WorkStore, error) {
	if directory == "" || os.MkdirAll(directory, 0o700) != nil {
		return nil, ErrRecovery
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, ErrRecovery
	}
	file, err := root.OpenFile(".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		root.Close()
		return nil, ErrRecovery
	}
	if err := lockWorkStore(file); err != nil {
		file.Close()
		root.Close()
		return nil, ErrStoreBusy
	}
	return &WorkStore{root: root, lock: file}, nil
}

func (s *WorkStore) Close() error {
	return errors.Join(s.lock.Close(), s.root.Close())
}

func validWorkID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 32 && err == nil && id == strings.ToLower(id)
}

func workName(id string) string { return ".mygo7z-work-" + id }

func (s *WorkStore) save(record workRecord) error {
	buf, err := json.Marshal(record)
	if err != nil {
		return ErrRecovery
	}
	if len(buf) > maxWorkRecord {
		return errors.Join(ErrPublish, ErrRecoveryRecordLimit)
	}
	return s.writeRecord(record.ID+".json", buf)
}

func (s *WorkStore) writeRecord(name string, buf []byte) error {
	temp := ".write-" + rand.Text()
	file, err := s.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return ErrRecovery
	}
	defer s.root.Remove(temp)
	_, writeErr := file.Write(buf)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err == nil {
		err = s.root.Rename(temp, name)
	}
	if err == nil {
		err = syncWorkDirectory(s.root)
	}
	if err != nil {
		return ErrRecovery
	}
	return nil
}

func readWorkRecord(root *os.Root, name string) (workRecord, error) {
	var record workRecord
	file, err := root.Open(name)
	if err != nil {
		return record, ErrRecovery
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxWorkRecord+1))
	if err != nil || len(data) > maxWorkRecord || json.Unmarshal(data, &record) != nil ||
		!validWorkID(record.ID) || record.ID+".json" != name || !filepath.IsAbs(record.Parent) ||
		record.ParentID == "" || (record.Kind != ArchiveWork && record.Kind != ExtractWork) {
		return record, ErrRecovery
	}
	switch record.Phase {
	case preparing, writing, publishing, published, rolledBack:
		return record, nil
	default:
		return record, ErrRecovery
	}
}

func (s *WorkStore) Recover() (Recovery, error) {
	var summary Recovery
	dir, err := s.root.Open(".")
	if err != nil {
		return summary, ErrRecovery
	}
	names, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return summary, ErrRecovery
	}
	tasks := make(map[string]struct{})
	for _, name := range names {
		id, ok := strings.CutSuffix(name.Name(), ".json")
		if !ok {
			id, ok = strings.CutSuffix(name.Name(), pendingSuffix)
		}
		if ok && validWorkID(id) {
			tasks[id] = struct{}{}
		}
	}
	ids := make([]string, 0, len(tasks))
	for id := range tasks {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		issue := RecoveryIssue{ID: id, State: RecoveryUnverified}
		if err := s.recoverTask(&issue); err != nil {
			summary.Blocked = append(summary.Blocked, id)
			summary.Issues = append(summary.Issues, issue)
		} else {
			summary.Cleaned = append(summary.Cleaned, id)
		}
	}
	if len(summary.Blocked) != 0 {
		return summary, ErrRecovery
	}
	return summary, nil
}

func (s *WorkStore) recoverTask(issue *RecoveryIssue) error {
	record, err := readWorkRecord(s.root, issue.ID+".json")
	if err != nil {
		s.locatePending(issue)
		return ErrRecovery
	}
	issue.Workspace = filepath.Join(record.Parent, workName(record.ID))
	return s.recoverRecord(record, issue)
}

func (s *WorkStore) recoverRecord(record workRecord, issue *RecoveryIssue) error {
	parent, err := os.OpenRoot(record.Parent)
	if err != nil {
		return ErrRecovery
	}
	defer parent.Close()
	w := &Workspace{store: s, record: record, parent: parent}
	if record.Kind == ExtractWork && record.Phase == publishing {
		if record.Extraction == nil || !record.Extraction.valid(record.ID) || w.owned() != nil {
			return ErrRecovery
		}
		issue.Destination = filepath.Join(record.Parent, record.Extraction.Base)
		if err := w.recoverExtraction(issue); err != nil {
			return err
		}
	}
	return w.remove()
}

// Workspace is a private directory on the output filesystem.
type Workspace struct {
	store  *WorkStore
	record workRecord
	parent *os.Root
}

func directoryID(root *os.Root, name string) (string, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", ErrRecovery
	}
	dir, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	opened, err := dir.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", ErrRecovery
	}
	return workObjectID(dir)
}

func (s *WorkStore) Begin(id, parentPath string, kind WorkKind) (*Workspace, error) {
	if !validWorkID(id) || (kind != ArchiveWork && kind != ExtractWork) {
		return nil, ErrStaging
	}
	parentPath, err := filepath.EvalSymlinks(parentPath)
	if err != nil {
		return nil, ErrStaging
	}
	parentPath, err = filepath.Abs(parentPath)
	if err != nil {
		return nil, ErrStaging
	}
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		return nil, ErrStaging
	}
	idParent, err := directoryID(parent, ".")
	if err != nil {
		parent.Close()
		return nil, ErrStaging
	}
	w := &Workspace{s, workRecord{ID: id, Parent: parentPath, ParentID: idParent, Kind: kind, Phase: preparing}, parent}
	if err := s.save(w.record); err != nil {
		parent.Close()
		return nil, err
	}
	name := workName(id)
	if err := parent.Mkdir(name, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			_ = s.root.Remove(id + ".json")
		}
		parent.Close()
		return nil, ErrStaging
	}
	w.record.ObjectID, err = directoryID(parent, name)
	if err == nil {
		err = parent.WriteFile(filepath.Join(name, ".owner"), []byte(id), 0o600)
	}
	if err == nil {
		err = w.mark(writing)
	}
	if err != nil {
		_ = w.Close()
		return nil, ErrStaging
	}
	return w, nil
}

func (w *Workspace) Path() string {
	return filepath.Join(w.record.Parent, workName(w.record.ID))
}

// ArchiveExclusions prevents a selected directory from including its own
// staging data or the archive it is replacing.
func (w *Workspace) ArchiveExclusions(sourceDir, target string) []string {
	resolved, err := filepath.EvalSymlinks(sourceDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, name := range []string{w.Path(), filepath.Join(w.record.Parent, filepath.Base(target))} {
		relative, err := filepath.Rel(resolved, name)
		if err == nil && filepath.IsLocal(relative) && relative != "." {
			names = append(names, relative)
		}
	}
	return names
}

func (w *Workspace) mark(phase workPhase) error {
	next := w.record
	next.Phase = phase
	if phase == published || phase == rolledBack {
		next.Extraction = nil
	}
	return w.checkpoint(next)
}

func (w *Workspace) checkpoint(next workRecord) error {
	if err := w.store.save(next); err != nil {
		return err
	}
	w.record = next
	return nil
}

func (w *Workspace) owned() error {
	id, err := directoryID(w.parent, ".")
	if err != nil || id != w.record.ParentID {
		return ErrRecovery
	}
	id, err = directoryID(w.parent, workName(w.record.ID))
	if err != nil {
		return err
	}
	if w.record.ObjectID == "" || id != w.record.ObjectID {
		return ErrRecovery
	}
	marker, err := w.parent.Open(filepath.Join(workName(w.record.ID), ".owner"))
	if err != nil {
		return ErrRecovery
	}
	defer marker.Close()
	data, err := io.ReadAll(io.LimitReader(marker, 33))
	if err != nil || string(data) != w.record.ID {
		return ErrRecovery
	}
	return nil
}

func (w *Workspace) remove() error {
	if err := w.owned(); err == nil {
		if err := w.parent.RemoveAll(workName(w.record.ID)); err != nil {
			return ErrRecovery
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrRecovery
	}
	if w.record.Kind == ExtractWork {
		if err := w.removePending(); err != nil {
			return err
		}
	}
	err := w.store.root.Remove(w.record.ID + ".json")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrRecovery
	}
	return nil
}

func (w *Workspace) Close() error {
	if w.record.Kind == ExtractWork && w.record.Phase == publishing {
		return errors.Join(ErrRecovery, w.Preserve())
	}
	return errors.Join(w.remove(), w.parent.Close())
}

// Preserve closes the handle and keeps recovery material for inspection.
func (w *Workspace) Preserve() error { return w.parent.Close() }

// PublishArchive atomically publishes the completed archive from its staging
// directory. The returned flag records publication even if journaling fails.
func (w *Workspace) PublishArchive(staged, target string, original fs.FileInfo) (bool, error) {
	if w.record.Kind != ArchiveWork || !localBase(staged) || !localBase(target) || w.owned() != nil {
		return false, ErrPublish
	}
	source := filepath.Join(workName(w.record.ID), staged)
	info, err := w.parent.Lstat(source)
	if err != nil || !info.Mode().IsRegular() {
		return false, ErrPublish
	}
	if existing, err := w.parent.Lstat(target); err == nil {
		if original == nil || !existing.Mode().IsRegular() || !os.SameFile(existing, original) {
			return false, ErrTargetExists
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, ErrPublish
	} else if original != nil {
		return false, ErrTargetExists
	}
	file, err := w.parent.OpenFile(source, os.O_RDWR, 0)
	if err != nil {
		return false, ErrPublish
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return false, ErrPublish
	}
	if err := w.mark(publishing); err != nil {
		return false, err
	}
	if original != nil {
		err = w.parent.Rename(source, target)
	} else {
		err = publicationLink(w.parent, source, target)
	}
	if errors.Is(err, os.ErrExist) {
		return false, ErrTargetExists
	}
	if err != nil {
		if errors.Is(err, ErrHardLinksUnsupported) {
			return false, err
		}
		return false, ErrPublish
	}
	if err := syncWorkDirectory(w.parent); err != nil {
		return true, ErrRecovery
	}
	return true, w.mark(published)
}

func localBase(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Base(name) == name
}
