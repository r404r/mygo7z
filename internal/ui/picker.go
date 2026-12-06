package ui

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
)

// Chooser picks paths. Tests supply one; a nil chooser uses the system dialogs.
type Chooser interface {
	Archive(parent *mygo.Window) (string, error)
	Files(parent *mygo.Window) ([]string, error)
	Folder(parent *mygo.Window) (string, error)
	Save(parent *mygo.Window, suggested string) (string, error)
	OutputDir(parent *mygo.Window) (string, error)
}

var archiveFilters = []mygo.FileFilter{
	{Name: "Archives", Extensions: []string{"7z", "zip"}},
	{Name: "All files", Extensions: []string{"*"}},
}

type nativeChooser struct{}

func (nativeChooser) Archive(parent *mygo.Window) (string, error) {
	return firstPath(mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: parent, Title: "Open archive", Filters: archiveFilters,
	}))
}

func (nativeChooser) Files(parent *mygo.Window) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: parent, Title: "Choose files", Multiple: true,
		Filters: []mygo.FileFilter{{Name: "All files", Extensions: []string{"*"}}},
	})
}

func (nativeChooser) Folder(parent *mygo.Window) (string, error) {
	return firstPath(mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: parent, Title: "Choose a folder", Directory: true,
	}))
}

func (nativeChooser) Save(parent *mygo.Window, suggested string) (string, error) {
	ext := strings.TrimPrefix(filepath.Ext(suggested), ".")
	if ext == "" {
		ext = "7z"
	}
	return mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent: parent, Title: "Save archive", DefaultPath: suggested,
		Filters: []mygo.FileFilter{{Name: "Archive", Extensions: []string{ext}}},
	})
}

func (nativeChooser) OutputDir(parent *mygo.Window) (string, error) {
	return firstPath(mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: parent, Title: "Choose a folder for extracted files",
		Directory: true, CreateDirectories: true,
	}))
}

func firstPath(paths []string, err error) (string, error) {
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

func withArchiveExtension(path, format string) string {
	ext := ".7z"
	if format == "ZIP" {
		ext = ".zip"
	}
	if strings.EqualFold(filepath.Ext(path), ext) {
		return path
	}
	return path + ext
}
