package gpusurface

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func iosTestNV12(format uint32, matrix int) iosFrameInfo {
	return iosFrameInfo{width: 5, height: 3, format: format, matrix: matrix, planes: 2,
		planeWidth: [2]int{5, 3}, planeHeight: [2]int{3, 2}}
}

func TestIOSColorConversion(t *testing.T) {
	// Reference video-range red samples differ for 601 and 709. Full-range
	// values exercise the separate range transform, not just the matrix.
	cases := []struct {
		name    string
		format  uint32
		matrix  int
		samples [3]float32
		want    [3]float32
	}{
		{"709 black", iosNV12, 2, [3]float32{16, 128, 128}, [3]float32{0, 0, 0}},
		{"709 white", iosNV12, 2, [3]float32{235, 128, 128}, [3]float32{1, 1, 1}},
		{"709 red", iosNV12, 2, [3]float32{63, 102, 240}, [3]float32{1, 0, 0}},
		{"601 red", iosNV12, 1, [3]float32{81, 90, 240}, [3]float32{1, 0, 0}},
		{"default 709", iosNV12, 0, [3]float32{63, 102, 240}, [3]float32{1, 0, 0}},
		{"full black", iosNV12Full, 2, [3]float32{0, 128, 128}, [3]float32{0, 0, 0}},
		{"full white", iosNV12Full, 1, [3]float32{255, 128, 128}, [3]float32{1, 1, 1}},
		{"full 709 red", iosNV12Full, 2, [3]float32{54, 99, 255}, [3]float32{1, 0, 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := iosFrameUniforms(iosTestNV12(tc.format, tc.matrix), iosTarget{width: 10, height: 6})
			if err != nil {
				t.Fatal(err)
			}
			y := (tc.samples[0]/255 - u[4]) * u[5]
			cb := (tc.samples[1]/255 - u[6]) * u[7]
			cr := (tc.samples[2]/255 - u[6]) * u[7]
			for row := range 3 {
				offset := 8 + row*4
				got := u[offset]*y + u[offset+1]*cb + u[offset+2]*cr
				if math.Abs(float64(got-tc.want[row])) > 0.008 {
					t.Errorf("channel %d = %v, want %v", row, got, tc.want[row])
				}
			}
		})
	}
}

func TestIOSAspectFit(t *testing.T) {
	for _, tc := range []struct {
		name           string
		fw, fh, dw, dh int
		want           [4]float32
	}{
		{"same aspect", 1920, 1080, 1280, 720, [4]float32{1, 1, 0, 0}},
		{"letterbox", 1920, 1080, 1000, 1000, [4]float32{1, 0.563, 0, 0.001}},
		{"pillarbox", 1080, 1920, 1000, 1000, [4]float32{0.563, 1, -0.001, 0}},
		{"maximum", 32768, 32768, 32768, 32768, [4]float32{1, 1, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, err := iosFrameUniforms(iosFrameInfo{width: tc.fw, height: tc.fh, format: iosBGRA}, iosTarget{width: tc.dw, height: tc.dh})
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range tc.want {
				if math.Abs(float64(u[i]-want)) > 0.00001 {
					t.Errorf("fit[%d] = %v, want %v", i, u[i], want)
				}
			}
		})
	}
}

func TestIOSRejectInvalidFrames(t *testing.T) {
	good := iosTestNV12(iosNV12, 2)
	target := iosTarget{width: 640, height: 360}
	for _, tc := range []struct {
		name   string
		mutate func(*iosFrameInfo, *iosTarget)
		want   error
	}{
		{"empty", func(f *iosFrameInfo, _ *iosTarget) { f.width = 0 }, ErrFormat},
		{"negative", func(f *iosFrameInfo, _ *iosTarget) { f.height = -1 }, ErrFormat},
		{"overflow", func(f *iosFrameInfo, _ *iosTarget) { f.width = int(^uint(0) >> 1) }, ErrFormat},
		{"oversized", func(f *iosFrameInfo, _ *iosTarget) { f.width = 32769 }, ErrFormat},
		{"P010", func(f *iosFrameInfo, _ *iosTarget) { f.format = 0x78343230 }, ErrFormat},
		{"missing plane", func(f *iosFrameInfo, _ *iosTarget) { f.planes = 1 }, ErrFormat},
		{"bad chroma width", func(f *iosFrameInfo, _ *iosTarget) { f.planeWidth[1] = 2 }, ErrFormat},
		{"bad chroma height", func(f *iosFrameInfo, _ *iosTarget) { f.planeHeight[1] = 1 }, ErrFormat},
		{"planar RGB", func(f *iosFrameInfo, _ *iosTarget) { f.format = iosBGRA }, ErrFormat},
		{"unknown matrix", func(f *iosFrameInfo, _ *iosTarget) { f.matrix = -1 }, ErrUnsupported},
		{"unallocated target", func(_ *iosFrameInfo, d *iosTarget) { d.width = 0 }, errIOSNotReady},
		{"oversized target", func(_ *iosFrameInfo, d *iosTarget) { d.height = 32769 }, errIOSNotReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d := good, target
			tc.mutate(&f, &d)
			if _, err := iosFrameUniforms(f, d); !errors.Is(err, tc.want) {
				t.Fatalf("error=%v, want %v", err, tc.want)
			}
		})
	}
}

