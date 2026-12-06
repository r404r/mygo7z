package ui

import "github.com/egoist/mygo/ui"

func archiveTheme() *ui.Theme {
	theme := ui.LightTheme()
	theme.Background = ui.Hex("#f3efe6")
	theme.Surface = ui.Hex("#fffaf3")
	theme.SurfaceHover = ui.Hex("#f0e4d4")
	theme.SurfacePressed = ui.Hex("#e4d3be")
	theme.Border = ui.Hex("#ddcbb6")
	theme.Text = ui.Hex("#2a2118")
	theme.TextMuted = ui.Hex("#6f6256")
	theme.Accent = ui.Hex("#9a4e24")
	theme.AccentHover = ui.Hex("#b35e2e")
	theme.AccentPressed = ui.Hex("#7a3c1a")
	theme.AccentText = ui.Hex("#fff8f1")
	theme.InactiveAccent = theme.Accent
	theme.Focus = ui.RGBA(154, 78, 36, 0.45)
	theme.Selection = ui.RGBA(154, 78, 36, 0.22)
	theme.Radius = 8
	return theme
}
