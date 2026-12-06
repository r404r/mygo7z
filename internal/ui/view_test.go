package ui

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/r404r/mygo7z/internal/core"
	"github.com/r404r/mygo7z/internal/engine"
)

type scriptedChooser struct {
	archive string
	files   []string
	folder  string
	save    string
	dir     string
}

func (s scriptedChooser) Archive(*mygo.Window) (string, error) { return s.archive, nil }
func (s scriptedChooser) Files(*mygo.Window) ([]string, error) { return s.files, nil }
func (s scriptedChooser) Folder(*mygo.Window) (string, error)  { return s.folder, nil }
func (s scriptedChooser) Save(*mygo.Window, string) (string, error) {
	return s.save, nil
}
func (s scriptedChooser) OutputDir(*mygo.Window) (string, error) { return s.dir, nil }

func newScreen(t *testing.T, desk *Desktop, chooser Chooser) (*shell, *ui.Tester) {
	t.Helper()
	page := &shell{
		desk: desk, chooser: chooser,
		format: "7z", level: "Normal", overwrite: keepExistingLabel,
	}
	return page, ui.NewTester(page.view, 980, 680)
}

func waitText(t *testing.T, screen *ui.Tester, text string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		screen.Frame()
		if screen.HasText(text) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("missing %q in %v", text, screen.Texts())
}

func TestWindowShowsTheFourActionsAndProtectedDefaults(t *testing.T) {
	desk, dir := openDesk(t, fakeEngine{list: func(context.Context, string, engine.Password) ([]engine.Entry, engine.Result, error) {
		return []engine.Entry{fileEntry("文档 文件.txt", 20)}, okResult(), nil
	}}, core.Limits{})
	page, screen := newScreen(t, desk, scriptedChooser{archive: filepath.Join(dir, "归档.7z")})
	for _, label := range []string{"Open", "Create", "Extract", "Test", "Cancel", "No archive loaded", "Password"} {
		if !screen.HasText(label) {
			t.Fatalf("missing %s in %v", label, screen.Texts())
		}
	}
	if err := screen.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	if desk.View().Busy || desk.View().Status != "Ready." {
		t.Fatalf("cancel while idle changed %q", desk.View().Status)
	}
	if err := screen.Click("Extract"); err != nil {
		t.Fatal(err)
	}
	if page.extractOpen {
		t.Fatal("extract opened before an archive was listed")
	}
	if err := screen.Click("Create"); err != nil {
		t.Fatalf("create: %v %v", err, screen.Texts())
	}
	for _, label := range []string{"New archive", "7z", "Normal", "Encrypt headers", "Replace an existing archive", "Existing archives are kept unless you replace them.", "No files selected."} {
		if !screen.HasText(label) {
			t.Fatalf("create sheet missing %s in %v", label, screen.Texts())
		}
	}
	if err := screen.Click("Create archive"); err != nil {
		t.Fatal(err)
	}
	waitText(t, screen, "Choose where to save the archive.")
	if err := screen.Click("Close"); err != nil {
		t.Fatal(err)
	}
	if err := screen.Click("Open"); err != nil {
		t.Fatalf("open: %v", err)
	}
	waitText(t, screen, "文档 文件.txt")
	if page.password != "" {
		t.Fatal("password field kept a value")
	}
	if err := screen.Click("Extract"); err != nil {
		t.Fatalf("extract: %v %v", err, screen.Texts())
	}
	for _, label := range []string{"Keep existing files", "Existing files are kept unless you choose another rule.", "Extract files"} {
		if !screen.HasText(label) {
			t.Fatalf("extract sheet missing %s in %v", label, screen.Texts())
		}
	}
}