func TestIOSOptions(t *testing.T) {
	for _, opts := range []Options{{Window: 1}, {Window: 1, Composite: true, Timings: 2}} {
		if err := validateIOSOptions(opts); err != nil {
			t.Fatal(err)
		}
	}
	for _, opts := range []Options{
		{}, {Window: 1, Timings: -1}, {Window: 1, HDR10: true}, {Window: 1, Drawable10Bit: true},
		{Window: 1, Adapter: "GPU"}, {Window: 1, Picture: true}, {Window: 1, AboveWindow: true},
	} {
		if err := validateIOSOptions(opts); err == nil {
			t.Fatalf("accepted %+v", opts)
		}
	}
}

type iosFake struct {
	t                                                       iosTarget
	frame                                                   iosFrameInfo
	infoErr, presentErr, resizeErr, attachErr               error
	presents, inspects, resizes, attaches, detaches, closes int
	lastHandle                                              uintptr
	lastKind                                                iosInput
	lastUniforms                                            iosUniforms
}

func (n *iosFake) target() iosTarget { return n.t }
func (n *iosFake) frameInfo(uintptr, iosInput) (iosFrameInfo, error) {
	n.inspects++
	return n.frame, n.infoErr
}
func (n *iosFake) present(h uintptr, k iosInput, u iosUniforms, _ iosTarget) error {
	n.presents++
	n.lastHandle = h
	n.lastKind = k
	n.lastUniforms = u
	return n.presentErr
}
func (n *iosFake) resize(w, h int) error {
	n.resizes++
	if n.resizeErr == nil {
		n.t.width = w
		n.t.height = h
	}
	return n.resizeErr
}
func (n *iosFake) attach(uintptr) error {
	n.attaches++
	if n.attachErr == nil {
		n.t.ready = true
	}
	return n.attachErr
}
func (n *iosFake) detach() { n.detaches++; n.t.ready = false }
func (n *iosFake) close()  { n.closes++ }
func iosFixture() (*iosCore, *iosFake) {
	n := &iosFake{t: iosTarget{width: 100, height: 100, scale: 2, ready: true}, frame: iosFrameInfo{width: 100, height: 50, format: iosBGRA}}
	return &iosCore{native: n, timings: &timings{recs: make([]Timing, 2)}}, n
}
func iosTestClock() func() int64 {
	var tick atomic.Int64
	return func() int64 { return tick.Add(10) }
}

func TestIOSSubmissionAndTiming(t *testing.T) {
	c, n := iosFixture()
	now := iosTestClock()
	for _, kind := range []iosInput{iosPixelBuffer, iosIOSurface, iosPixelBuffer} {
		if err := c.present(42, kind, now); err != nil {
			t.Fatal(err)
		}
		if n.lastHandle != 42 || n.lastKind != kind {
			t.Fatal("input contract lost")
		}
	}
	if n.presents != 3 || c.timings.next.Load() != 2 || c.timings.resolved.Load() != 2 {
		t.Fatal("unbounded/missing timing records")
	}
	for i, record := range c.timings.recs {
		if record.Submitted != int64(i*20+10) || record.Encoded != record.Submitted+10 || record.Presented != 0 {
			t.Fatalf("record %d=%+v", i, record)
		}
	}
	if n.lastUniforms[0] != 1 || n.lastUniforms[1] != 0.5 {
		t.Fatalf("fit=%v", n.lastUniforms[:4])
	}
}

