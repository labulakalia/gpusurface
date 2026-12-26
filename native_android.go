//go:build android && (arm64 || amd64)

package gpusurface

import (
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	androidEGLNone            = 0x3038
	androidExternalTexture    = 0x8d65
	androidEGLSyncFence       = 0x30f9 // EGL_SYNC_FENCE_KHR
	androidEGLSyncNativeFence = 0x3144 // EGL_SYNC_NATIVE_FENCE_ANDROID
	androidEGLSyncNativeFD    = 0x3145 // EGL_SYNC_NATIVE_FENCE_FD_ANDROID
	androidEGLSyncFlushBit    = 0x0001 // EGL_SYNC_FLUSH_COMMANDS_BIT_KHR
	androidEGLSyncSatisfied   = 0x30f6 // EGL_CONDITION_SATISFIED_KHR
)
const androidVertexBody = `
uniform vec4 fit;
void main() {
 gl_Position=vec4(position*fit.xy+fit.zw,0.0,1.0);
 uv=vec2(position.x*0.5+0.5,0.5-position.y*0.5);
}`
const androidExternal = `#extension GL_OES_EGL_image_external : require
#ifdef GL_FRAGMENT_PRECISION_HIGH
precision highp float;
#else
precision mediump float;
#endif
uniform samplerExternalOES video;
varying vec2 uv;
#define OUTPUT gl_FragColor
vec3 sampleVideo(vec2 p) { return texture2D(video,p).rgb; }
`
const androidYUVShader = `#version 300 es
#extension GL_EXT_YUV_target : require
precision highp float;
uniform highp __samplerExternal2DY2YEXT video;
uniform vec4 levels,coeff;
in vec2 uv;
out vec4 result;
#define OUTPUT result
vec3 sampleVideo(vec2 p) {
 vec3 yuv=texture(video,p).rgb;
 float y=(yuv.x-levels.x)*levels.y;
 vec2 c=(yuv.yz-levels.zz)*levels.w;
 return y+vec3(coeff.x*c.y,dot(coeff.yz,c),coeff.w*c.x);
}
`
const androidFragmentBody = `
uniform vec4 pointerInfo, crop;
void main() {
 vec2 p=(uv-pointerInfo.xy)*pointerInfo.zw;
 vec3 rgb=sampleVideo(crop.xy+uv*crop.zw);
 if(pointerInfo.z>0.0 && p.x>=0.0 && p.x<=p.y*0.72 && p.y<1.0-p.x*0.6) {
   float edge=min(min(p.x,p.y*0.72-p.x),1.0-p.x*0.6-p.y);
   rgb=vec3(step(0.05,edge));
 }
 OUTPUT=vec4(rgb,1.0);
}
`

type androidProgram struct {
	id                                uint32
	fit, pointer, crop, levels, coeff int32
}
type androidImport struct {
	buffer, image uintptr
	texture       uint32
}
type androidStamp struct {
	id     uint64
	report *func(int64)
}
type androidEGL struct {
	rawProgram                        androidProgram
	dupFence                          func(uintptr, uintptr) int32
	nextID                            func(uintptr, uintptr, *uint64) uint32
	getTimes                          func(uintptr, uintptr, uint64, int32, *int32, *int64) uint32
	pending                           []androidStamp
	inflight                          []uintptr
	window, display, context, surface uintptr
	program                           androidProgram
	vertexBuffer                      uint32

	cache          []androidImport
	broken         error
	nativeBuffer   func(uintptr) uintptr
	createImage    func(uintptr, uintptr, uint32, uintptr, *int32) uintptr
	destroyImage   func(uintptr, uintptr) uint32
	bindImage      func(uint32, uintptr)
	createSync     func(uintptr, uint32, *int32) uintptr
	destroySync    func(uintptr, uintptr) uint32
	waitSync       func(uintptr, uintptr, int32) int32
	clientWaitSync func(uintptr, uintptr, int32, uint64) int32
	hasNativeFence bool
}

