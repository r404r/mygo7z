// Package ui owns the native MyGo desktop interface.
package ui

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/r404r/mygo7z/internal/core"
)

// Launch carries the reserved command-line paths. ExtractDir opens the
// extract sheet instead of writing files before the user confirms it.
type Launch struct {
	Archive    string
	ExtractDir string
}

// Run opens the desktop and blocks on its event loop.
func Run(launch Launch) error {
	dir, err := appStateDir()
	var svc *core.Service
	var recovery core.Recovery
	if err == nil {
		svc, recovery, err = core.Open(context.Background(), dir, core.Limits{})
	}
	return run(launch, NewDesktop(svc, recovery, err), nil)
}

func appStateDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "mygo7z")
	return dir, os.MkdirAll(dir, 0o700)
}

type shell struct {
	desk    *Desktop
	win     *mygo.Window
	chooser Chooser

	password       string
	format         string
	level          string
	encryptHeaders bool
	replaceArchive bool
	sources        []string
	archivePath    string
	overwrite      string
	extractDir     string
	createOpen     bool
	extractOpen    bool
	promptOpen     bool
	promptLatch    bool
	list           ui.ListState
	selected       int
	didClose       bool
	title          string

	launchArchive string
	launchExtract bool
}

func run(launch Launch, desk *Desktop, chooser Chooser) error {
	page := &shell{
		desk:          desk,
		chooser:       chooser,
		format:        "7z",
		level:         "Normal",
		overwrite:     keepExistingLabel,
		launchArchive: launch.Archive,
		launchExtract: launch.ExtractDir != "",
		extractDir:    launch.ExtractDir,
	}
	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:   "MyGo7z",
			Width:   980,
			Height:  680,
			Content: ui.View(page.view),
		})
		page.win = win
		desk.SetUpdater(func(fn func()) { win.Update(fn) })
		win.OnClose(func(event *mygo.CloseEvent) {
			if !desk.RequestClose() {
				event.PreventDefault()
				return
			}
			_ = desk.Shutdown()
		})
		page.applyLaunch()
	})
	return mygo.App.Run()
}

func (s *shell) applyLaunch() {
	if s.launchExtract && s.launchArchive != "" && !s.desk.View().StartupBlocked {
		s.overwrite = keepExistingLabel
		s.extractOpen = true
	}
	if s.launchArchive != "" && s.desk.View().CanAct {
		s.desk.List(s.launchArchive, "", 0)
	}
}

func (s *shell) picker() Chooser {
	if s.chooser != nil {
		return s.chooser
	}
	return nativeChooser{}
}

func (s *shell) view(c *ui.Context) {
	c.SetTheme(archiveTheme())
	m := s.desk.View()
	if m.ClearPassword {
		s.password = ""
		s.desk.PasswordCleared()
	}
	if m.ShouldClose && !s.didClose {
		s.didClose = true
		if s.win != nil {
			s.win.Close()
		}
	}
	if m.Busy {
		c.After(100 * time.Millisecond)
	}
	title := "MyGo7z"
	if m.Archive != "" {
		title = "MyGo7z — " + filepath.Base(m.Archive)
	}
	if s.win != nil && title != s.title {
		s.title = title
		s.win.SetTitle(title)
	}
	theme := c.Theme()
	ui.Column(c).Fill().Background(theme.Background).Children(func() {
		s.toolbar(c, m)
		s.listing(c, m)
		s.statusBar(c, m)
	})
	s.createSheet(c, m)
	s.extractSheet(c, m)
	s.prompt(c, m)
}

func (s *shell) toolbar(c *ui.Context, m Model) {
	ui.Column(c).Padding(14, 16, 8, 16).Gap(8).Children(func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Text(c, "MyGo7z").Bold().FontSize(20)
			ui.Text(c, "Local archives").TextColor(c.Theme().TextMuted)
			ui.Box(c).Grow(1)
			if ui.Button(c, "Open").Disabled(!m.CanAct).Clicked() {
				s.chooseArchive()
			}
			if ui.Button(c, "Create").Disabled(!m.CanAct).Clicked() {
				s.openCreate()
			}
			if ui.Button(c, "Extract").Disabled(!m.CanExtract).Clicked() {
				s.openExtract()
			}
			if ui.Button(c, "Test").Disabled(!m.CanExtract).Clicked() {
				s.desk.Test(m.Archive, s.password, 0)
			}
			if ui.Button(c, "Cancel").Disabled(!m.CanCancel).Clicked() {
				s.desk.Cancel()
			}
		})
		ui.Field(c, "Password", func() {
			ui.TextInput(c.Key("password"), &s.password).Password().Placeholder("Optional").Disabled(m.Busy || m.Prompt != promptNone)
		})
	})
}

