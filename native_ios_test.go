//go:build ios && arm64

package gpusurface

import (
	"errors"
	"runtime"
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func iosTestContext(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	if err := loadIOS(); err != nil {
		t.Fatal(err)
	}
	pool := iosAPI.poolPush()
	t.Cleanup(func() { iosAPI.poolPop(pool) })
}
func iosTestPixel(t *testing.T, format uint32, shared bool) uintptr {
	t.Helper()
	var create func(uintptr, uintptr, uintptr, uint32, uintptr, *uintptr) int32
	purego.RegisterLibFunc(&create, iosAPI.handles["CoreVideo"], "CVPixelBufferCreate")
	var attributes uintptr
	if shared {
		attributes = iosSend(iosClass("NSMutableDictionary"), "dictionary")
		iosSend(attributes, "setObject:forKey:", iosSend(iosClass("NSDictionary"), "dictionary"), iosConstant("CoreVideo", "kCVPixelBufferIOSurfacePropertiesKey"))
		iosSend(attributes, "setObject:forKey:", iosSend(iosClass("NSNumber"), "numberWithBool:", true), iosConstant("CoreVideo", "kCVPixelBufferMetalCompatibilityKey"))
	}
	var pixel uintptr
	if code := create(0, 64, 36, format, attributes, &pixel); code != 0 || pixel == 0 {
		t.Fatalf("CVPixelBufferCreate: %d", code)
	}
	t.Cleanup(func() { iosAPI.release(pixel) })
	return pixel
}
func iosTestImporter(t *testing.T) *iosMetal {
	t.Helper()
	n := &iosMetal{device: iosAPI.device()}
	if n.device == 0 {
		t.Fatal("Metal device unavailable")
	}
	if iosAPI.cacheCreate(0, 0, n.device, 0, &n.textureCache) != 0 || n.textureCache == 0 {
		iosRelease(n.device)
		t.Fatal("texture cache unavailable")
	}
	t.Cleanup(func() {
		for _, f := range n.cache {
			f.release()
		}
		iosAPI.release(n.textureCache)
		iosRelease(n.device)
	})
	return n
}
func TestIOSNativeMetadataAndImport(t *testing.T) {
	iosTestContext(t)
	n := iosTestImporter(t)
	for _, format := range []uint32{iosBGRA, iosNV12, iosNV12Full} {
		pixel := iosTestPixel(t, format, true)
		info, err := n.frameInfo(pixel, iosPixelBuffer)
		if err != nil || info.width != 64 || info.height != 36 || info.format != format {
			t.Fatalf("metadata: %+v %v", info, err)
		}
		if _, err = iosFrameUniforms(info, iosTarget{width: 64, height: 36}); err != nil {
			t.Fatal(err)
		}
		f, err := n.importFrame(pixel, iosPixelBuffer)
		if err != nil {
			t.Fatal(err)
		}
		if iosSend(f.textures[0], "width") != 64 {
			t.Fatal("wrong texture width")
		}
		again, err := n.importFrame(iosAPI.pixelSurface(pixel), iosIOSurface)
		if err != nil || again != f {
			t.Fatal("IOSurface cache identity mismatch")
		}
		if format != iosBGRA && iosSend(f.textures[1], "width") != 32 {
			t.Fatal("wrong chroma width")
		}
		if _, err = n.frameInfo(pixel, iosIOSurface); !errors.Is(err, ErrFormat) {
			t.Fatal("accepted pixel buffer as IOSurface")
		}
	}
	cpu := iosTestPixel(t, iosBGRA, false)
	if _, err := n.importFrame(cpu, iosPixelBuffer); !errors.Is(err, ErrFormat) {
		t.Fatalf("CPU-backed input: %v", err)
	}
}
func TestIOSNativeColorAttachments(t *testing.T) {
	iosTestContext(t)
	pixel := iosTestPixel(t, iosNV12, true)
	var set func(uintptr, uintptr, uintptr, uint32)
	purego.RegisterLibFunc(&set, iosAPI.handles["CoreVideo"], "CVBufferSetAttachment")
	n := &iosMetal{}
	for i, name := range []string{"kCVImageBufferYCbCrMatrix_ITU_R_601_4", "kCVImageBufferYCbCrMatrix_ITU_R_709_2"} {
		set(pixel, iosConstant("CoreVideo", "kCVImageBufferYCbCrMatrixKey"), iosConstant("CoreVideo", name), 1)
		info, err := n.frameInfo(pixel, iosPixelBuffer)
		if err != nil || info.matrix != i+1 {
			t.Fatalf("matrix: %+v %v", info, err)
		}
	}
	set(pixel, iosConstant("CoreVideo", "kCVImageBufferTransferFunctionKey"), iosConstant("CoreVideo", "kCVImageBufferTransferFunction_SMPTE_ST_2084_PQ"), 1)
	if _, err := n.frameInfo(pixel, iosPixelBuffer); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HDR: %v", err)
	}
}
func TestIOSNativeCacheEviction(t *testing.T) {
	iosTestContext(t)
	n := iosTestImporter(t)
	first, err := n.importFrame(iosTestPixel(t, iosBGRA, true), iosPixelBuffer)
	if err != nil {
		t.Fatal(err)
	}
	first.retain()
	defer first.release() // simulated GPU read
	for range 32 {
		if _, err := n.importFrame(iosTestPixel(t, iosBGRA, true), iosPixelBuffer); err != nil {
			t.Fatal(err)
		}
		if len(n.cache) > 16 {
			t.Fatal("unbounded cache")
		}
	}
	if iosSend(first.textures[0], "width") != 64 {
		t.Fatal("eviction invalidated in-flight texture")
	}
}
func TestIOSNativeUIViewLifecycle(t *testing.T) {
	iosTestContext(t)
	if iosAPI.mainThread() == 0 {
		t.Skip("requires an iOS test host executing on the UIKit main thread")
	}
	view := iosAPI.initRect(iosSend(iosClass("UIView"), "alloc"), objc.RegisterName("initWithFrame:"), iosRect{W: 160, H: 90})
	defer iosRelease(view)
	s, err := New(Options{Window: view, Composite: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n := s.core.native.(*iosMetal)
	if iosSend(n.view, "superview") != view || iosSend(n.view, "isUserInteractionEnabled") != 0 {
		t.Fatal("video view contract")
	}
	if err := s.PresentPixelBuffer(iosTestPixel(t, iosBGRA, true)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("no window: %v", err)
	}
	if err := s.Resize(320, 180); err != nil {
		t.Fatal(err)
	}
	if w, h := s.Size(); w != 320 || h != 180 {
		t.Fatal("resize")
	}
	s.Detach()
	if iosSend(n.view, "superview") != 0 {
		t.Fatal("detach")
	}
	if err := s.Attach(view); err != nil {
		t.Fatal(err)
	}
	if err := s.Attach(n.view); !errors.Is(err, ErrFormat) {
		t.Fatal("accepted cyclic view hierarchy")
	}
	s.Close()
	s.Close()
	if s.Device() != 0 || s.Queue() != 0 {
		t.Fatal("closed handles")
	}
}

func TestIOSNativeCacheDoesNotPinDecoderPool(t *testing.T) {
	iosTestContext(t)
	n := iosTestImporter(t)
	attributes := iosSend(iosClass("NSMutableDictionary"), "dictionary")
	for key, value := range map[string]uintptr{
		"kCVPixelBufferWidthKey":               iosSend(iosClass("NSNumber"), "numberWithInt:", int32(64)),
		"kCVPixelBufferHeightKey":              iosSend(iosClass("NSNumber"), "numberWithInt:", int32(36)),
		"kCVPixelBufferPixelFormatTypeKey":     iosSend(iosClass("NSNumber"), "numberWithUnsignedInt:", iosBGRA),
		"kCVPixelBufferMetalCompatibilityKey":  iosSend(iosClass("NSNumber"), "numberWithBool:", true),
		"kCVPixelBufferIOSurfacePropertiesKey": iosSend(iosClass("NSDictionary"), "dictionary"),
	} {
		iosSend(attributes, "setObject:forKey:", value, iosConstant("CoreVideo", key))
	}
	var create func(uintptr, uintptr, uintptr, *uintptr) int32
	var acquire func(uintptr, uintptr, uintptr, *uintptr) int32
	purego.RegisterLibFunc(&create, iosAPI.handles["CoreVideo"], "CVPixelBufferPoolCreate")
	purego.RegisterLibFunc(&acquire, iosAPI.handles["CoreVideo"], "CVPixelBufferPoolCreatePixelBufferWithAuxAttributes")
	var pool uintptr
	if status := create(0, 0, attributes, &pool); status != 0 || pool == 0 {
		t.Fatalf("pool: %d", status)
	}
	defer iosAPI.release(pool)
	limit := iosSend(iosClass("NSDictionary"), "dictionaryWithObject:forKey:", iosSend(iosClass("NSNumber"), "numberWithInt:", int32(1)), iosConstant("CoreVideo", "kCVPixelBufferPoolAllocationThresholdKey"))
	var first uintptr
	if status := acquire(0, pool, limit, &first); status != 0 || first == 0 {
		t.Fatalf("first pixel: %d", status)
	}
	_, err := n.importFrame(first, iosPixelBuffer)
	iosAPI.release(first)
	if err != nil {
		t.Fatal(err)
	}
	var second uintptr
	if status := acquire(0, pool, limit, &second); status != 0 || second == 0 {
		t.Fatalf("cache pins producer pool: %d", status)
	}
	iosAPI.release(second)
}

func TestIOSNativeSubmissionFailureReleasesSlot(t *testing.T) {
	iosTestContext(t)
	n := iosTestImporter(t)
	pixel := iosTestPixel(t, iosNV12, true)
	target := iosTarget{width: 64, height: 36, scale: 1, ready: true}
	n.state = target
	n.state.generation++
	if err := n.present(pixel, iosPixelBuffer, iosUniforms{}, target); !errors.Is(err, ErrNotReady) || len(n.cache) != 0 {
		t.Fatalf("old same-sized target imported a frame: %v", err)
	}
	target = n.state
	var reservations []func(bool)
	for range 3 {
		done, err := n.flights.reserve()
		if err != nil {
			t.Fatal(err)
		}
		reservations = append(reservations, done)
	}
	if err := n.present(pixel, iosPixelBuffer, iosUniforms{}, target); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy: %v", err)
	}
	if len(n.cache) != 0 {
		t.Fatal("busy submission imported input")
	}
	for _, done := range reservations {
		done(false)
	}
	// There is no CAMetalLayer/drawable. Import succeeds, submission must fail
	// without leaking the reserved slot or retaining a producer pixel buffer.
	if err := n.present(pixel, iosPixelBuffer, iosUniforms{}, target); !errors.Is(err, ErrNotReady) {
		t.Fatalf("no drawable: %v", err)
	}
	if n.flights.count.Load() != 0 {
		t.Fatal("failed submission leaked a slot")
	}
	n.state.ready = false
	if err := n.present(pixel, iosPixelBuffer, iosUniforms{}, target); !errors.Is(err, ErrNotReady) {
		t.Fatalf("inactive: %v", err)
	}
}
