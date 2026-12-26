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
	copyWord                                           func(*uintptr, uintptr, uintptr) uintptr
	once                                               sync.Once
	err                                                error
	handles                                            map[string]uintptr
	msgSend                                            uintptr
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

	// Pre-resolved framework constants (0 when unavailable on an older OS).
	constSRGB           uintptr
	constYCbCrMatrixKey uintptr
	constMatrix601      uintptr
	constMatrix709      uintptr
	constTransferKey    uintptr
	constTransferPQ     uintptr
	constTransferHLG    uintptr
	constMetalCompatKey uintptr
	notifyConstants     map[string]uintptr

	// Cached ObjC classes and selectors for hot-path calls.
	clsRenderPassDescriptor uintptr
	clsNSDictionary         uintptr
	clsNSNumber             uintptr
	clsCATransaction        uintptr
	clsUIApplication        uintptr

	selRetain                   objc.SEL
	selRelease                  objc.SEL
	selNextDrawable             objc.SEL
	selCommandBuffer            objc.SEL
	selRenderPassDescriptor     objc.SEL
	selColorAttachments         objc.SEL
	selObjectAtIndexedSubscript objc.SEL
	selTexture                  objc.SEL
	selWidth                    objc.SEL
	selHeight                   objc.SEL
	selSetTexture               objc.SEL
	selSetLoadAction            objc.SEL
	selSetStoreAction           objc.SEL
	selSetClearColor            objc.SEL
	selRenderCommandEncoder     objc.SEL
	selSetRenderPipelineState   objc.SEL
	selSetVertexBytes           objc.SEL
	selSetFragmentBytes         objc.SEL
	selSetFragmentTexture       objc.SEL
	selDrawPrimitives           objc.SEL
	selEndEncoding              objc.SEL
	selAddCompletedHandler      objc.SEL
	selPresentDrawable          objc.SEL
	selCommit                   objc.SEL
	selStatus                   objc.SEL
	selBounds                   objc.SEL
	selSetFrame                 objc.SEL
	selSetContentsScale         objc.SEL
	selSetDrawableSize          objc.SEL
}

type iosSuper struct {
	object uintptr
	class  objc.Class
}

