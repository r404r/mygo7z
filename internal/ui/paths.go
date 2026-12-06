package ui

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var errNoSource = errors.New("no source")
var errBadPath = errors.New("bad path")

// sourceInputs returns the directory Core treats as the compress root and the
// selected paths relative to it. A chosen folder is stored under its own name.
func sourceInputs(paths []string) (string, []string, error) {
	if len(paths) == 0 {
		return "", nil, errNoSource
	}
	abs := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if path == "" || !utf8.ValidString(path) || strings.ContainsAny(path, "\x00\r\n") {
			return "", nil, errBadPath
		}
		resolved, err := filepath.Abs(path)
		if err != nil {
			return "", nil, errBadPath
		}
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		abs = append(abs, resolved)
	}
	if len(abs) == 0 {
		return "", nil, errNoSource
	}
	base := filepath.Dir(abs[0])
	for _, path := range abs[1:] {
		for !pathInside(base, path) {
			next := filepath.Dir(base)
			if next == base {
				return "", nil, errBadPath
			}
			base = next
		}
	}
	inputs := make([]string, len(abs))
	for i, path := range abs {
		rel, err := filepath.Rel(base, path)
		if err != nil || !filepath.IsLocal(rel) {
			return "", nil, errBadPath
		}
		inputs[i] = rel
	}
	return base, inputs, nil
}

func pathInside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
