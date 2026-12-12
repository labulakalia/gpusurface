//go:build (linux && !android && (amd64 || arm64)) || windows || (darwin && !ios)

package main

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/labulakalia/gpusurface/examples/internal/demoplayer"
	"log"
	"runtime"
	"time"
)

func main() {
	runtime.LockOSThread()
	mygo.App.WhenReady(func() {
		var win *mygo.Window
		var player *demoplayer.Player
		var failure error
		paused, closed := false, false
		win = mygo.NewWindow(mygo.WindowOptions{Title: "gpusurface reference demo", Width: 960, Height: 640, Transparent: true, Content: ui.View(func(c *ui.Context) {
			if closed || win == nil {
				return
			}
			if player == nil && failure == nil {
				player, failure = demoplayer.New(win.NativeHandle())
			}
			ui.Box(c).Fill().Children(func() {
				if player != nil {
					_ = player.Tick(paused)
					drawVideo(c, player)
				}
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Padding(16).Gap(8).Background(ui.RGBA(0, 0, 0, 190)).Children(func() {
					ui.Text(c, "gpusurface / "+runtime.GOOS).FontSize(22).TextColor(ui.RGB(255, 255, 255))
					status := "Opening native target…"
					if failure != nil {
						status = failure.Error()
					} else if player != nil {
						status = player.Status()
					}
					ui.Text(c, status).TextColor(ui.RGB(255, 255, 255))
					ui.Text(c, "TOP LEFT red · BOTTOM RIGHT blue · white block cycles 3 positions").TextColor(ui.RGB(255, 255, 255))
					ui.Row(c).Gap(8).Children(func() {
						label := "Pause"
						if paused {
							label = "Resume"
						}
						if ui.Button(c, label).Clicked() {
							paused = !paused
						}
						if ui.Button(c, "Recreate surface").Clicked() {
							if player != nil {
								player.Close()
								player = nil
							}
							failure = nil
						}
					})
					ui.Text(c, "Reference images uploaded once; not a hardware-decoder benchmark.").TextColor(ui.RGB(255, 255, 255))
				})
			})
			if player != nil {
				time.AfterFunc(time.Second/30, win.Invalidate)
			}
		})})
		win.OnResize(func() {
			if player != nil {
				w, h := win.ContentSize()
				scale := player.Surface.Scale()
				if w > 0 && h > 0 {
					if err := player.Surface.Resize(int(float64(w)*scale), int(float64(h)*scale)); err != nil {
						failure = fmt.Errorf("resize: %w", err)
					}
				}
			}
		})
		win.OnClose(func(*mygo.CloseEvent) {
			closed = true
			if player != nil {
				player.Close()
				player = nil
			}
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
