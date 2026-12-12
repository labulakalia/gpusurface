//go:build android && (arm64 || amd64)

package gpusurface

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	androidEGLNone         = 0x3038
	androidExternalTexture = 0x8d65
)
const androidVertexShader = `attribute vec2 position;
uniform vec4 fit;
varying vec2 uv;
void main() {
 gl_Position=vec4(position*fit.xy+fit.zw,0.0,1.0);
 uv=vec2(position.x*0.5+0.5,0.5-position.y*0.5);
}`
const androidFragmentShader = `#extension GL_OES_EGL_image_external : require
precision mediump float;
uniform samplerExternalOES video;
varying vec2 uv;
void main() { gl_FragColor=vec4(texture2D(video,uv).rgb,1.0); }
`

type androidImport struct {
	buffer, image uintptr
	texture       uint32
}
type androidEGL struct {
	window, display, context, surface uintptr
	program                           uint32
	vertexBuffer                      uint32
	fit                               int32
	cache                             []androidImport
	broken                            error
	nativeBuffer                      func(uintptr) uintptr
	createImage                       func(uintptr, uintptr, uint32, uintptr, *int32) uintptr
	destroyImage                      func(uintptr, uintptr) uint32
	bindImage                         func(uint32, uintptr)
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
	code := androidAPI.glError()
	if code == 0 {
		return nil
	}
	if code == 0x507 {
		n.broken = errAndroidContextLost
		return n.broken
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
	contextAttrs := []int32{0x3098, 2, androidEGLNone}
	n.context = androidAPI.createContext(n.display, config, 0, &contextAttrs[0])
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
	if err = n.createProgram(); err != nil {
		return err
	}
	n.broken = nil
	return nil
}
func (n *androidEGL) createProgram() error {
	shaders := []uint32{}
	defer func() {
		for _, s := range shaders {
			androidAPI.deleteShader(s)
		}
	}()
	for i, source := range []string{androidVertexShader, androidFragmentShader} {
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
	n.program = androidAPI.createProgram()
	if n.program == 0 {
		return errors.New("gpusurface: cannot create GLES program")
	}
	for _, s := range shaders {
		androidAPI.attachShader(n.program, s)
	}
	androidAPI.bindAttrib(n.program, 0, "position")
	androidAPI.linkProgram(n.program)
	var ok int32
	androidAPI.programStatus(n.program, 0x8b82, &ok)
	if ok == 0 {
		return fmt.Errorf("%w: Android external texture shader link failed", ErrUnsupported)
	}
	n.fit = androidAPI.uniformLocation(n.program, "fit")
	androidAPI.useProgram(n.program)
	sampler := androidAPI.uniformLocation(n.program, "video")
	if n.fit < 0 || sampler < 0 {
		return errors.New("gpusurface: missing GLES shader uniforms")
	}
	androidAPI.uniform1i(sampler, 0)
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
	if current && n.program != 0 {
		androidAPI.deleteProgram(n.program)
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
	n.program = 0
	n.vertexBuffer = 0
	n.broken = nil
}
func (n *androidEGL) close() { n.detach() }
func (n *androidEGL) importBuffer(buffer uintptr) (androidImport, error) {
	for _, f := range n.cache {
		if f.buffer == buffer {
			androidAPI.bindTexture(androidExternalTexture, f.texture)
			// Rebind on every submission so external sampling sees producer updates.
			n.bindImage(androidExternalTexture, f.image)
			return f, n.glFailure("rebind EGL image")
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
	if len(n.cache) >= 16 {
		n.releaseImport(n.cache[0], true)
		n.cache = n.cache[1:]
	}
	n.cache = append(n.cache, f)
	success = true
	return f, nil
}
func (n *androidEGL) present(frame HardwareBufferFrame) error {
	w, h, err := n.size()
	if err != nil {
		return err
	}
	if frame.AcquireFenceFD >= 0 {
		fd := androidPollFD{FD: int32(frame.AcquireFenceFD), Events: 1}
		result := androidAPI.poll(&fd, 1, 0)
		if err := androidFenceResult(result, fd.Revents); err != nil {
			return err
		}
	}
	var desc androidBufferDesc
	androidAPI.describe(frame.Buffer, &desc)
	if err := validateAndroidBuffer(desc, frame.DriverYUV); err != nil {
		return err
	}
	androidAPI.activeTexture(0x84c0)
	if _, err := n.importBuffer(frame.Buffer); err != nil {
		return err
	}
	fit, _ := fitRect(uintptr(desc.Width), uintptr(desc.Height), uintptr(w), uintptr(h))
	androidAPI.viewport(0, 0, int32(w), int32(h))
	androidAPI.clearColor(0, 0, 0, 1)
	androidAPI.clear(0x4000)
	androidAPI.useProgram(n.program)
	androidAPI.uniform4f(n.fit, fit[0], fit[1], fit[2], fit[3])
	androidAPI.bindBuffer(0x8892, n.vertexBuffer)
	androidAPI.enableAttribute(0)
	androidAPI.attributePointer(0, 2, 0x1406, 0, 0, nil)
	androidAPI.draw(5, 0, 4)
	// Always finish before returning (including draw/swap errors). This holds
	// the producer's borrowed lease until GL stops reading the source. No pixel
	// readback or CPU YUV conversion occurs; glFinish waits for GPU execution.
	androidAPI.finish()
	androidAPI.disableAttribute(0)
	androidAPI.attributePointer(0, 2, 0x1406, 0, 0, nil)
	if err := n.glFailure("draw video"); err != nil {
		return err
	}
	if androidAPI.swap(n.display, n.surface) == 0 {
		return n.eglFailure("swap video")
	}
	return nil
}
