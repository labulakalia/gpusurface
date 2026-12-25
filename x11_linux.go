//go:build linux && !android && (amd64 || arm64)

package gpusurface

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var errNoX11DMABuf = errors.New("gpusurface: X11 EGL does not support EXT_image_dma_buf_import")

const (
	xInputOutput   = 1
	xCWBackPixel   = 1 << 1
	xCWBorderPixel = 1 << 3
	xCWEventMask   = 1 << 11
	xCWColormap    = 1 << 13
	xAllocNone     = 0
	xVisualIDMask  = 1

	eglDefaultDisplay = 0
	eglNoDisplay      = 0
	eglNoContext      = 0
	eglNoSurface      = 0
	eglNoImageKHR     = 0
	eglTrue           = 1
	eglNone           = 0x3038
	eglExtensions     = 0x3055
	eglOpenGLESAPI    = 0x30A0
	eglOpenGLES2Bit   = 0x0004
	eglWindowBit      = 0x0004
	eglSurfaceType    = 0x3033
	eglRenderableType = 0x3040
	eglRedSize        = 0x3024
	eglGreenSize      = 0x3023
	eglBlueSize       = 0x3022
	eglAlphaSize      = 0x3021
	eglNativeVisualID = 0x302E
	eglContextVersion = 0x3098

	eglWidth  = 0x3057
	eglHeight = 0x3056

	eglLinuxDMABufExt    = 0x3270
	eglLinuxDRMFourccExt = 0x3271

	eglDMABufPlane0FDExt     = 0x3272
	eglDMABufPlane0OffsetExt = 0x3273
	eglDMABufPlane0PitchExt  = 0x3274
	eglDMABufPlane1FDExt     = 0x3275
	eglDMABufPlane1OffsetExt = 0x3276
	eglDMABufPlane1PitchExt  = 0x3277
	eglDMABufPlane2FDExt     = 0x3278
	eglDMABufPlane2OffsetExt = 0x3279
	eglDMABufPlane2PitchExt  = 0x327A
	eglDMABufPlane3FDExt     = 0x3440
	eglDMABufPlane3OffsetExt = 0x3441
	eglDMABufPlane3PitchExt  = 0x3442

	eglDMABufPlane0ModLoExt = 0x3443
	eglDMABufPlane0ModHiExt = 0x3444
	eglDMABufPlane1ModLoExt = 0x3445
	eglDMABufPlane1ModHiExt = 0x3446
	eglDMABufPlane2ModLoExt = 0x3447
	eglDMABufPlane2ModHiExt = 0x3448
	eglDMABufPlane3ModLoExt = 0x3449
	eglDMABufPlane3ModHiExt = 0x344A

	eglYUVColorSpaceHintExt = 0x327B
	eglSampleRangeHintExt   = 0x327C
	eglYUVChromaHSitingExt  = 0x327D
	eglYUVChromaVSitingExt  = 0x327E
	eglITURec709Ext         = 0x3280
	eglYUVNarrowRangeExt    = 0x3283
	eglYUVChromaSiting0Ext  = 0x3284

	glExtensions         = 0x1F03
	glTextureExternalOES = 0x8D65
	glTexture0           = 0x84C0
	glTextureMinFilter   = 0x2801
	glTextureMagFilter   = 0x2800
	glTextureWrapS       = 0x2802
	glTextureWrapT       = 0x2803
	glLinear             = 0x2601
	glClampToEdge        = 0x812F
	glColorBufferBit     = 0x00004000
	glVertexShader       = 0x8B31
	glFragmentShader     = 0x8B30
	glCompileStatus      = 0x8B81
	glLinkStatus         = 0x8B82
	glFloat              = 0x1406
	glTriangleStrip      = 0x0005
	glFalse              = 0
)

type xSetWindowAttributes struct {
	BackgroundPixmap   uint64
	BackgroundPixel    uint64
	BorderPixmap       uint64
	BorderPixel        uint64
	BitGravity         int32
	WinGravity         int32
	BackingStore       int32
	_                  int32
	BackingPlanes      uint64
	BackingPixel       uint64
	SaveUnder          int32
	_                  int32
	EventMask          int64
	DoNotPropagateMask int64
	OverrideRedirect   int32
	_                  int32
	Colormap           uint64
	Cursor             uint64
}

type xVisualInfo struct {
	Visual       uintptr
	VisualID     uint64
	Screen       int32
	Depth        int32
	Class        int32
	_            int32
	RedMask      uint64
	GreenMask    uint64
	BlueMask     uint64
	ColormapSize int32
	BitsPerRGB   int32
}

