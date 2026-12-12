//go:build windows || (darwin && !ios)

package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/labulakalia/gpusurface/examples/internal/demoplayer"
)

func drawVideo(*ui.Context, *demoplayer.Player) {}
