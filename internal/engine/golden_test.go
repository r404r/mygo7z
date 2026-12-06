package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const goldenReplayDir = "MYGO7Z_TEST_GOLDEN_REPLAY_DIR"

// The test binary can act as a child process that emits captured engine bytes.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "--supervisor-fixture" {
		os.Exit(supervisorFixture(os.Args[2:]))
	}
	if dir := os.Getenv(goldenReplayDir); dir != "" && len(os.Args) > 1 {
		capture := map[string]string{"l": "list", "a": "progress", "t": "error"}[os.Args[1]]
		if capture != "" {
			code, err := replayGolden(dir, capture)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(125)
			}
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}

func replayGolden(dir, capture string) (int, error) {
	for _, stream := range []struct {
		name string
		file *os.File
	}{{"stdout", os.Stdout}, {"stderr", os.Stderr}} {
		raw, err := os.ReadFile(filepath.Join(dir, capture+"."+stream.name+".bin"))
		if err != nil {
			return 0, err
		}
		if _, err := stream.file.Write(raw); err != nil {
			return 0, err
		}
	}

	codes, err := os.ReadFile(filepath.Join(dir, "exit-codes.txt"))
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(codes)) {
		name, value, ok := strings.Cut(line, "=")
		if ok && name == capture {
			return strconv.Atoi(strings.TrimSpace(value))
		}
	}
	return 0, fmt.Errorf("missing captured exit code for %s", capture)
}

type goldenExpectation struct {
	Entries     []Entry
	Progress    []int
	Diagnostics string
}

func TestGoldenCaptures(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{path: binary}
	for _, platform := range []string{"linux-arm64", "windows-amd64", "darwin-arm64"} {
		t.Run(platform, func(t *testing.T) {
			dir, err := filepath.Abs(filepath.Join("testdata", "golden", platform))
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "expect.json"))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) && platform == "windows-amd64" {
					if _, dirErr := os.Stat(dir); errors.Is(dirErr, os.ErrNotExist) {
						t.Skip("native capture pending")
					}
				}
				t.Fatal(err)
			}
			var want goldenExpectation
			if err := json.Unmarshal(data, &want); err != nil {
				t.Fatal(err)
			}
			if len(want.Entries) == 0 || len(want.Progress) < 2 || slices.Max(want.Progress) <= 0 ||
				want.Diagnostics == "" {
				t.Fatal("capture must include listing entries, numeric progress and a diagnostic")
			}

			t.Setenv(goldenReplayDir, dir)

			t.Run("list", func(t *testing.T) {
				entries, result, err := r.List(t.Context(), "listing.zip", Password{})
				if err != nil || result.Status != StatusSuccess || result.ExitCode != 0 ||
					result.Diagnostics != "" || len(entries) != len(want.Entries) {
					t.Fatalf("list returned %d entries, exit %d, status %s, error %v",
						len(entries), result.ExitCode, result.Status, err)
				}
				checkGoldenStdout(t, dir, "list", result)
				for i, entry := range entries {
					expected := want.Entries[i]
					if entry.Path != expected.Path || !reflect.DeepEqual(entry.Size, expected.Size) ||
						!reflect.DeepEqual(entry.PackedSize, expected.PackedSize) {
						t.Fatalf("entry %d differs in path or size", i)
					}
					for key, value := range expected.Properties {
						if actual, ok := entry.Properties[key]; !ok || actual != value {
							t.Errorf("entry %d property %q = %q, want %q", i, key, actual, value)
						}
					}
				}
				t.Logf("%d technical listing entries", len(entries))
			})

			t.Run("progress", func(t *testing.T) {
				var progress []int
				result, err := r.run(t.Context(), []string{"a"}, "", Password{}, func(n int) {
					progress = append(progress, n)
				}, nil)
				if err != nil || result.Status != StatusSuccess || result.ExitCode != 0 ||
					result.Diagnostics != "" || !slices.Equal(progress, want.Progress) {
					t.Fatalf("progress = %v, exit %d, status %s, error %v",
						progress, result.ExitCode, result.Status, err)
				}
				checkGoldenStdout(t, dir, "progress", result)
				t.Logf("%d numeric callbacks, from %d%% to %d%%", len(progress), progress[0], progress[len(progress)-1])
			})

			t.Run("error", func(t *testing.T) {
				result, err := r.Test(t.Context(), "invalid.7z", Password{}, nil)
				var exit *ExitError
				if !errors.As(err, &exit) || exit.Code != 2 || exit.Status != StatusFatal ||
					result.Status != StatusFatal || result.ExitCode != 2 {
					t.Fatalf("test returned exit %d, status %s, error %v", result.ExitCode, result.Status, err)
				}
				checkGoldenStdout(t, dir, "error", result)
				if result.Diagnostics != want.Diagnostics {
					t.Fatalf("diagnostics differ: got %q, want %q", result.Diagnostics, want.Diagnostics)
				}
				t.Logf("exit %d mapped to fatal, with %d diagnostic bytes", result.ExitCode, len(result.Diagnostics))
			})
		})
	}
}

func checkGoldenStdout(t *testing.T, dir, capture string, result Result) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, capture+".stdout.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Truncated || result.Output != string(raw) {
		t.Fatalf("%s stdout differs from the native capture", capture)
	}
}
