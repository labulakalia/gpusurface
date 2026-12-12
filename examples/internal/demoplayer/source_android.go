//go:build android && (arm64 || amd64)

package demoplayer

import (
	"fmt"
	"github.com/ebitengine/purego"
	gs "github.com/labulakalia/gpusurface"
	"unsafe"
)

type nativeSource struct {
	s       *gs.Surface
	frames  [Frames]uintptr
	release func(uintptr)
}
type bufferDesc struct {
	Width, Height, Layers, Format uint32
	Usage                         uint64
	Stride, Rfu0                  uint32
	Rfu1                          uint64
}

func options(window uintptr) gs.Options {
	return gs.Options{Window: window, Composite: true, Timings: 120}
}
func backend() string { return "Android / AHardwareBuffer RGBA8 / EGL" }
func newSource(s *gs.Surface) (_ source, err error) {
	lib, e := purego.Dlopen("libandroid.so", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if e != nil {
		return nil, e
	}
	var allocate func(*bufferDesc, *uintptr) int32
	var describe func(uintptr, *bufferDesc)
	var lock func(uintptr, uint64, int32, uintptr, *uintptr) int32
	var unlock func(uintptr, uintptr) int32
	purego.RegisterLibFunc(&allocate, lib, "AHardwareBuffer_allocate")
	purego.RegisterLibFunc(&describe, lib, "AHardwareBuffer_describe")
	purego.RegisterLibFunc(&lock, lib, "AHardwareBuffer_lock")
	purego.RegisterLibFunc(&unlock, lib, "AHardwareBuffer_unlock")
	n := &nativeSource{s: s}
	purego.RegisterLibFunc(&n.release, lib, "AHardwareBuffer_release")
	defer func() {
		if err != nil {
			n.close()
		}
	}()
	for i := range n.frames {
		desc := bufferDesc{Width: Width, Height: Height, Layers: 1, Format: 1, Usage: 1<<8 | 0x30}
		if code := allocate(&desc, &n.frames[i]); code != 0 {
			return nil, fmt.Errorf("demo AHardwareBuffer_allocate: %d", code)
		}
		frame := n.frames[i]
		describe(frame, &desc)
		var pixels uintptr
		if code := lock(frame, 0x30, -1, 0, &pixels); code != 0 {
			return nil, fmt.Errorf("demo AHardwareBuffer_lock: %d", code)
		}
		if pixels == 0 || desc.Stride < Width {
			unlock(frame, 0)
			return nil, fmt.Errorf("demo AHardwareBuffer layout")
		}
		p, _ := Pattern(Width, Height, i)
		for y := 0; y < Height; y++ {
			copy(unsafe.Slice((*byte)(unsafe.Pointer(pixels+uintptr(y)*uintptr(desc.Stride)*4)), Width*4), p[y*Width*4:(y+1)*Width*4])
		}
		if code := unlock(frame, 0); code != 0 {
			return nil, fmt.Errorf("demo AHardwareBuffer_unlock: %d", code)
		}
	}
	return n, nil
}
func (n *nativeSource) present(i int) error { return n.s.Present(n.frames[i]) }
func (n *nativeSource) close() {
	for i, p := range n.frames {
		if p != 0 {
			n.release(p)
			n.frames[i] = 0
		}
	}
}
