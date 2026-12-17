//go:build android && (arm64 || amd64)

package gpusurface

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// These opt-in tests create a real EGL window backed by an AImageReader.
// CPU writes and readback below are exclusively reference-image verification;
// production rendering never locks AHardwareBuffer pixels or reads them back.
func androidGPUContext(t *testing.T) {
	t.Helper()
	if os.Getenv("GPUSURFACE_ANDROID_GPU_TEST") != "1" {
		t.Skip("set GPUSURFACE_ANDROID_GPU_TEST=1 on an Android GPU test host")
	}
	if err := loadAndroid(); err != nil {
		t.Fatal(err)
	}
}
func androidTestLibrary(t *testing.T, name string) uintptr {
	t.Helper()
	h, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	return h
}
func androidTestInput(t *testing.T) uintptr {
	t.Helper()
	h := androidTestLibrary(t, "libandroid.so")
	var allocate func(*androidBufferDesc, *uintptr) int32
	var lock func(uintptr, uint64, int32, uintptr, *uintptr) int32
	var unlock func(uintptr, uintptr) int32
	purego.RegisterLibFunc(&allocate, h, "AHardwareBuffer_allocate")
	purego.RegisterLibFunc(&lock, h, "AHardwareBuffer_lock")
	purego.RegisterLibFunc(&unlock, h, "AHardwareBuffer_unlock")
	desc := androidBufferDesc{Width: 64, Height: 36, Layers: 1, Format: 1, Usage: 1<<8 | 0x30}
	var buffer uintptr
	if code := allocate(&desc, &buffer); code != 0 || buffer == 0 {
		t.Fatalf("AHardwareBuffer_allocate: %d", code)
	}
	t.Cleanup(func() { androidAPI.bufferRelease(buffer) })
	androidAPI.describe(buffer, &desc)
	var pixels uintptr
	if code := lock(buffer, 0x30, -1, 0, &pixels); code != 0 || pixels == 0 {
		t.Fatalf("AHardwareBuffer_lock (test only): %d", code)
	}
	for y := uint32(0); y < desc.Height; y++ {
		for x := uint32(0); x < desc.Width; x++ {
			pixel := unsafe.Slice((*byte)(unsafe.Pointer(pixels+uintptr((y*desc.Stride+x)*4))), 4)
			pixel[0], pixel[1], pixel[2], pixel[3] = 0, 0, 0, 255
			if y < 18 {
				pixel[0] = 255
			} else {
				pixel[2] = 255
			}
		}
	}
	if code := unlock(buffer, 0); code != 0 {
		t.Fatalf("AHardwareBuffer_unlock: %d", code)
	}
	return buffer
}

type androidTestReader struct {
	reader, window         uintptr
	acquire                func(uintptr, *uintptr) int32
	imageDelete            func(uintptr)
	data                   func(uintptr, int32, *uintptr, *int32) int32
	rowStride, pixelStride func(uintptr, int32, *int32) int32
}

