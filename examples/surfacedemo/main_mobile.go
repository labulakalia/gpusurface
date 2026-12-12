//go:build (android && (arm64 || amd64)) || (ios && arm64)

package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"log"
	"runtime"
)

func main() {
	mygo.App.WhenReady(func() {
		args, err := mobileSetup()
		var view *mygo.PluginView
		win := mygo.NewWindow(mygo.WindowOptions{Title: "gpusurface mobile demo", Width: 960, Height: 640, Content: ui.View(func(c *ui.Context) {
			if err != nil {
				ui.Text(c, "gpusurface "+runtime.GOOS+": "+err.Error())
				return
			}
			if view != nil {
				ui.WebView(c, view).Fill()
			}
		})})
		if err == nil {
			view, err = mygo.NewPluginView(win, "gpusurface-demo", args)
		}
		win.Invalidate()

		win.OnClose(func(*mygo.CloseEvent) {
			if view != nil {
				view.Destroy()
			}
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
