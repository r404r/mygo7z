package engine

import (
	"cmp"
	"context"
	"errors"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var ErrUnsafeListing = errors.New("archive paths or entry metadata could not be verified")

// Selection is an exact archive leaf to check against the engine. An empty
// directory is a leaf. Parent directory names are implied by their leaves.
type Selection struct {
	Path      string
	Directory bool
}

// VerifySelection checks names with a case-sensitive literal include list.
// 7-Zip's console can substitute underscores for control characters in its
// listing. A displayed name must also match the name used by the engine.
// The archive is a private snapshot so its temporary list shares its lifetime.
func (r *Runner) VerifySelection(ctx context.Context, archive string, password Password, selection []Selection) (Result, error) {
	if len(selection) == 0 {
		return Result{ExitCode: 0, Status: StatusSuccess}, nil
	}
	names := make([]string, 0, len(selection))
	wanted := make(map[string]bool, len(selection))
	for _, entry := range selection {
		name := entry.Path
		if entry.Directory {
			name += string(filepath.Separator)
		}
		names = append(names, name)
		wanted[entry.Path] = true
	}
	list, err := writeNames(names, false, filepath.Dir(archive))
	if err != nil {
		return failed(err)
	}
	defer os.Remove(list)
	entries, result, err := r.list(ctx, archive, password, []string{"-ssc", "-imw-@" + list})
	if err != nil {
		return result, err
	}
	for _, entry := range entries {
		if !wanted[entry.Path] {
			result.Status = StatusFailed
			return result, ErrUnsafeListing
		}
		delete(wanted, entry.Path)
	}
	if len(wanted) != 0 {
		result.Status = StatusFailed
		return result, ErrUnsafeListing
	}
	return result, nil
}

// Item is a normalized, checked path in the extraction target.
type Item struct {
	Name      string // slash-separated, relative to the destination
	Directory bool
	Size      uint64
}

// Inventory includes explicit entries and the directories implied by them.
type Inventory struct {
	Items     []Item
	Selection []Selection
	Bytes     uint64
	Count     uint64
}

// InspectEntries rejects listings whose critical path, type or size cannot be
// established. It does not trust a file extension to identify its type.
func InspectEntries(entries []Entry) (Inventory, error) {
	return inspectEntries(entries, runtime.GOOS)
}

func inspectEntries(entries []Entry, goos string) (Inventory, error) {
	items := make(map[string]Item)
	explicit := make(map[string]Selection)
	parents := make(map[string]bool)
	var inventory Inventory
	seenRoot := false
	for _, entry := range entries {
		isDir, valid := entryDirectory(entry)
		name, validName := normalizeEntry(entry.Path, goos)
		if !valid || !validName || entry.Size == nil || (isDir && *entry.Size != 0) {
			return Inventory{}, ErrUnsafeListing
		}
		inventory.Count++
		if name == "." {
			if !isDir || seenRoot {
				return Inventory{}, ErrUnsafeListing
			}
			seenRoot = true
			continue
		}
		key := targetKey(name, goos)
		if old, exists := items[key]; exists && (old.Name != name || old.Directory != isDir) {
			return Inventory{}, ErrUnsafeListing
		}
		if _, exists := explicit[key]; exists {
			return Inventory{}, ErrUnsafeListing
		}
		if math.MaxUint64-inventory.Bytes < *entry.Size {
			return Inventory{}, ErrUnsafeListing
		}
		inventory.Bytes += *entry.Size
		items[key] = Item{name, isDir, *entry.Size}
		explicit[key] = Selection{entry.Path, isDir}

		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			key := targetKey(dir, goos)
			if item, exists := items[key]; exists && (!item.Directory || item.Name != dir) {
				return Inventory{}, ErrUnsafeListing
			}
			items[key] = Item{Name: dir, Directory: true}
			parents[key] = true
		}
	}
	for key, item := range items {
		inventory.Items = append(inventory.Items, item)
		if original, ok := explicit[key]; ok && !parents[key] {
			inventory.Selection = append(inventory.Selection, original)
		}
	}
	slices.SortFunc(inventory.Items, func(a, b Item) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(inventory.Selection, func(a, b Selection) int { return cmp.Compare(a.Path, b.Path) })
	// Directory creation also consumes resources when directories were implicit.
	inventory.Count = max(inventory.Count, uint64(len(inventory.Items)))
	return inventory, nil
}

func entryDirectory(entry Entry) (isDir, valid bool) {
	props := entry.Properties
	for _, field := range []string{"Symbolic Link", "Hard Link", "Reparse", "Alternate Stream"} {
		if props[field] != "" && props[field] != "-" {
			return false, false
		}
	}
	folder := props["Folder"]
	if folder != "" && folder != "+" && folder != "-" {
		return false, false
	}
	isDir, valid = folder == "+", folder != ""
	for _, field := range []string{"Mode", "Attributes"} {
		tokens := strings.Fields(props[field])
		if len(tokens) == 0 {
			continue
		}
		if field == "Attributes" && strings.ContainsRune(tokens[0], 'L') {
			return false, false
		}
		last := tokens[len(tokens)-1]
		var dir bool
		switch {
		case len(last) == 10 && strings.ContainsRune("-d0lbcps", rune(last[0])):
			if !strings.ContainsRune("-d0", rune(last[0])) {
				return false, false
			}
			dir = last[0] == 'd'
		case field == "Attributes" && strings.ContainsRune(tokens[0], 'D'):
			dir = true
		case field == "Attributes" && (valid || strings.ContainsAny(tokens[0], "ARHSCN")):
			dir = isDir
		default:
			return false, false
		}
		if valid && dir != isDir {
			return false, false
		}
		isDir, valid = dir, true
	}
	return isDir, valid
}

func normalizeEntry(name, goos string) (string, bool) {
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", false
	}
	// Check portable absolute and traversal spellings even on Unix.
	portable := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(portable, "/") || strings.Contains(strings.SplitN(portable, "/", 2)[0], ":") {
		return "", false
	}
	for part := range strings.SplitSeq(portable, "/") {
		if part == ".." {
			return "", false
		}
	}
	if goos == "windows" {
		name = portable
	}
	for strings.HasPrefix(name, "./") {
		name = strings.TrimPrefix(name, "./")
	}
	name = strings.TrimSuffix(name, "/")
	if name == "." || name == "" && portable == "./" {
		return ".", true
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || (goos == "windows" && !windowsName(part)) {
			return "", false
		}
	}
	return name, true
}

func windowsName(name string) bool {
	if strings.ContainsAny(name, `<>:"|?*`) || strings.TrimRight(name, " .") != name {
		return false
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	for _, family := range []string{"COM", "LPT"} {
		if n, ok := strings.CutPrefix(base, family); ok && slices.Contains([]string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³"}, n) {
			return false
		}
	}
	return true
}

func targetKey(name, goos string) string {
	switch goos {
	case "windows":
		return strings.ToUpper(name)
	case "darwin":
		return strings.ToUpper(norm.NFD.String(name))
	default:
		return name
	}
}
