//go:build (android && (arm64 || amd64)) || (ios && arm64)

package main

import (
	"errors"
	gs "github.com/labulakalia/gpusurface"
	"github.com/labulakalia/gpusurface/examples/internal/demoplayer"
	"log"
	"sync"
)

// Native hosts synchronously invoke stop before invalidating the target. The
// mutex also prevents accidental host tick/stop overlap. No Go pointer is
// stored in Java or UIKit objects; only purego trampoline addresses cross.
var mobileSession struct {
	sync.Mutex
	player *demoplayer.Player
}

func startDemo(window uintptr) int32 {
	mobileSession.Lock()
	defer mobileSession.Unlock()
	if mobileSession.player != nil {
		mobileSession.player.Close()
		mobileSession.player = nil
	}
	player, err := demoplayer.New(window)
	if err != nil {
		log.Printf("gpusurface demo start: %v", err)
		return -1
	}
	mobileSession.player = player
	return 0
}
func tickDemo(paused bool) int32 {
	mobileSession.Lock()
	defer mobileSession.Unlock()
	if mobileSession.player == nil {
		return 1
	}
	if err := mobileSession.player.Tick(paused); err != nil {
		if errors.Is(err, gs.ErrNotReady) {
			return 1
		}
		log.Printf("gpusurface demo present: %v", err)
		return -1
	}
	return 0
}
func stopDemo() {
	mobileSession.Lock()
	defer mobileSession.Unlock()
	if mobileSession.player != nil {
		mobileSession.player.Close()
		mobileSession.player = nil
	}
}
