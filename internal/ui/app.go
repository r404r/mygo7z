// Package ui owns the native MyGo desktop interface.
package ui

import (
	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"
)

// Run opens the T0 window and runs the desktop event loop.
func Run() error {
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:  "MyGo7z",
			Width:  640,
			Height: 420,
			Content: mygoui.View(func(ctx *mygoui.Context) {
				mygoui.Column(ctx).Fill().Center().Children(func() {
					mygoui.Text(ctx, "No archive loaded")
				})
			}),
		})
	})
	return mygo.App.Run()
}
