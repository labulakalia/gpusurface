//go:build windows

package gpusurface

import (
	"errors"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	gdi32                = syscall.NewLazyDLL("gdi32.dll")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procClientToScreen   = user32.NewProc("ClientToScreen")
	procPeekMessageW     = user32.NewProc("PeekMessageW")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procGetDC            = user32.NewProc("GetDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procGetPixel         = gdi32.NewProc("GetPixel")
)

func testWindow(t *testing.T, w, h int) uintptr {
	const wsPopup, wsVisible, wsExTopmost, wsExToolWindow, wsExNoActivate = 0x80000000, 0x10000000, 0x8, 0x80, 0x08000000
	cls, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, err := procCreateWindowExW.Call(wsExTopmost|wsExToolWindow|wsExNoActivate, uintptr(unsafe.Pointer(cls)), 0,
		wsPopup|wsVisible, 40, 40, uintptr(w), uintptr(h), 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW: %v", err)
	}
	t.Cleanup(func() { procDestroyWindow.Call(hwnd) })
	return hwnd
}

func pumpFor(d time.Duration) {
	var msg [48]byte
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		for {
			if r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, 1); r == 0 {
				break
			}
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg[0])))
		}
	}
}

// solid makes a BGRA texture of the surface's device filled with bgra.
func solid(t *testing.T, s *Surface, w, h int, bgra uint32) uintptr {
	const devCreateTexture2D, usageDefault, bindShaderResource = 5, 0, 0x8
	pixels := make([]uint32, w*h)
	for i := range pixels {
		pixels[i] = bgra
	}
	td := texture2DDesc{Width: uint32(w), Height: uint32(h), MipLevels: 1, ArraySize: 1, Format: formatB8G8R8A8Unorm,
		SampleCount: 1, Usage: usageDefault, BindFlags: bindShaderResource}
	data := subresourceData{SysMem: uintptr(unsafe.Pointer(&pixels[0])), SysMemPitch: uint32(w * 4)}
	var tex uintptr
	if hr := call(s.device, devCreateTexture2D, uintptr(unsafe.Pointer(&td)), uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&tex))); failed(hr) {
		t.Fatalf("CreateTexture2D: %#x", uint32(hr))
	}
	runtime.KeepAlive(pixels)
	t.Cleanup(func() { free(&tex) })
	return tex
}

// screenPixel reads the desktop's pixel at the client point x, y of hwnd,
// as 0x00BBGGRR.
func screenPixel(hwnd uintptr, x, y int32) uint32 {
	p := struct{ X, Y int32 }{x, y}
	procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	dc, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, dc)
	c, _, _ := procGetPixel.Call(dc, uintptr(p.X), uintptr(p.Y))
	return uint32(c)
}

