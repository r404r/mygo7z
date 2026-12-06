package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type extractRecoveryFixture struct {
	store  *WorkStore
	work   *Workspace
	plan   *ExtractionPlan
	parent string
	state  string
}

func setupExtractRecovery(t *testing.T, mode Overwrite, originals bool) extractRecoveryFixture {
	t.Helper()
	parent, state := t.TempDir(), t.TempDir()
	store, err := OpenWorkStore(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	w, err := store.Begin(strings.Repeat("ab", 16), parent, ExtractWork)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Preserve() })
	if originals {
		if err := os.Mkdir(filepath.Join(parent, "destination"), 0o755); err != nil {
			t.Fatal(err)
		}
		recoveryWrite(t, filepath.Join(parent, "destination", "a.txt"), "old a")
		recoveryWrite(t, filepath.Join(parent, "destination", "b.txt"), "old b")
	}
	plan, err := w.PlanExtraction("destination", Inventory{Items: []Item{
		{Name: "a.txt", Size: 5}, {Name: "b.txt", Size: 5},
		{Name: "dir", Directory: true}, {Name: "dir/entry.txt", Size: 5},
	}}, mode)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := plan.Stage()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(stage, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	recoveryWrite(t, filepath.Join(stage, "a.txt"), "new a")
	recoveryWrite(t, filepath.Join(stage, "b.txt"), "new b")
	recoveryWrite(t, filepath.Join(stage, "dir", "entry.txt"), "entry")
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	return extractRecoveryFixture{store, w, plan, parent, state}
}

func recoveryWrite(t *testing.T, name, contents string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func recoveryCheck(t *testing.T, name, contents string) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil || string(data) != contents {
		t.Fatalf("read %s = %q, %v; want %q", name, data, err, contents)
	}
}

func recoveryAbsent(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent: %v", name, err)
	}
}

func (f extractRecoveryFixture) target(name string) string {
	return filepath.Join(f.parent, "destination", name)
}

func (f extractRecoveryFixture) restart(t *testing.T) *WorkStore {
	t.Helper()
	if err := errors.Join(f.work.Preserve(), f.store.Close()); err != nil {
		t.Fatal(err)
	}
	return reopenRecoveryStore(t, f.state)
}