func (s *shell) listing(c *ui.Context, m Model) {
	ui.Column(c).Grow(1).Padding(4, 16).Gap(6).Children(func() {
		if m.Archive == "" {
			ui.Text(c, "No archive loaded").TextColor(c.Theme().TextMuted)
			return
		}
		ui.Text(c, m.Archive).SingleLine()
		if len(m.Rows) == 0 {
			ui.Text(c, "No entries to show.").TextColor(c.Theme().TextMuted)
			return
		}
		cols := []ui.TableColumn{
			{Title: "Name"},
			{Title: "Size", Width: 110, Align: ui.End},
			{Title: "Packed size", Width: 130, Align: ui.End},
			{Title: "Modified", Width: 190},
		}
		s.list.Selected = &s.selected
		if s.selected < 0 || s.selected >= len(m.Rows) {
			s.selected = 0
		}
		ui.Table(c, &s.list, cols, len(m.Rows), func(row, col int) {
			item := m.Rows[row]
			text := item.Name
			switch col {
			case 1:
				text = item.Size
			case 2:
				text = item.Packed
			case 3:
				text = item.Modified
			}
			ui.Text(c, text).SingleLine()
		}).Grow(1)
	})
}

func (s *shell) statusBar(c *ui.Context, m Model) {
	ui.Column(c).Padding(8, 16, 14, 16).Gap(4).Children(func() {
		if m.ShowProgress {
			value := -1.0
			if m.Percent >= 0 {
				value = float64(m.Percent) / 100
			}
			ui.Progress(c, value).Label("Task progress")
		}
		status := m.Status
		if status == "" {
			status = "Ready."
		}
		ui.Text(c, status).Role(ui.RoleStatus)
		for _, line := range m.Recovery {
			ui.Text(c, line).FontSize(12).TextColor(c.Theme().TextMuted)
		}
		for _, line := range m.Lines {
			ui.Text(c, line).FontSize(12)
		}
	})
}

func (s *shell) chooseArchive() {
	path, err := s.picker().Archive(s.win)
	if err != nil {
		s.desk.Note("The archive could not be chosen.")
		return
	}
	if path == "" {
		return
	}
	s.desk.List(path, s.password, 0)
}

func (s *shell) openCreate() {
	s.encryptHeaders = false
	s.replaceArchive = false
	if s.format == "" {
		s.format = "7z"
	}
	if s.level == "" {
		s.level = "Normal"
	}
	s.createOpen = true
}

func (s *shell) openExtract() {
	s.overwrite = keepExistingLabel
	s.extractOpen = true
}

func (s *shell) createSheet(c *ui.Context, m Model) {
	ui.Modal(c, &s.createOpen, func() {
		ui.Column(c).Width(460).Gap(10).Children(func() {
			ui.Text(c, "New archive").Bold().FontSize(18)
			ui.Text(c, "Existing archives are kept unless you replace them.").FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, "Add files").Disabled(!m.CanAct).Clicked() {
					s.addFiles()
				}
				if ui.Button(c, "Add folder").Disabled(!m.CanAct).Clicked() {
					s.addFolder()
				}
				if ui.Button(c, "Clear sources").Disabled(len(s.sources) == 0).Clicked() {
					s.sources = nil
				}
			})
			if len(s.sources) == 0 {
				ui.Text(c, "No files selected.").TextColor(c.Theme().TextMuted)
			}
			for _, path := range s.sources {
				ui.Text(c, path).SingleLine()
			}
			if ui.Button(c, "Choose archive path").Disabled(!m.CanAct).Clicked() {
				s.chooseSave()
			}
			if s.archivePath != "" {
				ui.Text(c, s.archivePath).SingleLine()
			}
			ui.Field(c, "Format", func() {
				ui.Select(c, &s.format, []string{"7z", "ZIP"})
			})
			ui.Field(c, "Level", func() {
				ui.Select(c, &s.level, []string{"Store", "Fastest", "Fast", "Normal", "Maximum", "Ultra"})
			})
			ui.Checkbox(c, &s.encryptHeaders, "Encrypt headers")
			ui.Checkbox(c, &s.replaceArchive, "Replace an existing archive")
			ui.Text(c, "The password field is used. Leave it empty for none.").FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, "Close").Clicked() {
					s.createOpen = false
				}
				if ui.PrimaryButton(c, "Create archive").Disabled(!m.CanAct).Clicked() {
					s.submitCreate()
				}
			})
		})
	})
}