var x11egl struct {
	once sync.Once
	err  error

	// libX11.so.6
	xInitThreads      uintptr
	xOpenDisplay      uintptr
	xCloseDisplay     uintptr
	xDefaultScreen    uintptr
	xGetVisualInfo    uintptr
	xFree             uintptr
	xCreateColormap   uintptr
	xFreeColormap     uintptr
	xCreateWindow     uintptr
	xDestroyWindow    uintptr
	xMapWindow        uintptr
	xMoveResizeWindow uintptr
	xFlush            uintptr
	xSync             uintptr

	// libEGL.so.1
	eglGetDisplay          uintptr
	eglInitialize          uintptr
	eglTerminate           uintptr
	eglBindAPI             uintptr
	eglChooseConfig        uintptr
	eglGetConfigAttrib     uintptr
	eglCreateContext       uintptr
	eglDestroyContext      uintptr
	eglCreateWindowSurface uintptr
	eglDestroySurface      uintptr
	eglMakeCurrent         uintptr
	eglSwapBuffers         uintptr
	eglSwapInterval        uintptr
	eglQueryString         uintptr
	eglGetProcAddress      uintptr
	eglGetError            uintptr

	// libGLESv2.so.2
	glGetString             uintptr
	glViewport              uintptr
	glClearColor            func(r, g, b, a float32)
	glClear                 uintptr
	glCreateShader          uintptr
	glShaderSource          uintptr
	glCompileShader         uintptr
	glGetShaderiv           uintptr
	glGetShaderInfoLog      uintptr
	glCreateProgram         uintptr
	glAttachShader          uintptr
	glLinkProgram           uintptr
	glGetProgramiv          uintptr
	glGetProgramInfoLog     uintptr
	glUseProgram            uintptr
	glDeleteShader          uintptr
	glDeleteProgram         uintptr
	glGenTextures           uintptr
	glDeleteTextures        uintptr
	glActiveTexture         uintptr
	glBindTexture           uintptr
	glTexParameteri         uintptr
	glGetUniformLocation    uintptr
	glUniform1i             uintptr
	glUniform4f             func(loc int32, x, y, z, w float32)
	glGetAttribLocation     uintptr
	glEnableVertexAttribArr uintptr
	glVertexAttribPointer   uintptr
	glDrawArrays            uintptr
	glGetError              uintptr
	glFinish                uintptr
	glFlush                 uintptr
}

func loadX11EGL() error {
	x11egl.once.Do(func() {
		lx, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			x11egl.err = fmt.Errorf("gpusurface: load libX11.so.6: %w", err)
			return
		}
		le, err := purego.Dlopen("libEGL.so.1", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			x11egl.err = fmt.Errorf("gpusurface: load libEGL.so.1: %w", err)
			return
		}
		lg, err := purego.Dlopen("libGLESv2.so.2", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			x11egl.err = fmt.Errorf("gpusurface: load libGLESv2.so.2: %w", err)
			return
		}
		for _, f := range []struct {
			lib  uintptr
			p    *uintptr
			name string
		}{
			{lx, &x11egl.xInitThreads, "XInitThreads"},
			{lx, &x11egl.xOpenDisplay, "XOpenDisplay"},
			{lx, &x11egl.xCloseDisplay, "XCloseDisplay"},
			{lx, &x11egl.xDefaultScreen, "XDefaultScreen"},
			{lx, &x11egl.xGetVisualInfo, "XGetVisualInfo"},
			{lx, &x11egl.xFree, "XFree"},
			{lx, &x11egl.xCreateColormap, "XCreateColormap"},
			{lx, &x11egl.xFreeColormap, "XFreeColormap"},
			{lx, &x11egl.xCreateWindow, "XCreateWindow"},
			{lx, &x11egl.xDestroyWindow, "XDestroyWindow"},
			{lx, &x11egl.xMapWindow, "XMapWindow"},
			{lx, &x11egl.xMoveResizeWindow, "XMoveResizeWindow"},
			{lx, &x11egl.xFlush, "XFlush"},
			{lx, &x11egl.xSync, "XSync"},
			{le, &x11egl.eglGetDisplay, "eglGetDisplay"},
			{le, &x11egl.eglInitialize, "eglInitialize"},
			{le, &x11egl.eglTerminate, "eglTerminate"},
			{le, &x11egl.eglBindAPI, "eglBindAPI"},
			{le, &x11egl.eglChooseConfig, "eglChooseConfig"},
			{le, &x11egl.eglGetConfigAttrib, "eglGetConfigAttrib"},
			{le, &x11egl.eglCreateContext, "eglCreateContext"},
			{le, &x11egl.eglDestroyContext, "eglDestroyContext"},
			{le, &x11egl.eglCreateWindowSurface, "eglCreateWindowSurface"},
			{le, &x11egl.eglDestroySurface, "eglDestroySurface"},
			{le, &x11egl.eglMakeCurrent, "eglMakeCurrent"},
			{le, &x11egl.eglSwapBuffers, "eglSwapBuffers"},
			{le, &x11egl.eglSwapInterval, "eglSwapInterval"},
			{le, &x11egl.eglQueryString, "eglQueryString"},
			{le, &x11egl.eglGetProcAddress, "eglGetProcAddress"},
			{le, &x11egl.eglGetError, "eglGetError"},
			{lg, &x11egl.glGetString, "glGetString"},
			{lg, &x11egl.glViewport, "glViewport"},
			{lg, &x11egl.glClear, "glClear"},
			{lg, &x11egl.glCreateShader, "glCreateShader"},
			{lg, &x11egl.glShaderSource, "glShaderSource"},
			{lg, &x11egl.glCompileShader, "glCompileShader"},
			{lg, &x11egl.glGetShaderiv, "glGetShaderiv"},
			{lg, &x11egl.glGetShaderInfoLog, "glGetShaderInfoLog"},
			{lg, &x11egl.glCreateProgram, "glCreateProgram"},
			{lg, &x11egl.glAttachShader, "glAttachShader"},
			{lg, &x11egl.glLinkProgram, "glLinkProgram"},
			{lg, &x11egl.glGetProgramiv, "glGetProgramiv"},
			{lg, &x11egl.glGetProgramInfoLog, "glGetProgramInfoLog"},
			{lg, &x11egl.glUseProgram, "glUseProgram"},
			{lg, &x11egl.glDeleteShader, "glDeleteShader"},
			{lg, &x11egl.glDeleteProgram, "glDeleteProgram"},
			{lg, &x11egl.glGenTextures, "glGenTextures"},
			{lg, &x11egl.glDeleteTextures, "glDeleteTextures"},
			{lg, &x11egl.glActiveTexture, "glActiveTexture"},
			{lg, &x11egl.glBindTexture, "glBindTexture"},
			{lg, &x11egl.glTexParameteri, "glTexParameteri"},
			{lg, &x11egl.glGetUniformLocation, "glGetUniformLocation"},
			{lg, &x11egl.glUniform1i, "glUniform1i"},
			{lg, &x11egl.glGetAttribLocation, "glGetAttribLocation"},
			{lg, &x11egl.glEnableVertexAttribArr, "glEnableVertexAttribArray"},
			{lg, &x11egl.glVertexAttribPointer, "glVertexAttribPointer"},
			{lg, &x11egl.glDrawArrays, "glDrawArrays"},
			{lg, &x11egl.glGetError, "glGetError"},
			{lg, &x11egl.glFinish, "glFinish"},
			{lg, &x11egl.glFlush, "glFlush"},
		} {
			sym, err := purego.Dlsym(f.lib, f.name)
			if err != nil {
				x11egl.err = fmt.Errorf("gpusurface: resolve %s: %w", f.name, err)
				return
			}
			*f.p = sym
		}
		purego.RegisterLibFunc(&x11egl.glClearColor, lg, "glClearColor")
		purego.RegisterLibFunc(&x11egl.glUniform4f, lg, "glUniform4f")
		call(x11egl.xInitThreads)
	})
	return x11egl.err
}

