//go:build android && (arm64 || amd64)

package gpusurface

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type androidPollFD struct {
	FD              int32
	Events, Revents int16
}

var androidAPI struct {
	once                              sync.Once
	err                               error
	windowAcquire, windowRelease      func(uintptr)
	windowGeometry                    func(uintptr, int32, int32, int32) int32
	bufferAcquire, bufferRelease      func(uintptr)
	describe                          func(uintptr, *androidBufferDesc)
	poll                              func(*androidPollFD, uintptr, int32) int32
	getDisplay                        func(uintptr) uintptr
	initialize                        func(uintptr, *int32, *int32) uint32
	bindAPI                           func(uint32) uint32
	chooseConfig                      func(uintptr, *int32, *uintptr, int32, *int32) uint32
	configAttrib                      func(uintptr, uintptr, int32, *int32) uint32
	createContext                     func(uintptr, uintptr, uintptr, *int32) uintptr
	createWindow                      func(uintptr, uintptr, uintptr, *int32) uintptr
	makeCurrent                       func(uintptr, uintptr, uintptr, uintptr) uint32
	destroyContext, destroySurface    func(uintptr, uintptr) uint32
	surfaceAttrib                     func(uintptr, uintptr, int32, int32) uint32
	querySurface                      func(uintptr, uintptr, int32, *int32) uint32
	queryString                       func(uintptr, int32) *byte
	swap                              func(uintptr, uintptr) uint32
	swapInterval                      func(uintptr, int32) uint32
	eglError                          func() int32
	proc                              func(string) uintptr
	getString                         func(uint32) *byte
	glError                           func() uint32
	createShader                      func(uint32) uint32
	shaderSource                      func(uint32, int32, **byte, *int32)
	compileShader                     func(uint32)
	shaderStatus                      func(uint32, uint32, *int32)
	deleteShader                      func(uint32)
	createProgram                     func() uint32
	attachShader                      func(uint32, uint32)
	bindAttrib                        func(uint32, uint32, string)
	linkProgram                       func(uint32)
	programStatus                     func(uint32, uint32, *int32)
	deleteProgram, useProgram         func(uint32)
	uniformLocation                   func(uint32, string) int32
	uniform1i                         func(int32, int32)
	uniform4f                         func(int32, float32, float32, float32, float32)
	genBuffers                        func(int32, *uint32)
	deleteBuffers                     func(int32, *uint32)
	bindBuffer                        func(uint32, uint32)
	bufferData                        func(uint32, int, unsafe.Pointer, uint32)
	genTextures                       func(int32, *uint32)
	deleteTextures                    func(int32, *uint32)
	bindTexture                       func(uint32, uint32)
	activeTexture                     func(uint32)
	texParameter                      func(uint32, uint32, int32)
	viewport                          func(int32, int32, int32, int32)
	clearColor                        func(float32, float32, float32, float32)
	clear                             func(uint32)
	enableAttribute, disableAttribute func(uint32)
	attributePointer                  func(uint32, int32, uint32, uint8, int32, unsafe.Pointer)
	draw                              func(uint32, int32, int32)
	finish                            func()
}

