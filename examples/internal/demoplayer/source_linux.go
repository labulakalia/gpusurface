//go:build linux && !android && (amd64 || arm64)

package demoplayer

import (
	gs "github.com/labulakalia/gpusurface"
	"runtime"
	"unsafe"
)

type nativeSource struct {
	s      *gs.Surface
	frames [Frames]gs.DMABuf
	pixels [Frames][]byte
}

func options(window uintptr) gs.Options {
	return gs.Options{Window: window, Picture: true, Timings: 120}
}
func backend() string { return "Linux / CPU NV12 picture mode (not DMA-BUF zero-copy)" }
func newSource(s *gs.Surface) (source, error) {
	n := &nativeSource{s: s}
	for i := range n.frames {
		rgba, _ := Pattern(Width, Height, i)
		p, _ := NV12(rgba, Width, Height)
		n.pixels[i] = p
		n.frames[i] = gs.DMABuf{Fourcc: gs.FourccNV12, Width: Width, Height: Height, Planes: 2, Pitches: [4]uint32{Width, Width}, CPU: [4]unsafe.Pointer{unsafe.Pointer(&p[0]), unsafe.Pointer(&p[Width*Height])}, Serial: uint64(i + 1)}
	}
	return n, nil
}
func (n *nativeSource) present(i int) error {
	err := n.s.Present(uintptr(unsafe.Pointer(&n.frames[i])))
	runtime.KeepAlive(n)
	return err
}
func (n *nativeSource) close() {}