type x11FrameCmd struct {
	dmabuf    DMABuf
	width     int
	height    int
	tag       int64
	submitted int64
	rec       int
	release   func()
	done      chan error
}

type x11PrevFrame struct {
	image   uintptr
	release func()
}

type x11Surface struct {
	owner *Surface

	parentXID uintptr
	xDisplay  uintptr
	xWindow   uintptr
	colormap  uint64

	eglDisplay uintptr
	eglContext uintptr
	eglSurface uintptr

	eglCreateImageKHR        uintptr
	eglDestroyImageKHR       uintptr
	glEGLImageTargetTex2DOES uintptr
	eglQueryDmaBufFormatsEXT uintptr
	eglQueryDmaBufModsEXT    uintptr
	hasModifiersExt          bool

	program  uint32
	texture  uint32
	locTex   int32
	locFit   int32
	locUV    int32
	locPos   int32
	locUVAtt int32
	quadVert [16]float32

	formatsMu sync.Mutex
	modifiers map[uint32][]uint64

	rectMu   sync.Mutex
	topInset int
	curX     int
	curY     int
	curW     int
	curH     int

	cmds    chan x11FrameCmd
	layoutC chan Native
	stop    chan struct{}
	done    chan struct{}
	prev    *x11PrevFrame
}

func newX11Surface(owner *Surface, n Native) (*x11Surface, error) {
	if err := loadX11EGL(); err != nil {
		return nil, err
	}
	if n.XDisplay == 0 || n.XID == 0 {
		return nil, errors.New("gpusurface: GTK gave no X11 surface")
	}
	// 确保父窗口 XID 在 X 服务器上已提交，随后在独立的 X11 连接上创建子窗口以避免跨线程锁冲突。
	call(x11egl.xFlush, n.XDisplay)

	x := &x11Surface{
		owner:     owner,
		parentXID: n.XID,
		modifiers: make(map[uint32][]uint64),
		cmds:      make(chan x11FrameCmd, 2),
		layoutC:   make(chan Native, 1),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
		quadVert: [16]float32{
			-1, -1, 0, 1,
			1, -1, 1, 1,
			-1, 1, 0, 0,
			1, 1, 1, 0,
		},
	}
	ready := make(chan error, 1)
	go x.run(n, ready)
	if err := <-ready; err != nil {
		<-x.done
		return nil, err
	}
	return x, nil
}

