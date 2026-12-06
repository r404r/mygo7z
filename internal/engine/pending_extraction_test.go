package engine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestExtractPendingReportsMissingTaskLog(t *testing.T) {
	f := setupExtractRecovery(t, OverwriteReplace, true)
	txn := f.record(t)
	id := f.work.record.ID
	f.checkPending(t)
	f.gap(t, txn)
	// Move only the primary task log. The independent record, both backups,
	// and the visible partial result remain on their original volumes.
	name := filepath.Join(f.state, id+".json")
	if err := os.Rename(name, filepath.Join(f.state, "saved-task-log")); err != nil {
		t.Fatal(err)
	}

	store := f.restart(t)
	for boot := 1; boot <= 2; boot++ {
		report, err := store.Recover()
		if !errors.Is(err, ErrRecovery) || !slices.Equal(report.Blocked, []string{id}) ||
			len(report.Issues) != 1 || len(report.Cleaned) != 0 {
			t.Fatalf("boot %d: recovery = %#v, %v", boot, report, err)
		}
		issue := report.Issues[0]
		if issue != (RecoveryIssue{ID: id, State: RecoveryUnverified,
			Workspace: f.work.Path(), Destination: f.target("")}) {
			t.Fatalf("boot %d: missing or unverified location %#v", boot, issue)
		}
		recoveryCheck(t, f.target("a.txt"), "new a")
		recoveryAbsent(t, f.target("b.txt"))
		recoveryCheck(t, filepath.Join(f.parent, txn.Files[0].Backup), "old a")
		recoveryCheck(t, filepath.Join(f.parent, txn.Files[1].Backup), "old b")
		recoveryAbsent(t, name)
		t.Logf("boot %d: task, owned workspace and destination reported; output and both backups unchanged", boot)
		if boot == 1 {
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store = reopenRecoveryStore(t, f.state)
		}
	}
}

func (f extractRecoveryFixture) checkPending(t *testing.T) {
	t.Helper()
	issue := RecoveryIssue{ID: f.work.record.ID}
	f.store.locatePending(&issue)
	if issue.Workspace != f.work.Path() || issue.Destination != f.target("") {
		t.Fatalf("pending record does not identify the owned workspace and destination: %#v", issue)
	}
}

func (f extractRecoveryFixture) checkRetired(t *testing.T) {
	t.Helper()
	recoveryAbsent(t, f.work.Path())
	id := f.work.record.ID
	recoveryAbsent(t, filepath.Join(f.state, id+pendingSuffix))
	recoveryAbsent(t, filepath.Join(f.state, id+".json"))
}