// The libraries remain loaded for the process lifetime; function pointers are
// shared, but EGL contexts, surfaces and imports are exclusively worker-owned.
func loadAndroid() error {
	androidAPI.once.Do(func() {
		defer func() {
			if r := recover(); r != nil {
				androidAPI.err = fmt.Errorf("gpusurface: Android API 26+ libraries: %v", r)
			}
		}()
		handles := map[string]uintptr{}
		for _, name := range []string{"libandroid.so", "libEGL.so", "libGLESv2.so", "libc.so"} {
			h, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_LOCAL)
			if err != nil {
				panic(err)
			}
			handles[name] = h
		}
		bind := func(dst any, lib, name string) { purego.RegisterLibFunc(dst, handles[lib], name) }
		bind(&androidAPI.windowAcquire, "libandroid.so", "ANativeWindow_acquire")
		bind(&androidAPI.windowRelease, "libandroid.so", "ANativeWindow_release")
		bind(&androidAPI.windowGeometry, "libandroid.so", "ANativeWindow_setBuffersGeometry")
		bind(&androidAPI.bufferAcquire, "libandroid.so", "AHardwareBuffer_acquire")
		bind(&androidAPI.bufferRelease, "libandroid.so", "AHardwareBuffer_release")
		bind(&androidAPI.describe, "libandroid.so", "AHardwareBuffer_describe")
		bind(&androidAPI.poll, "libc.so", "poll")
		bind(&androidAPI.getDisplay, "libEGL.so", "eglGetDisplay")
		bind(&androidAPI.initialize, "libEGL.so", "eglInitialize")
		bind(&androidAPI.bindAPI, "libEGL.so", "eglBindAPI")
		bind(&androidAPI.chooseConfig, "libEGL.so", "eglChooseConfig")
		bind(&androidAPI.configAttrib, "libEGL.so", "eglGetConfigAttrib")
		bind(&androidAPI.createContext, "libEGL.so", "eglCreateContext")
		bind(&androidAPI.createWindow, "libEGL.so", "eglCreateWindowSurface")
		bind(&androidAPI.makeCurrent, "libEGL.so", "eglMakeCurrent")
		bind(&androidAPI.destroyContext, "libEGL.so", "eglDestroyContext")
		bind(&androidAPI.destroySurface, "libEGL.so", "eglDestroySurface")
		bind(&androidAPI.surfaceAttrib, "libEGL.so", "eglSurfaceAttrib")
		bind(&androidAPI.querySurface, "libEGL.so", "eglQuerySurface")
		bind(&androidAPI.queryString, "libEGL.so", "eglQueryString")
		bind(&androidAPI.swap, "libEGL.so", "eglSwapBuffers")
		bind(&androidAPI.swapInterval, "libEGL.so", "eglSwapInterval")
		bind(&androidAPI.eglError, "libEGL.so", "eglGetError")
		bind(&androidAPI.proc, "libEGL.so", "eglGetProcAddress")
		bind(&androidAPI.getString, "libGLESv2.so", "glGetString")
		bind(&androidAPI.glError, "libGLESv2.so", "glGetError")
		bind(&androidAPI.createShader, "libGLESv2.so", "glCreateShader")
		bind(&androidAPI.shaderSource, "libGLESv2.so", "glShaderSource")
		bind(&androidAPI.compileShader, "libGLESv2.so", "glCompileShader")
		bind(&androidAPI.shaderStatus, "libGLESv2.so", "glGetShaderiv")
		bind(&androidAPI.deleteShader, "libGLESv2.so", "glDeleteShader")
		bind(&androidAPI.createProgram, "libGLESv2.so", "glCreateProgram")
		bind(&androidAPI.attachShader, "libGLESv2.so", "glAttachShader")
		bind(&androidAPI.bindAttrib, "libGLESv2.so", "glBindAttribLocation")
		bind(&androidAPI.linkProgram, "libGLESv2.so", "glLinkProgram")
		bind(&androidAPI.programStatus, "libGLESv2.so", "glGetProgramiv")
		bind(&androidAPI.deleteProgram, "libGLESv2.so", "glDeleteProgram")
		bind(&androidAPI.useProgram, "libGLESv2.so", "glUseProgram")
		bind(&androidAPI.uniformLocation, "libGLESv2.so", "glGetUniformLocation")
		bind(&androidAPI.uniform1i, "libGLESv2.so", "glUniform1i")
		bind(&androidAPI.uniform4f, "libGLESv2.so", "glUniform4f")
		bind(&androidAPI.genBuffers, "libGLESv2.so", "glGenBuffers")
		bind(&androidAPI.deleteBuffers, "libGLESv2.so", "glDeleteBuffers")
		bind(&androidAPI.bindBuffer, "libGLESv2.so", "glBindBuffer")
		bind(&androidAPI.bufferData, "libGLESv2.so", "glBufferData")
		bind(&androidAPI.genTextures, "libGLESv2.so", "glGenTextures")
		bind(&androidAPI.deleteTextures, "libGLESv2.so", "glDeleteTextures")
		bind(&androidAPI.bindTexture, "libGLESv2.so", "glBindTexture")
		bind(&androidAPI.activeTexture, "libGLESv2.so", "glActiveTexture")
		bind(&androidAPI.texParameter, "libGLESv2.so", "glTexParameteri")
		bind(&androidAPI.viewport, "libGLESv2.so", "glViewport")
		bind(&androidAPI.clearColor, "libGLESv2.so", "glClearColor")
		bind(&androidAPI.clear, "libGLESv2.so", "glClear")
		bind(&androidAPI.enableAttribute, "libGLESv2.so", "glEnableVertexAttribArray")
		bind(&androidAPI.disableAttribute, "libGLESv2.so", "glDisableVertexAttribArray")
		bind(&androidAPI.attributePointer, "libGLESv2.so", "glVertexAttribPointer")
		bind(&androidAPI.draw, "libGLESv2.so", "glDrawArrays")
		bind(&androidAPI.finish, "libGLESv2.so", "glFinish")
	})
	return androidAPI.err
}

func androidCString(p *byte) string {
	if p == nil {
		return ""
	}
	// EGL/GL extension strings are driver-owned, NUL-terminated and stable
	// while the display/context is alive. Cap reads for a malformed driver.
	b := make([]byte, 0, 1024)
	for i := uintptr(0); i < 1<<20; i++ {
		c := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}
