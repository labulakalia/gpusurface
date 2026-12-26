//go:build ios && arm64

package gpusurface

import (
	"errors"
	"runtime"
	"time"
)

// ErrNotReady reports a detached, inactive, zero-sized, or unavailable iOS target.
// The caller retains its input and can retry when the target becomes active.
var ErrNotReady = errIOSNotReady

// ErrBusy reports three GPU submissions still in flight. The input was not
// accepted; the producer can drop it or retry without growing a frame queue.
var ErrBusy = errIOSBusy

// Surface presents GPU frames in a UIView of its own on iOS. New, Resize,
// Attach, Detach and Close run on the UIKit main thread. Present can run on
// another goroutine; operations are serialized internally. The producer must
// keep each input valid for the call and must not overwrite its pixels until
// the surface's command queue has finished reading them. Native input objects
// are retained until GPU completion, independently of the producer's reference.
type Surface struct {
	timings timings
	core    *iosCore
}

// New creates an SDR Metal video view filling opts.Window, a UIView* container
// supplied by the host. Composite inserts it at index 0, behind the host's
// transparent UI; otherwise it is appended above the container's contents.
// The view never handles touches. HDR10, Drawable10Bit and desktop-only output
// options are unsupported. A view not yet in a window is allowed, but cannot
// present until attached to an active window with nonzero bounds.
func New(opts Options) (*Surface, error) {
	if err := validateIOSOptions(opts); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := iosMainThread(); err != nil {
		return nil, err
	}
	native, err := newIOSNative(opts)
	if err != nil {
		return nil, err
	}
	s := &Surface{timings: timings{recs: make([]Timing, opts.Timings)}}
	s.core = &iosCore{native: native, timings: &s.timings}
	return s, nil
}

// Present presents an IOSurfaceRef, matching the macOS input contract. BGRA8,
// NV12 video range (420v), and NV12 full range (420f) are accepted when Metal
// can import them. Raw IOSurface YUV uses BT.709; use PresentPixelBuffer to
// preserve a Core Video BT.601/BT.709 matrix attachment.
func (s *Surface) Present(surface uintptr) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.present(surface, iosIOSurface, Now)
}

// PresentTagged is Present with a tag delivered to the OnPresented handler.
func (s *Surface) PresentTagged(surface uintptr, tag int64) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.presentTagged(surface, iosIOSurface, tag, Now)
}

// OnPresented sets f to be called for each successfully submitted frame.
// Passing nil clears the handler.
func (s *Surface) OnPresented(f func(tag, submitted, presented int64)) {
	if s == nil || s.core == nil {
		return
	}
	s.core.setOnPresented(f)
}

// PresentPixelBuffer presents a CVPixelBufferRef without downloading pixels.
// Supports BGRA8, NV12 video/full range, and BT.601/BT.709 matrix attachments.
// An absent matrix defaults to BT.709 as on the desktop backend. Unsupported
// formats/matrices are rejected. Returns before the GPU finishes; the caller
// may release its own reference after a successful call, but must not mutate
// the input while the GPU is reading it. CVPixelBuffer pools must respect the
// retained reference before reusing storage.
func (s *Surface) PresentPixelBuffer(buffer uintptr) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.present(buffer, iosPixelBuffer, Now)
}

// Resize sets the drawable size in physical pixels. The video UIView continues
// to follow its container's bounds. Subsequent UIKit layouts update the size
// to bounds multiplied by the current screen scale.
func (s *Surface) Resize(w, h int) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := iosMainThread(); err != nil {
		return err
	}
	return s.core.resize(w, h)
}

func (s *Surface) Size() (w, h int) {
	if s == nil || s.core == nil {
		return 0, 0
	}
	t := s.core.target()
	return t.width, t.height
}

// Scale returns the current screen's pixels per UIKit point.
func (s *Surface) Scale() float64 {
	if s == nil || s.core == nil {
		return 1
	}
	return s.core.target().scale
}

// Attach moves the existing video view to a new UIView* container. Metal
// resources remain alive. This also reattaches a surface after Detach.
func (s *Surface) Attach(view uintptr) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := iosMainThread(); err != nil {
		return err
	}
	return s.core.attach(view)
}

// Detach removes the video view without destroying its GPU resources. Call
// on the main thread. Present returns ErrNotReady until a valid Attach.
func (s *Surface) Detach() {
	if s == nil || s.core == nil {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := iosMainThread(); err != nil {
		panic(err)
	}
	s.core.detach()
}

// Close stops submission, removes the view and releases the surface's native
// references. GPU completion handlers retain only the resources still needed
// by submitted work. It is idempotent and must run on the main thread; it does
// not wait for a display callback or block the main thread on the GPU.
func (s *Surface) Close() {
	if s == nil || s.core == nil {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := iosMainThread(); err != nil {
		panic(err)
	}
	s.core.close()
}

// Device and Queue return borrowed MTLDevice* and MTLCommandQueue* handles,
// valid until Close. Producers using the same queue commit their writes before
// Present and enqueue reuse after it; other queues require producer-side GPU
// synchronization before submission. Do not release these borrowed handles.
func (s *Surface) Device() uintptr { return s.iosHandle(false) }
func (s *Surface) Queue() uintptr  { return s.iosHandle(true) }

func (s *Surface) iosHandle(queue bool) uintptr {
	if s == nil || s.core == nil {
		return 0
	}
	s.core.mu.Lock()
	defer s.core.mu.Unlock()
	if s.core.closed {
		return 0
	}
	n, ok := s.core.native.(*iosMetal)
	if !ok || n == nil {
		return 0
	}
	if queue {
		return n.queue
	}
	return n.device
}

var iosClockFallbackStart = time.Now()

// Now reads the monotonic host clock, in nanoseconds.
func Now() int64 {
	if err := loadIOS(); err != nil {
		return time.Since(iosClockFallbackStart).Nanoseconds()
	}
	return int64(iosAPI.clock())
}

func iosMainThread() error {
	if err := loadIOS(); err != nil {
		return err
	}
	if iosAPI.mainThread() == 0 {
		return errors.New("gpusurface: UIKit operation requires the main thread")
	}
	return nil
}

// SetViewport applies to subsequent submissions. Resubmit the last leased
// decoder frame for immediate redraw while a remote desktop is idle.
func (s *Surface) SetViewport(v Viewport) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	if !v.valid() {
		return ErrFormat
	}
	s.core.mu.Lock()
	defer s.core.mu.Unlock()
	if s.core.closed {
		return ErrClosed
	}
	s.core.viewport = v
	return nil
}
func (s *Surface) PresentPixelBufferTagged(buffer uintptr, tag int64) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.presentTagged(buffer, iosPixelBuffer, tag, Now)
}

// OnDisplayed reports actual display timestamps where supported, separately
// from submission. Callbacks must not block or re-enter the surface. A
// dropped frame or destroyed target may have no timestamp.
func (s *Surface) OnDisplayed(f func(tag, submitted, displayed int64)) {
	if s == nil || s.core == nil {
		return
	}
	if f == nil {
		s.core.onDisplayed.Store(nil)
		return
	}
	s.core.onDisplayed.Store(&f)
}