func TestIOSSubmissionFailureOwnership(t *testing.T) {
	sentinel := errors.New("GPU failure")
	for _, tc := range []struct {
		name    string
		setup   func(*iosCore, *iosFake)
		handle  uintptr
		want    error
		submits int
	}{
		{"nil input", func(*iosCore, *iosFake) {}, 0, ErrFormat, 0},
		{"background", func(_ *iosCore, n *iosFake) { n.t.ready = false }, 1, errIOSNotReady, 0},
		{"invalid input", func(_ *iosCore, n *iosFake) { n.infoErr = ErrFormat }, 1, ErrFormat, 0},
		{"unsupported", func(_ *iosCore, n *iosFake) { n.infoErr = ErrUnsupported }, 1, ErrUnsupported, 0},
		{"bad dimensions", func(_ *iosCore, n *iosFake) { n.frame.width = 0 }, 1, ErrFormat, 0},
		{"busy", func(_ *iosCore, n *iosFake) { n.presentErr = errIOSBusy }, 1, errIOSBusy, 1},
		{"lost drawable", func(_ *iosCore, n *iosFake) { n.presentErr = errIOSNotReady }, 1, errIOSNotReady, 1},
		{"GPU error", func(_ *iosCore, n *iosFake) { n.presentErr = sentinel }, 1, sentinel, 1},
		{"closed", func(c *iosCore, _ *iosFake) { c.close() }, 1, errIOSClosed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, n := iosFixture()
			tc.setup(c, n)
			if err := c.present(tc.handle, iosPixelBuffer, iosTestClock()); !errors.Is(err, tc.want) {
				t.Fatalf("error=%v", err)
			}
			if n.presents != tc.submits || c.timings.next.Load() != 0 {
				t.Fatal("failed frame recorded or submitted unexpectedly")
			}
		})
	}
}

func TestIOSLifecycle(t *testing.T) {
	c, n := iosFixture()
	now := iosTestClock()
	if err := c.resize(200, 100); err != nil {
		t.Fatal(err)
	}
	if got := c.target(); got.width != 200 || got.height != 100 || got.scale != 2 {
		t.Fatalf("target=%+v", got)
	}
	if err := c.present(1, iosPixelBuffer, now); err != nil {
		t.Fatal(err)
	}
	if n.lastUniforms[0] != 1 || n.lastUniforms[1] != 1 {
		t.Fatal("resize did not update fit")
	}
	c.detach()
	if err := c.present(1, iosPixelBuffer, now); !errors.Is(err, errIOSNotReady) {
		t.Fatal(err)
	}
	if err := c.attach(2); err != nil {
		t.Fatal(err)
	}
	if err := c.present(1, iosPixelBuffer, now); err != nil {
		t.Fatal(err)
	}
	c.close()
	c.close()
	c.detach()
	if n.closes != 1 || n.detaches != 1 {
		t.Fatal("native resources closed/detached more than once")
	}
	if err := c.attach(3); !errors.Is(err, errIOSClosed) {
		t.Fatal(err)
	}
	if err := c.resize(1, 1); !errors.Is(err, errIOSClosed) {
		t.Fatal(err)
	}
	if err := c.present(1, iosPixelBuffer, now); !errors.Is(err, errIOSClosed) {
		t.Fatal(err)
	}
	if c.target() != (iosTarget{scale: 1}) {
		t.Fatal("closed target still accessible")
	}
}

func TestIOSLifecycleFailures(t *testing.T) {
	c, n := iosFixture()
	for _, size := range [][2]int{{0, 1}, {1, 0}, {-1, 2}, {32769, 1}, {1, 32769}} {
		if err := c.resize(size[0], size[1]); err == nil {
			t.Fatalf("accepted %v", size)
		}
	}
	if err := c.attach(0); err == nil {
		t.Fatal("accepted nil container")
	}
	if n.resizes != 0 || n.attaches != 0 {
		t.Fatal("invalid operation reached UIKit")
	}
	sentinel := errors.New("native failure")
	n.resizeErr, n.attachErr = sentinel, sentinel
	if err := c.resize(200, 100); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if err := c.attach(1); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if c.target().width != 100 {
		t.Fatal("failed resize changed size")
	}
	for _, scale := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		n.t.scale = scale
		if c.target().scale != 1 {
			t.Fatalf("invalid scale %v propagated", scale)
		}
	}
}

