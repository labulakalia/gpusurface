//go:build linux && !android && (amd64 || arm64)

package gpusurface

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/labulakalia/gpusurface/wl"
)

func init() { runtime.LockOSThread() }

var gtkMainCalls = make(chan func())

func gtkDo(fn func()) {
	done := make(chan struct{})
	gtkMainCalls <- func() {
		defer close(done)
		fn()
	}
	<-done
}

func TestMain(m *testing.M) {
	code := make(chan int, 1)
	go func() { code <- m.Run() }()
	for {
		select {
		case fn := <-gtkMainCalls:
			fn()
		case c := <-code:
			os.Exit(c)
		}
	}
}

// nv12 is a w x h NV12 frame in memory of one colour.
func nv12(w, h int, y, u, v byte) (*DMABuf, []byte) {
	pitch := (w + 63) &^ 63
	pix := make([]byte, pitch*h+pitch*((h+1)/2))
	for i := range pitch * h {
		pix[i] = y
	}
	for i := pitch * h; i+1 < len(pix); i += 2 {
		pix[i], pix[i+1] = u, v
	}
	d := &DMABuf{Fourcc: FourccNV12, Width: w, Height: h, Planes: 2, Serial: 1}
	d.Pitches = [4]uint32{uint32(pitch), uint32(pitch)}
	d.CPU[0] = unsafe.Pointer(&pix[0])
	d.CPU[1] = unsafe.Pointer(&pix[pitch*h])
	return d, pix
}

func TestBT709(t *testing.T) {
	for _, c := range []struct {
		y, u, v byte
		want    uint32
	}{
		{16, 128, 128, 0xff000000},
		{235, 128, 128, 0xffffffff},
		{63, 102, 240, 0xffff0000}, // BT.709 video-range red
	} {
		got := bt709(int(c.y), int(c.u), int(c.v))
		if d := diff(got, c.want); d > 2 {
			t.Errorf("Y'CbCr %d,%d,%d: %#08x, want %#08x", c.y, c.u, c.v, got, c.want)
		}
	}
}

func TestPresentFrameInPictureMode(t *testing.T) {
	s := &Surface{pic: newPictureMode(nil)}
	frame, pixels := nv12(4, 2, 100, 128, 128)
	if err := s.PresentFrame(frame); err != nil {
		t.Fatal(err)
	}
	if !s.Refresh() {
		t.Fatal("Refresh() = false after presenting a CPU NV12 frame")
	}
	runtime.KeepAlive(pixels)
}

