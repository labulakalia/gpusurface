//go:build windows

package demoplayer

import (
	"fmt"
	"github.com/ebitengine/purego"
	gs "github.com/labulakalia/gpusurface"
	"runtime"
	"unsafe"
)

type nativeSource struct {
	s      *gs.Surface
	frames [Frames]uintptr
}

func options(window uintptr) gs.Options {
	return gs.Options{Window: window, Composite: true, Timings: 120}
}
func backend() string { return "Windows / D3D11 BGRA8" }
func com(object uintptr, index int, args ...uintptr) uintptr {
	table := *(*uintptr)(unsafe.Pointer(object))
	fn := *(*uintptr)(unsafe.Pointer(table + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := purego.SyscallN(fn, append([]uintptr{object}, args...)...)
	return r
}
func newSource(s *gs.Surface) (_ source, err error) {
	n := &nativeSource{s: s}
	defer func() {
		if err != nil {
			n.close()
		}
	}()
	for i := range n.frames {
		rgba, _ := Pattern(Width, Height, i)
		p := bgra(rgba)
		// D3D11_TEXTURE2D_DESC: one BGRA8 immutable shader-resource texture.
		desc := [11]uint32{Width, Height, 1, 1, 87, 1, 0, 1, 8, 0, 0}
		data := struct {
			pixels       unsafe.Pointer
			pitch, slice uint32
		}{unsafe.Pointer(&p[0]), Width * 4, 0}
		hr := com(s.Device(), 5, uintptr(unsafe.Pointer(&desc[0])), uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&n.frames[i])))
		runtime.KeepAlive(p)
		if int32(hr) < 0 {
			return nil, fmt.Errorf("demo CreateTexture2D: HRESULT 0x%x", uint32(hr))
		}
	}
	return n, nil
}
func (n *nativeSource) present(i int) error { return n.s.Present(n.frames[i]) }
func (n *nativeSource) close() {
	for i, p := range n.frames {
		if p != 0 {
			com(p, 2)
			n.frames[i] = 0
		}
	}
}
