package gpusurface

// This file deliberately has no platform constraint: submission policy and
// color conversion can be tested without UIKit, an Apple SDK, or a GPU.
import (
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
)

var (
	errIOSGPU      = errors.New("gpusurface: Metal command buffer failed; recreate the surface")
	errIOSClosed   = ErrClosed
	errIOSNotReady = errors.New("gpusurface: video target is not active or has no drawable")
	errIOSBusy     = errors.New("gpusurface: GPU frame limit reached")
)

type iosInput uint32

const (
	iosPixelBuffer iosInput = iota
	iosIOSurface
	iosBGRA     uint32 = 0x42475241
	iosNV12     uint32 = 0x34323076 // 420v, video range
	iosNV12Full uint32 = 0x34323066 // 420f, full range
)

type iosFrameInfo struct {
	width, height           int
	format                  uint32
	planes                  int
	planeWidth, planeHeight [2]int
	// 0: absent (BT.709, matching desktop); 1: BT.601; 2: BT.709.
	// Other attachments must be rejected rather than silently miscolored.
	matrix int
}

type iosTarget struct {
	width, height int
	scale         float64
	ready         bool
	generation    uint64 // invalidates a pending drawable even after same-size reattachment
}

// Five float4 vectors, matching the Metal constant buffer. The shader dots
// (Y, Cb, Cr) against the three rows after range normalization.
type iosUniforms [20]float32

const iosMaxDimension = 32768

func iosFrameUniforms(f iosFrameInfo, target iosTarget) (iosUniforms, error) {
	var u iosUniforms
	// Bounds also make FitRect's products safe on supported 64-bit iOS CPUs.
	if f.width < 1 || f.height < 1 || f.width > iosMaxDimension || f.height > iosMaxDimension {
		return u, ErrFormat
	}
	if target.width < 1 || target.height < 1 || target.width > iosMaxDimension || target.height > iosMaxDimension {
		return u, errIOSNotReady
	}
	switch f.format {
	case iosBGRA:
		if f.planes != 0 {
			return u, ErrFormat
		}
	case iosNV12, iosNV12Full:
		if f.planes != 2 || f.planeWidth != [2]int{f.width, (f.width + 1) / 2} ||
			f.planeHeight != [2]int{f.height, (f.height + 1) / 2} {
			return u, ErrFormat
		}
	default:
		return u, ErrFormat
	}
	fit, _ := fitRect(uintptr(f.width), uintptr(f.height), uintptr(target.width), uintptr(target.height))
	copy(u[:4], fit[:])
	if f.format == iosBGRA {
		return u, nil
	}
	if f.format == iosNV12 {
		u[4], u[5], u[6], u[7] = 16.0/255, 255.0/219, 128.0/255, 255.0/224
	} else {
		u[4], u[5], u[6], u[7] = 0, 1, 128.0/255, 1
	}
	switch f.matrix {
	case 0, 2:
		u[8], u[10] = 1, 1.5748
		u[12], u[13], u[14] = 1, -0.187324, -0.468124
		u[16], u[17] = 1, 1.8556
	case 1:
		u[8], u[10] = 1, 1.402
		u[12], u[13], u[14] = 1, -0.344136, -0.714136
		u[16], u[17] = 1, 1.772
	default:
		return iosUniforms{}, fmt.Errorf("%w: iOS YUV matrix", ErrUnsupported)
	}
	return u, nil
}

// Native objects never store Go pointers. purego owns callback closures; each
// successful present retains its input until the Metal completion callback.
type iosNative interface {
	target() iosTarget
	// These may overlap a lifecycle operation. Implementations retain
	// their working set and revalidate the target before committing.
	frameInfo(uintptr, iosInput) (iosFrameInfo, error)
	present(uintptr, iosInput, iosUniforms, iosTarget) error
	resize(int, int) error
	attach(uintptr) error
	detach()
	close()
}

type iosCore struct {
	// Only submitters take submitMu. UIKit must never queue behind a
	// worker waiting for nextDrawable. mu protects lifecycle and timings.
	submitMu    sync.Mutex
	mu          sync.Mutex
	native      iosNative
	timings     *timings
	closed      bool
	onPresented atomic.Pointer[func(tag, submitted, presented int64)]
}

func (c *iosCore) setOnPresented(f func(tag, submitted, presented int64)) {
	if f == nil {
		c.onPresented.Store(nil)
		return
	}
	c.onPresented.Store(&f)
}

func validateIOSOptions(opts Options) error {
	if opts.Window == 0 {
		return errors.New("gpusurface: no UIView container")
	}
	if opts.Timings < 0 {
		return errors.New("gpusurface: negative timing capacity")
	}
	if opts.HDR10 || opts.Drawable10Bit || opts.Adapter != "" || opts.Picture || opts.AboveWindow {
		return ErrUnsupported
	}
	return nil
}

func (c *iosCore) present(frame uintptr, kind iosInput, now func() int64) error {
	return c.presentTagged(frame, kind, 0, now)
}

func (c *iosCore) presentTagged(frame uintptr, kind iosInput, tag int64, now func() int64) error {
	c.submitMu.Lock()
	submitted, err := c.submit(frame, kind, now)
	if err != nil {
		c.submitMu.Unlock()
		return err
	}
	// A commit may have completed just before Close acquired the lock.
	// Keep its successful return, but do not start new bookkeeping after
	// Close. Timings must remain immutable for the caller.
	var cb *func(tag, submitted, presented int64)
	c.mu.Lock()
	if !c.closed {
		if i := c.timings.start(submitted); i >= 0 {
			c.timings.recs[i].Encoded = now()
			c.timings.resolve(i, 0)
		}
		cb = c.onPresented.Load()
	}
	c.mu.Unlock()
	c.submitMu.Unlock()
	if cb != nil {
		(*cb)(tag, submitted, 0)
	}
	return nil
}

func (c *iosCore) submit(frame uintptr, kind iosInput, now func() int64) (int64, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, errIOSClosed
	}
	if frame == 0 {
		c.mu.Unlock()
		return 0, ErrFormat
	}
	submitted := now()
	target := c.native.target()
	c.mu.Unlock()
	if !target.ready {
		return 0, errIOSNotReady
	}
	f, err := c.native.frameInfo(frame, kind)
	if err != nil {
		return 0, err
	}
	u, err := iosFrameUniforms(f, target)
	if err != nil {
		return 0, err
	}
	return submitted, c.native.present(frame, kind, u, target)
}

func (c *iosCore) resize(w, h int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errIOSClosed
	}
	if w < 1 || h < 1 || w > iosMaxDimension || h > iosMaxDimension {
		return fmt.Errorf("gpusurface: size %dx%d", w, h)
	}
	return c.native.resize(w, h)
}

func (c *iosCore) attach(view uintptr) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errIOSClosed
	}
	if view == 0 {
		return errors.New("gpusurface: no UIView container")
	}
	return c.native.attach(view)
}

func (c *iosCore) detach() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.native.detach()
	}
}

func (c *iosCore) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		c.native.close()
	}
}

func (c *iosCore) target() iosTarget {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return iosTarget{scale: 1}
	}
	t := c.native.target()
	if math.IsNaN(t.scale) || math.IsInf(t.scale, 0) || t.scale <= 0 {
		t.scale = 1
	}
	return t
}