func TestPictureModeOptionUsesBitmapOnWayland(t *testing.T) {
	win, _ := gtkWindow(t, 64, 64, false)
	var (
		s   *Surface
		err error
	)
	gtkDo(func() { s, err = New(Options{Window: win, Picture: true}) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { gtkDo(s.Close) }()
	if s.Wayland() || s.Bitmap() == nil {
		t.Fatalf("Picture option selected wayland=%v, bitmap=%v; want bitmap mode", s.Wayland(), s.Bitmap() != nil)
	}
	frame, pixels := nv12(4, 2, 100, 128, 128)
	if err := s.PresentFrame(frame); err != nil {
		t.Fatal(err)
	}
	if !s.Refresh() {
		t.Fatal("Refresh() = false after presenting a CPU NV12 frame")
	}
	runtime.KeepAlive(pixels)
}

func TestSupportsDMABufFormat(t *testing.T) {
	s := &Surface{}
	if s.SupportsDMABufFormat(FourccNV12) {
		t.Fatal("picture mode advertised DMA-BUF import")
	}
	s.way = &waySurface{dmabuf: 1, modifiers: map[uint32][]uint64{FourccNV12: {42}}}
	if !s.SupportsDMABufFormat(FourccNV12) || !s.Accepts(FourccNV12, 42) {
		t.Fatal("advertised NV12 format and modifier were rejected")
	}
	if s.SupportsDMABufFormat(FourccXRGB8888) || s.Accepts(FourccNV12, 99) {
		t.Fatal("unadvertised format or modifier was accepted")
	}
	s.way.dmabuf = 0
	if s.SupportsDMABufFormat(FourccNV12) {
		t.Fatal("DMA-BUF format was accepted without a protocol object")
	}
}

func TestFrameCopyFormatForcesOpaqueRGB(t *testing.T) {
	d := &DMABuf{Fourcc: FourccNV12, Width: 4}
	format, stride, err := frameCopyFormat(d, true, true)
	if err != nil || format != shmXRGB8888 || stride != 16 {
		t.Fatalf("forced copy format = %#x/%d, %v; want XRGB8888/16", format, stride, err)
	}
	format, stride, err = frameCopyFormat(d, false, true)
	if err != nil || format != FourccNV12 || stride != 4 {
		t.Fatalf("native shm copy format = %#x/%d, %v; want NV12/4", format, stride, err)
	}
}

func TestFittedVideoRectUsesLogicalContentSize(t *testing.T) {
	for _, tc := range []struct {
		name          string
		n             Native
		width, height int
		want          [4]int
	}{
		{"initial window", Native{AreaW: 1100, AreaH: 660}, 2560, 1080, [4]int{0, 98, 1100, 464}},
		{"smaller window with decorations and scale", Native{AreaX: 12, AreaY: 34, AreaW: 400, AreaH: 280, Scale: 2}, 2560, 1080, [4]int{12, 89, 400, 169}},
		{"portrait source", Native{AreaW: 640, AreaH: 360}, 1080, 2560, [4]int{244, 0, 152, 360}},
		{"very thin fit", Native{AreaW: 1, AreaH: 1}, 2560, 1, [4]int{0, 0, 1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fittedVideoRect(tc.n, tc.width, tc.height); got != tc.want {
				t.Fatalf("fitted rect = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUnallocatedWaylandContentDropsFrame(t *testing.T) {
	for _, n := range []Native{{}, {AreaW: 1100}, {AreaH: 660}} {
		s := &Surface{native: n}
		way := &waySurface{s: s}
		s.way = way
		// No Wayland objects are needed: neither path should try to import
		// or attach a buffer until it has a destination.
		frame := &DMABuf{Width: 2560, Height: 1080}
		if err := s.PresentFrame(frame); err != nil {
			t.Fatal(err)
		}
		releases := 0
		if err := way.presentOwned(frame, 2560, 1080, 0, func() { releases++ }); err != nil {
			t.Fatal(err)
		}
		if releases != 1 || way.visibleWidth != 0 || way.visibleHeight != 0 {
			t.Fatalf("unallocated content %v: releases = %d, visible size = %dx%d", n, releases, way.visibleWidth, way.visibleHeight)
		}
	}
}

func diff(a, b uint32) int {
	m := 0
	for s := 0; s < 24; s += 8 {
		d := int(a>>s&0xff) - int(b>>s&0xff)
		m = max(m, d, -d)
	}
	return m
}

func TestYUVToXRGBPadded(t *testing.T) {
	d, pix := nv12(5, 3, 235, 128, 128)
	stride := 5*4 + 12
	dst := make([]byte, stride*3)
	yuvToXRGB(dst, stride, d)
	runtime.KeepAlive(pix)
	for r := range 3 {
		for x := range 5 {
			if got := uint32(dst[r*stride+4*x]) | uint32(dst[r*stride+4*x+1])<<8 | uint32(dst[r*stride+4*x+2])<<16 | uint32(dst[r*stride+4*x+3])<<24; got != 0xffffffff {
				t.Fatalf("pixel %d,%d %#08x", x, r, got)
			}
		}
		for _, b := range dst[r*stride+20 : (r+1)*stride] {
			if b != 0 {
				t.Fatalf("row %d: the padding was written", r)
			}
		}
	}
}

func TestPictureModeCopiesP010HighBits(t *testing.T) {
	w, h := 4, 2
	pitch := w * 2
	pix := make([]byte, pitch*h+pitch)
	for i := 0; i < len(pix); i += 2 {
		pix[i], pix[i+1] = 0xc0, byte(i) // 10 bits high: the high byte is the 8-bit sample
	}
	d := &DMABuf{Fourcc: FourccP010, Width: w, Height: h, Planes: 2, Pitches: [4]uint32{uint32(pitch), uint32(pitch)}}
	d.CPU[0], d.CPU[1] = unsafe.Pointer(&pix[0]), unsafe.Pointer(&pix[pitch*h])
	p := newPictureMode(nil)
	if err := p.present(d); err != nil {
		t.Fatal(err)
	}
	b := p.bufs[p.middle.Load()&^overlayFresh]
	for i, got := range b.pix {
		if want := byte(2 * i); got != want {
			t.Fatalf("sample %d: %d, want %d", i, got, want)
		}
	}
	if !p.refresh() || p.refresh() {
		t.Fatal("refresh should show the frame once")
	}
}

// gtkWindow opens a GTK 4 window of w x h on whatever display GDK picks,
// shown and realized, on the GTK main thread; iterate runs GTK's main loop
// on that thread.
func gtkWindow(t *testing.T, w, h int, transparent bool) (win uintptr, iterate func(time.Duration)) {
	if os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("DISPLAY") == "" {
		t.Skip("no display")
	}
	var (
		skipMsg       string
		fatalMsg      string
		iterationDo   func(ctx uintptr, block bool) bool
		windowDestroy func(win uintptr)
	)
	gtkDo(func() {
		g, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			skipMsg = "no GTK 4: " + err.Error()
			return
		}
		gl, err := purego.Dlopen("libglib-2.0.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			skipMsg = "no GLib: " + err.Error()
			return
		}
		var (
			initCheck  func() bool
			windowNew  func() uintptr
			setDefault func(win uintptr, w, h int32)
			present    func(win uintptr)
		)
		purego.RegisterLibFunc(&initCheck, g, "gtk_init_check")
		purego.RegisterLibFunc(&windowNew, g, "gtk_window_new")
		purego.RegisterLibFunc(&setDefault, g, "gtk_window_set_default_size")
		purego.RegisterLibFunc(&present, g, "gtk_window_present")
		purego.RegisterLibFunc(&iterationDo, gl, "g_main_context_iteration")
		purego.RegisterLibFunc(&windowDestroy, g, "gtk_window_destroy")
		if !initCheck() {
			skipMsg = "GTK found no display"
			return
		}
		win = windowNew()
		if transparent {
			if err := makeGTKWindowTransparent(g, win); err != nil {
				fatalMsg = err.Error()
				return
			}
		}
		setDefault(win, int32(w), int32(h))
		present(win)
	})
	if skipMsg != "" {
		t.Skip(skipMsg)
	}
	if fatalMsg != "" {
		t.Fatal(fatalMsg)
	}
	iterate = func(d time.Duration) {
		gtkDo(func() {
			for end := time.Now().Add(d); time.Now().Before(end); {
				if !iterationDo(0, false) {
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
	iterate(300 * time.Millisecond)
	t.Cleanup(func() {
		gtkDo(func() {
			windowDestroy(win)
			for range 10 {
				if !iterationDo(0, false) {
					break
				}
			}
		})
	})
	return win, iterate
}

func makeGTKWindowTransparent(g, win uintptr) error {
	var (
		providerNew func() uintptr
		loadCSS     func(provider uintptr, css *byte)
		getDisplay  func() uintptr
		addProvider func(display, provider uintptr, priority uint32)
		addCSSClass func(widget uintptr, class *byte)
		queueDraw   func(widget uintptr)
		unref       func(object uintptr)
	)
	purego.RegisterLibFunc(&providerNew, g, "gtk_css_provider_new")
	purego.RegisterLibFunc(&loadCSS, g, "gtk_css_provider_load_from_string")
	purego.RegisterLibFunc(&getDisplay, g, "gdk_display_get_default")
	purego.RegisterLibFunc(&addProvider, g, "gtk_style_context_add_provider_for_display")
	purego.RegisterLibFunc(&addCSSClass, g, "gtk_widget_add_css_class")
	purego.RegisterLibFunc(&queueDraw, g, "gtk_widget_queue_draw")
	purego.RegisterLibFunc(&unref, g, "g_object_unref")

	provider := providerNew()
	if provider == 0 {
		return errors.New("gtk_css_provider_new returned nil")
	}
	css := "window.test-video-transparent, window.test-video-transparent > contents { background: none; box-shadow: none; }\x00"
	loadCSS(provider, unsafe.StringData(css))
	addProvider(getDisplay(), provider, 800)
	unref(provider)
	class := "test-video-transparent\x00"
	addCSSClass(win, unsafe.StringData(class))
	queueDraw(win)
	return nil
}

// TestPresentLive shows NV12 frames in memory in a GTK window: in a
// subsurface on Wayland, where each must reach the screen (wp_presentation)
// or be replaced, and in picture mode on X11.
func TestPresentLive(t *testing.T) {
	testPresentLive(t, false, false)
}

// TestTransparentWaylandVideoPresented exercises the video subsurface over
// its opaque backdrop while the GTK top-level itself draws transparently.
func TestTransparentWaylandVideoPresented(t *testing.T) {
	testPresentLive(t, true, true)
}

func testPresentLive(t *testing.T, transparent, waylandOnly bool) {
	win, iterate := gtkWindow(t, 640, 360, transparent)
	var (
		s   *Surface
		err error
	)
	gtkDo(func() { s, err = New(Options{Window: win, Timings: 30}) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { gtkDo(s.Close) }()
	t.Logf("wayland subsurface: %v; content %dx%d at scale %v", s.Wayland(), s.native.AreaW, s.native.AreaH, s.Scale())
	if waylandOnly && !s.Wayland() {
		t.Skip("transparent subsurface presentation requires Wayland")
	}
	if s.Wayland() {
		t.Logf("shm formats %v, dmabuf formats %d, presentation clock %d", s.way.shmFormats, len(s.way.modifiers), s.way.clock.Load())
	}
	presented := make(chan int64, 64)
	s.OnPresented(func(tag, submitted, at int64) { presented <- at })
	frame, pix := nv12(1280, 720, 63, 102, 240)
	for i := range 30 {
		frame.Serial = uint64(i % 3)
		var err error
		if transparent {
			err = s.PresentFrame(frame)
		} else {
			err = s.PresentTagged(frame.handle(), int64(i))
		}
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		iterate(16 * time.Millisecond)
	}
	iterate(200 * time.Millisecond)
	runtime.KeepAlive(pix)
	gtkDo(s.Close)
	got, onScreen := len(presented), 0
	for range got {
		if <-presented != 0 {
			onScreen++
		}
	}
	tms := s.Timings()
	if len(tms) != 30 {
		t.Fatalf("%d timings", len(tms))
	}
	if s.way != nil && s.way.presentation != 0 {
		if got == 0 {
			t.Fatal("no presentation feedback reports received")
		}
		if onScreen == 0 {
			if waylandOnly {
				t.Skip("Wayland discards frames below this transparent toplevel; use picture mode")
			}
			t.Skipf("compositor discarded all %d presentation reports (window occluded or off-screen)", got)
		}
		last := tms[0]
		for _, tm := range tms {
			if tm.Presented != 0 {
				last = tm
			}
		}
		glass := float64(last.Presented-last.Submitted) / 1e6
		t.Logf("%d of 30 frames reported, %d on screen; last present to screen %.2f ms", got, onScreen, glass)
		if glass < 0 || glass > 1000 {
			t.Errorf("present to screen %.2f ms: the clocks disagree", glass)
		}
	}
}

func (d *DMABuf) handle() uintptr { return uintptr(unsafe.Pointer(d)) }

func TestNewRejectsNegativeTimings(t *testing.T) {
	if _, err := New(Options{Window: 1, Timings: -1}); err == nil {
		t.Fatal("New accepted negative Timings")
	}
}

func TestClosedSurfaceRejectsOperations(t *testing.T) {
	s, err := New(Options{Picture: true, Timings: 2})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s.Close() // idempotent

	frame, pixels := nv12(4, 2, 100, 128, 128)
	defer runtime.KeepAlive(pixels)
	if err := s.PresentFrame(frame); !errors.Is(err, ErrClosed) {
		t.Fatalf("PresentFrame after Close = %v, want ErrClosed", err)
	}
	if err := s.Present(frame.handle()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Present after Close = %v, want ErrClosed", err)
	}
	if err := s.PresentDMABufTagged(*frame, 4, 2, 7, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("PresentDMABufTagged after Close = %v, want ErrClosed", err)
	}
	if err := s.Resize(320, 240); !errors.Is(err, ErrClosed) {
		t.Fatalf("Resize after Close = %v, want ErrClosed", err)
	}
}

func TestPresentDMABufTaggedValidation(t *testing.T) {
	s, err := New(Options{Picture: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PresentDMABufTagged(DMABuf{Fourcc: FourccNV12, Width: 16, Height: 16, Planes: 2}, 16, 16, 1, nil); !errors.Is(err, ErrFormat) {
		t.Fatalf("picture mode PresentDMABufTagged = %v, want ErrFormat", err)
	}

	ws := &Surface{native: Native{AreaW: 640, AreaH: 360}}
	ws.way = &waySurface{s: ws, dmabuf: 1, modifiers: map[uint32][]uint64{FourccNV12: {0}}}
	if err := ws.PresentDMABufTagged(DMABuf{Fourcc: FourccNV12, Width: 16, Height: 16, Planes: 2}, 0, 16, 1, nil); !errors.Is(err, ErrFormat) {
		t.Fatalf("zero width PresentDMABufTagged = %v, want ErrFormat", err)
	}
	if err := ws.PresentDMABufTagged(DMABuf{Fourcc: FourccNV12, Width: 16, Height: 16, Planes: 0}, 16, 16, 1, nil); !errors.Is(err, ErrFormat) {
		t.Fatalf("zero planes PresentDMABufTagged = %v, want ErrFormat", err)
	}
}

func TestEvictIdleImportsPreservesBusy(t *testing.T) {
	busy := &importedBuffer{buf: wl.Proxy(101)}
	busy.busy.Store(true)
	idle := &importedBuffer{buf: wl.Proxy(102)}
	failed := &importedBuffer{failed: true}
	imports := map[uint64]*importedBuffer{
		1: busy,
		2: idle,
		3: failed,
	}
	var destroyed []wl.Proxy
	evictIdleImports(imports, func(b wl.Proxy) { destroyed = append(destroyed, b) })
	if len(imports) != 1 || imports[1] != busy {
		t.Fatalf("imports after eviction = %v, want only busy serial 1", imports)
	}
	if len(destroyed) != 1 || destroyed[0] != wl.Proxy(102) {
		t.Fatalf("destroyed proxies = %v, want [102]", destroyed)
	}
}

func TestCachedImportRejectsBusyAndAcceptsRelease(t *testing.T) {
	b := &importedBuffer{buf: wl.Proxy(101)}
	s := &Surface{native: Native{AreaW: 640, AreaH: 360}}
	s.way = &waySurface{s: s, imports: map[uint64]*importedBuffer{1: b},
		modifiers: map[uint32][]uint64{FourccNV12: {0}}, shmFormats: map[uint32]bool{FourccNV12: true}}
	d := &DMABuf{Fourcc: FourccNV12, Width: 64, Height: 48, Planes: 2, Serial: 1, FDs: [4]int32{3, 4}}
	for _, memory := range []bool{false, true} {
		d.Memory = memory
		b.busy.Store(true)
		if err := s.PresentFrame(d); !errors.Is(err, errImportBusy) {
			t.Fatalf("Memory=%v, busy PresentFrame: %v", d.Memory, err)
		}
		b.busy.Store(false) // wl_buffer.release
		if buf, err := s.way.bufferFor(d, false); err != nil || buf != b.buf || !b.busy.Load() {
			t.Fatalf("Memory=%v, reacquire = %v, %v, busy %v", d.Memory, buf, err, b.busy.Load())
		}
	}
}

func TestWaylandCacheFullDoesNotEvictBusy(t *testing.T) {
	w := &waySurface{imports: map[uint64]*importedBuffer{}}
	for i := range 64 {
		b := &importedBuffer{buf: wl.Proxy(i + 1)}
		b.busy.Store(true)
		w.imports[uint64(i)] = b
	}
	if _, err := w.imported(&DMABuf{Serial: 100}, nil); !errors.Is(err, errImportBusy) || len(w.imports) != 64 {
		t.Fatalf("full cache: len=%d, err=%v", len(w.imports), err)
	}
}

func TestWaylandDrainWaitsForReleaseOrRetiresOnce(t *testing.T) {
	w := &waySurface{ownedChanged: make(chan struct{}, 1)}
	w.drainOwned(func() { t.Fatal("detach without a lease") }, 0)
	// A zero proxy exercises the real ownership path without libwayland:
	// Destroy is a no-op for a null handle.
	var calls int
	released := make(chan struct{})
	w.owned.Store(wl.Proxy(0), func() { calls++ })
	w.drainOwned(func() {
		go func() {
			w.releaseOwned(0)
			close(released)
		}()
	}, time.Second)
	if w.hasOwned() {
		t.Fatal("did not drain lease")
	}
	<-released
	w.releaseOwned(0)
	if calls != 1 {
		t.Fatalf("release count = %d", calls)
	}
	w.owned.Store(wl.Proxy(0), func() { calls++ })
	w.drainOwned(func() {}, 0)
	if !w.hasOwned() || calls != 1 {
		t.Fatal("timeout fabricated a release")
	}
	w.releaseOwned(0) // Close retires the lease after stopping the queue
	w.releaseOwned(0)
	if calls != 2 {
		t.Fatalf("retirement count = %d", calls)
	}
}

// A memfd used to register two listeners, losing the release event.
// Check a real import and release on hosts with GTK 4 and Wayland.
func TestWaylandMemfdReleaseLive(t *testing.T) {
	win, iterate := gtkWindow(t, 320, 240, false)
	var s *Surface
	var err error
	gtkDo(func() { s, err = New(Options{Window: win}) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { gtkDo(s.Close) }()
	if !s.Wayland() || !s.way.takesShm(FourccXRGB8888) || !s.native.hasArea() {
		t.Skip("requires an allocated Wayland surface with XRGB8888 shm")
	}
	fd, err := memfd("gpusurface-release-test")
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Ftruncate(fd, 64*48*4); err != nil {
		t.Fatal(err)
	}
	d := &DMABuf{Fourcc: FourccXRGB8888, Width: 64, Height: 48, Planes: 1,
		Memory: true, Serial: 7, FDs: [4]int32{int32(fd)}, Pitches: [4]uint32{64 * 4}}
	gtkDo(func() { err = s.PresentFrame(d) })
	if err != nil {
		t.Fatal(err)
	}
	b := s.way.imports[d.Serial]
	if b == nil || b.failed {
		t.Fatal("memfd was not imported")
	}
	s.way.video.Marshal(wl.SurfaceAttach, nil, 0, 0, 0, 0)
	s.way.video.Marshal(wl.SurfaceCommit, nil, 0)
	s.way.q.Flush()
	for deadline := time.Now().Add(2 * time.Second); b.busy.Load() && time.Now().Before(deadline); {
		iterate(10 * time.Millisecond)
	}
	if b.busy.Load() {
		t.Fatal("no release after detaching memfd")
	}
}