func (x *x11Surface) run(initial Native, ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(x.done)
	defer x.teardown()

	if err := x.init(initial); err != nil {
		ready <- err
		return
	}
	ready <- nil

	for {
		select {
		case <-x.stop:
			return
		case n := <-x.layoutC:
			x.applyLayoutLocked(n)
		case cmd := <-x.cmds:
			err := x.drawFrame(&cmd)
			if cmd.done != nil {
				cmd.done <- err
			}
		}
	}
}

func (x *x11Surface) init(n Native) error {
	xDisplay := call(x11egl.xOpenDisplay, 0)
	if xDisplay == 0 {
		return errors.New("gpusurface: XOpenDisplay failed")
	}
	x.xDisplay = xDisplay

	eglDisplay := call(x11egl.eglGetDisplay, xDisplay)
	if eglDisplay == eglNoDisplay {
		eglDisplay = call(x11egl.eglGetDisplay, eglDefaultDisplay)
	}
	if eglDisplay == eglNoDisplay {
		return errors.New("gpusurface: eglGetDisplay failed")
	}
	var major, minor int32
	if call(x11egl.eglInitialize, eglDisplay, uintptr(unsafe.Pointer(&major)), uintptr(unsafe.Pointer(&minor)))&1 == 0 {
		return fmt.Errorf("gpusurface: eglInitialize failed: %#x", uint32(call(x11egl.eglGetError)))
	}
	x.eglDisplay = eglDisplay

	eglExt := cString(call(x11egl.eglQueryString, eglDisplay, eglExtensions))
	if !hasExtension(eglExt, "EGL_EXT_image_dma_buf_import") {
		return errNoX11DMABuf
	}
	x.hasModifiersExt = hasExtension(eglExt, "EGL_EXT_image_dma_buf_import_modifiers")
	x.eglCreateImageKHR = eglProc("eglCreateImageKHR")
	x.eglDestroyImageKHR = eglProc("eglDestroyImageKHR")
	x.glEGLImageTargetTex2DOES = eglProc("glEGLImageTargetTexture2DOES")
	if x.eglCreateImageKHR == 0 || x.eglDestroyImageKHR == 0 || x.glEGLImageTargetTex2DOES == 0 {
		return errNoX11DMABuf
	}
	if x.hasModifiersExt {
		x.eglQueryDmaBufFormatsEXT = eglProc("eglQueryDmaBufFormatsEXT")
		x.eglQueryDmaBufModsEXT = eglProc("eglQueryDmaBufModifiersEXT")
	}
	if call(x11egl.eglBindAPI, eglOpenGLESAPI)&1 == 0 {
		return fmt.Errorf("gpusurface: eglBindAPI(GLES) failed: %#x", uint32(call(x11egl.eglGetError)))
	}

	configAttribs := [...]int32{
		eglSurfaceType, eglWindowBit,
		eglRenderableType, eglOpenGLES2Bit,
		eglRedSize, 8,
		eglGreenSize, 8,
		eglBlueSize, 8,
		eglAlphaSize, 0,
		eglNone,
	}
	var config uintptr
	var numConfig int32
	if call(x11egl.eglChooseConfig, eglDisplay, uintptr(unsafe.Pointer(&configAttribs[0])), uintptr(unsafe.Pointer(&config)), 1, uintptr(unsafe.Pointer(&numConfig)))&1 == 0 || numConfig < 1 {
		return fmt.Errorf("gpusurface: eglChooseConfig failed: %#x", uint32(call(x11egl.eglGetError)))
	}

	var visualID int32
	if call(x11egl.eglGetConfigAttrib, eglDisplay, config, eglNativeVisualID, uintptr(unsafe.Pointer(&visualID)))&1 == 0 || visualID == 0 {
		return errors.New("gpusurface: eglGetConfigAttrib(EGL_NATIVE_VISUAL_ID) failed")
	}
	screen := int32(call(x11egl.xDefaultScreen, xDisplay))
	tmpl := xVisualInfo{VisualID: uint64(uint32(visualID)), Screen: screen}
	var nItems int32
	vinfoPtr := call(x11egl.xGetVisualInfo, xDisplay, xVisualIDMask, uintptr(unsafe.Pointer(&tmpl)), uintptr(unsafe.Pointer(&nItems)))
	if vinfoPtr == 0 || nItems < 1 {
		if vinfoPtr != 0 {
			call(x11egl.xFree, vinfoPtr)
		}
		return fmt.Errorf("gpusurface: XGetVisualInfo failed for visual %#x", uint32(visualID))
	}
	vinfo := *(*xVisualInfo)(ptr(vinfoPtr))
	call(x11egl.xFree, vinfoPtr)

	x.colormap = uint64(call(x11egl.xCreateColormap, xDisplay, x.parentXID, vinfo.Visual, xAllocNone))
	cx, cy, cw, ch := x.calcRect(n)
	attrs := xSetWindowAttributes{
		BackgroundPixel: 0,
		BorderPixel:     0,
		EventMask:       0, // 输入事件透明，全部冒泡到父 GTK4 窗口。
		Colormap:        x.colormap,
	}
	mask := uintptr(xCWBackPixel | xCWBorderPixel | xCWEventMask | xCWColormap)
	win := call(x11egl.xCreateWindow,
		xDisplay, x.parentXID,
		uintptr(cx), uintptr(cy), uintptr(cw), uintptr(ch),
		0, uintptr(vinfo.Depth), xInputOutput, vinfo.Visual,
		mask, uintptr(unsafe.Pointer(&attrs)),
	)
	if win == 0 {
		return errors.New("gpusurface: XCreateWindow failed")
	}
	x.xWindow = win
	x.curX, x.curY, x.curW, x.curH = cx, cy, cw, ch
	call(x11egl.xMapWindow, xDisplay, win)
	call(x11egl.xFlush, xDisplay)

	ctxAttribs := [...]int32{eglContextVersion, 2, eglNone}
	eglCtx := call(x11egl.eglCreateContext, eglDisplay, config, eglNoContext, uintptr(unsafe.Pointer(&ctxAttribs[0])))
	if eglCtx == eglNoContext {
		return fmt.Errorf("gpusurface: eglCreateContext failed: %#x", uint32(call(x11egl.eglGetError)))
	}
	x.eglContext = eglCtx

	eglSurf := call(x11egl.eglCreateWindowSurface, eglDisplay, config, win, 0)
	if eglSurf == eglNoSurface {
		return fmt.Errorf("gpusurface: eglCreateWindowSurface failed: %#x", uint32(call(x11egl.eglGetError)))
	}
	x.eglSurface = eglSurf

	if call(x11egl.eglMakeCurrent, eglDisplay, eglSurf, eglSurf, eglCtx)&1 == 0 {
		return fmt.Errorf("gpusurface: eglMakeCurrent failed: %#x", uint32(call(x11egl.eglGetError)))
	}
	call(x11egl.eglSwapInterval, eglDisplay, 0)

	glExt := cString(call(x11egl.glGetString, glExtensions))
	if !hasExtension(glExt, "GL_OES_EGL_image_external") {
		return errors.New("gpusurface: GLES lacks GL_OES_EGL_image_external")
	}
	if err := x.initGL(); err != nil {
		return err
	}
	x.queryFormats()
	if !x.SupportsDMABufFormat(FourccNV12) && !x.SupportsDMABufFormat(FourccXRGB8888) {
		return errNoX11DMABuf
	}
	return nil
}

