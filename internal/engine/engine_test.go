package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTargetEngines(t *testing.T) {
	for _, test := range []struct{ os, arch, name string }{
		{"windows", "amd64", "7z.exe"},
		{"linux", "arm64", "7zz"},
		{"darwin", "arm64", "7zz"},
		{"linux", "amd64", ""},
	} {
		got, err := engineName(test.os, test.arch)
		if got != test.name || (test.name == "") != errors.Is(err, ErrBundle) {
			t.Errorf("%s/%s got %q, %v", test.os, test.arch, got, err)
		}
	}
}

func TestCommandArgsAndListFile(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "归档 😀.7z")
	example := NewPassword("example only")
	args, err := commandArgs("a", archive, example, "-t7z")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a", "-y", "-sccUTF-8", "-scsUTF-8", "-spd", "-bso1", "-bse2", "-bsp2", "-t7z"}
	if len(args) != len(want)+2 || !reflect.DeepEqual(args[:len(want)], want) ||
		args[len(want)] != "-p"+example.value || args[len(want)+1] != archive {
		t.Fatal("invalid structured argv")
	}

	name, err := writeList([]string{"." + string(filepath.Separator) + filepath.Join("目录", "测试 文件😀.txt"), "-literal", "@literal"})
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	expected := "\"目录" + sep + "测试 文件😀.txt\"\n\"-literal\"\n\"@literal\"\n"
	if string(data) != expected {
		t.Fatalf("unexpected list file %q", data)
	}
	for _, path := range []string{"", ".." + sep + "outside", "name\nline", archive} {
		if _, err := writeList([]string{path}); !errors.Is(err, ErrRequest) {
			t.Errorf("list file accepted invalid path %q", path)
		}
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%q", "%d"} {
		if text := fmt.Sprintf(format, AddOptions{Password: example}); strings.Contains(text, example.value) {
			t.Errorf("format %s exposed the sample password", format)
		}
	}
}

func TestParseSLT(t *testing.T) {
	records := "Path = 目录/测试 = 文件😀.txt \r\nSize = 42\r\nPacked Size = \r\nEncrypted = -\r\n" +
		"Comment = first line\r_Size = comment text\r\n\r\nPath = link\r\nSymbolic Link = target\r\n"
	for _, listing := range []string{records, "7-Zip (z) 26.06 (arm64)\r\n\r\n--\r\nPath = archive\r\n----------\r\n" + records} {
		entries, err := ParseSLT(strings.NewReader(listing))
		if err != nil || len(entries) != 2 {
			t.Fatalf("parse listing: %v, %v", entries, err)
		}
		if entries[0].Path != "目录/测试 = 文件😀.txt " || *entries[0].Size != 42 || entries[0].PackedSize != nil ||
			entries[0].Properties["Comment"] != "first line\r_Size = comment text" ||
			entries[1].Properties["Symbolic Link"] != "target" {
			t.Errorf("unexpected entries: %#v", entries)
		}
	}
	for _, malformed := range []string{
		"7-Zip 26.06", "Path = a\nPath = b", "Path = a\nSize = -1", "Path = a\nextra line",
		"Path = a\rbroken\nSize = 1\n", "Path = a\nComment = first line\x00suffix\n",
	} {
		if entries, err := ParseSLT(strings.NewReader(malformed)); entries != nil || !errors.Is(err, ErrListing) {
			t.Errorf("accepted malformed listing %q", malformed)
		}
	}
}

func TestDiagnosticStream(t *testing.T) {
	var progress []int
	output := diagnosticOutput{
		output:         limitedOutput{limit: consoleLimit},
		reportProgress: func(update ProgressUpdate) { progress = append(progress, update.Percent) },
	}
	for _, chunk := range []string{
		"  0M Scan ./\b\b  ", " \b\b  12% 3 + 文件", "\b\bWARNING text\r",
		"\n 100%\r", "2nd diagnostic",
	} {
		output.Write([]byte(chunk))
	}
	output.flush()
	if !reflect.DeepEqual(progress, []int{12, 100}) || output.output.text() != "WARNING text\n2nd diagnostic" {
		t.Fatalf("progress=%v diagnostics=%q", progress, output.output.text())
	}
	bounded := limitedOutput{limit: 20}
	bounded.Write([]byte("safe line\nunfinished sample value"))
	if !bounded.truncated || bounded.text() != "safe line\n" {
		t.Fatal("truncated output exposed an incomplete line")
	}
}
