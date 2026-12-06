package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoverArchiveWorkspace(t *testing.T) {
	cases := []struct {
		name  string
		phase workPhase
		link  bool
	}{
		{"during-write", writing, false},
		{"before-publication", publishing, false},
		{"after-link-before-record", publishing, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent, state := t.TempDir(), t.TempDir()
			original := filepath.Join(parent, "existing.7z")
			if err := os.WriteFile(original, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			store, err := OpenWorkStore(state)
			if err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("ab", 16)
			w, err := store.Begin(id, parent, ArchiveWork)
			if err != nil {
				t.Fatal(err)
			}
			staged := filepath.Join(w.Path(), "archive.partial")
			if err := os.WriteFile(staged, []byte("archive"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := w.mark(tc.phase); err != nil {
				t.Fatal(err)
			}
			final := filepath.Join(parent, "final.7z")
			if tc.link {
				if err := os.Link(staged, final); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(w.Preserve(), store.Close()); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenWorkStore(state)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			first, err := reopened.Recover()
			if err != nil || len(first.Cleaned) != 1 || first.Cleaned[0] != id {
				t.Fatalf("first recovery: %v, %v", first, err)
			}
			second, err := reopened.Recover()
			if err != nil || len(second.Cleaned) != 0 {
				t.Fatalf("second recovery: %v, %v", second, err)
			}
			if _, err := os.Stat(w.Path()); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("archive staging directory survived recovery")
			}
			if content, err := os.ReadFile(original); err != nil || string(content) != "keep" {
				t.Fatal("recovery modified a preexisting file")
			}
			if tc.link {
				if content, err := os.ReadFile(final); err != nil || string(content) != "archive" {
					t.Fatal("recovery removed a published archive")
				}
			}
		})
	}
}

func TestRecoveryPreservesUnverifiedDirectoriesAndExtractBackups(t *testing.T) {
	for _, kind := range []WorkKind{ArchiveWork, ExtractWork} {
		t.Run(string(kind), func(t *testing.T) {
			parent, state := t.TempDir(), t.TempDir()
			store, err := OpenWorkStore(state)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			id := strings.Repeat("cd", 16)
			w, err := store.Begin(id, parent, kind)
			if err != nil {
				t.Fatal(err)
			}
			name := w.Path()
			if kind == ArchiveWork {
				if err := os.Rename(name, name+"-original"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(name, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := w.mark(publishing); err != nil {
				t.Fatal(err)
			}
			protected := filepath.Join(name, "protected")
			if err := os.WriteFile(protected, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			w.Preserve()
			for range 2 {
				report, err := store.Recover()
				if !errors.Is(err, ErrRecovery) || len(report.Blocked) != 1 || report.Blocked[0] != id {
					t.Fatalf("unsafe recovery: %v, %v", report, err)
				}
			}
			if data, err := os.ReadFile(protected); err != nil || string(data) != "keep" {
				t.Fatal("unverified data was modified")
			}
		})
	}
}
