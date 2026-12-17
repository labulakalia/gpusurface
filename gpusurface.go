// Package gpusurface presents frames that are already on the GPU, as a
// hardware video decoder leaves them, into a window without copying their
// pixels through CPU memory.
//
// A frame is an IOSurface on macOS and an ID3D11Texture2D on Windows, in
// BGRA, NV12 or P010. The surface wraps it as a texture once (a decoder
// cycles through a small pool of frames), samples it in one pass into the
// window's drawable, converting YUV to RGB in the shader, and presents at
// once: on macOS a CAMetalLayer of its own with two drawables and display
// sync off, on Windows a flip-model swap chain (flip-sequential for
// DirectComposition, flip-discard for HWND) presenting with sync interval 0
// and tearing where the system allows it.
//
// On iOS, Present also takes an IOSurface, and PresentPixelBuffer takes a
// CVPixelBuffer. A UIKit host supplies a UIView container for an independent
// Metal video view. See docs/ios-rendering.md for ownership and lifecycle.
//
// On Android, Present takes a ready RGBA8/RGBX8 AHardwareBuffer;
// PresentHardwareBuffer adds an input fence and explicit driver YUV sampling.
// A host supplies an independent ANativeWindow. See docs/android-rendering.md.
//
// On macOS and Windows, Present allocates nothing on the Go heap once each
// frame of the pool was seen. Timings, when asked for, record each frame's
// way from Present to the screen.
package gpusurface

import (
	"errors"
	"sync/atomic"
)

// Format is the pixel layout of a frame.
type Format uint8

const (
	FormatBGRA8 Format = iota + 1
	// FormatNV12 is 8-bit 4:2:0, luma plane then interleaved chroma,
	// BT.709 video range.
	FormatNV12
	// FormatP010 is NV12's layout with 10 bits a sample in the high bits
	// of 16, BT.709 video range.
	FormatP010
	// FormatBGR10A2 is 10-bit RGB in 32 bits, as an IOSurface 'l10r' holds
	// it.
	FormatBGR10A2
)

func (f Format) String() string {
	switch f {
	case FormatBGRA8:
		return "BGRA8"
	case FormatNV12:
		return "NV12"
	case FormatP010:
		return "P010"
	case FormatBGR10A2:
		return "BGR10A2"
	}
	return "unknown"
}

// Options configure a surface.
type Options struct {
	// Window is the window the surface fills: an NSWindow* on macOS, an
	// HWND on Windows (as mygo.Window.NativeHandle returns). On Windows the
	// surface makes the window's swap chain, so the window must have none.
	// On iOS, Window is a UIView* container supplied by the host;
	// it is not a MyGo window ID or the UI renderer's CAMetalLayer*.
	// On Android, Window is a dedicated video ANativeWindow*, never the
	// BufferQueue already used by the host UI renderer.
	Window uintptr
	// Adapter picks the GPU on Windows: the first DXGI adapter whose
	// description contains it, ignoring case (as "4080" or "Radeon"). Empty
	// takes the system's default. On macOS the surface draws on the default
	// Metal device.
	Adapter string
	// Timings is how many frames, from the first, record a Timing.
	Timings int
	// Composite, on Windows, shows the frames through a DirectComposition
	// target on Window that is not topmost, under the window's own content
	// and the topmost target a MyGo window with Transparent draws through,
	// which shows the frames where it paints nothing. The window may then
	// have a swap chain of its own.
	//
	// On macOS the surface's layer goes in a view of its own at the back of
	// the window's content view, under MyGo's surface view, which shows the
	// frames where the UI paints nothing; the view follows the window's
	// size, and Resize sets only the drawables' size. Close removes the
	// view. Without Composite the layer is added to the content view's own
	// layer, which suits a window holding nothing else.
	// On iOS a separate video UIView fills the container: Composite inserts
	// it behind the host's transparent UI; otherwise it is added above it.
	// On Android the host arranges a separate video Surface and transparent
	// UI; Composite does not create views or change their Z order.
	Composite bool
	// Drawable10Bit makes the drawables BGR10A2 instead of BGRA8, on macOS.
	Drawable10Bit bool
	// HDR10 presents the frames as BT.2020 PQ on macOS: BGR10A2
	// drawables, the layer's extended dynamic range on and its colour space
	// kCGColorSpaceITUR_2100_PQ, YUV converted with the BT.2020 matrix and
	// the overlay mapped to PQ at SDR reference white. SetHDR10 turns it
	// off and on again. Windows ignores it.
	HDR10 bool
	// Redraw, on Linux in picture mode (Surface.Bitmap), is called on the
	// presenting thread after each frame, to have the window draw it. Any
	// goroutine may be calling it.
	Redraw func()
	// Picture, on Linux, draws frames through Surface.Bitmap in the window's
	// content instead of presenting them in a Wayland subsurface.
	Picture bool
	// AboveWindow places the Wayland video and backdrop above opaque GTK content.
	AboveWindow bool
	// Dispatch posts a Wayland parent redraw to the GTK thread when frames
	// are submitted from a worker. Leave nil when presenting on the GTK thread.
	Dispatch func(func())
}

// Timing is the way of one frame from Present to the screen, in
// nanoseconds of the clock Now reads.
type Timing struct {
	// Submitted is when Present was called, Encoded when it returned with
	// the frame handed to the GPU and the compositor.
	Submitted, Encoded int64
	// Presented is when the frame reached the screen, as the platform
	// reports it, or 0 when it never did: a newer frame replaced it before
	// the next refresh, or the platform could not tell.
	Presented int64
}

// ErrUnsupported is the error of a feature the platform's surface lacks.
var ErrUnsupported = errors.New("gpusurface: not supported on this platform")

// ErrFormat is Present's error for a frame in a format the surface does
// not take.
var ErrFormat = errors.New("gpusurface: unsupported frame format")

// ErrClosed reports an operation on a surface after Close.
var ErrClosed = errors.New("gpusurface: surface is closed")

// timings records the frames' Timing, from the first, up to its capacity.
type timings struct {
	recs []Timing
	// next is the index of the next frame Present records; resolved counts
	// the frames whose Presented is final.
	next, resolved atomic.Int64
}

func (t *timings) start(submitted int64) int {
	i := int(t.next.Load())
	if i >= len(t.recs) {
		return -1
	}
	t.next.Store(int64(i + 1))
	t.recs[i].Submitted = submitted
	return i
}

func (t *timings) resolve(i int, presented int64) {
	if i < 0 || i >= len(t.recs) {
		return
	}
	atomic.StoreInt64(&t.recs[i].Presented, presented)
	t.resolved.Add(1)
}

// Timings returns the timing of each frame recorded, once Close returned.
func (s *Surface) Timings() []Timing {
	return s.timings.recs[:s.timings.next.Load()]
}
