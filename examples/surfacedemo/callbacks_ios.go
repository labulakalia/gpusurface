//go:build ios && arm64

package main

import (
	"github.com/ebitengine/purego"
	"strconv"
)

func mobileSetup() (map[string]any, error) {
	// The Swift view calls these on UIKit's actual main thread, including stop
	// on background/removal. LockOSThread inside gpusurface verifies this.
	start := purego.NewCallback(func(view uintptr) int32 { return startDemo(view) })
	tick := purego.NewCallback(func(paused int32) int32 { return tickDemo(paused != 0) })
	stop := purego.NewCallback(func() { stopDemo() })
	return map[string]any{"start": strconv.FormatUint(uint64(start), 10), "tick": strconv.FormatUint(uint64(tick), 10), "stop": strconv.FormatUint(uint64(stop), 10)}, nil
}
