//go:build android && (arm64 || amd64)

package main

import (
	"fmt"
	"github.com/ebitengine/purego"
	"github.com/egoist/mygo"
	"runtime"
	"unsafe"
)

func jniFunction(object uintptr, index int, dst any) {
	table := *(*uintptr)(unsafe.Pointer(object))
	purego.RegisterFunc(dst, *(*uintptr)(unsafe.Pointer(table + uintptr(index)*unsafe.Sizeof(uintptr(0)))))
}
func mobileSetup() (map[string]any, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	vm := mygo.JavaVM()
	if vm == 0 {
		return nil, fmt.Errorf("MyGo JavaVM unavailable")
	}
	var getEnv func(uintptr, *uintptr, int32) int32
	var attach func(uintptr, *uintptr, uintptr) int32
	var detach func(uintptr) int32
	jniFunction(vm, 6, &getEnv)
	jniFunction(vm, 4, &attach)
	jniFunction(vm, 5, &detach)
	var env uintptr
	code := getEnv(vm, &env, 0x00010006)
	if code == -2 {
		if attach(vm, &env, 0) != 0 {
			return nil, fmt.Errorf("AttachCurrentThread failed")
		}
		defer detach(vm)
	} else if code != 0 {
		return nil, fmt.Errorf("GetEnv: %d", code)
	}
	var getClass func(uintptr, uintptr) uintptr
	var getMethod func(uintptr, uintptr, string, string) uintptr
	var callObject func(uintptr, uintptr, uintptr, uintptr) uintptr
	var newString func(uintptr, string) uintptr
	var deleteLocal func(uintptr, uintptr)
	var exception func(uintptr) uint8
	var clearException func(uintptr)
	jniFunction(env, 31, &getClass)
	jniFunction(env, 33, &getMethod)
	jniFunction(env, 36, &callObject)
	jniFunction(env, 167, &newString)
	jniFunction(env, 23, &deleteLocal)
	jniFunction(env, 228, &exception)
	jniFunction(env, 17, &clearException)
	checked := func() bool {
		if exception(env) != 0 {
			clearException(env)
			return false
		}
		return true
	}
	context := mygo.AndroidContext()
	contextClass := getClass(env, context)
	if !checked() || contextClass == 0 {
		return nil, fmt.Errorf("context class unavailable")
	}
	defer deleteLocal(env, contextClass)
	loaderMethod := getMethod(env, contextClass, "getClassLoader", "()Ljava/lang/ClassLoader;")
	if !checked() || loaderMethod == 0 {
		return nil, fmt.Errorf("getClassLoader unavailable")
	}
	loader := callObject(env, context, loaderMethod, 0)
	if !checked() || loader == 0 {
		return nil, fmt.Errorf("app classloader unavailable")
	}
	defer deleteLocal(env, loader)
	loaderClass := getClass(env, loader)
	defer deleteLocal(env, loaderClass)
	loadMethod := getMethod(env, loaderClass, "loadClass", "(Ljava/lang/String;)Ljava/lang/Class;")
	if !checked() || loadMethod == 0 {
		return nil, fmt.Errorf("loadClass unavailable")
	}
	name := newString(env, "dev.mygo.SurfaceDemoNative")
	defer deleteLocal(env, name)
	args := [1]uint64{uint64(name)}
	class := callObject(env, loader, loadMethod, uintptr(unsafe.Pointer(&args[0])))
	runtime.KeepAlive(args)
	if !checked() || class == 0 {
		return nil, fmt.Errorf("SurfaceDemoNative missing; build with mygo plugin sources")
	}
	defer deleteLocal(env, class)
	lib, err := purego.Dlopen("libandroid.so", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	var fromSurface func(uintptr, uintptr) uintptr
	var release func(uintptr)
	purego.RegisterLibFunc(&fromSurface, lib, "ANativeWindow_fromSurface")
	purego.RegisterLibFunc(&release, lib, "ANativeWindow_release")
	start := purego.NewCallback(func(env, object, surface uintptr) int32 {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		window := fromSurface(env, surface)
		if window == 0 {
			return -1
		}
		defer release(window)
		return startDemo(window)
	})
	tick := purego.NewCallback(func(env, object uintptr, paused uint8) int32 { return tickDemo(paused != 0) })
	stop := purego.NewCallback(func(env, object uintptr) { stopDemo() })
	// RegisterNatives is itself called through purego: no additional JNI C bridge.
	type method struct {
		name, signature *byte
		fn              uintptr
	}
	cstr := func(s string) []byte { return append([]byte(s), 0) }
	names := [][]byte{cstr("start"), cstr("tick"), cstr("stop")}
	sigs := [][]byte{cstr("(Landroid/view/Surface;)I"), cstr("(Z)I"), cstr("()V")}
	methods := []method{{&names[0][0], &sigs[0][0], start}, {&names[1][0], &sigs[1][0], tick}, {&names[2][0], &sigs[2][0], stop}}
	var register func(uintptr, uintptr, unsafe.Pointer, int32) int32
	jniFunction(env, 215, &register)
	code = register(env, class, unsafe.Pointer(&methods[0]), int32(len(methods)))
	runtime.KeepAlive(names)
	runtime.KeepAlive(sigs)
	runtime.KeepAlive(methods)
	if !checked() || code != 0 {
		return nil, fmt.Errorf("RegisterNatives: %d", code)
	}
	return map[string]any{}, nil
}
