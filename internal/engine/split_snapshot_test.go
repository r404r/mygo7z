package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSplitSnapshotChecksCombinedSpaceBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenWorkStore(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	work, err := store.Begin(strings.Repeat("a", 32), dir, ExtractWork)
	if err != nil {
		t.Fatal(err)
	}
	defer work.Close()
	for _, name := range []string{"test.7z.001", "test.7z.002"} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, 64), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	available := func(string) (uint64, error) { return 127, nil }
	if _, err := work.snapshot(t.Context(), filepath.Join(dir, "test.7z.001"), available); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("two 64-byte files must exceed the 127-byte limit: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(work.Path(), "input")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory should not exist: %v", err)
	}
}
