//go:build linux && !android && (amd64 || arm64)

package wl

import (
	"syscall"
	"testing"
)

func TestQueueStopPreventsRunAndIsIdempotent(t *testing.T) {
	q := &Queue{}
	q.Stop()
	q.Stop()
	if err := q.Run(); err != nil {
		t.Fatalf("Run after Stop returned %v, want nil", err)
	}
	q.Close()
	q.Close()
}

func TestQueueStopDrainsRunningAndClosesPipesOnce(t *testing.T) {
	var p [2]int
	if err := syscall.Pipe2(p[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	q := &Queue{
		stop:    p,
		running: done,
	}
	go func() {
		defer close(done)
		buf := make([]byte, 1)
		for {
			n, err := syscall.Read(p[0], buf)
			if n > 0 || (err != nil && err != syscall.EAGAIN && err != syscall.EINTR) {
				return
			}
		}
	}()
	q.Stop()
	// Calling Stop/Close again must not double-close pipe FDs or block.
	q.Stop()
	q.Close()
	if q.stop != [2]int{-1, -1} {
		t.Fatalf("stop fds = %v, want [-1 -1]", q.stop)
	}
}
