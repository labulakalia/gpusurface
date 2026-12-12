//go:build ios && arm64

package gpusurface

import (
	"errors"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

const iosShader = `#include <metal_stdlib>
using namespace metal;
struct Params { float4 fit, range, red, green, blue; };
struct Out { float4 pos [[position]]; float2 uv; };
vertex Out vs(uint id [[vertex_id]], constant Params &p [[buffer(0)]]) {
 float2 uv = float2(id & 1, id >> 1); Out o; o.uv = uv;
 o.pos = float4((uv * float2(2,-2) + float2(-1,1)) * p.fit.xy + p.fit.zw, 0, 1); return o;
}
constexpr sampler smp(filter::linear, address::clamp_to_edge);
fragment float4 rgb(Out i [[stage_in]], texture2d<float> t [[texture(0)]]) {
 return float4(t.sample(smp, i.uv).rgb, 1);
}
fragment float4 yuv(Out i [[stage_in]], texture2d<float> y [[texture(0)]],
 texture2d<float> c [[texture(1)]], constant Params &p [[buffer(0)]]) {
 float l = (y.sample(smp, i.uv).r - p.range.x) * p.range.y;
 float2 uv = (c.sample(smp, i.uv).rg - p.range.z) * p.range.w;
 float3 v = float3(l, uv);
 return float4(dot(v,p.red.xyz), dot(v,p.green.xyz), dot(v,p.blue.xyz), 1);
}`

type iosTextureFrame struct {
	*iosResource
	storage          uintptr
	planes, textures [2]uintptr
}

type iosMetal struct {
	mu                                                 sync.Mutex // UIKit callbacks and worker submissions; separate from iosCore
	view, layer, device, queue, rgb, yuv, textureCache uintptr
	state                                              iosTarget
	composite, stopped, inactive                       bool
	inactiveScene                                      uintptr // retained until scene activation/Close
	observers                                          []uintptr
	cache                                              []*iosTextureFrame
	flights                                            iosFlights
}

func newIOSNative(opts Options) (_ *iosMetal, err error) {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	if iosSend(opts.Window, "isKindOfClass:", iosClass("UIView")) == 0 {
		return nil, ErrFormat
	}
	n := &iosMetal{composite: opts.Composite, state: iosTarget{scale: 1}}
	defer func() {
		if err != nil {
			n.close()
		}
	}()
	n.device = iosAPI.device()
	n.queue = iosSend(n.device, "newCommandQueue")
	if n.device == 0 || n.queue == 0 {
		return nil, errors.New("gpusurface: cannot create Metal device or queue")
	}
	library := iosSend(n.device, "newLibraryWithSource:options:error:", iosString(iosShader), uintptr(0), uintptr(0))
	if library == 0 {
		return nil, errors.New("gpusurface: cannot compile iOS Metal shader")
	}
	defer iosRelease(library)
	vertex := iosSend(library, "newFunctionWithName:", iosString("vs"))
	defer iosRelease(vertex)
	for i, name := range []string{"rgb", "yuv"} {
		descriptor := iosSend(iosClass("MTLRenderPipelineDescriptor"), "new")
		fragment := iosSend(library, "newFunctionWithName:", iosString(name))
		iosSend(descriptor, "setVertexFunction:", vertex)
		iosSend(descriptor, "setFragmentFunction:", fragment)
		attachment := iosSend(iosSend(descriptor, "colorAttachments"), "objectAtIndexedSubscript:", uintptr(0))
		iosSend(attachment, "setPixelFormat:", uintptr(80))
		pipeline := iosSend(n.device, "newRenderPipelineStateWithDescriptor:error:", descriptor, uintptr(0))
		iosRelease(fragment)
		iosRelease(descriptor)
		if pipeline == 0 {
			return nil, errors.New("gpusurface: cannot create iOS Metal pipeline")
		}
		if i == 0 {
			n.rgb = pipeline
		} else {
			n.yuv = pipeline
		}
	}
	if iosAPI.cacheCreate(0, 0, n.device, 0, &n.textureCache) != 0 || n.textureCache == 0 {
		return nil, errors.New("gpusurface: cannot create Metal texture cache")
	}
	bounds := iosAPI.rect(opts.Window, objc.RegisterName("bounds"))
	n.view = iosAPI.initRect(iosSend(uintptr(iosAPI.viewClass), "alloc"), objc.RegisterName("initWithFrame:"), bounds)
	n.layer = iosSend(iosClass("CAMetalLayer"), "new")
	if n.view == 0 || n.layer == 0 {
		return nil, errors.New("gpusurface: cannot create iOS video view")
	}
	iosSend(n.view, "setUserInteractionEnabled:", false)
	iosSend(n.view, "setOpaque:", true)
	iosSend(n.view, "setClipsToBounds:", true)
	iosSend(n.view, "setAutoresizingMask:", uintptr(2|16))
	iosSend(iosSend(n.view, "layer"), "addSublayer:", n.layer)
	iosSend(n.layer, "setDevice:", n.device)
	iosSend(n.layer, "setPixelFormat:", uintptr(80))
	iosSend(n.layer, "setFramebufferOnly:", true)
	iosSend(n.layer, "setMaximumDrawableCount:", uintptr(3))
	iosSend(n.layer, "setAllowsNextDrawableTimeout:", true)
	iosSend(n.layer, "setPresentsWithTransaction:", false)
	color := iosAPI.colorSpace(iosConstant("CoreGraphics", "kCGColorSpaceSRGB"))
	if color != 0 {
		iosSend(n.layer, "setColorspace:", color)
		iosAPI.release(color)
	}
	iosViews.Store(n.view, n)
	center := iosSend(iosClass("NSNotificationCenter"), "defaultCenter")
	mainQueue := iosSend(iosClass("NSOperationQueue"), "mainQueue")
	for _, name := range []string{
		"UIApplicationDidBecomeActiveNotification", "UIApplicationWillResignActiveNotification",
		"UIApplicationDidEnterBackgroundNotification", "UIApplicationWillEnterForegroundNotification",
		"UISceneDidActivateNotification", "UISceneWillDeactivateNotification",
		"UISceneDidEnterBackgroundNotification", "UISceneWillEnterForegroundNotification",
	} {
		event := name
		block := objc.NewBlock(func(_ objc.Block, notification objc.ID) { n.notification(event, uintptr(notification)) })
		token := iosSend(center, "addObserverForName:object:queue:usingBlock:", iosConstant("UIKit", name), uintptr(0), mainQueue, block)
		block.Release()
		if token == 0 {
			return nil, errors.New("gpusurface: cannot observe UIKit lifecycle")
		}
		iosSend(token, "retain")
		n.observers = append(n.observers, token)
	}
	if err = n.attach(opts.Window); err != nil {
		return nil, err
	}
	return n, nil
}

func (n *iosMetal) notification(event string, notification uintptr) {
	n.mu.Lock()
	if n.stopped {
		n.mu.Unlock()
		return
	}
	switch event {
	case "UIApplicationWillResignActiveNotification", "UIApplicationDidEnterBackgroundNotification":
		n.inactive = true
	case "UIApplicationDidBecomeActiveNotification":
		n.inactive = false
	case "UISceneWillDeactivateNotification", "UISceneDidEnterBackgroundNotification":
		scene := iosSend(notification, "object")
		if scene != 0 && scene == iosSend(iosSend(n.view, "window"), "windowScene") {
			iosRelease(n.inactiveScene)
			n.inactiveScene = iosSend(scene, "retain")
		}
	case "UISceneDidActivateNotification":
		if iosSend(notification, "object") == n.inactiveScene {
			iosRelease(n.inactiveScene)
			n.inactiveScene = 0
		}
	}
	n.mu.Unlock()
	n.layout()
}

func (n *iosMetal) layout() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped {
		return
	}
	bounds := iosAPI.rect(n.view, objc.RegisterName("bounds"))
	window := iosSend(n.view, "window")
	scale := iosAPI.number(iosSend(window, "screen"), objc.RegisterName("scale"))
	if window == 0 {
		scale = iosAPI.number(iosSend(n.view, "traitCollection"), objc.RegisterName("displayScale"))
	}
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		scale = 1
	}
	dimension := func(v float64) int {
		v = math.Round(v * scale)
		if v < 1 || v > iosMaxDimension || math.IsNaN(v) {
			return 0
		}
		return int(v)
	}
	n.state = iosTarget{width: dimension(bounds.W), height: dimension(bounds.H), scale: scale}
	active := !n.inactive && iosSend(iosSend(iosClass("UIApplication"), "sharedApplication"), "applicationState") == 0
	scene := iosSend(window, "windowScene")
	if scene != 0 {
		active = active && scene != n.inactiveScene && iosSend(scene, "activationState") == 0
	}
	n.state.ready = window != 0 && active && n.state.width > 0 && n.state.height > 0
	iosSend(iosClass("CATransaction"), "begin")
	iosSend(iosClass("CATransaction"), "setDisableActions:", true)
	iosAPI.setRect(n.layer, objc.RegisterName("setFrame:"), bounds)
	iosAPI.setNumber(n.layer, objc.RegisterName("setContentsScale:"), scale)
	n.drawableSize(n.state.width, n.state.height)
	iosSend(iosClass("CATransaction"), "commit")
}
func (n *iosMetal) drawableSize(w, h int) {
	iosAPI.setSize(n.layer, objc.RegisterName("setDrawableSize:"), iosSize{float64(w), float64(h)})
}
func (n *iosMetal) target() iosTarget { n.mu.Lock(); defer n.mu.Unlock(); return n.state }
func (n *iosMetal) resize(w, h int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.drawableSize(w, h)
	n.state.width, n.state.height = w, h
	// Readiness also depends on window and application state; resizing alone
	// cannot reactivate a suspended or detached target.
	return nil
}
func (n *iosMetal) attach(view uintptr) error {
	if iosSend(view, "isKindOfClass:", iosClass("UIView")) == 0 || view == n.view || iosSend(view, "isDescendantOfView:", n.view) != 0 {
		return ErrFormat
	}
	iosSend(n.view, "removeFromSuperview")
	iosAPI.setRect(n.view, objc.RegisterName("setFrame:"), iosAPI.rect(view, objc.RegisterName("bounds")))
	if n.composite {
		iosSend(view, "insertSubview:atIndex:", n.view, uintptr(0))
	} else {
		iosSend(view, "addSubview:", n.view)
	}
	n.layout()
	return nil
}
func (n *iosMetal) detach() { iosSend(n.view, "removeFromSuperview"); n.layout() }
func (n *iosMetal) close() {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	n.mu.Lock()
	n.stopped = true
	n.state = iosTarget{scale: 1}
	n.mu.Unlock()
	center := iosSend(iosClass("NSNotificationCenter"), "defaultCenter")
	for _, token := range n.observers {
		iosSend(center, "removeObserver:", token)
		iosRelease(token)
	}
	n.observers = nil
	iosViews.Delete(n.view)
	iosSend(n.view, "removeFromSuperview")
	for _, f := range n.cache {
		f.release()
	}
	n.cache = nil
	if n.textureCache != 0 {
		iosAPI.release(n.textureCache)
		n.textureCache = 0
	}
	for _, p := range []uintptr{n.inactiveScene, n.layer, n.view, n.rgb, n.yuv, n.queue, n.device} {
		iosRelease(p)
	}
	n.inactiveScene, n.layer, n.view, n.rgb, n.yuv, n.queue, n.device = 0, 0, 0, 0, 0, 0, 0
}

