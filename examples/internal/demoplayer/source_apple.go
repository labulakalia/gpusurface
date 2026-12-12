//go:build darwin && (!ios || arm64)

package demoplayer

import (
	"fmt"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	gs "github.com/labulakalia/gpusurface"
	"runtime"
	"unsafe"
)

type nativeSource struct {
	s       *gs.Surface
	frames  [Frames]uintptr
	release func(uintptr)
	queue   uintptr
}

func options(window uintptr) gs.Options {
	return gs.Options{Window: window, Composite: true, Timings: 120}
}
func backend() string { return runtime.GOOS + " / IOSurface BGRA8 / Metal" }
func msg(o uintptr, s string, args ...any) uintptr {
	return uintptr(objc.ID(o).Send(objc.RegisterName(s), args...))
}
func cls(s string) uintptr { return uintptr(objc.GetClass(s)) }
func newSource(s *gs.Surface) (_ source, err error) {
	io, e := purego.Dlopen("/System/Library/Frameworks/IOSurface.framework/IOSurface", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if e != nil {
		return nil, e
	}
	cf, e := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if e != nil {
		return nil, e
	}
	var create func(uintptr) uintptr
	var lock, unlock func(uintptr, uint32, uintptr) int32
	var address func(uintptr) uintptr
	var stride func(uintptr) uintptr
	purego.RegisterLibFunc(&create, io, "IOSurfaceCreate")
	purego.RegisterLibFunc(&lock, io, "IOSurfaceLock")
	purego.RegisterLibFunc(&unlock, io, "IOSurfaceUnlock")
	purego.RegisterLibFunc(&address, io, "IOSurfaceGetBaseAddress")
	purego.RegisterLibFunc(&stride, io, "IOSurfaceGetBytesPerRow")
	n := &nativeSource{s: s, queue: msg(s.Queue(), "retain")}
	purego.RegisterLibFunc(&n.release, cf, "CFRelease")
	defer func() {
		if err != nil {
			n.close()
		}
	}()
	pool := msg(cls("NSAutoreleasePool"), "new")
	defer msg(pool, "drain")
	for i := range n.frames {
		props := msg(cls("NSMutableDictionary"), "dictionary")
		for key, value := range map[string]int{"kIOSurfaceWidth": Width, "kIOSurfaceHeight": Height, "kIOSurfaceBytesPerElement": 4, "kIOSurfaceBytesPerRow": Width * 4, "kIOSurfacePixelFormat": 0x42475241} {
			symbol, e := purego.Dlsym(io, key)
			if e != nil {
				return nil, e
			}
			k := *(*uintptr)(unsafe.Pointer(symbol))
			msg(props, "setObject:forKey:", msg(cls("NSNumber"), "numberWithLongLong:", int64(value)), k)
		}
		frame := create(props)
		if frame == 0 {
			return nil, fmt.Errorf("demo IOSurfaceCreate failed")
		}
		n.frames[i] = frame
		if lock(frame, 0, 0) != 0 {
			return nil, fmt.Errorf("demo IOSurfaceLock failed")
		}
		rgba, _ := Pattern(Width, Height, i)
		p := bgra(rgba)
		base, row := address(frame), stride(frame)
		if base == 0 || row < Width*4 {
			unlock(frame, 0, 0)
			return nil, fmt.Errorf("demo IOSurface layout")
		}
		for y := 0; y < Height; y++ {
			copy(unsafe.Slice((*byte)(unsafe.Pointer(base+uintptr(y)*row)), Width*4), p[y*Width*4:(y+1)*Width*4])
		}
		if unlock(frame, 0, 0) != 0 {
			return nil, fmt.Errorf("demo IOSurfaceUnlock failed")
		}
	}
	return n, nil
}
func (n *nativeSource) present(i int) error { return n.s.Present(n.frames[i]) }
func (n *nativeSource) close() {
	pool := msg(cls("NSAutoreleasePool"), "new")
	defer msg(pool, "drain")
	// Source storage survives Surface.Close and all asynchronous GPU readers.
	if n.queue != 0 {
		cb := msg(n.queue, "commandBuffer")
		msg(cb, "commit")
		msg(cb, "waitUntilCompleted")
		msg(n.queue, "release")
		n.queue = 0
	}
	for i, p := range n.frames {
		if p != 0 {
			n.release(p)
			n.frames[i] = 0
		}
	}
}
