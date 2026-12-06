package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxPublicFileName = 4096
	maxObservedPaths  = 100000
	maxWarningFiles   = 256
)

// PublicFileName filters an already identified name for use in task status.
// A name that would contain a password is suppressed in full.
func (p Password) PublicFileName(name string) string {
	if name == "" || len(name) > maxPublicFileName || !utf8.ValidString(name) ||
		strings.ContainsFunc(name, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
		}) {
		return ""
	}
	if p.value != "" {
		quoted := strconv.Quote(p.value)
		if strings.Contains(name, p.value) || strings.Contains(name, quoted[1:len(quoted)-1]) {
			return ""
		}
	}
	return name
}

func progressFile(tail, action string) string {
	body, ok := strings.CutPrefix(tail, " ")
	if !ok {
		return ""
	}
	if first, rest, found := strings.Cut(body, " "); found && len(first) <= 20 && decimal(first) {
		body = rest
	}
	name, ok := strings.CutPrefix(body, action+" ")
	// 26.06 inserts this marker when shortening the middle of a path.
	if !ok || strings.Contains(name, " . ") {
		return ""
	}
	return name
}

func decimal(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// A recursive input can introduce names whose spelling has not been checked.
// Only direct regular files can confirm add progress. Exact warning paths
// containing underscores are usable only when the inputs cannot recurse.
func addObservedPaths(source string, inputs []string, progress bool) (files, warnings map[string]struct{}) {
	if len(inputs) > maxObservedPaths {
		return nil, nil
	}
	warnings = make(map[string]struct{}, len(inputs))
	if progress {
		files = make(map[string]struct{}, len(inputs))
	}
	onlyExplicit := true
	for _, input := range inputs {
		name := filepath.Clean(input)
		if !plainSelectedName(name) {
			onlyExplicit = false
			continue
		}
		warnings[name] = struct{}{}
		if !onlyExplicit {
			continue
		}
		info, err := os.Lstat(filepath.Join(source, name))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil || !info.Mode().IsRegular():
			onlyExplicit = false
		case progress:
			files[name] = struct{}{}
		}
	}
	if !onlyExplicit {
		// The console can turn a descendant's newline into an underscore.
		for name := range warnings {
			if strings.ContainsRune(name, '_') {
				delete(warnings, name)
			}
		}
		files = nil
	}
	return files, warnings
}

func extractProgressFiles(selection []Selection) map[string]struct{} {
	if len(selection) > maxObservedPaths {
		return nil
	}
	files := make(map[string]struct{}, len(selection))
	for _, item := range selection {
		if !item.Directory {
			files[item.Path] = struct{}{}
		}
	}
	return files
}

func plainSelectedName(name string) bool {
	return name != "." && filepath.IsLocal(name) && !strings.ContainsRune(name, '"') &&
		(Password{}).PublicFileName(name) != ""
}

const (
	scanWarningHeading = "Scan WARNINGS for files and folders:"
	openWarningHeading = "WARNINGS for files:"
	warningSeparator   = "----------------"
)

// The console prints these counted groups at the end of Add's stdout. Match
// only explicit request paths with a verified errno boundary, independent of
// the localized message. Preserve useful names from a partial group but never
// report a complete list when any record or the group footer is uncertain.
func warningFiles(output string, truncated bool, selected map[string]struct{}, password Password) ([]string, bool) {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	var names []string
	seen := make(map[string]struct{})
	complete, started, inGroup, needCount := !truncated, false, false, false
	var scan bool
	var rowCount int
	seenScan, seenOpen := false, false
	for _, line := range lines {
		switch {
		case line == "":
		case !inGroup && !needCount && line == scanWarningHeading && !seenScan && !seenOpen:
			started, inGroup, scan, seenScan = true, true, true, true
			rowCount = 0
		case !inGroup && !needCount && line == openWarningHeading && !seenOpen:
			started, inGroup, scan, seenOpen = true, true, false, true
			rowCount = 0
		case inGroup && line == warningSeparator:
			inGroup, needCount = false, true
		case inGroup:
			rowCount++
			name := warningFileName(line)
			_, selectedName := selected[name]
			name = password.PublicFileName(name)
			if !selectedName || name == "" {
				complete = false
				continue
			}
			if _, duplicate := seen[name]; !duplicate {
				if len(names) == maxWarningFiles {
					complete = false
					continue
				}
				names = append(names, name)
				seen[name] = struct{}{}
			}
		case needCount:
			complete = matchesWarningCount(line, scan, rowCount) && complete
			needCount = false
		case started:
			complete = false
		}
	}
	return names, complete && len(names) != 0 && !inGroup && !needCount
}

func warningFileName(line string) string {
	name, rest, found := strings.Cut(line, " : errno=")
	if !found || strings.Contains(rest, " : errno=") {
		return ""
	}
	code, reason, found := strings.Cut(rest, " : ")
	if !found || !decimal(code) || reason == "" {
		return ""
	}
	return name
}

func matchesWarningCount(line string, scan bool, count int) bool {
	if count == 0 {
		return false
	}
	n := strconv.Itoa(count)
	if scan {
		return line == "Scan WARNINGS: "+n
	}
	word := " files"
	if count == 1 {
		word = " file"
	}
	return line == "WARNING: Cannot open "+n+word
}

// PublicWarningFiles returns a detached, bounded set suitable for the task
// outcome, including when the Engine implementation is a substitute.
func PublicWarningFiles(result Result, password Password) ([]string, bool) {
	var names []string
	seen := make(map[string]struct{})
	complete := result.UnprocessedFilesComplete && !result.Truncated
	for _, name := range result.UnprocessedFiles[:min(len(result.UnprocessedFiles), maxWarningFiles)] {
		name = password.PublicFileName(name)
		if name == "" {
			complete = false
			continue
		}
		if _, duplicate := seen[name]; !duplicate {
			names = append(names, name)
			seen[name] = struct{}{}
		}
	}
	return names, complete && len(names) != 0 && len(result.UnprocessedFiles) <= maxWarningFiles
}