func (n *iosMetal) frameInfo(frame uintptr, kind iosInput) (iosFrameInfo, error) {
	var f iosFrameInfo
	width, height, planes := iosAPI.surfaceWidth, iosAPI.surfaceHeight, iosAPI.surfacePlanes
	pw, ph, format := iosAPI.surfacePlaneWidth, iosAPI.surfacePlaneHeight, iosAPI.surfaceFormat
	switch kind {
	case iosPixelBuffer:
		if iosAPI.typeID(frame) != iosAPI.pixelType() {
			return f, ErrFormat
		}
		width, height, planes = iosAPI.pixelWidth, iosAPI.pixelHeight, iosAPI.pixelPlanes
		pw, ph, format = iosAPI.pixelPlaneWidth, iosAPI.pixelPlaneHeight, iosAPI.pixelFormat
		matrix := iosAPI.attachment(frame, iosConstant("CoreVideo", "kCVImageBufferYCbCrMatrixKey"), 0)
		if matrix != 0 {
			switch {
			case iosAPI.equal(matrix, iosConstant("CoreVideo", "kCVImageBufferYCbCrMatrix_ITU_R_601_4")):
				f.matrix = 1
			case iosAPI.equal(matrix, iosConstant("CoreVideo", "kCVImageBufferYCbCrMatrix_ITU_R_709_2")):
				f.matrix = 2
			default:
				f.matrix = -1
			}
		}
		transfer := iosAPI.attachment(frame, iosConstant("CoreVideo", "kCVImageBufferTransferFunctionKey"), 0)
		if transfer != 0 && (iosAPI.equal(transfer, iosConstant("CoreVideo", "kCVImageBufferTransferFunction_SMPTE_ST_2084_PQ")) || iosAPI.equal(transfer, iosConstant("CoreVideo", "kCVImageBufferTransferFunction_ITU_R_2100_HLG"))) {
			return f, ErrUnsupported
		}
	case iosIOSurface:
		if iosAPI.typeID(frame) != iosAPI.surfaceType() {
			return f, ErrFormat
		}
	default:
		return f, ErrFormat
	}
	f.width, f.height, f.planes, f.format = int(width(frame)), int(height(frame)), int(planes(frame)), format(frame)
	for i := 0; i < f.planes && i < 2; i++ {
		f.planeWidth[i], f.planeHeight[i] = int(pw(frame, uintptr(i))), int(ph(frame, uintptr(i)))
	}
	return f, nil
}

