//go:build ios && arm64

package gpusurface

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type iosSize struct{ W, H float64 }
type iosRect struct{ X, Y, W, H float64 }
type iosColor struct{ R, G, B, A float64 }

var iosAPI struct {
	once                                               sync.Once
	err                                                error
	handles                                            map[string]uintptr
	viewClass                                          objc.Class
	mainThread                                         func() int32
	clock                                              func() uint64
	poolPush                                           func() uintptr
	poolPop                                            func(uintptr)
	retain                                             func(uintptr) uintptr
	release                                            func(uintptr)
	typeID                                             func(uintptr) uintptr
	equal                                              func(uintptr, uintptr) bool
	device                                             func() uintptr
	rect                                               func(uintptr, objc.SEL) iosRect
	setRect                                            func(uintptr, objc.SEL, iosRect)
	initRect                                           func(uintptr, objc.SEL, iosRect) uintptr
	setSize                                            func(uintptr, objc.SEL, iosSize)
	number                                             func(uintptr, objc.SEL) float64
	setNumber                                          func(uintptr, objc.SEL, float64)
	setColor                                           func(uintptr, objc.SEL, iosColor)
	super                                              func(*iosSuper, objc.SEL)
	pixelType, surfaceType                             func() uintptr
	pixelWidth, pixelHeight, pixelPlanes, pixelSurface func(uintptr) uintptr
	pixelFormat                                        func(uintptr) uint32
	pixelPlaneWidth, pixelPlaneHeight                  func(uintptr, uintptr) uintptr
	surfaceWidth, surfaceHeight, surfacePlanes         func(uintptr) uintptr
	surfaceFormat                                      func(uintptr) uint32
	surfacePlaneWidth, surfacePlaneHeight              func(uintptr, uintptr) uintptr
	attachment                                         func(uintptr, uintptr, uintptr) uintptr
	pixelAlias                                         func(uintptr, uintptr, uintptr, *uintptr) int32
	cacheCreate                                        func(uintptr, uintptr, uintptr, uintptr, *uintptr) int32
	textureCreate                                      func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, *uintptr) int32
	texture                                            func(uintptr) uintptr
	flush                                              func(uintptr, uintptr)
	colorSpace                                         func(uintptr) uintptr
}

type iosSuper struct {
	object uintptr
	class  objc.Class
}

func iosSend(object uintptr, selector string, args ...any) uintptr {
	return uintptr(objc.ID(object).Send(objc.RegisterName(selector), args...))
}
func iosClass(name string) uintptr { return uintptr(objc.GetClass(name)) }
func iosRelease(object uintptr) {
	if object != 0 {
		iosSend(object, "release")
	}
}
func iosString(s string) uintptr { return iosSend(iosClass("NSString"), "stringWithUTF8String:", s) }
func iosConstant(framework, name string) uintptr {
	p, err := purego.Dlsym(iosAPI.handles[framework], name)
	if err != nil {
		panic(err)
	}
	return *(*uintptr)(unsafe.Pointer(p))
}