func reopenRecoveryStore(t *testing.T, state string) *WorkStore {
	t.Helper()
	store, err := OpenWorkStore(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func (f extractRecoveryFixture) record(t *testing.T) *extractPublication {
	t.Helper()
	txn, err := f.plan.preparePublication()
	if err != nil {
		t.Fatal(err)
	}
	record, err := readWorkRecord(f.store.root, f.work.record.ID+".json")
	if err != nil || record.Phase != publishing || record.Extraction == nil || !record.Extraction.valid(f.work.record.ID) {
		t.Fatalf("durable publishing record: %#v, %v", record, err)
	}
	for i, m := range f.plan.files {
		if txn.Files[i].Target != m.target || txn.Files[i].Backup != m.backup ||
			record.Extraction.Files[i] != txn.Files[i] {
			t.Fatalf("file %d missing target or backup evidence", i)
		}
	}
	return txn
}

func (f extractRecoveryFixture) gap(t *testing.T, txn *extractPublication) {
	t.Helper()
	var undo []func() error
	root := f.work.parent
	if err := txn.Files[0].install(f.work, 0, &undo); err != nil {
		t.Fatal(err)
	}
	second := txn.Files[1]
	if err := second.backupOriginal(root); err != nil {
		t.Fatal(err)
	}
	if err := removeSame(root, second.Target, f.plan.files[1].old); err != nil {
		t.Fatal(err)
	}
	recoveryCheck(t, f.target("a.txt"), "new a")
	recoveryAbsent(t, f.target("b.txt"))
}

func recoveredTwice(t *testing.T, store *WorkStore, id string) {
	t.Helper()
	first, err := store.Recover()
	if err != nil || !slices.Equal(first.Cleaned, []string{id}) || len(first.Blocked) != 0 {
		t.Fatalf("first recovery: %#v, %v", first, err)
	}
	second, err := store.Recover()
	if err != nil || len(second.Cleaned) != 0 || len(second.Blocked) != 0 {
		t.Fatalf("second recovery: %#v, %v", second, err)
	}
	t.Log("reopened recovery cleaned the transaction once; repeated recovery was a no-op")
}

func TestExtractPublicationRecovery(t *testing.T) {
	for _, point := range []string{
		"before-first-target-change", "after-backup", "double-file-gap-1", "double-file-gap-2",
		"recovery-interrupted", "before-published-record", "after-published-record", "rename-old-gap",
	} {
		t.Run(point, func(t *testing.T) {
			mode := OverwriteReplace
			if point == "rename-old-gap" {
				mode = OverwriteRenameOld
			}
			f := setupExtractRecovery(t, mode, true)
			txn := f.record(t)
			id := f.work.record.ID
			recoveryCheck(t, f.target("a.txt"), "old a")
			recoveryCheck(t, f.target("b.txt"), "old b")
			recoveryAbsent(t, f.target("dir"))
			store := f.store
			switch point {
			case "after-backup":
				if err := txn.Files[0].backupOriginal(f.work.parent); err != nil {
					t.Fatal(err)
				}
			case "double-file-gap-1", "double-file-gap-2", "rename-old-gap":
				f.gap(t, txn)
			case "recovery-interrupted":
				f.gap(t, txn)
				store = f.restart(t)
				record, err := readWorkRecord(store.root, id+".json")
				if err != nil {
					t.Fatal(err)
				}
				root, err := os.OpenRoot(f.parent)
				if err != nil {
					t.Fatal(err)
				}
				// The second restoration completed. Returning the first
				// incoming file to its slot left the first original path vacant.
				if err = record.Extraction.Files[1].revert(root, publicationFileSlot(id, 1), workName(id)); err != nil {
					t.Fatal(err)
				}
				first := record.Extraction.Files[0]
				if err := moveExclusive(root, first.Target, publicationFileSlot(id, 0)); err != nil {
					t.Fatal(err)
				}
				recoveryAbsent(t, f.target("a.txt"))
				recoveryCheck(t, f.target("b.txt"), "old b")
				if err = errors.Join(root.Close(), store.Close()); err != nil {
					t.Fatal(err)
				}
				store = reopenRecoveryStore(t, f.state)
			case "before-published-record", "after-published-record":
				var undo []func() error
				if err := txn.install(f.work, &undo); err != nil {
					t.Fatal(err)
				}
				if point == "after-published-record" {
					if err := txn.sync(f.work); err != nil {
						t.Fatal(err)
					}
					if err := f.work.mark(published); err != nil {
						t.Fatal(err)
					}
				}
			}
			if store == f.store {
				store = f.restart(t)
			}
			recoveredTwice(t, store, id)
			recoveryAbsent(t, f.work.Path())
			if point == "after-published-record" {
				recoveryCheck(t, f.target("a.txt"), "new a")
				recoveryCheck(t, f.target("b.txt"), "new b")
				recoveryCheck(t, f.target("dir/entry.txt"), "entry")
			} else {
				recoveryCheck(t, f.target("a.txt"), "old a")
				recoveryCheck(t, f.target("b.txt"), "old b")
				recoveryAbsent(t, f.target("a_1.txt"))
				recoveryAbsent(t, f.target("b_1.txt"))
				recoveryAbsent(t, f.target("dir"))
			}
		})
	}
}

func TestExtractPublicationProtectsLaterChanges(t *testing.T) {
	for _, change := range []string{"new-file", "in-place", "deleted-after-install", "changed-backup", "parent-replaced"} {
		t.Run(change, func(t *testing.T) {
			f := setupExtractRecovery(t, OverwriteReplace, true)
			txn := f.record(t)
			f.gap(t, txn)
			target, backup := f.target("a.txt"), filepath.Join(f.parent, txn.Files[0].Backup)
			wantTarget, wantBackup := "new a", "old a"
			switch change {
			case "new-file":
				next := f.target("next")
				recoveryWrite(t, next, "later")
				if err := os.Rename(next, target); err != nil {
					t.Fatal(err)
				}
				wantTarget = "later"
			case "in-place":
				info, err := os.Stat(target)
				if err != nil {
					t.Fatal(err)
				}
				recoveryWrite(t, target, "later")
				if err := os.Chtimes(target, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
				wantTarget = "later"
			case "deleted-after-install":
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
				wantTarget = ""
			case "changed-backup":
				recoveryWrite(t, backup, "changed backup")
				wantBackup = "changed backup"
			case "parent-replaced":
				if err := os.Rename(f.target(""), filepath.Join(f.parent, "moved")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(f.target(""), 0o755); err != nil {
					t.Fatal(err)
				}
				recoveryWrite(t, target, "later")
				wantTarget = "later"
			}
			store := f.restart(t)
			for range 2 {
				report, err := store.Recover()
				if !errors.Is(err, ErrRecovery) || len(report.Issues) != 1 || len(report.Cleaned) != 0 {
					t.Fatalf("expected blocked recovery, got %#v, %v", report, err)
				}
				issue := report.Issues[0]
				wantPath, backupPath := target, backup
				if change == "parent-replaced" {
					wantPath, backupPath = f.target(""), ""
				}
				if issue.State != RecoveryConflict || issue.Destination != f.target("") ||
					issue.Target != wantPath || issue.Backup != backupPath || issue.Workspace != f.work.Path() {
					t.Fatalf("unhelpful recovery issue: %#v", issue)
				}
				recoveryAbsent(t, f.target("b.txt"))
				recoveryCheck(t, filepath.Join(f.parent, txn.Files[1].Backup), "old b")
				recoveryCheck(t, backup, wantBackup)
				if wantTarget == "" {
					recoveryAbsent(t, target)
				} else {
					recoveryCheck(t, target, wantTarget)
				}
			}
		})
	}
}

func TestExtractPublicationNewDestination(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("later-file=%v", changed), func(t *testing.T) {
			f := setupExtractRecovery(t, OverwriteSkip, false)
			txn := f.record(t)
			recoveryAbsent(t, f.target(""))
			var undo []func() error
			if err := txn.install(f.work, &undo); err != nil {
				t.Fatal(err)
			}
			if changed {
				recoveryWrite(t, f.target("dir/personal.txt"), "keep")
			}
			store := f.restart(t)
			if !changed {
				recoveredTwice(t, store, f.work.record.ID)
				recoveryAbsent(t, f.target(""))
				return
			}
			result, err := store.Recover()
			if !errors.Is(err, ErrRecovery) || len(result.Issues) != 1 ||
				result.Issues[0].Target != f.target("dir") || result.Issues[0].State != RecoveryConflict {
				t.Fatalf("expected a directory conflict: %#v, %v", result, err)
			}
			recoveryCheck(t, f.target("dir/personal.txt"), "keep")
			recoveryCheck(t, f.target("a.txt"), "new a")
		})
	}
}

func TestExtractPublicationLargeRecord(t *testing.T) {
	f := setupExtractRecovery(t, OverwriteReplace, true)
	txn := f.record(t)
	record := f.work.record
	txn.Files = nil
	for i := range 1000 {
		txn.Files = append(txn.Files, publicationFile{
			Target: filepath.Join(txn.Base, fmt.Sprintf("entry-%04d.txt", i)),
			New: fileEvidence{
				ID: fmt.Sprintf("device:%04d", i), Size: 1, Mode: 0o600,
				SHA256: strings.Repeat("1", 64),
			},
		})
	}
	if !txn.valid(record.ID) {
		t.Fatal("the large ordinary-path record should be valid")
	}
	if err := f.store.save(record); err != nil {
		t.Fatal(err)
	}
	name := record.ID + ".json"
	info, err := f.store.root.Stat(name)
	if err != nil || info.Size() <= 64<<10 {
		t.Fatalf("fixture should exceed the old record limit: %v, %v", info, err)
	}
	got, err := readWorkRecord(f.store.root, name)
	if err != nil || got.Extraction == nil || !got.Extraction.valid(record.ID) ||
		len(got.Extraction.Files) != 1000 {
		t.Fatalf("could not read the complete large publication record: %v", err)
	}
	t.Logf("read %d-byte journal with %d file records", info.Size(), len(got.Extraction.Files))
}