func (n *iosMetal) importFrame(frame uintptr, kind iosInput) (*iosTextureFrame, error) {
	storage := frame
	if kind == iosPixelBuffer {
		storage = iosAPI.pixelSurface(frame)
	}
	if storage == 0 {
		return nil, ErrFormat
	}
	for _, f := range n.cache {
		if f.storage == storage {
			return f, nil
		}
	}
	f := &iosTextureFrame{storage: iosAPI.retain(storage)}
	f.iosResource = newIOSResource(func() {
		for _, p := range f.planes {
			if p != 0 {
				iosAPI.release(p)
			}
		}
		iosAPI.release(f.storage)
	})
	var alias uintptr
	// A distinct pixel-buffer wrapper keeps the texture cache from pinning a
	// decoder pool's original CVPixelBuffer. No pixel data is copied.
	attributes := iosSend(iosClass("NSDictionary"), "dictionaryWithObject:forKey:", iosSend(iosClass("NSNumber"), "numberWithBool:", true), iosConstant("CoreVideo", "kCVPixelBufferMetalCompatibilityKey"))
	if iosAPI.pixelAlias(0, storage, attributes, &alias) != 0 || alias == 0 {
		f.release()
		return nil, ErrFormat
	}
	defer iosAPI.release(alias)
	yuv := iosAPI.pixelFormat(alias) != iosBGRA
	count := 1
	if yuv {
		count = 2
	}
	for i := 0; i < count; i++ {
		w, h, pixelFormat := iosAPI.pixelWidth(alias), iosAPI.pixelHeight(alias), uintptr(80)
		if yuv {
			w, h = iosAPI.pixelPlaneWidth(alias, uintptr(i)), iosAPI.pixelPlaneHeight(alias, uintptr(i))
			pixelFormat = 10
			if i == 1 {
				pixelFormat = 30
			}
		}
		if iosAPI.textureCreate(0, n.textureCache, alias, 0, pixelFormat, w, h, uintptr(i), &f.planes[i]) != 0 || f.planes[i] == 0 {
			f.release()
			return nil, ErrFormat
		}
		f.textures[i] = iosAPI.texture(f.planes[i])
		if f.textures[i] == 0 {
			f.release()
			return nil, ErrFormat
		}
	}
	if len(n.cache) >= 16 {
		n.cache[0].release()
		n.cache = n.cache[1:]
		iosAPI.flush(n.textureCache, 0)
	}
	n.cache = append(n.cache, f)
	return f, nil
}