func loadIOS() error {
	iosAPI.once.Do(func() {
		// Load public framework entry points once and report loader failures
		// through New rather than panicking during package initialization.
		defer func() {
			if r := recover(); r != nil {
				iosAPI.err = fmt.Errorf("gpusurface: iOS initialization: %v", r)
			}
		}()
		iosAPI.handles = make(map[string]uintptr)
		for _, name := range []string{"Foundation", "UIKit", "QuartzCore", "Metal", "CoreVideo", "CoreFoundation", "CoreGraphics", "IOSurface"} {
			h, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err != nil {
				panic(err)
			}
			iosAPI.handles[name] = h
		}
		h, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		iosAPI.handles["System"] = h
		h, err = purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		iosAPI.handles["objc"] = h
		bind := func(dst any, framework, symbol string) {
			purego.RegisterLibFunc(dst, iosAPI.handles[framework], symbol)
		}
		bind(&iosAPI.mainThread, "System", "pthread_main_np")
		// clock_gettime_nsec_np(CLOCK_UPTIME_RAW) below provides nanoseconds without
		// floating point conversion or overflow in mach timebase multiplication.
		var clock func(uint32) uint64
		bind(&clock, "System", "clock_gettime_nsec_np")
		iosAPI.clock = func() uint64 { return clock(8) }
		bind(&iosAPI.poolPush, "objc", "objc_autoreleasePoolPush")
		bind(&iosAPI.poolPop, "objc", "objc_autoreleasePoolPop")
		bind(&iosAPI.retain, "CoreFoundation", "CFRetain")
		bind(&iosAPI.release, "CoreFoundation", "CFRelease")
		bind(&iosAPI.typeID, "CoreFoundation", "CFGetTypeID")
		bind(&iosAPI.equal, "CoreFoundation", "CFEqual")
		bind(&iosAPI.device, "Metal", "MTLCreateSystemDefaultDevice")
		bind(&iosAPI.rect, "objc", "objc_msgSend")
		bind(&iosAPI.setRect, "objc", "objc_msgSend")
		bind(&iosAPI.initRect, "objc", "objc_msgSend")
		bind(&iosAPI.setSize, "objc", "objc_msgSend")
		bind(&iosAPI.number, "objc", "objc_msgSend")
		bind(&iosAPI.setNumber, "objc", "objc_msgSend")
		bind(&iosAPI.setColor, "objc", "objc_msgSend")
		bind(&iosAPI.super, "objc", "objc_msgSendSuper")
		bind(&iosAPI.pixelType, "CoreVideo", "CVPixelBufferGetTypeID")
		bind(&iosAPI.surfaceType, "IOSurface", "IOSurfaceGetTypeID")
		bind(&iosAPI.pixelWidth, "CoreVideo", "CVPixelBufferGetWidth")
		bind(&iosAPI.pixelHeight, "CoreVideo", "CVPixelBufferGetHeight")
		bind(&iosAPI.pixelPlanes, "CoreVideo", "CVPixelBufferGetPlaneCount")
		bind(&iosAPI.pixelFormat, "CoreVideo", "CVPixelBufferGetPixelFormatType")
		bind(&iosAPI.pixelPlaneWidth, "CoreVideo", "CVPixelBufferGetWidthOfPlane")
		bind(&iosAPI.pixelPlaneHeight, "CoreVideo", "CVPixelBufferGetHeightOfPlane")
		bind(&iosAPI.pixelSurface, "CoreVideo", "CVPixelBufferGetIOSurface")
		bind(&iosAPI.surfaceWidth, "IOSurface", "IOSurfaceGetWidth")
		bind(&iosAPI.surfaceHeight, "IOSurface", "IOSurfaceGetHeight")
		bind(&iosAPI.surfacePlanes, "IOSurface", "IOSurfaceGetPlaneCount")
		bind(&iosAPI.surfaceFormat, "IOSurface", "IOSurfaceGetPixelFormat")
		bind(&iosAPI.surfacePlaneWidth, "IOSurface", "IOSurfaceGetWidthOfPlane")
		bind(&iosAPI.surfacePlaneHeight, "IOSurface", "IOSurfaceGetHeightOfPlane")
		bind(&iosAPI.attachment, "CoreVideo", "CVBufferGetAttachment")
		bind(&iosAPI.pixelAlias, "CoreVideo", "CVPixelBufferCreateWithIOSurface")
		bind(&iosAPI.cacheCreate, "CoreVideo", "CVMetalTextureCacheCreate")
		bind(&iosAPI.textureCreate, "CoreVideo", "CVMetalTextureCacheCreateTextureFromImage")
		bind(&iosAPI.texture, "CoreVideo", "CVMetalTextureGetTexture")
		bind(&iosAPI.flush, "CoreVideo", "CVMetalTextureCacheFlush")
		bind(&iosAPI.colorSpace, "CoreGraphics", "CGColorSpaceCreateWithName")
		iosAPI.viewClass, err = objc.RegisterClass("GPUSurfacePureGoVideoView", objc.GetClass("UIView"), nil, nil, []objc.MethodDef{
			{Cmd: objc.RegisterName("layoutSubviews"), Fn: iosViewLayout},
			{Cmd: objc.RegisterName("didMoveToWindow"), Fn: iosViewLayout},
		})
		if err != nil {
			panic(err)
		}
	})
	return iosAPI.err
}

// UIKit invokes these methods on the main thread. Go state stays in a Go
// registry, never in an Objective-C ivar. Explicit UIView superclass dispatch
// avoids recursion if the runtime supplies a dynamic subclass.
var iosViews sync.Map // UIView handle -> *iosMetal
func iosViewLayout(self objc.ID, cmd objc.SEL) {
	iosAPI.super(&iosSuper{uintptr(self), objc.GetClass("UIView")}, cmd)
	if value, ok := iosViews.Load(uintptr(self)); ok {
		value.(*iosMetal).layout()
	}
}
