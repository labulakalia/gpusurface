//go:build android && (arm64 || amd64)

package gpusurface

import (
	"errors"
	"syscall"
	"time"
	"unsafe"
)

var ErrBusy = errors.New("gpusurface: Android GPU frame limit reached")
var ErrNotReady = errAndroidNotReady
var ErrContextLost = errAndroidContextLost

// Surface displays AHardwareBuffers through an independent ANativeWindow.
// EGL/GL runs on a locked OS thread. Only PresentHardwareBufferAsync may
// transfer outstanding GPU reads to the caller via a release fence.
type Surface struct {
	timings timings
	core    *androidCore
}

// New takes an ANativeWindow* in Options.Window. The host supplies a dedicated
// video SurfaceView/Surface and arranges transparent UI above it. Composite
// describes that host arrangement; the library does not create Java views or
// change Z order. API 26+ and required EGL/GLES extensions are checked at run time.
func New(o Options) (*Surface, error) {
	if err := validateAndroidOptions(o); err != nil {
		return nil, err
	}
	if err := loadAndroid(); err != nil {
		return nil, err
	}
	s := &Surface{timings: timings{recs: make([]Timing, o.Timings)}}
	n := &androidEGL{}
	s.core = &androidCore{exec: newAndroidExecutor(), native: n, timings: &s.timings, scale: 1}
	if err := s.core.attach(o.Window); err != nil {
		s.core.close()
		return nil, err
	}
	return s, nil
}

// Present accepts an AHardwareBuffer whose producer writes have completed.
// RGBA8/RGBX8 only. YUV and input fences use PresentHardwareBuffer explicitly.
func (s *Surface) Present(buffer uintptr) error {
	return s.PresentHardwareBuffer(HardwareBufferFrame{Buffer: buffer, AcquireFenceFD: -1})
}

// PresentTagged is Present with a tag delivered to the OnPresented handler.
func (s *Surface) PresentTagged(buffer uintptr, tag int64) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.presentTagged(HardwareBufferFrame{Buffer: buffer, AcquireFenceFD: -1}, tag, Now)
}

// OnPresented sets f to be called for each successfully submitted frame.
// Passing nil clears the handler.
func (s *Surface) OnPresented(f func(tag, submitted, presented int64)) {
	if s == nil || s.core == nil {
		return
	}
	s.core.setOnPresented(f)
}

// PresentHardwareBuffer borrows the input and its fence. When
// EGL_ANDROID_native_fence_sync is available, the GPU waits on a duplicated
// fence fd asynchronously; otherwise an unsignaled fence returns ErrNotReady.
// No ownership is transferred on any path. Successful return means GPU reads
// have finished, not that the image was shown.
func (s *Surface) PresentHardwareBuffer(f HardwareBufferFrame) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.present(f, Now)
}
func (s *Surface) Resize(w, h int) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.resize(w, h)
}
func (s *Surface) Size() (int, int) {
	if s == nil || s.core == nil {
		return 0, 0
	}
	return s.core.size()
}

// Scale defaults to 1. The Android host can supply its pixels-per-dp density.
func (s *Surface) Scale() float64 {
	if s == nil || s.core == nil {
		return 1
	}
	return s.core.getScale()
}
func (s *Surface) SetScale(v float64) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.setScale(v)
}

// Attach rebuilds EGL resources, including after context loss. The host must
// keep window valid until the call returns; the backend acquires its own ref.
func (s *Surface) Attach(window uintptr) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.attach(window)
}

// Detach releases the target and all imports. Host surfaceDestroyed must call
// this synchronously before allowing Android to invalidate its native surface.
// The host also detaches on background and attaches on foreground/recreation.
func (s *Surface) Detach() {
	if s == nil || s.core == nil {
		return
	}
	s.core.detach()
}
func (s *Surface) Close() {
	if s == nil || s.core == nil {
		return
	}
	s.core.close()
}

var androidClockStart = time.Now()

func Now() int64 {
	var ts syscall.Timespec
	if _, _, errno := syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 1, uintptr(unsafe.Pointer(&ts)), 0); errno == 0 {
		return ts.Nano()
	}
	return time.Since(androidClockStart).Nanoseconds()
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
	return s.core.exec.call(func() error { s.core.viewport = v; return nil })
}
func (s *Surface) PresentHardwareBufferTagged(frame HardwareBufferFrame, tag int64) error {
	if s == nil || s.core == nil {
		return ErrClosed
	}
	return s.core.presentTagged(frame, tag, Now)
}

// PresentHardwareBufferAsync returns a caller-owned release fence. Keep the
// producer lease until it signals or transfer it to AImage_deleteAsync.
// A negative descriptor means reads are complete. Errors return no fence.
func (s *Surface) PresentHardwareBufferAsync(frame HardwareBufferFrame, tag int64) (int, error) {
	fd := -1
	frame.releaseFD = &fd
	err := s.PresentHardwareBufferTagged(frame, tag)
	return fd, err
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