func TestExtractPendingWriteFailureLeavesTargetsUntouched(t *testing.T) {
	f := setupExtractRecovery(t, OverwriteReplace, true)
	id := f.work.record.ID
	name := filepath.Join(f.state, id+pendingSuffix)
	if err := os.Mkdir(name, 0o700); err != nil {
		t.Fatal(err)
	}
	published, preserve, err := f.plan.Publish()
	if published || !preserve || !errors.Is(err, ErrRecovery) {
		t.Fatalf("blocked pending write: published=%v preserve=%v err=%v", published, preserve, err)
	}
	record, err := readWorkRecord(f.store.root, id+".json")
	if err != nil || record.Phase != publishing || record.Extraction == nil {
		t.Fatalf("primary record missing after pending write failed: %#v, %v", record, err)
	}
	recoveryCheck(t, f.target("a.txt"), "old a")
	recoveryCheck(t, f.target("b.txt"), "old b")
	recoveryAbsent(t, f.target("dir"))
	for _, file := range record.Extraction.Files[:2] {
		recoveryAbsent(t, filepath.Join(f.parent, file.Backup))
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	recoveredTwice(t, f.restart(t), id)
	f.checkRetired(t)
}

func TestExtractPendingCreationInterrupted(t *testing.T) {
	for _, point := range []string{"writing", "primary-without-pending", "both-before-first-change", "older-primary-with-partial-output"} {
		t.Run(point, func(t *testing.T) {
			f := setupExtractRecovery(t, OverwriteReplace, true)
			id := f.work.record.ID
			if point != "writing" {
				txn := f.record(t)
				f.checkPending(t)
				if point == "older-primary-with-partial-output" {
					f.gap(t, txn)
				}
			}
			if point == "primary-without-pending" || point == "older-primary-with-partial-output" {
				// A main log on its own is valid both before the pending
				// rename and for interrupted tasks from the older format.
				if err := f.store.root.Remove(id + pendingSuffix); err != nil {
					t.Fatal(err)
				}
			}
			recoveredTwice(t, f.restart(t), id)
			f.checkRetired(t)
			recoveryCheck(t, f.target("a.txt"), "old a")
			recoveryCheck(t, f.target("b.txt"), "old b")
			recoveryAbsent(t, f.target("dir"))
		})
	}
}

func TestExtractPendingCleanupInterrupted(t *testing.T) {
	for _, phase := range []workPhase{published, rolledBack} {
		for _, point := range []string{"terminal-record", "workspace-removed", "pending-removed"} {
			t.Run(string(phase)+"/"+point, func(t *testing.T) {
				f := setupExtractRecovery(t, OverwriteReplace, true)
				txn := f.record(t)
				f.checkPending(t)
				var undo []func() error
				if err := txn.install(f.work, &undo); err != nil {
					t.Fatal(err)
				}
				want := "new "
				if phase == rolledBack {
					if err := f.work.revertExtraction(); err != nil {
						t.Fatal(err)
					}
					want = "old "
				}
				if err := f.work.mark(phase); err != nil {
					t.Fatal(err)
				}
				id := f.work.record.ID
				if point != "terminal-record" {
					if err := f.work.parent.RemoveAll(workName(id)); err != nil {
						t.Fatal(err)
					}
				}
				if point == "pending-removed" {
					if err := f.work.removePending(); err != nil {
						t.Fatal(err)
					}
				}
				recoveredTwice(t, f.restart(t), id)
				f.checkRetired(t)
				recoveryCheck(t, f.target("a.txt"), want+"a")
				recoveryCheck(t, f.target("b.txt"), want+"b")
				if phase == published {
					recoveryCheck(t, f.target("dir/entry.txt"), "entry")
				} else {
					recoveryAbsent(t, f.target("dir"))
				}
			})
		}
	}
}

func TestExtractPendingNormalCompletionCleansBothRecords(t *testing.T) {
	for _, point := range []string{"published", "synchronous-rollback"} {
		t.Run(point, func(t *testing.T) {
			mode := OverwriteReplace
			if point == "synchronous-rollback" {
				mode = OverwriteRenameNew
			}
			f := setupExtractRecovery(t, mode, true)
			if point == "synchronous-rollback" {
				// The first incoming file can be installed; the second
				// alternate path has been claimed since preflight.
				recoveryWrite(t, f.target("b_1.txt"), "later")
			}
			published, keep, err := f.plan.Publish()
			if point == "synchronous-rollback" {
				if published || keep || !errors.Is(err, ErrTargetExists) || f.work.record.Phase != rolledBack {
					t.Fatalf("rollback: published=%v keep=%v err=%v", published, keep, err)
				}
				recoveryCheck(t, f.target("a.txt"), "old a")
				recoveryCheck(t, f.target("b.txt"), "old b")
				recoveryCheck(t, f.target("b_1.txt"), "later")
				recoveryAbsent(t, f.target("a_1.txt"))
			} else {
				if !published || keep || err != nil {
					t.Fatalf("publish: published=%v keep=%v err=%v", published, keep, err)
				}
				recoveryCheck(t, f.target("a.txt"), "new a")
				recoveryCheck(t, f.target("b.txt"), "new b")
			}
			f.checkPending(t)
			if err := f.work.Close(); err != nil {
				t.Fatal(err)
			}
			f.checkRetired(t)
			report, err := f.store.Recover()
			if err != nil || len(report.Cleaned) != 0 || len(report.Issues) != 0 {
				t.Fatalf("completed task left records: %#v, %v", report, err)
			}
		})
	}
}

func TestExtractPendingDoesNotUseUnownedWorkspace(t *testing.T) {
	f := setupExtractRecovery(t, OverwriteReplace, true)
	txn := f.record(t)
	f.gap(t, txn)
	id := f.work.record.ID
	if err := f.store.root.Remove(id + ".json"); err != nil {
		t.Fatal(err)
	}
	displaced := filepath.Join(f.parent, "original-stage")
	if err := os.Rename(f.work.Path(), displaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.work.Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(f.work.Path(), "foreign.txt")
	recoveryWrite(t, foreign, "keep")
	report, err := f.restart(t).Recover()
	if !errors.Is(err, ErrRecovery) || !slices.Equal(report.Issues, []RecoveryIssue{{ID: id, State: RecoveryUnverified}}) {
		t.Fatalf("unowned workspace should be blocked without claiming its locations: %#v, %v", report, err)
	}
	recoveryCheck(t, foreign, "keep")
	recoveryCheck(t, f.target("a.txt"), "new a")
	recoveryAbsent(t, f.target("b.txt"))
	recoveryCheck(t, filepath.Join(displaced, "backup-0"), "old a")
	recoveryCheck(t, filepath.Join(displaced, "backup-1"), "old b")
}