// TestComposite shows frames through a DirectComposition target that is
// not topmost: the swap chain takes the client size, follows a resize, and
// what it presents reaches the screen.
func TestComposite(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := testWindow(t, 320, 180)
	s, err := New(Options{Window: hwnd, Composite: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const scGetDesc1 = 18 // IDXGISwapChain1::GetDesc1
	var desc swapChainDesc1
	if hr := call(s.SwapChain(), scGetDesc1, uintptr(unsafe.Pointer(&desc))); failed(hr) {
		t.Fatalf("GetDesc1: %#x", uint32(hr))
	}
	if desc.SwapEffect != swapEffectFlipSequential || desc.Scaling != 0 {
		t.Fatalf("composition swap chain: effect=%d, scaling=%d", desc.SwapEffect, desc.Scaling)
	}
	if w, h := s.Size(); w != 320 || h != 180 {
		t.Fatalf("surface %dx%d, want the client size 320x180", w, h)
	}
	if err := s.Present(solid(t, s, 64, 64, 0xff00ff00)); err != nil {
		t.Fatal(err)
	}
	pumpFor(300 * time.Millisecond)
	if c := screenPixel(hwnd, 160, 90); c != 0x0000ff00 {
		t.Fatalf("screen shows %#06x at the surface's centre, want green 0x00ff00", c)
	}

	const swpNoMove, swpNoZOrder, swpNoActivate = 0x2, 0x4, 0x10
	procSetWindowPos.Call(hwnd, 0, 0, 0, 480, 270, swpNoMove|swpNoZOrder|swpNoActivate)
	pumpFor(50 * time.Millisecond)
	if err := s.Resize(0, 0); err != nil {
		t.Fatal(err)
	}
	if w, h := s.Size(); w != 480 || h != 270 {
		t.Fatalf("surface %dx%d after resize, want 480x270", w, h)
	}
	if err := s.Present(solid(t, s, 64, 36, 0xffff0000)); err != nil {
		t.Fatal(err)
	}
	pumpFor(300 * time.Millisecond)
	if c := screenPixel(hwnd, 400, 220); c != 0x000000ff {
		t.Fatalf("screen shows %#06x after resize, want red 0x0000ff (COLORREF)", c)
	}
	t.Logf("on %s, tearing %v", s.AdapterName(), s.Tearing())
}

// TestCompositeKeepsAspect: a square picture in a 16:9 swap chain shows
// whole between black bars, not stretched over the window.
func TestCompositeKeepsAspect(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := testWindow(t, 320, 180)
	s, err := New(Options{Window: hwnd, Composite: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Present(solid(t, s, 64, 64, 0xff00ff00)); err != nil {
		t.Fatal(err)
	}
	pumpFor(300 * time.Millisecond)
	if c := screenPixel(hwnd, 160, 90); c != 0x0000ff00 {
		t.Fatalf("screen shows %#06x at the centre, want green 0x00ff00", c)
	}
	for _, x := range []int32{10, 309} {
		if c := screenPixel(hwnd, x, 90); c != 0 {
			t.Fatalf("screen shows %#06x at x %d, want the black pillar", c, x)
		}
	}
}

func TestFitViewport(t *testing.T) {
	s := &Surface{width: 5120, height: 1440}
	if !s.fitViewport(1920, 1080) || s.vp != (viewport{X: 1280, W: 2560, H: 1440, MaxDepth: 1}) {
		t.Fatalf("16:9 in 32:9: viewport %+v", s.vp)
	}
	if s.fitViewport(2560, 720) || s.vp != (viewport{W: 5120, H: 1440, MaxDepth: 1}) {
		t.Fatalf("32:9 in 32:9: viewport %+v", s.vp)
	}
}

func TestNewMissingAdapterReturnsError(t *testing.T) {
	// An impossible adapter name fails after allocating the Surface, but
	// before DXGI ever uses the window. Cleanup must not mask the error.
	s, err := New(Options{Window: 1, Adapter: "gpusurface\x00no-such-adapter"})
	if err == nil || s != nil {
		t.Fatalf("New with missing adapter = %p, %v; want nil, error", s, err)
	}
}

func TestNewRejectsNegativeTimings(t *testing.T) {
	if _, err := New(Options{Window: 1, Timings: -1}); err == nil {
		t.Fatal("New accepted negative Timings")
	}
}

func TestClosedAndMissingRTV(t *testing.T) {
	s := &Surface{}
	s.size.Store(uint64(1920)<<32 | 1080)
	if w, h := s.Size(); w != 1920 || h != 1080 {
		t.Fatalf("Size = %dx%d, want 1920x1080", w, h)
	}
	if err := s.PresentSlice(0, 0, 0, 0); err == nil {
		t.Fatal("PresentSlice with nil RTV succeeded")
	}
	s.Close()
	s.Close()
	if w, h := s.Size(); w != 0 || h != 0 {
		t.Fatalf("Size after Close = %dx%d, want 0x0", w, h)
	}
	if err := s.PresentSlice(0, 0, 0, 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("PresentSlice after Close = %v, want ErrClosed", err)
	}
	if err := s.Resize(640, 480); !errors.Is(err, ErrClosed) {
		t.Fatalf("Resize after Close = %v, want ErrClosed", err)
	}
}