func iosSend(object uintptr, selector string, args ...any) uintptr {
	return uintptr(objc.ID(object).Send(objc.RegisterName(selector), args...))
}
func iosMsg(obj uintptr, sel objc.SEL) uintptr {
	r, _, _ := purego.SyscallN(iosAPI.msgSend, obj, uintptr(sel))
	return r
}
func iosMsg1(obj uintptr, sel objc.SEL, a uintptr) uintptr {
	r, _, _ := purego.SyscallN(iosAPI.msgSend, obj, uintptr(sel), a)
	return r
}
func iosMsg2(obj uintptr, sel objc.SEL, a, b uintptr) uintptr {
	r, _, _ := purego.SyscallN(iosAPI.msgSend, obj, uintptr(sel), a, b)
	return r
}
func iosMsg3(obj uintptr, sel objc.SEL, a, b, c uintptr) uintptr {
	r, _, _ := purego.SyscallN(iosAPI.msgSend, obj, uintptr(sel), a, b, c)
	return r
}
func iosClass(name string) uintptr { return uintptr(objc.GetClass(name)) }
func iosRelease(object uintptr) {
	if object != 0 {
		iosMsg(object, iosAPI.selRelease)
	}
}
func iosString(s string) uintptr { return iosSend(iosClass("NSString"), "stringWithUTF8String:", s) }
func iosLookupConstant(framework, name string) (uintptr, bool) {
	h := iosAPI.handles[framework]
	if h == 0 {
		return 0, false
	}
	p, err := purego.Dlsym(h, name)
	if err != nil || p == 0 {
		return 0, false
	}
	var value uintptr
	iosAPI.copyWord(&value, p, unsafe.Sizeof(value))
	return value, true
}
func iosConstant(framework, name string) uintptr {
	if v, ok := iosLookupConstant(framework, name); ok {
		return v
	}
	panic(fmt.Sprintf("gpusurface: missing %s constant %s", framework, name))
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
		bind(&iosAPI.copyWord, "System", "memcpy")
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
		iosAPI.msgSend, err = purego.Dlsym(iosAPI.handles["objc"], "objc_msgSend")
		if err != nil {
			panic(err)
		}
		iosAPI.constSRGB, _ = iosLookupConstant("CoreGraphics", "kCGColorSpaceSRGB")
		iosAPI.constYCbCrMatrixKey, _ = iosLookupConstant("CoreVideo", "kCVImageBufferYCbCrMatrixKey")
		iosAPI.constMatrix601, _ = iosLookupConstant("CoreVideo", "kCVImageBufferYCbCrMatrix_ITU_R_601_4")
		iosAPI.constMatrix709, _ = iosLookupConstant("CoreVideo", "kCVImageBufferYCbCrMatrix_ITU_R_709_2")
		iosAPI.constTransferKey, _ = iosLookupConstant("CoreVideo", "kCVImageBufferTransferFunctionKey")
		iosAPI.constTransferPQ, _ = iosLookupConstant("CoreVideo", "kCVImageBufferTransferFunction_SMPTE_ST_2084_PQ")
		iosAPI.constTransferHLG, _ = iosLookupConstant("CoreVideo", "kCVImageBufferTransferFunction_ITU_R_2100_HLG")
		iosAPI.constMetalCompatKey, _ = iosLookupConstant("CoreVideo", "kCVPixelBufferMetalCompatibilityKey")
		iosAPI.notifyConstants = make(map[string]uintptr)
		for _, name := range []string{
			"UIApplicationDidBecomeActiveNotification", "UIApplicationWillResignActiveNotification",
			"UIApplicationDidEnterBackgroundNotification", "UIApplicationWillEnterForegroundNotification",
			"UISceneDidActivateNotification", "UISceneWillDeactivateNotification",
			"UISceneDidEnterBackgroundNotification", "UISceneWillEnterForegroundNotification",
		} {
			if c, ok := iosLookupConstant("UIKit", name); ok && c != 0 {
				iosAPI.notifyConstants[name] = c
			}
		}
		iosAPI.clsRenderPassDescriptor = iosClass("MTLRenderPassDescriptor")
		iosAPI.clsNSDictionary = iosClass("NSDictionary")
		iosAPI.clsNSNumber = iosClass("NSNumber")
		iosAPI.clsCATransaction = iosClass("CATransaction")
		iosAPI.clsUIApplication = iosClass("UIApplication")
		iosAPI.selRetain = objc.RegisterName("retain")
		iosAPI.selRelease = objc.RegisterName("release")
		iosAPI.selNextDrawable = objc.RegisterName("nextDrawable")
		iosAPI.selCommandBuffer = objc.RegisterName("commandBuffer")
		iosAPI.selRenderPassDescriptor = objc.RegisterName("renderPassDescriptor")
		iosAPI.selColorAttachments = objc.RegisterName("colorAttachments")
		iosAPI.selObjectAtIndexedSubscript = objc.RegisterName("objectAtIndexedSubscript:")
		iosAPI.selTexture = objc.RegisterName("texture")
		iosAPI.selWidth = objc.RegisterName("width")
		iosAPI.selHeight = objc.RegisterName("height")
		iosAPI.selSetTexture = objc.RegisterName("setTexture:")
		iosAPI.selSetLoadAction = objc.RegisterName("setLoadAction:")
		iosAPI.selSetStoreAction = objc.RegisterName("setStoreAction:")
		iosAPI.selSetClearColor = objc.RegisterName("setClearColor:")
		iosAPI.selRenderCommandEncoder = objc.RegisterName("renderCommandEncoderWithDescriptor:")
		iosAPI.selSetRenderPipelineState = objc.RegisterName("setRenderPipelineState:")
		iosAPI.selSetVertexBytes = objc.RegisterName("setVertexBytes:length:atIndex:")
		iosAPI.selSetFragmentBytes = objc.RegisterName("setFragmentBytes:length:atIndex:")
		iosAPI.selSetFragmentTexture = objc.RegisterName("setFragmentTexture:atIndex:")
		iosAPI.selDrawPrimitives = objc.RegisterName("drawPrimitives:vertexStart:vertexCount:")
		iosAPI.selEndEncoding = objc.RegisterName("endEncoding")
		iosAPI.selAddCompletedHandler = objc.RegisterName("addCompletedHandler:")
		iosAPI.selPresentDrawable = objc.RegisterName("presentDrawable:")
		iosAPI.selCommit = objc.RegisterName("commit")
		iosAPI.selStatus = objc.RegisterName("status")
		iosAPI.selBounds = objc.RegisterName("bounds")
		iosAPI.selSetFrame = objc.RegisterName("setFrame:")
		iosAPI.selSetContentsScale = objc.RegisterName("setContentsScale:")
		iosAPI.selSetDrawableSize = objc.RegisterName("setDrawableSize:")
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
