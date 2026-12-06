package engine

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrListing      = errors.New("invalid 7-Zip technical listing")
	ErrListingLimit = errors.New("7-Zip technical listing exceeded the output limit")
)

// Entry holds archive data: the exact path and the other -slt fields for one item.
// The numeric sizes can be absent, for example for directories or solid blocks.
// Use Result.Output or Result.Diagnostics for redacted command text.
type Entry struct {
	Path       string
	Size       *uint64
	PackedSize *uint64
	Properties map[string]string
}

// ParseSLT parses the entry records from 7-Zip l -slt, with or without -ba.
// It preserves field values verbatim and recognizes the technical field keys.
func ParseSLT(input io.Reader) ([]Entry, error) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var entries []Entry
	var entry Entry
	var banner, inEntries bool

	for scanner.Scan() {
		line := scanner.Text()
		if !inEntries {
			switch {
			case line == "":
				continue
			case line == "----------":
				inEntries = true
				continue
			case banner:
				continue
			case strings.HasPrefix(line, "7-Zip "):
				banner = true
				continue
			case strings.HasPrefix(line, "Path = "):
				inEntries = true
			default:
				return nil, ErrListing
			}
		}
		if line == "" {
			if entry.Path != "" {
				entries = append(entries, entry)
				entry = Entry{}
			}
			continue
		}
		key, value, ok := strings.Cut(line, " = ")
		// ScanLines handles CRLF terminators. 7-Zip renders LF in a ZIP
		// entry comment as an underscore and keeps the preceding CR in
		// the field value.
		if !ok || key == "" || !utf8.ValidString(line) || strings.ContainsRune(line, 0) ||
			(key != "Comment" && strings.ContainsRune(line, '\r')) {
			return nil, ErrListing
		}
		if entry.Path == "" {
			if key != "Path" || value == "" {
				return nil, ErrListing
			}
			entry = Entry{Path: value, Properties: make(map[string]string)}
			continue
		}
		if _, exists := entry.Properties[key]; exists || key == "Path" {
			return nil, ErrListing
		}
		if (key == "Size" || key == "Packed Size") && value != "" {
			size, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				return nil, ErrListing
			}
			if key == "Size" {
				entry.Size = &size
			} else {
				entry.PackedSize = &size
			}
		}
		entry.Properties[key] = value
	}

	if scanner.Err() != nil {
		return nil, fmt.Errorf("%w: cannot read entry records", ErrListing)
	}
	if banner && !inEntries {
		return nil, ErrListing
	}
	if entry.Path != "" {
		entries = append(entries, entry)
	}
	return entries, nil
}
