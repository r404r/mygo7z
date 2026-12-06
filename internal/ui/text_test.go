package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r404r/mygo7z/internal/core"
)

func TestProgressDetailsReadsStructuredFields(t *testing.T) {
	unknown, files, complete := progressDetails(core.Snapshot{Operation: core.Extract, State: core.Running, Percent: -1}, nil)
	if unknown != "" || files != nil || complete {
		t.Fatalf("unknown progress returned %q %v %v", unknown, files, complete)
	}
	named, _, _ := progressDetails(core.Snapshot{Operation: core.Extract, State: core.Running, Percent: 40, CurrentFile: "文档 🌱.txt"}, nil)
	if named != "文档 🌱.txt" {
		t.Fatal(named)
	}
	out := &core.Outcome{
		State: core.Warning, Published: false,
		UnprocessedFiles: []string{"遗漏 🧾.txt", "other.txt"}, UnprocessedFilesComplete: false,
	}
	_, listed, done := progressDetails(core.Snapshot{}, out)
	if done || len(listed) != 2 || listed[0] != "遗漏 🧾.txt" {
		t.Fatalf("partial list %#v %v", listed, done)
	}
	listed[0] = "changed"
	if out.UnprocessedFiles[0] != "遗漏 🧾.txt" {
		t.Fatal("progress details aliased the outcome slice")
	}
	body, err := os.ReadFile(filepath.Join(sourceDir(t), "details.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CurrentFile", "UnprocessedFiles", "UnprocessedFilesComplete"} {
		if !strings.Contains(string(body), name) {
			t.Fatalf("details.go does not name %s", name)
		}
	}
	status := describeTask(core.Snapshot{Operation: core.Extract, State: core.Running, Percent: 40}, named, false, false)
	if !strings.Contains(status, "文档 🌱.txt") || !strings.Contains(status, "40%") {
		t.Fatal(status)
	}
	blind := describeTask(core.Snapshot{Operation: core.Test, State: core.Running, Percent: -1}, "", false, false)
	if !strings.Contains(blind, "Progress is unavailable") || strings.Contains(blind, "%") {
		t.Fatal(blind)
	}
	held := describeTask(core.Snapshot{Operation: core.Compress, State: core.Finalizing}, "", true, false)
	if !strings.Contains(held, "not accepted") {
		t.Fatal(held)
	}
	warning, lines := describeOutcome(core.Outcome{Operation: core.Compress, State: core.Warning, Published: true}, []string{"missing.txt"}, true)
	if !strings.Contains(warning, "warnings") || strings.Contains(warning, "Nothing was published") || len(lines) != 1 || lines[0] != "missing.txt" {
		t.Fatalf("%q %v", warning, lines)
	}
	partial, partialLines := describeOutcome(core.Outcome{Operation: core.Compress, State: core.Warning, Published: false}, []string{"遗漏 🧾.txt"}, false)
	if !strings.Contains(partial, "Nothing was published") || !strings.Contains(partial, "not fully reported") || len(partialLines) != 1 || partialLines[0] != "遗漏 🧾.txt" {
		t.Fatalf("%q %v", partial, partialLines)
	}
	if strings.Contains(strings.ToLower(partial), "succeeded") {
		t.Fatal(partial)
	}
	unpublished, emptyLines := describeOutcome(core.Outcome{Operation: core.Compress, State: core.Warning, Published: false}, nil, false)
	if !strings.Contains(unpublished, "Nothing was published") || !strings.Contains(unpublished, "not fully reported") || emptyLines != nil {
		t.Fatalf("%q %v", unpublished, emptyLines)
	}
}

func TestStatusCopyCoversStatesAndProblems(t *testing.T) {
	for _, state := range []core.State{core.Queued, core.Running, core.Finalizing, core.Succeeded, core.Warning, core.Failed, core.Canceled, core.TimedOut} {
		var text string
		switch state {
		case core.Queued, core.Running, core.Finalizing:
			text = describeTask(core.Snapshot{Operation: core.Test, State: state, Percent: -1}, "", false, false)
		default:
			text, _ = describeOutcome(core.Outcome{Operation: core.Test, State: state, Problem: core.EngineFailure}, nil, false)
		}
		if text == "" || strings.Contains(text, "7-Zip") || strings.Contains(text, "-slt") {
			t.Fatalf("%s: %q", state, text)
		}
	}
	for _, problem := range []core.Problem{
		core.InvalidRequest, core.EngineFailure, core.PasswordIssue, core.UnsafeArchive,
		core.QuotaExceeded, core.ConfirmationNeeded, core.InsufficientSpace, core.TargetExists,
		core.PublicationFailed, core.HardLinksUnsupported, core.RecoveryRecordTooLarge, core.RecoveryNeeded,
	} {
		text := problemText(problem)
		if text == "" || text == "The task failed." || strings.Contains(text, "7-Zip") {
			t.Fatalf("%s: %q", problem, text)
		}
	}
}

func TestSourceInputsUseACommonParent(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.txt")
	second := filepath.Join(dir, "nested", "b.txt")
	if err := os.MkdirAll(filepath.Dir(second), 0o700); err != nil {
		t.Fatal(err)
	}
	base, inputs, err := sourceInputs([]string{first, second, first})
	if err != nil || base != dir || len(inputs) != 2 || inputs[0] != "a.txt" || inputs[1] != filepath.Join("nested", "b.txt") {
		t.Fatalf("%s %v %v", base, inputs, err)
	}
	if _, _, err := sourceInputs(nil); err == nil {
		t.Fatal("empty source was accepted")
	}
	if _, _, err := sourceInputs([]string{"bad\nname"}); err == nil {
		t.Fatal("broken path was accepted")
	}
}

func TestArchiveExtensionAndSizes(t *testing.T) {
	if withArchiveExtension("/tmp/Archive.ZIP", "ZIP") != "/tmp/Archive.ZIP" {
		t.Fatal("zip extension was duplicated")
	}
	if withArchiveExtension("/tmp/notes", "7z") != "/tmp/notes.7z" {
		t.Fatal(withArchiveExtension("/tmp/notes", "7z"))
	}
	if formatSize(nil) != "—" {
		t.Fatal(formatSize(nil))
	}
	n := uint64(1234567)
	if formatSize(&n) != "1,234,567" {
		t.Fatal(formatSize(&n))
	}
	if !validLevel(5) || validLevel(2) || !validPassword("你好") || validPassword("a\nb") {
		t.Fatal("level or password check drifted")
	}
}