func (n *iosMetal) present(frame uintptr, kind iosInput, u iosUniforms, t iosTarget) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped || !n.state.ready || n.state.width != t.width || n.state.height != t.height {
		return ErrNotReady
	}
	finish, err := n.flights.reserve()
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			finish(false)
		}
	}()
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	f, err := n.importFrame(frame, kind)
	if err != nil {
		return err
	}
	drawable := iosSend(n.layer, "nextDrawable")
	if drawable == 0 {
		return ErrNotReady
	}
	cb := iosSend(n.queue, "commandBuffer")
	pass := iosSend(iosClass("MTLRenderPassDescriptor"), "renderPassDescriptor")
	attachment := iosSend(iosSend(pass, "colorAttachments"), "objectAtIndexedSubscript:", uintptr(0))
	iosSend(attachment, "setTexture:", iosSend(drawable, "texture"))
	iosSend(attachment, "setLoadAction:", uintptr(2))
	iosSend(attachment, "setStoreAction:", uintptr(1))
	iosAPI.setColor(attachment, objc.RegisterName("setClearColor:"), iosColor{A: 1})
	encoder := iosSend(cb, "renderCommandEncoderWithDescriptor:", pass)
	if cb == 0 || encoder == 0 {
		return errors.New("gpusurface: cannot create Metal command buffer or encoder")
	}
	pipeline := n.rgb
	if f.textures[1] != 0 {
		pipeline = n.yuv
	}
	iosSend(encoder, "setRenderPipelineState:", pipeline)
	iosSend(encoder, "setVertexBytes:length:atIndex:", unsafe.Pointer(&u[0]), uintptr(80), uintptr(0))
	iosSend(encoder, "setFragmentBytes:length:atIndex:", unsafe.Pointer(&u[0]), uintptr(80), uintptr(0))
	runtime.KeepAlive(u)
	iosSend(encoder, "setFragmentTexture:atIndex:", f.textures[0], uintptr(0))
	if f.textures[1] != 0 {
		iosSend(encoder, "setFragmentTexture:atIndex:", f.textures[1], uintptr(1))
	}
	iosSend(encoder, "drawPrimitives:vertexStart:vertexCount:", uintptr(4), uintptr(0), uintptr(4))
	iosSend(encoder, "endEncoding")
	f.retain()
	var pixel uintptr
	if kind == iosPixelBuffer {
		pixel = iosAPI.retain(frame)
	}
	block := objc.NewBlock(func(_ objc.Block, done objc.ID) {
		f.release()
		if pixel != 0 {
			iosAPI.release(pixel)
		}
		finish(iosSend(uintptr(done), "status") == 5)
	})
	iosSend(cb, "addCompletedHandler:", block)
	block.Release()
	iosSend(cb, "presentDrawable:", drawable)
	iosSend(cb, "commit")
	committed = true
	return nil
}