func (s *shell) extractSheet(c *ui.Context, m Model) {
	ui.Modal(c, &s.extractOpen, func() {
		ui.Column(c).Width(460).Gap(10).Children(func() {
			ui.Text(c, "Extract").Bold().FontSize(18)
			ui.Text(c, "Existing files are kept unless you choose another rule.").FontSize(12).TextColor(c.Theme().TextMuted)
			if m.Archive != "" {
				ui.Text(c, m.Archive).SingleLine()
			}
			if ui.Button(c, "Choose folder").Disabled(!m.CanAct).Clicked() {
				s.chooseExtractDir()
			}
			if s.extractDir != "" {
				ui.Text(c, s.extractDir).SingleLine()
			}
			ui.Field(c, "Existing files", func() {
				ui.Select(c, &s.overwrite, []string{keepExistingLabel, replaceLabel, renameNewLabel, renameOldLabel})
			})
			ui.Text(c, "The password field is used. Leave it empty when the archive has none.").FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, "Close").Clicked() {
					s.extractOpen = false
				}
				if ui.PrimaryButton(c, "Extract files").Disabled(!m.CanExtract).Clicked() {
					s.submitExtract(m)
				}
			})
		})
	})
}

func (s *shell) prompt(c *ui.Context, m Model) {
	if m.Prompt != promptNone && !s.promptLatch {
		s.promptOpen = true
		s.promptLatch = true
	}
	if m.Prompt == promptNone {
		s.promptOpen = false
		s.promptLatch = false
		return
	}
	confirm := m.PromptConfirm
	if confirm == "" {
		confirm = "Continue"
	}
	var choice int
	if confirm == "Replace" {
		choice = ui.AlertDialogWith(c, &s.promptOpen, m.PromptTitle, m.PromptBody,
			ui.AlertButton{Label: "Cancel"},
			ui.AlertButton{Label: "Replace", Destructive: true},
		)
	} else {
		choice = ui.AlertDialog(c, &s.promptOpen, m.PromptTitle, m.PromptBody, "Cancel", confirm)
	}
	switch choice {
	case 1:
		if s.desk.AcceptPrompt() == actionSubmitted {
			s.password = ""
			s.createOpen = false
			s.extractOpen = false
		}
	case 0, ui.AlertDismissed:
		s.desk.DismissPrompt()
	}
}

func (s *shell) addFiles() {
	paths, err := s.picker().Files(s.win)
	if err != nil {
		s.desk.Note("The files could not be chosen.")
		return
	}
	s.sources = append(s.sources, paths...)
}

func (s *shell) addFolder() {
	path, err := s.picker().Folder(s.win)
	if err != nil {
		s.desk.Note("The folder could not be chosen.")
		return
	}
	if path != "" {
		s.sources = append(s.sources, path)
	}
}

func (s *shell) chooseSave() {
	suggested := "archive.7z"
	if s.format == "ZIP" {
		suggested = "archive.zip"
	}
	path, err := s.picker().Save(s.win, suggested)
	if err != nil {
		s.desk.Note("The archive path could not be chosen.")
		return
	}
	if path != "" {
		s.archivePath = withArchiveExtension(path, s.format)
	}
}

func (s *shell) chooseExtractDir() {
	path, err := s.picker().OutputDir(s.win)
	if err != nil {
		s.desk.Note("The folder could not be chosen.")
		return
	}
	if path != "" {
		s.extractDir = path
	}
}

func (s *shell) submitCreate() {
	result := s.desk.Create(CreateSpec{
		Sources:        append([]string(nil), s.sources...),
		Archive:        s.archivePath,
		Format:         formatFromLabel(s.format),
		Level:          levelFromLabel(s.level),
		Password:       s.password,
		EncryptHeaders: s.encryptHeaders,
		Replace:        s.replaceArchive,
	})
	if result == actionSubmitted {
		s.password = ""
		s.createOpen = false
	}
}

func (s *shell) submitExtract(m Model) {
	result := s.desk.Extract(ExtractSpec{
		Archive:     m.Archive,
		Destination: s.extractDir,
		Overwrite:   overwriteFromLabel(s.overwrite),
		Password:    s.password,
	})
	if result == actionSubmitted {
		s.password = ""
		s.extractOpen = false
	}
}

func formatFromLabel(label string) core.Format {
	if label == "ZIP" {
		return core.ZIP
	}
	return core.SevenZip
}

func levelFromLabel(label string) int {
	switch label {
	case "Store":
		return 0
	case "Fastest":
		return 1
	case "Fast":
		return 3
	case "Maximum":
		return 7
	case "Ultra":
		return 9
	default:
		return 5
	}
}

func overwriteFromLabel(label string) core.Overwrite {
	switch label {
	case replaceLabel:
		return core.Replace
	case renameNewLabel:
		return core.RenameIncoming
	case renameOldLabel:
		return core.RenameExisting
	default:
		return core.SkipExisting
	}
}
