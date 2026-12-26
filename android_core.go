package gpusurface

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	errAndroidClosed      = ErrClosed
	errAndroidNotReady    = errors.New("gpusurface: Android video target or input fence is not ready")
	errAndroidContextLost = errors.New("gpusurface: EGL context lost; Attach to recreate the target")
)

// HardwareBufferFrame is an Android AHardwareBuffer submission. Buffer and
// AcquireFenceFD are borrowed for the entire call. Set AcquireFenceFD to -1
// when the producer has completed its writes; fd 0 is a valid fence. The fd
// is never closed or transferred. Hold the producer lease through synchronous
// calls or until the returned asynchronous release fence signals. A buffer
// reference alone does not prevent producer reuse.
type HardwareBufferFrame struct {
	viewport       Viewport
	displayed      *func(int64)
	releaseFD      *int
	Buffer         uintptr
	AcquireFenceFD int
	// DriverYUV allows implicit conversion if the source metadata or raw
	// sampler is unavailable. Its color accuracy depends on the driver.
	DriverYUV bool
	// Matrix selects BT.601 or BT.709 on GL_EXT_YUV_target. Zero always
	// uses the driver. DriverYUV permits fallback if raw sampling is absent.
	Matrix    int
	FullRange bool
	// Crop in buffer pixels, right and bottom exclusive. Zero uses all pixels.
	Crop [4]int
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
	switch {
	case d.Format == 1 || d.Format == 2:
		return nil // RGBA8 / RGBX8
	case d.Format == 0x23 || d.Format == 0x11 || d.Format == 0x22 || d.Format >= 0x7f000000:
		// YUV_420_888 (0x23), YCrCb_420_SP / NV21 (0x11), IMPLEMENTATION_DEFINED (0x22),
		// and vendor hardware-decoder private YUV formats (>= 0x7f000000).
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
	viewport    Viewport
	onDisplayed atomic.Pointer[func(int64, int64, int64)]
	exec        *androidExecutor
	native      androidNative
	timings     *timings
	scale       float64 // accessed only on the executor
	cachedSize  atomic.Uint64
	cachedScale atomic.Uint64
	closed      atomic.Bool
	onPresented atomic.Pointer[func(tag, submitted, presented int64)]
}

func (c *androidCore) setOnPresented(f func(tag, submitted, presented int64)) {
	if f == nil {
		c.onPresented.Store(nil)
		return
	}
	c.onPresented.Store(&f)
}

func (c *androidCore) storeSize(w, h int) {
	if w > 0 && h > 0 {
		c.cachedSize.Store(uint64(uint32(w))<<32 | uint64(uint32(h)))
	} else {
		c.cachedSize.Store(0)
	}
}

func (c *androidCore) present(f HardwareBufferFrame, now func() int64) error {
	return c.presentTagged(f, 0, now)
}

func (c *androidCore) presentTagged(f HardwareBufferFrame, tag int64, now func() int64) error {
	var submitted int64
	err := c.exec.call(func() error {
		if f.Buffer == 0 || f.AcquireFenceFD < -1 || int64(f.AcquireFenceFD) > math.MaxInt32 {
			return ErrFormat
		}
		submitted = now()
		f.viewport = c.viewport
		if cb := c.onDisplayed.Load(); cb != nil {
			report := func(at int64) { (*cb)(tag, submitted, at) }
			f.displayed = &report
		}
		if err := c.native.present(f); err != nil {
			return err
		}
		// Android 旋转后实际尺寸可能到第一次 swap 才改变。
		if w, h, err := c.native.size(); err == nil {
			c.storeSize(w, h)
		}
		if i := c.timings.start(submitted); i >= 0 {
			c.timings.recs[i].Encoded = now()
			c.timings.resolve(i, 0)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if cb := c.onPresented.Load(); cb != nil {
		(*cb)(tag, submitted, 0)
	}
	return nil
}
func (c *androidCore) attach(window uintptr) error {
	return c.exec.call(func() error {
		if window == 0 {
			return ErrFormat
		}
		if err := c.native.attach(window); err != nil {
			c.storeSize(0, 0)
			return err
		}
		if w, h, err := c.native.size(); err == nil {
			c.storeSize(w, h)
		} else {
			c.storeSize(0, 0)
		}
		return nil
	})
}
func (c *androidCore) resize(w, h int) error {
	return c.exec.call(func() error {
		if w < 1 || h < 1 || w > 32768 || h > 32768 {
			return ErrFormat
		}
		if err := c.native.resize(w, h); err != nil {
			return err
		}
		if cw, ch, err := c.native.size(); err == nil {
			c.storeSize(cw, ch)
		} else {
			c.storeSize(w, h)
		}
		return nil
	})
}
func (c *androidCore) size() (w, h int) {
	if c.closed.Load() {
		return 0, 0
	}
	v := c.cachedSize.Load()
	return int(v >> 32), int(uint32(v))
}
func (c *androidCore) setScale(v float64) error {
	return c.exec.call(func() error {
		if !androidScale(v) {
			return ErrFormat
		}
		c.cachedScale.Store(math.Float64bits(v))
		return nil
	})
}
func (c *androidCore) getScale() float64 {
	if c.closed.Load() {
		return 1
	}
	if bits := c.cachedScale.Load(); bits != 0 {
		return math.Float64frombits(bits)
	}
	if androidScale(c.scale) {
		return c.scale
	}
	return 1
}
func (c *androidCore) detach() {
	_ = c.exec.call(func() error {
		c.native.detach()
		c.storeSize(0, 0)
		return nil
	})
}
func (c *androidCore) close() {
	c.exec.close(func() {
		c.closed.Store(true)
		c.storeSize(0, 0)
		c.cachedScale.Store(0)
		c.native.close()
	})
}

// androidDrainGLErrors drains up to 32 queued GL errors so a previous error
// never bleeds into a later frame. Returns the first error code and whether
// GL_CONTEXT_LOST (0x507) was observed.
func androidDrainGLErrors(getError func() uint32) (first uint32, contextLost bool) {
	for range 32 {
		code := getError()
		if code == 0 {
			break
		}
		if code == 0x507 {
			return code, true
		}
		if first == 0 {
			first = code
		}
	}
	return first, false
}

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

func androidYUV(matrix int, full bool) (levels, coeff [4]float32) {
	levels = [4]float32{16.0 / 255, 255.0 / 219, 128.0 / 255, 255.0 / 224}
	if full {
		levels = [4]float32{0, 1, 128.0 / 255, 1}
	}
	coeff = [4]float32{1.5748, -0.187324, -0.468124, 1.8556}
	if matrix == 601 {
		coeff = [4]float32{1.402, -0.344136, -0.714136, 1.772}
	}
	return
}
