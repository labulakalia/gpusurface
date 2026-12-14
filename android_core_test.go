package gpusurface

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"
)

func TestAndroidBufferValidation(t *testing.T) {
	good := androidBufferDesc{Width: 1920, Height: 1080, Layers: 1, Format: 1, Usage: 1 << 8}
	for _, format := range []uint32{1, 2, 0x23} {
		d := good
		d.Format = format
		if err := validateAndroidBuffer(d, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name   string
		change func(*androidBufferDesc)
		want   error
	}{
		{"zero width", func(d *androidBufferDesc) { d.Width = 0 }, ErrFormat},
		{"oversize", func(d *androidBufferDesc) { d.Height = 32769 }, ErrFormat},
		{"array", func(d *androidBufferDesc) { d.Layers = 2 }, ErrFormat},
		{"no sampling", func(d *androidBufferDesc) { d.Usage = 0 }, ErrUnsupported},
		{"protected", func(d *androidBufferDesc) { d.Usage |= 1 << 14 }, ErrUnsupported},
		{"P010", func(d *androidBufferDesc) { d.Format = 0x36 }, ErrFormat},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := good
			test.change(&d)
			if err := validateAndroidBuffer(d, true); !errors.Is(err, test.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
	good.Format = 0x23
	if err := validateAndroidBuffer(good, false); !errors.Is(err, ErrUnsupported) {
		t.Fatal("implicit YUV color conversion accepted")
	}
	good.Width, good.Height = 32768, 32768
	if err := validateAndroidBuffer(good, true); err != nil {
		t.Fatal(err)
	}
	if unsafe.Sizeof(androidBufferDesc{}) != 40 || unsafe.Offsetof(good.Usage) != 16 || unsafe.Offsetof(good.Rfu1) != 32 {
		t.Fatal("AHardwareBuffer_Desc ABI")
	}
}
func TestAndroidOptions(t *testing.T) {
	if err := validateAndroidOptions(Options{Window: 1, Composite: true}); err != nil {
		t.Fatal(err)
	}
	for _, o := range []Options{{}, {Window: 1, Timings: -1}, {Window: 1, HDR10: true}, {Window: 1, Drawable10Bit: true}, {Window: 1, Adapter: "gpu"}, {Window: 1, Picture: true}, {Window: 1, AboveWindow: true}} {
		if validateAndroidOptions(o) == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
}

type androidFake struct {
	attached                  bool
	w, h                      int
	closes, detaches, submits int
	frame                     HardwareBufferFrame
	failure                   error
}

func (n *androidFake) attach(uintptr) error {
	if n.failure != nil {
		return n.failure
	}
	n.attached = true
	n.w, n.h = 640, 360
	return nil
}
func (n *androidFake) detach() { n.attached = false; n.detaches++ }
func (n *androidFake) size() (int, int, error) {
	if !n.attached {
		return 0, 0, errAndroidNotReady
	}
	return n.w, n.h, nil
}
func (n *androidFake) resize(w, h int) error {
	if !n.attached {
		return errAndroidNotReady
	}
	n.w, n.h = w, h
	return n.failure
}
func (n *androidFake) present(f HardwareBufferFrame) error {
	if !n.attached {
		return errAndroidNotReady
	}
	n.frame = f
	n.submits++
	return n.failure
}
func (n *androidFake) close() { n.closes++; n.attached = false }
func androidTestCore(t *testing.T) (*androidCore, *androidFake) {
	t.Helper()
	n := &androidFake{}
	c := &androidCore{exec: newAndroidExecutor(), native: n, timings: &timings{recs: make([]Timing, 2)}, scale: 1}
	t.Cleanup(c.close)
	return c, n
}
func TestAndroidCoreLifecycle(t *testing.T) {
	c, n := androidTestCore(t)
	now := func() int64 { return 42 }
	f := HardwareBufferFrame{Buffer: 1, AcquireFenceFD: -1}
	if err := c.present(f, now); !errors.Is(err, errAndroidNotReady) {
		t.Fatal(err)
	}
	if err := c.attach(0); !errors.Is(err, ErrFormat) {
		t.Fatal(err)
	}
	if err := c.attach(1); err != nil {
		t.Fatal(err)
	}
	if err := c.resize(1920, 1080); err != nil {
		t.Fatal(err)
	}
	if w, h := c.size(); w != 1920 || h != 1080 {
		t.Fatal("resize")
	}
	if err := c.attach(2); err != nil {
		t.Fatal(err)
	}
	c.detach()
	if w, h := c.size(); w != 0 || h != 0 {
		t.Fatal("detached size")
	}
	if err := c.resize(4, 4); !errors.Is(err, errAndroidNotReady) {
		t.Fatal(err)
	}
	if err := c.attach(1); err != nil {
		t.Fatal(err)
	}
	if err := c.present(f, now); err != nil {
		t.Fatal(err)
	}
	c.close()
	c.close()
	if n.closes != 1 {
		t.Fatal("Close not idempotent")
	}
	if err := c.present(f, now); !errors.Is(err, errAndroidClosed) {
		t.Fatal(err)
	}
	if err := c.attach(1); !errors.Is(err, errAndroidClosed) {
		t.Fatal(err)
	}
	if err := c.resize(4, 4); !errors.Is(err, errAndroidClosed) {
		t.Fatal(err)
	}
	c.detach()
	if n.detaches != 1 {
		t.Fatal("native called after Close")
	}
}
func TestAndroidFrameFenceAndFailure(t *testing.T) {
	c, n := androidTestCore(t)
	_ = c.attach(1)
	var clock int64
	now := func() int64 { clock++; return clock }
	for _, fd := range []int{-1, 0, 7} {
		f := HardwareBufferFrame{Buffer: 2, AcquireFenceFD: fd, DriverYUV: true}
		if err := c.present(f, now); err != nil {
			t.Fatal(err)
		}
		if n.frame != f {
			t.Fatal("frame/fence changed")
		}
	}
	if len(c.timings.recs) != 2 || c.timings.next.Load() != 2 || c.timings.recs[0].Presented != 0 || c.timings.recs[0].Encoded <= c.timings.recs[0].Submitted {
		t.Fatal("timings capacity/clock")
	}
	calls := n.submits
	for _, f := range []HardwareBufferFrame{{AcquireFenceFD: -1}, {Buffer: 1, AcquireFenceFD: -2}, {Buffer: 1, AcquireFenceFD: math.MaxInt32 + 1}} {
		if err := c.present(f, now); !errors.Is(err, ErrFormat) {
			t.Fatal(err)
		}
	}
	if n.submits != calls {
		t.Fatal("invalid frame reached native API")
	}
	for _, failure := range []error{ErrFormat, errAndroidNotReady, errAndroidContextLost, errors.New("swap failed")} {
		n.failure = failure
		if err := c.present(HardwareBufferFrame{Buffer: 1, AcquireFenceFD: -1}, now); !errors.Is(err, failure) {
			t.Fatal(err)
		}
		if err := c.attach(1); !errors.Is(err, failure) {
			t.Fatal(err)
		}
	}
}
func TestAndroidSizeAndDensityBoundaries(t *testing.T) {
	c, _ := androidTestCore(t)
	_ = c.attach(1)
	for _, size := range [][2]int{{0, 1}, {1, 0}, {-1, 1}, {32769, 1}, {1, 32769}} {
		if err := c.resize(size[0], size[1]); !errors.Is(err, ErrFormat) {
			t.Fatal(err)
		}
	}
	if err := c.resize(32768, 32768); err != nil {
		t.Fatal(err)
	}
	for _, v := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if err := c.setScale(v); !errors.Is(err, ErrFormat) {
			t.Fatal(err)
		}
	}
	if c.getScale() != 1 {
		t.Fatal("default density")
	}
	if err := c.setScale(2.75); err != nil || c.getScale() != 2.75 {
		t.Fatal("density")
	}
	c.close()
	if c.getScale() != 1 {
		t.Fatal("closed density")
	}
}
func TestAndroidExecutorSerializesAndCloses(t *testing.T) {
	e := newAndroidExecutor()
	var active, calls atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if err := e.call(func() error {
				if active.Add(1) != 1 {
					t.Error("concurrent native execution")
				}
				calls.Add(1)
				active.Add(-1)
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 32 {
		t.Fatal("lost calls")
	}
	closed := 0
	for range 8 {
		wg.Go(func() { e.close(func() { closed++ }) })
	}
	wg.Wait()
	if closed != 1 {
		t.Fatal("close count")
	}
	if err := e.call(func() error { t.Fatal("called after close"); return nil }); !errors.Is(err, errAndroidClosed) {
		t.Fatal(err)
	}
}
func TestAndroidCloseWaitsForSubmission(t *testing.T) {
	e := newAndroidExecutor()
	entered, release, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { _ = e.call(func() error { close(entered); <-release; return nil }) })
	<-entered
	wg.Go(func() { e.close(func() { close(closed) }) })
	select {
	case <-closed:
		t.Fatal("closed during submission")
	default:
	}
	close(release)
	wg.Wait()
	<-closed
}

func TestAndroidFencePollResults(t *testing.T) {
	for _, test := range []struct {
		result         int32
		events         int16
		ready, waiting bool
	}{
		{1, 1, true, false}, {0, 0, false, true}, {1, 0, false, true},
		{-1, 0, false, false}, {1, 8, false, false}, {1, 16, false, false}, {1, 32, false, false}, {1, 9, false, false},
	} {
		err := androidFenceResult(test.result, test.events)
		if (err == nil) != test.ready || errors.Is(err, errAndroidNotReady) != test.waiting {
			t.Fatalf("poll %+v: %v", test, err)
		}
	}
}
func TestAndroidExtensionTokens(t *testing.T) {
	if !androidExtension("EGL_EXT_other EGL_KHR_image_base\tEGL_ANDROID_image_native_buffer", "EGL_KHR_image_base") {
		t.Fatal("missing exact extension")
	}
	if androidExtension("EGL_KHR_image_base_extra", "EGL_KHR_image_base") || androidExtension("", "GL_OES_EGL_image_external") {
		t.Fatal("accepted extension substring")
	}
}
func TestAndroidFailedSubmissionHasNoTiming(t *testing.T) {
	c, n := androidTestCore(t)
	_ = c.attach(1)
	n.failure = errAndroidNotReady
	if err := c.present(HardwareBufferFrame{Buffer: 1, AcquireFenceFD: -1}, func() int64 { return 1 }); err == nil {
		t.Fatal("failed frame accepted")
	}
	if c.timings.next.Load() != 0 {
		t.Fatal("failure recorded a successful timing")
	}
	n.failure = nil
	c.timings = &timings{}
	if err := c.present(HardwareBufferFrame{Buffer: 1, AcquireFenceFD: -1}, func() int64 { return 1 }); err != nil {
		t.Fatal(err)
	}
	if c.timings.next.Load() != 0 {
		t.Fatal("zero capacity timing grew")
	}
}

func TestAndroidExtendedYUVFormats(t *testing.T) {
	base := androidBufferDesc{Width: 1920, Height: 1080, Layers: 1, Usage: 1 << 8}
	for _, format := range []uint32{0x11, 0x22, 0x23, 0x7fa30c06} {
		d := base
		d.Format = format
		if err := validateAndroidBuffer(d, false); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("format %#x without DriverYUV: got %v, want ErrUnsupported", format, err)
		}
		if err := validateAndroidBuffer(d, true); err != nil {
			t.Fatalf("format %#x with DriverYUV: got %v, want nil", format, err)
		}
	}
	d := base
	d.Format = 0x99
	if err := validateAndroidBuffer(d, true); !errors.Is(err, ErrFormat) {
		t.Fatalf("unknown format 0x99: got %v, want ErrFormat", err)
	}
}

func TestAndroidDrainGLErrors(t *testing.T) {
	if code, lost := androidDrainGLErrors(func() uint32 { return 0 }); code != 0 || lost {
		t.Fatalf("empty queue: %#x %v", code, lost)
	}
	queue := []uint32{0x501, 0x502, 0}
	idx := 0
	code, lost := androidDrainGLErrors(func() uint32 {
		v := queue[idx]
		idx++
		return v
	})
	if code != 0x501 || lost || idx != 3 {
		t.Fatalf("multi-error drain: code=%#x lost=%v reads=%d", code, lost, idx)
	}
	queue = []uint32{0x501, 0x507, 0}
	idx = 0
	code, lost = androidDrainGLErrors(func() uint32 {
		v := queue[idx]
		idx++
		return v
	})
	if code != 0x507 || !lost {
		t.Fatalf("context lost drain: code=%#x lost=%v", code, lost)
	}
	calls := 0
	code, lost = androidDrainGLErrors(func() uint32 {
		calls++
		return 0x502
	})
	if code != 0x502 || lost || calls != 32 {
		t.Fatalf("stuck error cap: code=%#x lost=%v calls=%d", code, lost, calls)
	}
}

type androidBlockingFake struct {
	androidFake
	entered chan struct{}
	release chan struct{}
}

func (n *androidBlockingFake) present(f HardwareBufferFrame) error {
	close(n.entered)
	<-n.release
	return n.androidFake.present(f)
}

func TestAndroidNonBlockingSizeScaleAndOnPresented(t *testing.T) {
	n := &androidBlockingFake{entered: make(chan struct{}), release: make(chan struct{})}
	c := &androidCore{exec: newAndroidExecutor(), native: n, timings: &timings{recs: make([]Timing, 2)}, scale: 1}
	t.Cleanup(c.close)
	if err := c.attach(1); err != nil {
		t.Fatal(err)
	}
	if err := c.setScale(2.5); err != nil {
		t.Fatal(err)
	}
	var gotTag int64
	var cbCalls atomic.Int32
	c.setOnPresented(func(tag, submitted, presented int64) {
		gotTag = tag
		cbCalls.Add(1)
	})

	done := make(chan error, 1)
	go func() {
		done <- c.presentTagged(HardwareBufferFrame{Buffer: 1, AcquireFenceFD: -1}, 77, func() int64 { return 123 })
	}()
	<-n.entered
	// Size() and getScale() must not block while present() holds the executor.
	if w, h := c.size(); w != 640 || h != 360 {
		t.Fatalf("non-blocking size = %dx%d, want 640x360", w, h)
	}
	if sc := c.getScale(); sc != 2.5 {
		t.Fatalf("non-blocking scale = %v, want 2.5", sc)
	}
	close(n.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if cbCalls.Load() != 1 || gotTag != 77 {
		t.Fatalf("OnPresented calls=%d tag=%d", cbCalls.Load(), gotTag)
	}
	c.setOnPresented(nil)
	n.entered = make(chan struct{})
	n.release = make(chan struct{})
	close(n.release)
	if err := c.presentTagged(HardwareBufferFrame{Buffer: 1, AcquireFenceFD: -1}, 88, func() int64 { return 456 }); err != nil {
		t.Fatal(err)
	}
	if cbCalls.Load() != 1 {
		t.Fatalf("nil OnPresented did not clear handler (%d)", cbCalls.Load())
	}
}