func (n *androidEGL) eglFailure(operation string) error {
	code := androidAPI.eglError()
	switch code {
	case 0x300e:
		n.broken = errAndroidContextLost
		return n.broken
	case 0x300d, 0x300b:
		n.broken = errAndroidNotReady
		return n.broken
	default:
		return fmt.Errorf("gpusurface: %s: EGL 0x%x", operation, code)
	}
}
func (n *androidEGL) glFailure(operation string) error {
	code, lost := androidDrainGLErrors(androidAPI.glError)
	if lost {
		n.broken = errAndroidContextLost
		return n.broken
	}
	if code == 0 {
		return nil
	}
	return fmt.Errorf("gpusurface: %s: GL 0x%x", operation, code)
}
func (n *androidEGL) attach(window uintptr) (err error) {
	// Acquire first: attaching the same window must keep its reference valid
	// while the old target and imports are destroyed.
	androidAPI.windowAcquire(window)
	n.detach()
	n.window = window
	defer func() {
		if err != nil {
			n.detach()
		}
	}()
	n.display = androidAPI.getDisplay(0)
	if n.display == 0 || androidAPI.initialize(n.display, nil, nil) == 0 {
		return n.eglFailure("initialize")
	}
	// EGLDisplay is process-shared. Do not eglTerminate it: that would invalidate
	// other libraries' contexts (including the host UI) on the same display.
	extensions := androidCString(androidAPI.queryString(n.display, 0x3055))
	for _, required := range []string{"EGL_KHR_image_base", "EGL_ANDROID_image_native_buffer", "EGL_ANDROID_get_native_client_buffer"} {
		if !androidExtension(extensions, required) {
			return fmt.Errorf("%w: %s", ErrUnsupported, required)
		}
	}
	for _, entry := range []struct {
		dst  any
		name string
	}{
		{&n.nativeBuffer, "eglGetNativeClientBufferANDROID"},
		{&n.createImage, "eglCreateImageKHR"},
		{&n.destroyImage, "eglDestroyImageKHR"},
		{&n.bindImage, "glEGLImageTargetTexture2DOES"},
	} {
		p := androidAPI.proc(entry.name)
		if p == 0 {
			return fmt.Errorf("%w: %s", ErrUnsupported, entry.name)
		}
		purego.RegisterFunc(entry.dst, p)
	}
	// Optional EGL fence sync extensions avoid per-frame glFinish stalls and
	// allow GPU-side waiting on incoming acquire fences.
	if androidExtension(extensions, "EGL_KHR_fence_sync") {
		if pCreate, pDestroy, pClientWait := androidAPI.proc("eglCreateSyncKHR"), androidAPI.proc("eglDestroySyncKHR"), androidAPI.proc("eglClientWaitSyncKHR"); pCreate != 0 && pDestroy != 0 && pClientWait != 0 {
			purego.RegisterFunc(&n.createSync, pCreate)
			purego.RegisterFunc(&n.destroySync, pDestroy)
			purego.RegisterFunc(&n.clientWaitSync, pClientWait)
			if androidExtension(extensions, "EGL_ANDROID_native_fence_sync") && androidExtension(extensions, "EGL_KHR_wait_sync") {
				if pWait := androidAPI.proc("eglWaitSyncKHR"); pWait != 0 {
					purego.RegisterFunc(&n.waitSync, pWait)
					n.hasNativeFence = true
				}
			}
		}
	}
	if androidAPI.bindAPI(0x30a0) == 0 {
		return n.eglFailure("bind GLES API")
	}
	attrs := []int32{0x3033, 4, 0x3040, 4, 0x3024, 8, 0x3023, 8, 0x3022, 8, 0x3021, 8, androidEGLNone}
	var config uintptr
	var count int32
	if androidAPI.chooseConfig(n.display, &attrs[0], &config, 1, &count) == 0 || count == 0 {
		return fmt.Errorf("%w: no EGL RGBA8 window config", ErrUnsupported)
	}
	var visual int32
	if androidAPI.configAttrib(n.display, config, 0x302e, &visual) == 0 {
		return n.eglFailure("query visual")
	}
	if androidAPI.windowGeometry(window, 0, 0, visual) != 0 {
		return errAndroidNotReady
	}
	contextAttrs := []int32{0x3098, 3, androidEGLNone}
	n.context = androidAPI.createContext(n.display, config, 0, &contextAttrs[0])
	if n.context == 0 {
		androidAPI.eglError()
		contextAttrs[1] = 2
		n.context = androidAPI.createContext(n.display, config, 0, &contextAttrs[0])
	}
	if n.context == 0 {
		return n.eglFailure("create context")
	}
	n.surface = androidAPI.createWindow(n.display, config, window, nil)
	if n.surface == 0 {
		return n.eglFailure("create window surface")
	}
	if androidAPI.makeCurrent(n.display, n.surface, n.surface, n.context) == 0 {
		return n.eglFailure("make current")
	}
	if !androidExtension(androidCString(androidAPI.getString(0x1f03)), "GL_OES_EGL_image_external") {
		return fmt.Errorf("%w: GL_OES_EGL_image_external", ErrUnsupported)
	}
	// Interval 0 is only a request. Android's compositor/BufferQueue may still
	// throttle swap; no display latency guarantee follows from this setting.
	androidAPI.swapInterval(n.display, 0)
	if n.hasNativeFence {
		if addr := androidAPI.proc("eglDupNativeFenceFDANDROID"); addr != 0 {
			purego.RegisterFunc(&n.dupFence, addr)
		}
	}
	if androidExtension(extensions, "EGL_ANDROID_get_frame_timestamps") {
		a, b := androidAPI.proc("eglGetNextFrameIdANDROID"), androidAPI.proc("eglGetFrameTimestampsANDROID")
		if a != 0 && b != 0 && androidAPI.surfaceAttrib(n.display, n.surface, 0x3430, 1) != 0 {
			purego.RegisterFunc(&n.nextID, a)
			purego.RegisterFunc(&n.getTimes, b)
		}
	}
	if err = n.program.init(false); err != nil {
		return err
	}
	if contextAttrs[1] == 3 && androidExtension(androidCString(androidAPI.getString(0x1f03)), "GL_EXT_YUV_target") {
		// 部分驱动报告扩展却无法编译原始 YUV 采样器，仅在调用方允许时回退。
		if err := n.rawProgram.init(true); err != nil {
			slog.Warn("Android raw YUV sampling unavailable", "error", err)
			if n.rawProgram.id != 0 {
				androidAPI.deleteProgram(n.rawProgram.id)
			}
			n.rawProgram = androidProgram{}
		}
	}
	n.broken = nil
	vertices := [8]float32{-1, -1, 1, -1, -1, 1, 1, 1}
	androidAPI.genBuffers(1, &n.vertexBuffer)
	if n.vertexBuffer == 0 {
		return errors.New("gpusurface: cannot allocate video vertex buffer")
	}
	androidAPI.bindBuffer(0x8892, n.vertexBuffer)
	androidAPI.bufferData(0x8892, 32, unsafe.Pointer(&vertices[0]), 0x88e4)
	runtime.KeepAlive(vertices)
	return n.glFailure("initialize program")
}
func (p *androidProgram) init(raw bool) error {
	shaders := []uint32{}
	defer func() {
		for _, s := range shaders {
			androidAPI.deleteShader(s)
		}
	}()
	vs, fs := "attribute vec2 position; varying vec2 uv;", androidExternal
	if raw {
		vs, fs = "#version 300 es\nin vec2 position; out vec2 uv;", androidYUVShader
	}
	for i, source := range []string{vs + androidVertexBody, fs + androidFragmentBody} {
		kind := uint32(0x8b31)
		if i == 1 {
			kind = 0x8b30
		}
		shader := androidAPI.createShader(kind)
		if shader == 0 {
			return errors.New("gpusurface: cannot create GLES shader")
		}
		shaders = append(shaders, shader)
		bytes := append([]byte(source), 0)
		ptr := &bytes[0]
		length := int32(len(source))
		androidAPI.shaderSource(shader, 1, &ptr, &length)
		runtime.KeepAlive(bytes)
		androidAPI.compileShader(shader)
		var ok int32
		androidAPI.shaderStatus(shader, 0x8b81, &ok)
		if ok == 0 {
			return fmt.Errorf("%w: Android external texture shader compile failed", ErrUnsupported)
		}
	}
	p.id = androidAPI.createProgram()
	if p.id == 0 {
		return errors.New("gpusurface: cannot create GLES program")
	}
	for _, s := range shaders {
		androidAPI.attachShader(p.id, s)
	}
	androidAPI.bindAttrib(p.id, 0, "position")
	androidAPI.linkProgram(p.id)
	var ok int32
	androidAPI.programStatus(p.id, 0x8b82, &ok)
	if ok == 0 {
		return fmt.Errorf("%w: Android external texture shader link failed", ErrUnsupported)
	}
	p.fit = androidAPI.uniformLocation(p.id, "fit")
	androidAPI.useProgram(p.id)
	sampler := androidAPI.uniformLocation(p.id, "video")
	if p.fit < 0 || sampler < 0 {
		return errors.New("gpusurface: missing GLES shader uniforms")
	}
	androidAPI.uniform1i(sampler, 0)
	p.pointer = androidAPI.uniformLocation(p.id, "pointerInfo")
	p.crop = androidAPI.uniformLocation(p.id, "crop")
	if raw {
		p.levels = androidAPI.uniformLocation(p.id, "levels")
		p.coeff = androidAPI.uniformLocation(p.id, "coeff")
	}
	return nil
}
func (n *androidEGL) size() (int, int, error) {
	if n.surface == 0 {
		return 0, 0, errAndroidNotReady
	}
	if n.broken != nil {
		return 0, 0, n.broken
	}
	var w, h int32
	if androidAPI.querySurface(n.display, n.surface, 0x3057, &w) == 0 || androidAPI.querySurface(n.display, n.surface, 0x3056, &h) == 0 {
		return 0, 0, n.eglFailure("query surface size")
	}
	if w < 1 || h < 1 || w > 32768 || h > 32768 {
		return 0, 0, errAndroidNotReady
	}
	return int(w), int(h), nil
}
func (n *androidEGL) resize(w, h int) error {
	if n.window == 0 {
		return errAndroidNotReady
	}
	if n.broken != nil {
		return n.broken
	}
	if androidAPI.windowGeometry(n.window, int32(w), int32(h), 0) != 0 {
		return errAndroidNotReady
	}
	// EGL reports the effective buffer size; it can update on the next swap.
	return nil
}
func (n *androidEGL) releaseImport(f androidImport, current bool) {
	if current && f.texture != 0 {
		androidAPI.deleteTextures(1, &f.texture)
	}
	if f.image != 0 {
		n.destroyImage(n.display, f.image)
	}
	androidAPI.bufferRelease(f.buffer)
}
func (n *androidEGL) detach() {
	current := false
	if n.context != 0 && n.surface != 0 {
		current = androidAPI.makeCurrent(n.display, n.surface, n.surface, n.context) != 0
	}
	if current {
		androidAPI.finish()
	}
	for _, f := range n.cache {
		n.releaseImport(f, current)
	}
	n.cache = nil
	if current && n.vertexBuffer != 0 {
		androidAPI.deleteBuffers(1, &n.vertexBuffer)
	}
	if current && n.rawProgram.id != 0 {
		androidAPI.deleteProgram(n.rawProgram.id)
	}
	n.rawProgram = androidProgram{}
	for _, sync := range n.inflight {
		n.destroySync(n.display, sync)
	}
	n.inflight = nil
	n.pending = nil
	n.nextID, n.getTimes, n.dupFence = nil, nil, nil
	if current && n.program.id != 0 {
		androidAPI.deleteProgram(n.program.id)
	}
	if n.display != 0 {
		androidAPI.makeCurrent(n.display, 0, 0, 0)
	}
	if n.surface != 0 {
		androidAPI.destroySurface(n.display, n.surface)
	}
	if n.context != 0 {
		androidAPI.destroyContext(n.display, n.context)
	}
	if n.window != 0 {
		androidAPI.windowRelease(n.window)
	}
	n.window, n.display, n.context, n.surface = 0, 0, 0, 0
	n.program = androidProgram{}
	n.vertexBuffer = 0
	n.createSync, n.destroySync, n.waitSync, n.clientWaitSync = nil, nil, nil, nil
	n.hasNativeFence = false
	n.broken = nil
}
func (n *androidEGL) close() { n.detach() }
func (n *androidEGL) importBuffer(buffer uintptr) (androidImport, error) {
	for i, f := range n.cache {
		if f.buffer == buffer {
			androidAPI.bindTexture(androidExternalTexture, f.texture)
			// Rebind on every submission so external sampling sees producer updates.
			n.bindImage(androidExternalTexture, f.image)
			if err := n.glFailure("rebind EGL image"); err != nil {
				// Evict poisoned entry rather than failing every subsequent frame.
				n.cache = append(n.cache[:i], n.cache[i+1:]...)
				n.releaseImport(f, true)
				return androidImport{}, err
			}
			promoteLRU(n.cache, i)
			return f, nil
		}
	}
	f := androidImport{buffer: buffer}
	androidAPI.bufferAcquire(buffer)
	success := false
	defer func() {
		if !success {
			n.releaseImport(f, true)
		}
	}()
	client := n.nativeBuffer(buffer)
	if client == 0 {
		return f, ErrFormat
	}
	attrs := []int32{0x30d2, 1, androidEGLNone} // EGL_IMAGE_PRESERVED_KHR
	f.image = n.createImage(n.display, 0, 0x3140, client, &attrs[0])
	if f.image == 0 {
		err := n.eglFailure("import AHardwareBuffer")
		if n.broken != nil {
			return f, err
		}
		return f, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	androidAPI.genTextures(1, &f.texture)
	if f.texture == 0 {
		return f, errors.New("gpusurface: cannot allocate external texture")
	}
	androidAPI.bindTexture(androidExternalTexture, f.texture)
	n.bindImage(androidExternalTexture, f.image)
	for _, parameter := range []uint32{0x2801, 0x2800} {
		androidAPI.texParameter(androidExternalTexture, parameter, 0x2601)
	}
	for _, parameter := range []uint32{0x2802, 0x2803} {
		androidAPI.texParameter(androidExternalTexture, parameter, 0x812f)
	}
	if err := n.glFailure("import AHardwareBuffer"); err != nil {
		return f, err
	}
	n.cache = evictLRU(n.cache, 16, func(old androidImport) {
		n.releaseImport(old, true)
	})
	n.cache = append(n.cache, f)
	success = true
	return f, nil
}
func androidPollFence(fd int32) error {
	pfd := androidPollFD{FD: fd, Events: 1}
	ts := syscall.Timespec{}
	for {
		pfd.Revents = 0
		r, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&pfd)), 1, uintptr(unsafe.Pointer(&ts)), 0, 0, 0)
		if errno == syscall.EINTR {
			continue
		}
		if errno != 0 {
			return androidFenceResult(-1, pfd.Revents)
		}
		return androidFenceResult(int32(r), pfd.Revents)
	}
}
func (n *androidEGL) waitAcquireFence(fd int) error {
	if fd < 0 {
		return nil
	}
	if n.hasNativeFence && n.createSync != nil && n.destroySync != nil && n.waitSync != nil {
		// Duplicate the borrowed fd because EGL_SYNC_NATIVE_FENCE_ANDROID takes
		// ownership of the fd passed to eglCreateSyncKHR.
		dupFD, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_DUPFD_CLOEXEC, 0)
		if errno == 0 {
			attrs := [3]int32{androidEGLSyncNativeFD, int32(dupFD), androidEGLNone}
			if sync := n.createSync(n.display, androidEGLSyncNativeFence, &attrs[0]); sync != 0 {
				waitOK := n.waitSync(n.display, sync, 0) != 0
				n.destroySync(n.display, sync)
				if waitOK {
					return nil
				}
			} else {
				_ = syscall.Close(int(dupFD))
			}
		}
	}
	return androidPollFence(int32(fd))
}
func (n *androidEGL) present(frame HardwareBufferFrame) error {
	err := n.draw(frame)
	if frame.releaseFD == nil || !errors.Is(err, errAndroidContextLost) || n.window == 0 {
		return err
	}
	// 窗口仍有效时在 EGL 线程上重建上下文，旧纹理与同步对象不会跨代复用。
	if e := n.attach(n.window); e != nil {
		return errors.Join(err, e)
	}
	return errAndroidNotReady
}

