//go:build android && (arm64 || amd64)

package gpusurface

import "time"

var ErrClosed = errAndroidClosed
var ErrNotReady = errAndroidNotReady
var ErrContextLost = errAndroidContextLost

// Surface displays AHardwareBuffers through an independent ANativeWindow.
// All EGL/GL calls run on an internal locked OS thread. Present is synchronous
// through GPU reading completion, so the producer may reuse input on return.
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

// PresentHardwareBuffer borrows the input and its fence. An unsignaled fence
// returns ErrNotReady immediately; no ownership is transferred on any path.
// Successful return means GPU reads have finished, not that the image was shown.
func (s *Surface) PresentHardwareBuffer(f HardwareBufferFrame) error { return s.core.present(f, Now) }
func (s *Surface) Resize(w, h int) error                             { return s.core.resize(w, h) }
func (s *Surface) Size() (int, int)                                  { return s.core.size() }

// Scale defaults to 1. The Android host can supply its pixels-per-dp density.
func (s *Surface) Scale() float64           { return s.core.getScale() }
func (s *Surface) SetScale(v float64) error { return s.core.setScale(v) }

// Attach rebuilds EGL resources, including after context loss. The host must
// keep window valid until the call returns; the backend acquires its own ref.
func (s *Surface) Attach(window uintptr) error { return s.core.attach(window) }

// Detach releases the target and all imports. Host surfaceDestroyed must call
// this synchronously before allowing Android to invalidate its native surface.
// The host also detaches on background and attaches on foreground/recreation.
func (s *Surface) Detach() { s.core.detach() }
func (s *Surface) Close()  { s.core.close() }

var androidClockStart = time.Now()

func Now() int64 { return time.Since(androidClockStart).Nanoseconds() }
