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
struct Params { float4 fit, range, red, green, blue, cursor; };
struct Out { float4 pos [[position]]; float2 uv; };
vertex Out vs(uint id [[vertex_id]], constant Params &p [[buffer(0)]]) {
 float2 uv = float2(id & 1, id >> 1); Out o; o.uv = uv;
 o.pos = float4((uv * float2(2,-2) + float2(-1,1)) * p.fit.xy + p.fit.zw, 0, 1); return o;
}
constexpr sampler smp(filter::linear, address::clamp_to_edge);
float4 pointerColor(float3 rgb, float2 uv, float4 cursor) {
 float2 p=(uv-cursor.xy)*cursor.zw;
 if(cursor.z>0 && p.x>=0 && p.x<=p.y*0.72 && p.y<1-p.x*0.6) {
  float edge=min(min(p.x,p.y*0.72-p.x),1-p.x*0.6-p.y);
  return float4(float3(step(0.05,edge)),1);
 }
 return float4(rgb,1);
}
fragment float4 rgb(Out i [[stage_in]], texture2d<float> t [[texture(0)]], constant Params &p [[buffer(0)]]) {
 return pointerColor(t.sample(smp, i.uv).rgb,i.uv,p.cursor);
}
fragment float4 yuv(Out i [[stage_in]], texture2d<float> y [[texture(0)]],
 texture2d<float> c [[texture(1)]], constant Params &p [[buffer(0)]]) {
 float l = (y.sample(smp, i.uv).r - p.range.x) * p.range.y;
 float2 uv = (c.sample(smp, i.uv).rg - p.range.z) * p.range.w;
 float3 v = float3(l, uv);
 return pointerColor(float3(dot(v,p.red.xyz),dot(v,p.green.xyz),dot(v,p.blue.xyz)),i.uv,p.cursor);
}`

const iosMaxCache = 8

type iosTextureFrame struct {
	*iosResource
	storage          uintptr
	planes, textures [2]uintptr
}

func (n *iosMetal) flushCacheLocked() {
	for _, f := range n.cache {
		f.release()
	}
	n.cache = nil
	if n.textureCache != 0 {
		iosAPI.flush(n.textureCache, 0)
	}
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
	if iosAPI.constSRGB != 0 {
		if color := iosAPI.colorSpace(iosAPI.constSRGB); color != 0 {
			iosSend(n.layer, "setColorspace:", color)
			iosAPI.release(color)
		}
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
		notifConst := iosAPI.notifyConstants[name]
		if notifConst == 0 {
			continue
		}
		event := name
		block := objc.NewBlock(func(_ objc.Block, notification objc.ID) { n.notification(event, uintptr(notification)) })
		token := iosSend(center, "addObserverForName:object:queue:usingBlock:", notifConst, uintptr(0), mainQueue, block)
		block.Release()
		if token == 0 {
			return nil, errors.New("gpusurface: cannot observe UIKit lifecycle")
		}
		iosMsg(token, iosAPI.selRetain)
		n.observers = append(n.observers, token)
	}
	if err = n.attach(opts.Window); err != nil {
		return nil, err
	}
	return n, nil
}

func (n *iosMetal) notification(event string, notification uintptr) {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	n.mu.Lock()
	if n.stopped {
		n.mu.Unlock()
		return
	}
	switch event {
	case "UIApplicationWillResignActiveNotification":
		n.inactive = true
	case "UIApplicationDidEnterBackgroundNotification":
		n.inactive = true
		n.flushCacheLocked()
	case "UIApplicationDidBecomeActiveNotification", "UIApplicationWillEnterForegroundNotification":
		n.inactive = false
	case "UISceneWillDeactivateNotification":
		scene := iosSend(notification, "object")
		if scene != 0 && scene == iosSend(iosSend(n.view, "window"), "windowScene") {
			iosRelease(n.inactiveScene)
			n.inactiveScene = iosMsg(scene, iosAPI.selRetain)
		}
	case "UISceneDidEnterBackgroundNotification":
		scene := iosSend(notification, "object")
		if scene != 0 && scene == iosSend(iosSend(n.view, "window"), "windowScene") {
			iosRelease(n.inactiveScene)
			n.inactiveScene = iosMsg(scene, iosAPI.selRetain)
			n.flushCacheLocked()
		}
	case "UISceneDidActivateNotification", "UISceneWillEnterForegroundNotification":
		if iosSend(notification, "object") == n.inactiveScene {
			iosRelease(n.inactiveScene)
			n.inactiveScene = 0
		}
	}
	n.mu.Unlock()
	n.layout()
}

func (n *iosMetal) layout() {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped {
		return
	}
	bounds := iosAPI.rect(n.view, iosAPI.selBounds)
	window := iosSend(n.view, "window")
	var scale float64
	if window != 0 {
		scale = iosAPI.number(iosSend(window, "screen"), objc.RegisterName("scale"))
	} else {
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
	active := !n.inactive && iosSend(iosSend(iosAPI.clsUIApplication, "sharedApplication"), "applicationState") == 0
	var scene uintptr
	if window != 0 {
		scene = iosSend(window, "windowScene")
	}
	if n.inactiveScene != 0 && scene != 0 && scene != n.inactiveScene {
		// View moved to a different window scene; drop stale inactive scene ref.
		iosRelease(n.inactiveScene)
		n.inactiveScene = 0
	}
	if scene != 0 {
		active = active && scene != n.inactiveScene && iosSend(scene, "activationState") == 0
	}
	n.state.ready = window != 0 && active && n.state.width > 0 && n.state.height > 0
	iosSend(iosAPI.clsCATransaction, "begin")
	iosSend(iosAPI.clsCATransaction, "setDisableActions:", true)
	iosAPI.setRect(n.layer, iosAPI.selSetFrame, bounds)
	iosAPI.setNumber(n.layer, iosAPI.selSetContentsScale, scale)
	n.drawableSize(n.state.width, n.state.height)
	iosSend(iosAPI.clsCATransaction, "commit")
}
func (n *iosMetal) drawableSize(w, h int) {
	iosAPI.setSize(n.layer, iosAPI.selSetDrawableSize, iosSize{float64(w), float64(h)})
}
func (n *iosMetal) target() iosTarget { n.mu.Lock(); defer n.mu.Unlock(); return n.state }
func (n *iosMetal) resize(w, h int) error {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped {
		return errIOSClosed
	}
	n.drawableSize(w, h)
	n.state.width, n.state.height = w, h
	// Readiness also depends on window and application state; resizing alone
	// cannot reactivate a suspended or detached target.
	return nil
}
func (n *iosMetal) attach(view uintptr) error {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	if iosSend(view, "isKindOfClass:", iosClass("UIView")) == 0 || view == n.view || iosSend(view, "isDescendantOfView:", n.view) != 0 {
		return ErrFormat
	}
	iosSend(n.view, "removeFromSuperview")
	iosAPI.setRect(n.view, iosAPI.selSetFrame, iosAPI.rect(view, iosAPI.selBounds))
	if n.composite {
		iosSend(view, "insertSubview:atIndex:", n.view, uintptr(0))
	} else {
		iosSend(view, "addSubview:", n.view)
	}
	n.layout()
	return nil
}
func (n *iosMetal) detach() {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	n.mu.Lock()
	n.flushCacheLocked()
	if n.inactiveScene != 0 {
		iosRelease(n.inactiveScene)
		n.inactiveScene = 0
	}
	n.mu.Unlock()
	iosSend(n.view, "removeFromSuperview")
	n.layout()
}
func (n *iosMetal) close() {
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
	n.mu.Lock()
	n.stopped = true
	n.state = iosTarget{scale: 1}
	n.flushCacheLocked()
	inactiveScene := n.inactiveScene
	n.inactiveScene = 0
	n.mu.Unlock()
	center := iosSend(iosClass("NSNotificationCenter"), "defaultCenter")
	for _, token := range n.observers {
		iosSend(center, "removeObserver:", token)
		iosRelease(token)
	}
	n.observers = nil
	iosViews.Delete(n.view)
	iosSend(n.view, "removeFromSuperview")
	if n.textureCache != 0 {
		iosAPI.release(n.textureCache)
		n.textureCache = 0
	}
	for _, p := range []uintptr{inactiveScene, n.layer, n.view, n.rgb, n.yuv, n.queue, n.device} {
		iosRelease(p)
	}
	n.layer, n.view, n.rgb, n.yuv, n.queue, n.device = 0, 0, 0, 0, 0, 0
}

func (n *iosMetal) frameInfo(frame uintptr, kind iosInput) (iosFrameInfo, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)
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
		if iosAPI.constYCbCrMatrixKey != 0 {
			matrix := iosAPI.attachment(frame, iosAPI.constYCbCrMatrixKey, 0)
			if matrix != 0 {
				switch {
				case iosAPI.constMatrix601 != 0 && iosAPI.equal(matrix, iosAPI.constMatrix601):
					f.matrix = 1
				case iosAPI.constMatrix709 != 0 && iosAPI.equal(matrix, iosAPI.constMatrix709):
					f.matrix = 2
				default:
					f.matrix = -1
				}
			}
		}
		if iosAPI.constTransferKey != 0 {
			transfer := iosAPI.attachment(frame, iosAPI.constTransferKey, 0)
			if transfer != 0 && ((iosAPI.constTransferPQ != 0 && iosAPI.equal(transfer, iosAPI.constTransferPQ)) ||
				(iosAPI.constTransferHLG != 0 && iosAPI.equal(transfer, iosAPI.constTransferHLG))) {
				return f, ErrUnsupported
			}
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
	for i, f := range n.cache {
		if f.storage == storage {
			promoteLRU(n.cache, i)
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
	var attributes uintptr
	if iosAPI.constMetalCompatKey != 0 {
		attributes = iosSend(iosAPI.clsNSDictionary, "dictionaryWithObject:forKey:", iosSend(iosAPI.clsNSNumber, "numberWithBool:", true), iosAPI.constMetalCompatKey)
	}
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
	n.cache = evictLRU(n.cache, iosMaxCache, func(old *iosTextureFrame) {
		old.release()
		if n.textureCache != 0 {
			iosAPI.flush(n.textureCache, 0)
		}
	})
	n.cache = append(n.cache, f)
	return f, nil
}

func (n *iosMetal) present(frame uintptr, kind iosInput, u iosUniforms, t iosTarget) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := iosAPI.poolPush()
	defer iosAPI.poolPop(pool)

	n.mu.Lock()
	if n.stopped || !n.state.ready || n.state.width != t.width || n.state.height != t.height {
		n.mu.Unlock()
		return ErrNotReady
	}
	finish, err := n.flights.reserve()
	if err != nil {
		n.mu.Unlock()
		return err
	}
	committed := false
	defer func() {
		if !committed {
			finish(false)
		}
	}()
	f, err := n.importFrame(frame, kind)
	if err != nil {
		n.mu.Unlock()
		return err
	}
	layer := n.layer
	if layer == 0 {
		n.mu.Unlock()
		return ErrNotReady
	}
	f.retain()
	iosMsg(layer, iosAPI.selRetain)
	n.mu.Unlock()

	// nextDrawable can block waiting for Core Animation; do not hold n.mu
	// while waiting so UIKit layout and lifecycle notifications never stall.
	drawable := iosMsg(layer, iosAPI.selNextDrawable)
	iosRelease(layer)
	if drawable == 0 {
		f.release()
		return ErrNotReady
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped || !n.state.ready || n.queue == 0 {
		f.release()
		return ErrNotReady
	}
	targetTex := iosMsg(drawable, iosAPI.selTexture)
	dw, dh := iosMsg(targetTex, iosAPI.selWidth), iosMsg(targetTex, iosAPI.selHeight)
	if dw == 0 || dh == 0 {
		f.release()
		return ErrNotReady
	}
	fw, fh := iosMsg(f.textures[0], iosAPI.selWidth), iosMsg(f.textures[0], iosAPI.selHeight)
	fit, cursor, bars := t.viewport.uniforms(int(fw), int(fh), int(dw), int(dh))
	copy(u[20:], cursor[:])
	copy(u[:4], fit[:])

	cb := iosMsg(n.queue, iosAPI.selCommandBuffer)
	pass := iosMsg(iosAPI.clsRenderPassDescriptor, iosAPI.selRenderPassDescriptor)
	attachment := iosMsg1(iosMsg(pass, iosAPI.selColorAttachments), iosAPI.selObjectAtIndexedSubscript, 0)
	iosMsg1(attachment, iosAPI.selSetTexture, targetTex)
	loadAction := uintptr(0) // MTLLoadActionDontCare
	if bars {
		loadAction = 2 // MTLLoadActionClear
		iosAPI.setColor(attachment, iosAPI.selSetClearColor, iosColor{A: 1})
	}
	iosMsg1(attachment, iosAPI.selSetLoadAction, loadAction)
	iosMsg1(attachment, iosAPI.selSetStoreAction, 1) // MTLStoreActionStore
	encoder := iosMsg1(cb, iosAPI.selRenderCommandEncoder, pass)
	if cb == 0 || encoder == 0 {
		f.release()
		return errors.New("gpusurface: cannot create Metal command buffer or encoder")
	}
	pipeline := n.rgb
	if f.textures[1] != 0 {
		pipeline = n.yuv
	}
	iosMsg1(encoder, iosAPI.selSetRenderPipelineState, pipeline)
	iosMsg3(encoder, iosAPI.selSetVertexBytes, uintptr(unsafe.Pointer(&u[0])), unsafe.Sizeof(u), 0)
	iosMsg3(encoder, iosAPI.selSetFragmentBytes, uintptr(unsafe.Pointer(&u[0])), unsafe.Sizeof(u), 0)
	runtime.KeepAlive(u)
	iosMsg2(encoder, iosAPI.selSetFragmentTexture, f.textures[0], 0)
	if f.textures[1] != 0 {
		iosMsg2(encoder, iosAPI.selSetFragmentTexture, f.textures[1], 1)
	}
	iosMsg3(encoder, iosAPI.selDrawPrimitives, 4, 0, 4)
	iosMsg(encoder, iosAPI.selEndEncoding)
	var pixel uintptr
	if kind == iosPixelBuffer {
		pixel = iosAPI.retain(frame)
	}
	block := objc.NewBlock(func(_ objc.Block, done objc.ID) {
		f.release()
		if pixel != 0 {
			iosAPI.release(pixel)
		}
		finish(iosMsg(uintptr(done), iosAPI.selStatus) == 5)
	})
	iosMsg1(cb, iosAPI.selAddCompletedHandler, uintptr(block))
	block.Release()
	if t.displayed != nil {
		report := *t.displayed
		shown := objc.NewBlock(func(_ objc.Block, d objc.ID) {
			seconds := objc.Send[float64](d, objc.RegisterName("presentedTime"))
			if seconds > 0 {
				report(int64(seconds * 1e9))
			}
		})
		iosSend(drawable, "addPresentedHandler:", shown)
		shown.Release()
	}
	iosMsg1(cb, iosAPI.selPresentDrawable, drawable)
	iosMsg(cb, iosAPI.selCommit)
	committed = true
	return nil
}
