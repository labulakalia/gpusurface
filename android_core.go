package gpusurface

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
)

var (
	errAndroidClosed      = errors.New("gpusurface: surface is closed")
	errAndroidNotReady    = errors.New("gpusurface: Android video target or input fence is not ready")
	errAndroidContextLost = errors.New("gpusurface: EGL context lost; Attach to recreate the target")
)

// HardwareBufferFrame is an Android AHardwareBuffer submission. Buffer and
// AcquireFenceFD are borrowed for the entire call. Set AcquireFenceFD to -1
// when the producer has completed its writes; fd 0 is a valid fence. The fd
// is never closed or transferred. Keep an AImage/producer lease alive until
// this synchronous call returns, even on failure; an AHardwareBuffer reference
// alone does not prevent the producer from reusing storage.
type HardwareBufferFrame struct {
	Buffer         uintptr
	AcquireFenceFD int
	// DriverYUV allows 8-bit YUV external sampling with the driver's implicit
	// conversion. The producer must validate its color matrix/range on the
	// target device. No explicit BT.601/709/full-range selection is promised.
	DriverYUV bool
}

// Matches AHardwareBuffer_Desc on supported 64-bit Android ABIs.
type androidBufferDesc struct {
	Width, Height, Layers, Format uint32
	Usage                         uint64
	Stride, Rfu0                  uint32
	Rfu1                          uint64
}

func validateAndroidBuffer(d androidBufferDesc, driverYUV bool) error {
	if d.Width == 0 || d.Height == 0 || d.Width > 32768 || d.Height > 32768 || d.Layers != 1 {
		return ErrFormat
	}
	if d.Usage&(1<<8) == 0 || d.Usage&(1<<14) != 0 {
		return fmt.Errorf("%w: Android buffer must be GPU sampled and unprotected", ErrUnsupported)
	}
	switch d.Format {
	case 1, 2:
		return nil // RGBA8 / RGBX8
	case 0x23:
		if driverYUV {
			return nil
		}
		return fmt.Errorf("%w: YUV requires explicit DriverYUV consent", ErrUnsupported)
	default:
		return ErrFormat
	}
}
func validateAndroidOptions(o Options) error {
	if o.Window == 0 {
		return errors.New("gpusurface: no independent ANativeWindow")
	}
	if o.Timings < 0 {
		return errors.New("gpusurface: negative timing capacity")
	}
	if o.HDR10 || o.Drawable10Bit || o.Picture || o.AboveWindow || o.Adapter != "" {
		return ErrUnsupported
	}
	return nil
}
func androidScale(scale float64) bool {
	return scale > 0 && !math.IsNaN(scale) && !math.IsInf(scale, 0)
}

// All EGL and GLES work, including destruction, runs on one OS thread. Calls
// serialize without a frame queue; Close rejects later calls and joins the
// worker only after native resources have been destroyed.
type androidExecutor struct {
	mu     sync.Mutex
	tasks  chan func()
	done   chan struct{}
	closed bool
}

func newAndroidExecutor() *androidExecutor {
	e := &androidExecutor{tasks: make(chan func()), done: make(chan struct{})}
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(e.done)
		for fn := range e.tasks {
			fn()
		}
	}()
	return e
}
func (e *androidExecutor) call(fn func() error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errAndroidClosed
	}
	done := make(chan error, 1)
	e.tasks <- func() { done <- fn() }
	return <-done
}
func (e *androidExecutor) close(fn func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	e.tasks <- fn
	close(e.tasks)
	<-e.done
}

type androidNative interface {
	attach(uintptr) error
	detach()
	size() (int, int, error)
	resize(int, int) error
	present(HardwareBufferFrame) error
	close()
}
type androidCore struct {
	exec    *androidExecutor
	native  androidNative
	timings *timings
	scale   float64 // accessed only on the executor
}

func (c *androidCore) present(f HardwareBufferFrame, now func() int64) error {
	return c.exec.call(func() error {
		if f.Buffer == 0 || f.AcquireFenceFD < -1 || int64(f.AcquireFenceFD) > math.MaxInt32 {
			return ErrFormat
		}
		submitted := now()
		if err := c.native.present(f); err != nil {
			return err
		}
		if i := c.timings.start(submitted); i >= 0 {
			c.timings.recs[i].Encoded = now()
			c.timings.resolve(i, 0)
		}
		return nil
	})
}
func (c *androidCore) attach(window uintptr) error {
	return c.exec.call(func() error {
		if window == 0 {
			return ErrFormat
		}
		return c.native.attach(window)
	})
}
func (c *androidCore) resize(w, h int) error {
	return c.exec.call(func() error {
		if w < 1 || h < 1 || w > 32768 || h > 32768 {
			return ErrFormat
		}
		return c.native.resize(w, h)
	})
}
func (c *androidCore) size() (w, h int) {
	_ = c.exec.call(func() error { var err error; w, h, err = c.native.size(); return err })
	return
}
func (c *androidCore) setScale(v float64) error {
	return c.exec.call(func() error {
		if !androidScale(v) {
			return ErrFormat
		}
		c.scale = v
		return nil
	})
}
func (c *androidCore) getScale() float64 {
	v := 1.0
	_ = c.exec.call(func() error { v = c.scale; return nil })
	return v
}
func (c *androidCore) detach() { _ = c.exec.call(func() error { c.native.detach(); return nil }) }
func (c *androidCore) close()  { c.exec.close(c.native.close) }

func androidExtension(list, name string) bool {
	for _, token := range strings.Fields(list) {
		if token == name {
			return true
		}
	}
	return false
}

func androidFenceResult(result int32, events int16) error {
	if result < 0 || events&(8|16|32) != 0 {
		return errors.New("gpusurface: invalid or failed acquire fence")
	}
	if result == 0 || events&1 == 0 {
		return errAndroidNotReady
	}
	return nil
}