func TestIOSConcurrentSubmitResizeClose(t *testing.T) {
	c, n := iosFixture()
	now := iosTestClock()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				err := c.present(1, iosPixelBuffer, now)
				if err != nil && !errors.Is(err, errIOSClosed) {
					t.Error(err)
				}
				_ = c.target()
			}
		})
	}
	wg.Go(func() {
		for range 100 {
			_ = c.resize(200, 100)
		}
	})
	wg.Go(func() { c.close() })
	wg.Wait()
	c.close()
	if n.closes != 1 {
		t.Fatalf("native close count=%d", n.closes)
	}
}

func TestIOSOnPresentedAndNilClear(t *testing.T) {
	c, n := iosFixture()
	now := iosTestClock()
	var gotTag, gotSub, gotPres int64
	calls := 0
	c.setOnPresented(func(tag, submitted, presented int64) {
		calls++
		gotTag, gotSub, gotPres = tag, submitted, presented
	})
	if err := c.presentTagged(42, iosIOSurface, 99, now); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || gotTag != 99 || gotSub == 0 || gotPres != 0 {
		t.Fatalf("callback got calls=%d tag=%d sub=%d pres=%d", calls, gotTag, gotSub, gotPres)
	}
	// Failed submission must not trigger callback.
	n.presentErr = errIOSBusy
	if err := c.presentTagged(42, iosIOSurface, 100, now); !errors.Is(err, errIOSBusy) {
		t.Fatalf("expected errIOSBusy, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("failed present invoked callback (%d)", calls)
	}
	// Passing nil clears handler without panicking.
	n.presentErr = nil
	c.setOnPresented(nil)
	if err := c.presentTagged(42, iosIOSurface, 101, now); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("cleared callback was still invoked (%d)", calls)
	}
}

// Simulate the native wait outside its resource lock, not a Metal device.
type iosWaitingNative struct {
	*iosFake
	entered, resume chan struct{}
	result          error
}

func (n *iosWaitingNative) present(uintptr, iosInput, iosUniforms, iosTarget) error {
	close(n.entered)
	<-n.resume
	return n.result
}

func TestIOSLifecycleDoesNotWaitForDrawable(t *testing.T) {
	c, fake := iosFixture()
	n := &iosWaitingNative{fake, make(chan struct{}), make(chan struct{}), errIOSNotReady}
	c.native = n
	done := make(chan error, 1)
	go func() { done <- c.present(1, iosPixelBuffer, iosTestClock()) }()
	<-n.entered
	lifecycle := make(chan error, 1)
	go func() {
		err := c.resize(200, 100)
		c.detach()
		if err == nil {
			err = c.attach(2)
		}
		c.close()
		lifecycle <- err
	}()
	select {
	case err := <-lifecycle:
		close(n.resume)
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(n.resume)
		t.Fatal("UIKit lifecycle blocked on a pending drawable")
	}
	if err := <-done; !errors.Is(err, errIOSNotReady) {
		t.Fatalf("stale drawable: %v", err)
	}
	if n.closes != 1 || n.detaches != 1 || n.attaches != 1 || c.timings.next.Load() != 0 {
		t.Fatal("unexpected lifecycle counts or stale timing")
	}
}

func TestIOSCommitReturningAfterCloseDoesNotPublish(t *testing.T) {
	c, fake := iosFixture()
	n := &iosWaitingNative{fake, make(chan struct{}), make(chan struct{}), nil}
	c.native = n
	c.setOnPresented(func(_, _, _ int64) { t.Error("callback published after Close") })
	done := make(chan error, 1)
	go func() { done <- c.present(1, iosPixelBuffer, iosTestClock()) }()
	<-n.entered
	closed := make(chan struct{})
	go func() { c.close(); close(closed) }()
	select {
	case <-closed:
		close(n.resume)
	case <-time.After(2 * time.Second):
		close(n.resume)
		t.Fatal("Close blocked on pending submission")
	}
	if err := <-done; err != nil || c.timings.next.Load() != 0 {
		t.Fatalf("commit returned %v; timing count=%d", err, c.timings.next.Load())
	}
}
