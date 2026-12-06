package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sourceDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("source directory is unavailable")
	}
	return filepath.Dir(file)
}

func TestProductionUIDoesNotNameEngineSwitches(t *testing.T) {
	root := filepath.Dir(filepath.Dir(sourceDir(t)))
	var files []string
	for _, dir := range []string{sourceDir(t), filepath.Join(root, "cmd", "app")} {
		matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matches...)
	}
	forbidden := []string{"internal/engine", "-slt", "-mx", "-mhe", "-ao", "-ssc", "7zz", "7z.exe", `"-p`}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		text := string(body)
		for _, token := range forbidden {
			if strings.Contains(text, token) {
				t.Fatalf("%s contains %s", name, token)
			}
		}
	}
	if checked < 8 {
		t.Fatalf("scanned %d production files", checked)
	}
}
