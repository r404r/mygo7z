package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestObservedProgressFrames(t *testing.T) {
	var got []ProgressUpdate
	password := NewPassword("sample-password")
	chunks := []string{
		"  0%\b\b  13% + 目录/确认 🌱.txt", "\b\b  28% 2 + with space.txt \b",
		"  39% 1 + abbreviated . name.txt\b", "  52% + note-sample-password.txt\b",
		"  61% 4 Removing archive.txt\r", "  69% + misleading.txt\b",
		"  81% + bad\x1bname\b", "  92% + " + strings.Repeat("x", consoleLimit) + "\b",
		"\nWARNING detail\r\n",
	}
	verified := map[string]bool{
		"目录/确认 🌱.txt": true, "with space.txt ": true,
		"abbreviated . name.txt": true, "note-sample-password.txt": true, "bad\x1bname": true,
	}
	d := diagnosticOutput{
		output: limitedOutput{limit: consoleLimit},
		reportProgress: func(update ProgressUpdate) {
			got = append(got, update)
		},
		currentFile: func(tail string) string {
			name := progressFile(tail, "+")
			if verified[name] {
				return password.PublicFileName(name)
			}
			return ""
		},
	}
	for _, chunk := range chunks {
		d.Write([]byte(chunk))
	}
	d.flush()
	want := []ProgressUpdate{
		{0, ""}, {13, "目录/确认 🌱.txt"}, {28, "with space.txt "}, {39, ""},
		{52, ""}, {61, ""}, {69, ""}, {81, ""}, {92, ""},
	}
	if !slices.Equal(got, want) || strings.TrimSpace(d.output.text()) != "WARNING detail" {
		t.Fatalf("progress=%v diagnostics=%q", got, d.output.text())
	}
	if got := progressFile(" 1 - 长文件 🍃.bin", "-"); got != "长文件 🍃.bin" {
		t.Fatalf("verify extraction frame: %q", got)
	}
}

func TestCategorizedWarningFiles(t *testing.T) {
	const (
		missing = "没有 🧾.txt"
		spaces  = "缺尾空格.txt "
		denied  = "无权限 🔒.txt"
		private = "sample-password.txt"
	)
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "recursive"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, paths := addObservedPaths(source, []string{missing, spaces, denied, private, "unverified_name.txt", "recursive"}, false)
	scan := func(lines, count string) string {
		return "Scanning drive\n\n" + scanWarningHeading + "\n\n" + lines + "\n" + warningSeparator + "\nScan WARNINGS: " + count + "\n"
	}
	opener := "\n" + openWarningHeading + "\n\n" + denied + " : errno=13 : Accès refusé\n" + warningSeparator + "\nWARNING: Cannot open 1 file\n"
	row := missing + " : errno=2 : 文件不存在"
	for _, tc := range []struct {
		label     string
		output    string
		truncated bool
		want      []string
		complete  bool
	}{
		{"counted CRLF, trailing space and duplicate", strings.ReplaceAll(scan(row+"\n"+row+"\n"+spaces+" : errno=2 : gone", "3"), "\n", "\r\n"), false, []string{missing, spaces}, true},
		{"scan and open", scan(row, "1") + opener, false, []string{missing, denied}, true},
		{"unknown path", scan(row+"\nother.txt : errno=2 : gone", "2"), false, []string{missing}, false},
		{"lossy console spelling", scan(row+"\nunverified_name.txt : errno=2 : gone", "2"), false, []string{missing}, false},
		{"password overlap", scan(row+"\n"+private+" : errno=2 : gone", "2"), false, []string{missing}, false},
		{"ambiguous separator", scan(row+" : errno=2 : gone", "1"), false, nil, false},
		{"wrong count", scan(row, "2"), false, []string{missing}, false},
		{"truncation", scan(row, "1"), true, []string{missing}, false},
		{"missing footer", scanWarningHeading + "\n\n" + row + "\n", false, []string{missing}, false},
		{"unknown warning", "WARNING: " + missing + "\n", false, nil, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got, complete := warningFiles(tc.output, tc.truncated, paths, NewPassword("sample-password"))
			if !reflect.DeepEqual(got, tc.want) || complete != tc.complete {
				t.Fatalf("warning files=%q complete=%t; want %q %t", got, complete, tc.want, tc.complete)
			}
		})
	}
}

func TestWarningFilesBound(t *testing.T) {
	var paths []string
	var stdout strings.Builder
	fmt.Fprintln(&stdout, scanWarningHeading)
	for index := range maxWarningFiles + 1 {
		name := fmt.Sprintf("unavailable-%d.txt", index)
		paths = append(paths, name)
		fmt.Fprintf(&stdout, "%s : errno=2 : unavailable\n", name)
	}
	fmt.Fprintln(&stdout, warningSeparator)
	fmt.Fprintf(&stdout, "Scan WARNINGS: %d\n", len(paths))
	_, confirmed := addObservedPaths(t.TempDir(), paths, false)
	names, complete := warningFiles(stdout.String(), false, confirmed, Password{})
	if !slices.Equal(names, paths[:maxWarningFiles]) || complete {
		t.Fatalf("got %d names, complete=%t", len(names), complete)
	}
}

func TestProgressRequiresKnownExactFile(t *testing.T) {
	source := t.TempDir()
	name := "确认 🌱.txt"
	if err := os.WriteFile(filepath.Join(source, name), []byte("ordinary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "recursive"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, _ := addObservedPaths(source, []string{name, "missing"}, true); len(got) != 1 {
		t.Fatalf("direct file candidates = %#v", got)
	} else if _, ok := got[name]; !ok {
		t.Fatal("known direct name was not available")
	}
	if got, _ := addObservedPaths(source, []string{name, "recursive"}, true); len(got) != 0 {
		t.Fatalf("recursive source provided unverified progress names: %#v", got)
	}
	_, confirmed := addObservedPaths(source, []string{name, "explicit_missing.txt"}, false)
	if _, ok := confirmed["explicit_missing.txt"]; !ok {
		t.Fatal("exact direct input containing an underscore was not available")
	}
	if got := NewPassword("[REDACTED]").PublicFileName("name [REDACTED].txt"); got != "" {
		t.Fatal("a password identical to the redaction placeholder was exposed as a name")
	}
	matches := extractProgressFiles([]Selection{{Path: name}, {Path: "empty/", Directory: true}})
	if _, exact := matches[name]; len(matches) != 1 || !exact {
		t.Fatalf("extraction file candidates = %#v", matches)
	}
}
