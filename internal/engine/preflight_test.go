package engine

import (
	"errors"
	"math"
	"testing"
)

func fileEntry(name string, size uint64) Entry {
	return Entry{Path: name, Size: &size, Properties: map[string]string{"Folder": "-"}}
}

func TestInspectRejectsAmbiguousPathsAndMetadata(t *testing.T) {
	for _, name := range []string{"/absolute", "../relative", "ok/../escape", "C:relative", `..\escape`, "control\nname"} {
		if _, err := inspectEntries([]Entry{fileEntry(name, 1)}, "linux"); !errors.Is(err, ErrUnsafeListing) {
			t.Errorf("accepted invalid entry %q: %v", name, err)
		}
	}
	for _, name := range []string{"CON.txt", "sub/NUL", "name.", "name ", "file:stream", "sub/COM¹"} {
		if _, err := inspectEntries([]Entry{fileEntry(name, 1)}, "windows"); !errors.Is(err, ErrUnsafeListing) {
			t.Errorf("accepted Windows-invalid entry %q: %v", name, err)
		}
	}
	link := fileEntry("link", 1)
	link.Properties["Symbolic Link"] = "target"
	sizeMissing := fileEntry("unknown", 0)
	sizeMissing.Size = nil
	for _, test := range []struct {
		goos    string
		entries []Entry
	}{
		{"linux", []Entry{link}},
		{"linux", []Entry{sizeMissing}},
		{"linux", []Entry{fileEntry("one", math.MaxUint64), fileEntry("two", 1)}},
		{"linux", []Entry{fileEntry("one", 1), fileEntry("one/two", 1)}},
		{"windows", []Entry{fileEntry("same/name", 1), fileEntry(`Same\Name`, 1)}},
	} {
		if _, err := inspectEntries(test.entries, test.goos); !errors.Is(err, ErrUnsafeListing) {
			t.Errorf("accepted invalid metadata on %s: %v", test.goos, err)
		}
	}
	inventory, err := inspectEntries([]Entry{fileEntry("目录/输入 = _.txt", 5)}, "linux")
	if err != nil || len(inventory.Items) != 2 || inventory.Bytes != 5 || inventory.Count != 2 ||
		len(inventory.Selection) != 1 || inventory.Selection[0].Path != "目录/输入 = _.txt" {
		t.Fatalf("ordinary inventory differs: %#v, %v", inventory, err)
	}
}