func (n *androidEGL) draw(frame HardwareBufferFrame) error {
	w, h, err := n.size()
	if err != nil {
		return err
	}
	// Only asynchronous submissions keep their syncs. Never block the
	// producer on a fourth outstanding draw.
	for len(n.inflight) > 0 {
		sync := n.inflight[0]
		status := n.clientWaitSync(n.display, sync, 0, 0)
		if status == 0x30f5 {
			break
		}
		n.destroySync(n.display, sync)
		n.inflight = n.inflight[1:]
		if status != androidEGLSyncSatisfied {
			return n.eglFailure("query release fence")
		}
	}
	if frame.releaseFD != nil && len(n.inflight) >= 3 {
		return ErrBusy
	}
	if err := n.waitAcquireFence(frame.AcquireFenceFD); err != nil {
		return err
	}
	var desc androidBufferDesc
	androidAPI.describe(frame.Buffer, &desc)
	raw := frame.Matrix != 0 && n.rawProgram.id != 0 && desc.Format != 1 && desc.Format != 2
	if frame.Matrix != 0 && frame.Matrix != 601 && frame.Matrix != 709 {
		return ErrFormat
	}
	if err := validateAndroidBuffer(desc, frame.DriverYUV || raw); err != nil {
		return err
	}
	androidAPI.activeTexture(0x84c0)
	if _, err := n.importBuffer(frame.Buffer); err != nil {
		return err
	}
	crop := frame.Crop
	bw, bh := int(desc.Width), int(desc.Height)
	if crop == [4]int{} {
		crop = [4]int{0, 0, bw, bh}
	}
	if crop[0] < 0 || crop[1] < 0 || crop[2] > bw || crop[3] > bh || crop[2] <= crop[0] || crop[3] <= crop[1] {
		return ErrFormat
	}
	fw, fh := crop[2]-crop[0], crop[3]-crop[1]
	fit, cursor, bars := frame.viewport.uniforms(fw, fh, w, h)
	androidAPI.viewport(0, 0, int32(w), int32(h))
	if bars {
		androidAPI.clearColor(0, 0, 0, 1)
		androidAPI.clear(0x4000)
	}
	program := n.program
	if raw {
		program = n.rawProgram
	}
	androidAPI.useProgram(program.id)
	set := func(loc int32, v [4]float32) { androidAPI.uniform4f(loc, v[0], v[1], v[2], v[3]) }
	set(program.fit, fit)
	set(program.pointer, cursor)
	set(program.crop, [4]float32{float32(crop[0]) / float32(bw), float32(crop[1]) / float32(bh), float32(fw) / float32(bw), float32(fh) / float32(bh)})
	if raw {
		levels, coeff := androidYUV(frame.Matrix, frame.FullRange)
		set(program.levels, levels)
		set(program.coeff, coeff)
	}
	androidAPI.bindBuffer(0x8892, n.vertexBuffer)
	androidAPI.enableAttribute(0)
	androidAPI.attributePointer(0, 2, 0x1406, 0, 0, nil)
	androidAPI.draw(5, 0, 4)
	var drawSync uintptr
	if n.createSync != nil && n.clientWaitSync != nil && n.destroySync != nil {
		if frame.releaseFD != nil && n.dupFence != nil {
			drawSync = n.createSync(n.display, androidEGLSyncNativeFence, nil)
		} else {
			drawSync = n.createSync(n.display, androidEGLSyncFence, nil)
		}
	}
	androidAPI.disableAttribute(0)
	// 只有成功导出释放栅栏时才可提前返回。同步调用、交换失败和不支持
	// 原生栅栏的驱动都必须先完成 GPU 读取。
	defer func() {
		if frame.releaseFD != nil && *frame.releaseFD >= 0 {
			return
		}
		if drawSync != 0 {
			const fiveSeconds = 5_000_000_000
			status := n.clientWaitSync(n.display, drawSync, androidEGLSyncFlushBit, fiveSeconds)
			n.destroySync(n.display, drawSync)
			if status == androidEGLSyncSatisfied {
				return
			}
		}
		androidAPI.finish()
	}()
	if err := n.glFailure("draw video"); err != nil {
		return err
	}
	var id uint64
	track := frame.displayed != nil && n.nextID != nil && n.nextID(n.display, n.surface, &id) != 0
	if androidAPI.swap(n.display, n.surface) == 0 {
		return n.eglFailure("swap video")
	}
	// swap flushes the native fence. Transfer the duplicate, never the EGLSync.
	if frame.releaseFD != nil && n.dupFence != nil && drawSync != 0 {
		if fd := n.dupFence(n.display, drawSync); fd >= 0 {
			*frame.releaseFD = int(fd)
			n.inflight = append(n.inflight, drawSync)
			drawSync = 0
		}
	}
	if track {
		const maxHistory = 8
		var name int32 = 0x343a
		remaining := n.pending[:0]
		for _, p := range n.pending {
			var at int64
			if n.getTimes(n.display, n.surface, p.id, 1, &name, &at) != 0 {
				if at > 0 {
					(*p.report)(at)
				} else if at == -2 {
					remaining = append(remaining, p)
				}
			}
		}
		if len(remaining) >= maxHistory {
			remaining = remaining[1:]
		}
		n.pending = append(remaining, androidStamp{id, frame.displayed})
	}
	return nil
}