func androidNewTestReader(t *testing.T) *androidTestReader {
	t.Helper()
	h := androidTestLibrary(t, "libmediandk.so")
	var create func(int32, int32, int32, uint64, int32, *uintptr) int32
	var destroy func(uintptr)
	var window func(uintptr, *uintptr) int32
	purego.RegisterLibFunc(&create, h, "AImageReader_newWithUsage")
	purego.RegisterLibFunc(&destroy, h, "AImageReader_delete")
	purego.RegisterLibFunc(&window, h, "AImageReader_getWindow")
	r := &androidTestReader{}
	purego.RegisterLibFunc(&r.acquire, h, "AImageReader_acquireNextImage")
	purego.RegisterLibFunc(&r.imageDelete, h, "AImage_delete")
	purego.RegisterLibFunc(&r.data, h, "AImage_getPlaneData")
	purego.RegisterLibFunc(&r.rowStride, h, "AImage_getPlaneRowStride")
	purego.RegisterLibFunc(&r.pixelStride, h, "AImage_getPlanePixelStride")
	if code := create(96, 96, 1, 1<<8|3, 3, &r.reader); code != 0 || r.reader == 0 {
		t.Fatalf("AImageReader_newWithUsage: %d", code)
	}
	t.Cleanup(func() { destroy(r.reader) })
	if code := window(r.reader, &r.window); code != 0 || r.window == 0 {
		t.Fatalf("AImageReader_getWindow: %d", code)
	}
	return r
}
func (r *androidTestReader) check(t *testing.T) {
	t.Helper()
	var image uintptr
	deadline := time.Now().Add(3 * time.Second)
	for image == 0 {
		code := r.acquire(r.reader, &image)
		if code != 0 && code != -30001 {
			t.Fatalf("acquire output: %d", code)
		} // AMEDIA_IMGREADER_NO_BUFFER_AVAILABLE
		if image == 0 {
			if time.Now().After(deadline) {
				t.Fatal("no rendered output")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	defer r.imageDelete(image)
	var ptr uintptr
	var length, row, pixel int32
	if r.data(image, 0, &ptr, &length) != 0 || r.rowStride(image, 0, &row) != 0 || r.pixelStride(image, 0, &pixel) != 0 {
		t.Fatal("cannot read reference output")
	}
	for _, sample := range []struct {
		x, y int32
		rgb  [3]byte
	}{
		{48, 4, [3]byte{0, 0, 0}},    // top black bar
		{48, 32, [3]byte{255, 0, 0}}, // top of source: red
		{48, 64, [3]byte{0, 0, 255}}, // bottom of source: blue
		{48, 92, [3]byte{0, 0, 0}},
	} {
		offset := sample.y*row + sample.x*pixel
		if ptr == 0 || offset < 0 || offset+3 >= length {
			t.Fatal("output plane bounds")
		}
		got := unsafe.Slice((*byte)(unsafe.Pointer(ptr+uintptr(offset))), 4)
		for c, want := range sample.rgb {
			delta := int(got[c]) - int(want)
			if delta < -3 || delta > 3 {
				t.Fatalf("pixel %d,%d: got %v want %v", sample.x, sample.y, got, sample.rgb)
			}
		}
	}
}
func TestAndroidNativeRenderAndLifecycle(t *testing.T) {
	androidGPUContext(t)
	reader := androidNewTestReader(t)
	buffer := androidTestInput(t)
	s, err := New(Options{Window: reader.window, Composite: true, Timings: 3})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	_ = s.core.exec.call(func() error {
		t.Logf("GPU: %s / %s / %s", androidCString(androidAPI.getString(0x1f00)), androidCString(androidAPI.getString(0x1f01)), androidCString(androidAPI.getString(0x1f02)))
		return nil
	})
	if err := s.Resize(96, 96); err != nil {
		t.Fatal(err)
	}
	if w, h := s.Size(); w != 96 || h != 96 {
		t.Fatalf("size: %dx%d", w, h)
	}
	for range 3 {
		if err := s.Present(buffer); err != nil {
			t.Fatal(err)
		}
		reader.check(t)
	}
	var cache int
	_ = s.core.exec.call(func() error { cache = len(s.core.native.(*androidEGL).cache); return nil })
	if cache != 1 {
		t.Fatal("AHardwareBuffer cache did not reuse import")
	}
	s.Detach()
	if err := s.Present(buffer); !errors.Is(err, ErrNotReady) {
		t.Fatalf("detached: %v", err)
	}
	if err := s.Attach(reader.window); err != nil {
		t.Fatal(err)
	}
	if err := s.Present(buffer); err != nil {
		t.Fatal(err)
	}
	reader.check(t)
	_ = s.core.exec.call(func() error { s.core.native.(*androidEGL).broken = errAndroidContextLost; return nil })
	if err := s.Present(buffer); !errors.Is(err, ErrContextLost) {
		t.Fatalf("context lost: %v", err)
	}
	if err := s.Attach(reader.window); err != nil {
		t.Fatal(err)
	}
	if err := s.Present(buffer); err != nil {
		t.Fatal(err)
	}
	reader.check(t)
	s.Close()
	s.Close()
	if err := s.Present(buffer); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if len(s.Timings()) != 3 || s.Timings()[0].Presented != 0 {
		t.Fatal("timing contract")
	}
}
func TestAndroidNativeCacheBound(t *testing.T) {
	androidGPUContext(t)
	reader := androidNewTestReader(t)
	s, err := New(Options{Window: reader.window})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for range 18 {
		if err := s.Present(androidTestInput(t)); err != nil {
			t.Fatal(err)
		}
		reader.check(t)
	}
	_ = s.core.exec.call(func() error {
		if len(s.core.native.(*androidEGL).cache) != 16 {
			t.Error("cache limit")
		}
		return nil
	})
}

// Fault injection exercises rollback before an image enters the live cache.
// No real native handle is passed to the driver in this test.
func TestAndroidNativeImportRollback(t *testing.T) {
	acquire, release := androidAPI.bufferAcquire, androidAPI.bufferRelease
	gen, del := androidAPI.genTextures, androidAPI.deleteTextures
	bind, parameter, getError := androidAPI.bindTexture, androidAPI.texParameter, androidAPI.glError
	eglError := androidAPI.eglError
	defer func() {
		androidAPI.bufferAcquire, androidAPI.bufferRelease = acquire, release
		androidAPI.genTextures, androidAPI.deleteTextures = gen, del
		androidAPI.bindTexture, androidAPI.texParameter, androidAPI.glError = bind, parameter, getError
		androidAPI.eglError = eglError
	}()
	for _, stage := range []string{"client", "image", "image context lost", "texture", "bind", "context lost"} {
		t.Run(stage, func(t *testing.T) {
			acquisitions, releases, images, textures := 0, 0, 0, 0
			androidAPI.bufferAcquire = func(uintptr) { acquisitions++ }
			androidAPI.bufferRelease = func(uintptr) { releases++ }
			androidAPI.genTextures = func(_ int32, p *uint32) {
				if stage != "texture" {
					*p = 7
				}
			}
			androidAPI.deleteTextures = func(int32, *uint32) { textures++ }
			androidAPI.bindTexture = func(uint32, uint32) {}
			androidAPI.texParameter = func(uint32, uint32, int32) {}
			androidAPI.glError = func() uint32 {
				if stage == "context lost" {
					return 0x507
				}
				return 0x502
			}
			androidAPI.eglError = func() int32 {
				if stage == "image context lost" {
					return 0x300e
				}
				return 0x3009
			}
			n := &androidEGL{
				nativeBuffer: func(uintptr) uintptr {
					if stage == "client" {
						return 0
					}
					return 1
				},
				createImage: func(uintptr, uintptr, uint32, uintptr, *int32) uintptr {
					if stage == "image" || stage == "image context lost" {
						return 0
					}
					return 2
				},
				destroyImage: func(uintptr, uintptr) uint32 { images++; return 1 },
				bindImage:    func(uint32, uintptr) {},
			}
			if _, err := n.importBuffer(1); err == nil {
				t.Fatal("injected failure ignored")
			}
			if acquisitions != 1 || releases != 1 || len(n.cache) != 0 {
				t.Fatal("buffer reference leaked or failed import cached")
			}
			wantImages, wantTextures := 0, 0
			if stage != "client" && stage != "image" && stage != "image context lost" {
				wantImages = 1
			}
			if stage == "bind" || stage == "context lost" {
				wantTextures = 1
			}
			if images != wantImages || textures != wantTextures {
				t.Fatalf("rollback images/textures: %d/%d", images, textures)
			}
			if (stage == "context lost" || stage == "image context lost") && !errors.Is(n.broken, errAndroidContextLost) {
				t.Fatal("context loss not latched")
			}
		})
	}
}
func TestAndroidNativeEGLErrorClassification(t *testing.T) {
	original := androidAPI.eglError
	defer func() { androidAPI.eglError = original }()
	for _, test := range []struct {
		code int32
		want error
	}{
		{0x300e, errAndroidContextLost}, {0x300d, errAndroidNotReady}, {0x300b, errAndroidNotReady},
	} {
		androidAPI.eglError = func() int32 { return test.code }
		n := &androidEGL{}
		if err := n.eglFailure("injected"); !errors.Is(err, test.want) || !errors.Is(n.broken, test.want) {
			t.Fatalf("EGL %x: %v", test.code, err)
		}
	}
	androidAPI.eglError = func() int32 { return 0x3003 }
	n := &androidEGL{}
	if err := n.eglFailure("allocation"); err == nil || n.broken != nil {
		t.Fatal("allocation error should not masquerade as context loss")
	}
}

func TestAndroidNativeExecutorThread(t *testing.T) {
	h := androidTestLibrary(t, "libc.so")
	var tid func() int32
	purego.RegisterLibFunc(&tid, h, "gettid")
	e := newAndroidExecutor()
	defer e.close(func() {})
	var worker int32
	for range 32 {
		if err := e.call(func() error {
			current := tid()
			if worker == 0 {
				worker = current
			}
			if current != worker {
				t.Errorf("EGL worker moved OS thread: %d -> %d", worker, current)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAndroidNativeRebindErrorEvictsCache(t *testing.T) {
	release, del, bind, getError := androidAPI.bufferRelease, androidAPI.deleteTextures, androidAPI.bindTexture, androidAPI.glError
	defer func() {
		androidAPI.bufferRelease, androidAPI.deleteTextures, androidAPI.bindTexture, androidAPI.glError = release, del, bind, getError
	}()
	released, deletedTex, destroyedImg := 0, 0, 0
	androidAPI.bufferRelease = func(uintptr) { released++ }
	androidAPI.deleteTextures = func(int32, *uint32) { deletedTex++ }
	androidAPI.bindTexture = func(uint32, uint32) {}
	androidAPI.glError = func() uint32 { return 0x502 }

	n := &androidEGL{
		cache:     []androidImport{{buffer: 11, image: 22, texture: 33}},
		bindImage: func(uint32, uintptr) {},
		destroyImage: func(uintptr, uintptr) uint32 {
			destroyedImg++
			return 1
		},
	}
	if _, err := n.importBuffer(11); err == nil {
		t.Fatal("rebind GL error ignored")
	}
	if len(n.cache) != 0 || released != 1 || deletedTex != 1 || destroyedImg != 1 {
		t.Fatalf("poisoned entry not evicted cleanly: cache=%d rel=%d tex=%d img=%d", len(n.cache), released, deletedTex, destroyedImg)
	}
}

func TestAndroidNativeWaitAcquireFencePreservesCallerFD(t *testing.T) {
	var pipeFDs [2]int
	if err := syscall.Pipe2(pipeFDs[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Close(pipeFDs[0])
		_ = syscall.Close(pipeFDs[1])
	}()

	var createdFD int32
	waited, destroyed := 0, 0
	n := &androidEGL{
		hasNativeFence: true,
		createSync: func(_ uintptr, kind uint32, attrs *int32) uintptr {
			if kind != androidEGLSyncNativeFence || attrs == nil {
				return 0
			}
			a := unsafe.Slice(attrs, 3)
			createdFD = a[1]
			// Simulate EGL taking ownership of the duplicated fd.
			_ = syscall.Close(int(createdFD))
			return 99
		},
		waitSync: func(uintptr, uintptr, int32) int32 {
			waited++
			return 1
		},
		destroySync: func(uintptr, uintptr) uint32 {
			destroyed++
			return 1
		},
	}
	if err := n.waitAcquireFence(pipeFDs[0]); err != nil {
		t.Fatalf("waitAcquireFence: %v", err)
	}
	if createdFD == int32(pipeFDs[0]) || waited != 1 || destroyed != 1 {
		t.Fatalf("native fence sync: dupFD=%d origFD=%d waited=%d destroyed=%d", createdFD, pipeFDs[0], waited, destroyed)
	}
	// Verify caller's original fd is still open and usable.
	if _, err := syscall.Write(pipeFDs[1], []byte{1}); err != nil {
		t.Fatalf("caller fd broken: %v", err)
	}
	buf := make([]byte, 1)
	if nr, err := syscall.Read(pipeFDs[0], buf); err != nil || nr != 1 {
		t.Fatalf("caller fd closed prematurely: n=%d err=%v", nr, err)
	}
}

func TestAndroidNativeFailedFenceImportTransfersDuplicate(t *testing.T) {
	var p [2]int
	if err := syscall.Pipe2(p[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(p[0])
	defer syscall.Close(p[1])
	dup := -1
	n := &androidEGL{
		hasNativeFence: true,
		createSync: func(_ uintptr, _ uint32, attrs *int32) uintptr {
			// Simulate an EGL implementation cleaning up its fd later.
			dup = int(unsafe.Slice(attrs, 3)[1])
			return 0
		},
		waitSync:    func(uintptr, uintptr, int32) int32 { t.Fatal("wait on failed sync"); return 0 },
		destroySync: func(uintptr, uintptr) uint32 { t.Fatal("destroy failed sync"); return 0 },
	}
	err := n.waitAcquireFence(p[0])
	if dup < 0 || dup == p[0] {
		t.Fatalf("EGL received fd %d, original %d", dup, p[0])
	}
	if closeErr := syscall.Close(dup); closeErr != nil {
		t.Fatalf("duplicate was closed by the caller instead of EGL: %v", closeErr)
	}
	if !errors.Is(err, errAndroidNotReady) {
		t.Fatalf("unsignaled borrowed fd: %v", err)
	}
}
