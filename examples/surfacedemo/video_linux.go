//go:build linux && !android && (amd64 || arm64)

package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/labulakalia/gpusurface/examples/internal/demoplayer"
)

func drawVideo(c *ui.Context, p *demoplayer.Player) {
	p.Surface.Refresh()
	ui.Image(c, p.Surface.Bitmap()).Fill().Fit(ui.Contain)
}