func (x *x11Surface) initGL() error {
	const vertSrc = `
attribute vec2 aPos;
attribute vec2 aUV;
varying vec2 vUV;
uniform vec4 uFit;
uniform vec4 uUVScale;
void main() {
    gl_Position = vec4(aPos * uFit.xy + uFit.zw, 0.0, 1.0);
    vUV = aUV * uUVScale.xy;
}
`
	const fragSrc = `
#extension GL_OES_EGL_image_external : require
precision mediump float;
varying vec2 vUV;
uniform samplerExternalOES uTex;
void main() {
    gl_FragColor = vec4(texture2D(uTex, vUV).rgb, 1.0);
}
`
	vs, err := compileShader(glVertexShader, vertSrc)
	if err != nil {
		return err
	}
	defer call(x11egl.glDeleteShader, uintptr(vs))

	fs, err := compileShader(glFragmentShader, fragSrc)
	if err != nil {
		return err
	}
	defer call(x11egl.glDeleteShader, uintptr(fs))

	prog := uint32(call(x11egl.glCreateProgram))
	call(x11egl.glAttachShader, uintptr(prog), uintptr(vs))
	call(x11egl.glAttachShader, uintptr(prog), uintptr(fs))
	call(x11egl.glLinkProgram, uintptr(prog))
	var linked int32
	call(x11egl.glGetProgramiv, uintptr(prog), glLinkStatus, uintptr(unsafe.Pointer(&linked)))
	if linked == 0 {
		var buf [512]byte
		var n int32
		call(x11egl.glGetProgramInfoLog, uintptr(prog), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
		call(x11egl.glDeleteProgram, uintptr(prog))
		return fmt.Errorf("gpusurface: link GLES program: %s", string(buf[:max(0, int(n))]))
	}
	x.program = prog
	x.locTex = glUniformLoc(prog, "uTex")
	x.locFit = glUniformLoc(prog, "uFit")
	x.locUV = glUniformLoc(prog, "uUVScale")
	x.locPos = glAttribLoc(prog, "aPos")
	x.locUVAtt = glAttribLoc(prog, "aUV")

	var tex uint32
	call(x11egl.glGenTextures, 1, uintptr(unsafe.Pointer(&tex)))
	x.texture = tex
	call(x11egl.glBindTexture, glTextureExternalOES, uintptr(tex))
	call(x11egl.glTexParameteri, glTextureExternalOES, glTextureMinFilter, glLinear)
	call(x11egl.glTexParameteri, glTextureExternalOES, glTextureMagFilter, glLinear)
	call(x11egl.glTexParameteri, glTextureExternalOES, glTextureWrapS, glClampToEdge)
	call(x11egl.glTexParameteri, glTextureExternalOES, glTextureWrapT, glClampToEdge)
	return nil
}

func (x *x11Surface) queryFormats() {
	supported := make(map[uint32][]uint64)
	if !x.hasModifiersExt || x.eglQueryDmaBufFormatsEXT == 0 || x.eglQueryDmaBufModsEXT == 0 {
		supported[FourccNV12] = []uint64{modifierInvalid}
		supported[FourccXRGB8888] = []uint64{modifierInvalid}
		supported[FourccARGB8888] = []uint64{modifierInvalid}
		x.formatsMu.Lock()
		x.modifiers = supported
		x.formatsMu.Unlock()
		return
	}
	var numFormats int32
	if call(x.eglQueryDmaBufFormatsEXT, x.eglDisplay, 0, 0, uintptr(unsafe.Pointer(&numFormats)))&1 == 0 || numFormats <= 0 {
		return
	}
	formats := make([]int32, numFormats)
	if call(x.eglQueryDmaBufFormatsEXT, x.eglDisplay, uintptr(numFormats), uintptr(unsafe.Pointer(&formats[0])), uintptr(unsafe.Pointer(&numFormats)))&1 == 0 {
		return
	}
	for _, raw := range formats {
		fourcc := uint32(raw)
		switch fourcc {
		case FourccNV12, FourccP010, FourccXRGB8888, FourccARGB8888:
		default:
			continue
		}
		var numMods int32
		if call(x.eglQueryDmaBufModsEXT, x.eglDisplay, uintptr(raw), 0, 0, 0, uintptr(unsafe.Pointer(&numMods)))&1 == 0 || numMods <= 0 {
			supported[fourcc] = []uint64{modifierInvalid}
			continue
		}
		mods := make([]uint64, numMods)
		externalOnly := make([]int32, numMods)
		if call(x.eglQueryDmaBufModsEXT, x.eglDisplay, uintptr(raw), uintptr(numMods), uintptr(unsafe.Pointer(&mods[0])), uintptr(unsafe.Pointer(&externalOnly[0])), uintptr(unsafe.Pointer(&numMods)))&1 == 0 {
			supported[fourcc] = []uint64{modifierInvalid}
			continue
		}
		supported[fourcc] = append(mods[:numMods], modifierInvalid)
	}
	x.formatsMu.Lock()
	x.modifiers = supported
	x.formatsMu.Unlock()
}

func (x *x11Surface) SupportsDMABufFormat(fourcc uint32) bool {
	x.formatsMu.Lock()
	defer x.formatsMu.Unlock()
	return len(x.modifiers[fourcc]) > 0
}

func (x *x11Surface) takesDMABuf(fourcc uint32, modifier uint64) bool {
	x.formatsMu.Lock()
	defer x.formatsMu.Unlock()
	mods := x.modifiers[fourcc]
	if len(mods) == 0 {
		return false
	}
	if modifier == modifierInvalid {
		return true
	}
	for _, m := range mods {
		if m == modifier || m == modifierInvalid {
			return true
		}
	}
	return false
}

func (x *x11Surface) setTopInset(px int) {
	if px < 0 {
		px = 0
	}
	x.rectMu.Lock()
	x.topInset = px
	x.rectMu.Unlock()
}

func (x *x11Surface) calcRect(n Native) (cx, cy, cw, ch int) {
	x.rectMu.Lock()
	inset := x.topInset
	x.rectMu.Unlock()
	scale := max(n.Scale, 1)
	cx = n.AreaX * scale
	cy = (n.AreaY + inset) * scale
	cw = max(n.AreaW*scale, 1)
	ch = max((n.AreaH-inset)*scale, 1)
	return cx, cy, cw, ch
}

func (x *x11Surface) applyLayout(n Native) {
	select {
	case <-x.layoutC:
	default:
	}
	select {
	case x.layoutC <- n:
	case <-x.stop:
	}
}

func (x *x11Surface) applyLayoutLocked(n Native) {
	cx, cy, cw, ch := x.calcRect(n)
	if cx == x.curX && cy == x.curY && cw == x.curW && ch == x.curH {
		return
	}
	x.curX, x.curY, x.curW, x.curH = cx, cy, cw, ch
	call(x11egl.xMoveResizeWindow, x.xDisplay, x.xWindow, uintptr(cx), uintptr(cy), uintptr(cw), uintptr(ch))
	call(x11egl.xFlush, x.xDisplay)
}

func (x *x11Surface) presentOwned(d *DMABuf, width, height int, tag int64, release func()) error {
	submitted := Now()
	rec := x.owner.timings.start(submitted)
	cmd := x11FrameCmd{
		dmabuf:    *d,
		width:     width,
		height:    height,
		tag:       tag,
		submitted: submitted,
		rec:       rec,
		release:   release,
		done:      make(chan error, 1),
	}
	select {
	case x.cmds <- cmd:
	case <-x.stop:
		return ErrClosed
	}
	select {
	case err := <-cmd.done:
		return err
	case <-x.stop:
		return ErrClosed
	}
}

func (x *x11Surface) drawFrame(cmd *x11FrameCmd) error {
	if n, moved := x.owner.area(); moved {
		x.applyLayoutLocked(n)
	}
	attribs := buildDMABufImageAttribs(&cmd.dmabuf, x.hasModifiersExt)
	img := call(x.eglCreateImageKHR, x.eglDisplay, eglNoContext, eglLinuxDMABufExt, 0, uintptr(unsafe.Pointer(&attribs[0])))
	if img == eglNoImageKHR {
		return fmt.Errorf("%w: eglCreateImageKHR failed (%#x) for %s modifier %#x", ErrFormat, uint32(call(x11egl.eglGetError)), fourccString(cmd.dmabuf.Fourcc), cmd.dmabuf.Modifier)
	}

	call(x11egl.glViewport, 0, 0, uintptr(x.curW), uintptr(x.curH))
	x11egl.glClearColor(0, 0, 0, 1)
	call(x11egl.glClear, glColorBufferBit)

	call(x11egl.glUseProgram, uintptr(x.program))
	call(x11egl.glActiveTexture, glTexture0)
	call(x11egl.glBindTexture, glTextureExternalOES, uintptr(x.texture))
	call(x.glEGLImageTargetTex2DOES, glTextureExternalOES, img)

	fit, _ := fitRect(uintptr(cmd.width), uintptr(cmd.height), uintptr(x.curW), uintptr(x.curH))
	sx := float32(cmd.width) / float32(max(cmd.dmabuf.Width, 1))
	sy := float32(cmd.height) / float32(max(cmd.dmabuf.Height, 1))
	call(x11egl.glUniform1i, uintptr(x.locTex), 0)
	x11egl.glUniform4f(x.locFit, fit[0], fit[1], fit[2], fit[3])
	x11egl.glUniform4f(x.locUV, sx, sy, 0, 0)

	stride := uintptr(4 * 4)
	call(x11egl.glEnableVertexAttribArr, uintptr(x.locPos))
	call(x11egl.glVertexAttribPointer, uintptr(x.locPos), 2, glFloat, glFalse, stride, uintptr(unsafe.Pointer(&x.quadVert[0])))
	call(x11egl.glEnableVertexAttribArr, uintptr(x.locUVAtt))
	call(x11egl.glVertexAttribPointer, uintptr(x.locUVAtt), 2, glFloat, glFalse, stride, uintptr(unsafe.Pointer(&x.quadVert[2])))
	call(x11egl.glDrawArrays, glTriangleStrip, 0, 4)

	if call(x11egl.eglSwapBuffers, x.eglDisplay, x.eglSurface)&1 == 0 {
		err := fmt.Errorf("gpusurface: eglSwapBuffers failed: %#x", uint32(call(x11egl.eglGetError)))
		call(x.eglDestroyImageKHR, x.eglDisplay, img)
		return err
	}

	// 保持上一帧的 EGLImage 与 DMA-BUF release 到本次 Swap 完成后再归还，避免解码器覆写仍在 GPU 采样的表面。
	if x.prev != nil {
		call(x.eglDestroyImageKHR, x.eglDisplay, x.prev.image)
		if x.prev.release != nil {
			x.prev.release()
		}
	}
	x.prev = &x11PrevFrame{image: img, release: cmd.release}

	at := Now()
	if cmd.rec >= 0 {
		x.owner.timings.recs[cmd.rec].Encoded = at
		x.owner.timings.resolve(cmd.rec, at)
	}
	if cb := x.owner.presented.Load(); cb != nil {
		(*cb)(cmd.tag, cmd.submitted, at)
	}
	return nil
}

func (x *x11Surface) close() {
	close(x.stop)
	<-x.done
}

func (x *x11Surface) teardown() {
	if x.eglDisplay != eglNoDisplay {
		if x.eglContext != eglNoContext {
			if x.prev != nil {
				call(x11egl.glFinish)
				call(x.eglDestroyImageKHR, x.eglDisplay, x.prev.image)
				if x.prev.release != nil {
					x.prev.release()
				}
				x.prev = nil
			}
			for {
				select {
				case cmd := <-x.cmds:
					if cmd.release != nil {
						cmd.release()
					}
					if cmd.done != nil {
						cmd.done <- ErrClosed
					}
				default:
					goto drained
				}
			}
		drained:
			if x.texture != 0 {
				call(x11egl.glDeleteTextures, 1, uintptr(unsafe.Pointer(&x.texture)))
				x.texture = 0
			}
			if x.program != 0 {
				call(x11egl.glDeleteProgram, uintptr(x.program))
				x.program = 0
			}
			call(x11egl.eglMakeCurrent, x.eglDisplay, eglNoSurface, eglNoSurface, eglNoContext)
		}
		if x.eglSurface != eglNoSurface {
			call(x11egl.eglDestroySurface, x.eglDisplay, x.eglSurface)
			x.eglSurface = eglNoSurface
		}
		if x.eglContext != eglNoContext {
			call(x11egl.eglDestroyContext, x.eglDisplay, x.eglContext)
			x.eglContext = eglNoContext
		}
		call(x11egl.eglTerminate, x.eglDisplay)
		x.eglDisplay = eglNoDisplay
	}
	if x.xDisplay != 0 {
		if x.xWindow != 0 {
			call(x11egl.xDestroyWindow, x.xDisplay, x.xWindow)
			x.xWindow = 0
		}
		if x.colormap != 0 {
			call(x11egl.xFreeColormap, x.xDisplay, uintptr(x.colormap))
			x.colormap = 0
		}
		call(x11egl.xSync, x.xDisplay, 0)
		call(x11egl.xCloseDisplay, x.xDisplay)
		x.xDisplay = 0
	}
}

var dmaBufPlaneKeys = [4]struct {
	fd, offset, pitch, modLo, modHi int32
}{
	{eglDMABufPlane0FDExt, eglDMABufPlane0OffsetExt, eglDMABufPlane0PitchExt, eglDMABufPlane0ModLoExt, eglDMABufPlane0ModHiExt},
	{eglDMABufPlane1FDExt, eglDMABufPlane1OffsetExt, eglDMABufPlane1PitchExt, eglDMABufPlane1ModLoExt, eglDMABufPlane1ModHiExt},
	{eglDMABufPlane2FDExt, eglDMABufPlane2OffsetExt, eglDMABufPlane2PitchExt, eglDMABufPlane2ModLoExt, eglDMABufPlane2ModHiExt},
	{eglDMABufPlane3FDExt, eglDMABufPlane3OffsetExt, eglDMABufPlane3PitchExt, eglDMABufPlane3ModLoExt, eglDMABufPlane3ModHiExt},
}

// buildDMABufImageAttribs constructs the EGLint attribute list for
// eglCreateImageKHR(EGL_LINUX_DMA_BUF_EXT).
func buildDMABufImageAttribs(d *DMABuf, useModifiers bool) []int32 {
	attribs := make([]int32, 0, 8+d.Planes*10+8)
	attribs = append(attribs,
		eglWidth, int32(d.Width),
		eglHeight, int32(d.Height),
		eglLinuxDRMFourccExt, int32(d.Fourcc),
	)
	includeMod := useModifiers && d.Modifier != modifierInvalid
	modLo := int32(uint32(d.Modifier))
	modHi := int32(uint32(d.Modifier >> 32))
	for i := 0; i < d.Planes && i < len(dmaBufPlaneKeys); i++ {
		k := dmaBufPlaneKeys[i]
		attribs = append(attribs,
			k.fd, d.FDs[i],
			k.offset, int32(d.Offsets[i]),
			k.pitch, int32(d.Pitches[i]),
		)
		if includeMod {
			attribs = append(attribs,
				k.modLo, modLo,
				k.modHi, modHi,
			)
		}
	}
	if d.Fourcc == FourccNV12 || d.Fourcc == FourccP010 {
		attribs = append(attribs,
			eglYUVColorSpaceHintExt, eglITURec709Ext,
			eglSampleRangeHintExt, eglYUVNarrowRangeExt,
			eglYUVChromaHSitingExt, eglYUVChromaSiting0Ext,
			eglYUVChromaVSitingExt, eglYUVChromaSiting0Ext,
		)
	}
	attribs = append(attribs, eglNone)
	return attribs
}

func hasExtension(exts, want string) bool {
	for _, e := range strings.Fields(exts) {
		if e == want {
			return true
		}
	}
	return false
}

func eglProc(name string) uintptr {
	b := append([]byte(name), 0)
	return call(x11egl.eglGetProcAddress, uintptr(unsafe.Pointer(&b[0])))
}

func cString(p uintptr) string {
	if p == 0 {
		return ""
	}
	var b []byte
	for ; *(*byte)(ptr(p)) != 0; p++ {
		b = append(b, *(*byte)(ptr(p)))
	}
	return string(b)
}

func compileShader(kind uintptr, src string) (uint32, error) {
	sh := uint32(call(x11egl.glCreateShader, kind))
	csrc := append([]byte(src), 0)
	p := uintptr(unsafe.Pointer(&csrc[0]))
	call(x11egl.glShaderSource, uintptr(sh), 1, uintptr(unsafe.Pointer(&p)), 0)
	call(x11egl.glCompileShader, uintptr(sh))
	var ok int32
	call(x11egl.glGetShaderiv, uintptr(sh), glCompileStatus, uintptr(unsafe.Pointer(&ok)))
	if ok == 0 {
		var buf [512]byte
		var n int32
		call(x11egl.glGetShaderInfoLog, uintptr(sh), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
		call(x11egl.glDeleteShader, uintptr(sh))
		return 0, fmt.Errorf("gpusurface: compile GLES shader: %s", string(buf[:max(0, int(n))]))
	}
	return sh, nil
}

func glUniformLoc(prog uint32, name string) int32 {
	b := append([]byte(name), 0)
	return int32(call(x11egl.glGetUniformLocation, uintptr(prog), uintptr(unsafe.Pointer(&b[0]))))
}

func glAttribLoc(prog uint32, name string) int32 {
	b := append([]byte(name), 0)
	return int32(call(x11egl.glGetAttribLocation, uintptr(prog), uintptr(unsafe.Pointer(&b[0]))))
}
