# Android GPU 视频显示

当前状态：首版代码、核心单元测试和 NDK 构建入口已加入。真机、硬解 YUV 色彩、宿主透明 UI 合成与性能验收尚未完成。本库不接入 libmpv，不创建或驱动 MediaCodec。

## 平台和依赖

Android API 26+，arm64-v8a / x86_64，EGL 和 OpenGL ES 2。系统 API 全部经 `github.com/ebitengine/purego v0.11.3` 动态调用；本库没有 `import "C"` 或 C/C++/JNI 桥接源文件。

当前 purego 的 Android `Dlopen` / `Dlsym` 内部使用其 `internal/cgo` 加载器，因此构建仍需 `CGO_ENABLED=1` 和 Android NDK；不能声称依赖链完全不使用 cgo。`CGO_ENABLED=0` 会在 purego 编译阶段失败。完全关闭 cgo 需要上游动态加载器支持，本次不修改或绕过依赖实现。

启动时检测 `EGL_KHR_image_base`、`EGL_ANDROID_image_native_buffer`、`EGL_ANDROID_get_native_client_buffer` 和 `GL_OES_EGL_image_external`，以及所需扩展入口。扩展存在不保证任意 AHardwareBuffer 都能导入；具体格式、usage 与驱动必须兼容。

## 宿主目标与 API

`Options.Window` 必须为有效的独立 `ANativeWindow*`，由宿主提供。不能传 Java Surface 对象、JNIEnv、MyGo 窗口 ID，也不能与 MyGo UI 的 EGLSurface 共用同一个 BufferQueue。本库 acquire 窗口并持有至 Detach/Close。

宿主创建视频 SurfaceView/Surface，把透明 UI 放在其上方，负责 Z 顺序、尺寸、裁剪和触摸。`Composite` 表达该用途，不自动创建 Java 视图或改变其 Z 顺序。当前 MyGo v0.11.1 的原生目标暴露与宿主透明 UI 需要另行集成，不能据此声称直接传 `NativeHandle()` 即可工作。

```go
video, err := gpusurface.New(gpusurface.Options{
    Window: hostVideoNativeWindow,
    Composite: true,
    Timings: 120,
})
// 检查 err。RGBA8 / RGBX8，生产者已完成写入：
err = video.Present(hardwareBuffer)
// 带就绪 fence 或经过设备色彩验证的 8 位 YUV：
err = video.PresentHardwareBuffer(gpusurface.HardwareBufferFrame{
    Buffer: hardwareBuffer,
    AcquireFenceFD: acquireFenceFD, // -1 为无 fence；0 是有效 fd
    DriverYUV: true,
})
```

所有公开操作可由任意 goroutine 调用；内部专用锁定 OS 线程串行执行 EGL/GL、导入和销毁，不借用宿主 UI 的 context。不要在其他代码中操作内部 context。

`Resize(w,h)` 通过 ANativeWindow 设置物理缓冲尺寸，`Size()` 查询 EGLSurface 的实际像素尺寸；驱动可能在下一次 swap 后才反映新尺寸。`Scale()` 默认为 1，宿主通过 `SetScale(pixelsPerDP)` 提供屏幕密度，密度不改变 Resize 的物理像素含义。零值、负值、NaN、无穷密度或超过 32768 的尺寸被拒绝。

## 输入、色彩与所有权

| 输入 | 支持范围 |
| --- | --- |
| RGBA8 / RGBX8 | AHardwareBuffer 格式 1 / 2，单层、GPU_SAMPLED_IMAGE、未受保护；Present 默认支持 |
| 8 位 YUV 420 | 格式 0x23，必须显式设置 DriverYUV；由外部纹理采样器隐式转换，依赖驱动支持 |
| P010 / 10 位 / HDR / 受保护内容 / 多层图像 | 首版拒绝，不降级到 CPU 路径 |

不把 YUV 当成连续 NV12 内存，不访问其 CPU 平面。外部纹理由驱动转换成 RGB，shader 不再施加第二次矩阵。AHardwareBuffer 句柄没有足以选择所有色彩语义的附件，且 EGL_NATIVE_BUFFER_ANDROID 忽略除 IMAGE_PRESERVED 外的导入属性；不能将 DMA-BUF 的 YUV hints 套用于此路径。因此首版不承诺显式 BT.601/709 或全/视频范围控制。调用方仅在目标设备验证颜色后启用 DriverYUV，不能将所有硬解 YUV 都当成已验证支持。RGB 输入按 SDR 内容处理，输入 alpha 被忽略，输出不透明。

输入 handle 和 acquire fence 都是借用。调用方须在整个调用期间保持有效引用和生产者租约，包含 AImageReader 的 AImage；只 acquire AHardwareBuffer 并不能阻止上游覆写。输入有未完成写入时提供 sync fence；支持所需扩展时，库复制 fd 并交给 EGL 排队等待，按 [EGL_ANDROID_native_fence_sync](https://registry.khronos.org/EGL/extensions/ANDROID/EGL_ANDROID_native_fence_sync.txt) 的约定，调用 `eglCreateSyncKHR` 后副本由 EGL 管理。扩展不可用或导入、等待失败时，库对原 fd 做零超时 poll，不就绪返回 `ErrNotReady`。原 fd 始终归调用方。无 fence 时必须显式使用 -1；结构体默认值 0 表示检查 fd 0。

库在绘制后插入可用的 EGL fence，在 swap 后等待 GPU 结束读取；swap 失败也会执行清理。若无可用 fence，或等待五秒超时、失败，则回退到 `glFinish`。这五秒不是整个调用的超时上限。调用方在返回后可按自己的协议释放/复用输入；不提供 release fence 或异步释放回调。GPU context 丢失时命令已无法继续，返回 `ErrContextLost`，宿主重新 Attach 后使用新的生产者提交。

**性能限制：** 这里的 CPU 等待 GPU 完成与像素读回不同，但会增加调用耗时、限制吞吐；与桌面异步提交并不完全相同。当前只允许一个同步提交执行，不维护播放帧队列、不按 PTS 调度；并发调用等待串行执行。异步归还输入、三帧在途及 release fence 作为后续优化，首版没有 ErrBusy 队列接口。

纹理缓存最多 16 项，按 acquire 保留的 AHardwareBuffer 身份命中，避免释放后指针复用误命中。每帧重新绑定 EGLImage 以获取生产者更新。缓存不持有 AImage 租约；调用方归还上游图像仍须遵守该次 GPU 读取已完成的条件。缓存淘汰、Detach/Close 在 GPU 完成后销毁纹理和 EGLImage，再 release 缓冲引用。

正常路径只有 GPU 采样和绘制，不调用 AHardwareBuffer_lock、glReadPixels 或 CPU 色彩转换。glFinish、poll、引用与元数据操作不会读取视频像素。GPU 测试中 CPU 写入色块和读取结果仅用于正确性验证。

## 显示与生命周期

保持 FitRect 宽高比、居中、黑边，显示完整输入；上下方向由测试参考图验证。没有新帧时不主动清空画面。Resize 或原生目标重建后需要生产者重新提交一帧。

宿主必须在 `surfaceDestroyed` 释放/失效目标前同步调用 `Detach()`；进入后台也应 Detach，前台有效 Surface 创建后 Attach。库不注册 Java Activity 生命周期，也不能仅靠保留 ANativeWindow 引用保证 Android 的 Surface 仍有效。

`Detach()` 清理导入缓存、GL/EGL 资源和窗口引用，后续 Present 返回 `ErrNotReady`。`Attach(newWindow)` 重建 context、shader、表面和缓存，可在 EGL_CONTEXT_LOST 后恢复；失败后保持 detached。Attach 同一个窗口也允许，重建前先取得新引用。旧提交先完成，再销毁或重建，因此不保留跨 generation 的异步工作。

EGL_BAD_SURFACE / BAD_NATIVE_WINDOW 标记目标失效，后续操作拒绝并要求 Attach；EGL_CONTEXT_LOST 返回 `ErrContextLost`。`Close()` 幂等，等待正在执行的同步提交和资源释放；关闭后提交、Attach、Resize、SetScale 返回 `ErrClosed`，Size 为 0×0，Scale 为 1。不调用 eglTerminate：默认 EGLDisplay 可与宿主其他库共享，不能因此销毁 UI 的 context。

`eglSwapInterval(0)` 仅为请求，BufferQueue 和系统合成器仍可能限速，swap 也可能阻塞；Close/Detach 会等待该操作结束，不承诺固定超时或完全不等待显示。后台和销毁顺序必须由宿主协调。

Timings 记录成功调用的 Submitted/Encoded，Encoded 包含 GPU 等待和 swap 时间；Presented 为 0，不伪造屏幕呈现时间。HDR10、Drawable10Bit、Adapter、Picture、AboveWindow 返回 ErrUnsupported。Direct/overlay 沿用非 macOS 占位接口，UI 由宿主合成。

## 验证

```sh
env -u DISPLAY -u WAYLAND_DISPLAY go test ./...
env -u DISPLAY -u WAYLAND_DISPLAY go test -race ./...
./scripts/check-android.sh /path/to/android-ndk
```

NDK 构建脚本以 API 26 编译 arm64 和 amd64 的完整包与测试程序，只编译、不执行。核心测试覆盖描述符 ABI、格式/usage/边界、fence fd 0/-1、poll 失败/未就绪、密度、状态机、timings、串行执行、关闭等待及幂等。

`native_android_test.go` 提供可选原生 GPU 测试：使用 AImageReader 的真实 ANativeWindow 作为离屏测试目标，验证 EGL/GLES 初始化、RGBA 导入、纹理缓存重用和上限、参考色块方向与黑边、Detach/Attach、context-loss 状态恢复与 Close。通过 NDK 生成 Go 测试二进制、adb push 到设备后执行：

```sh
# CC 指向 NDK 中对应设备架构的 API 26 clang。
CC="$android_compiler" GOOS=android GOARCH=arm64 CGO_ENABLED=1 go test -c -o /tmp/gpusurface-android.test .
adb push /tmp/gpusurface-android.test /data/local/tmp/gpusurface-android.test
adb shell 'GPUSURFACE_ANDROID_GPU_TEST=1 /data/local/tmp/gpusurface-android.test -test.v -test.run TestAndroid'
```

context-loss 测试注入错误状态以验证重建，不伪装成设备真实 GPU reset。上述输出目标不等于屏幕 SurfaceView；真机硬解、YUV 色彩、UI 透明合成、旋转、锁屏和前后台仍需独立验收。软件 GPU 模拟器也不能证明 Adreno/Mali 性能或兼容性。

参考：[NDK AHardwareBuffer](https://developer.android.com/ndk/reference/group/a-hardware-buffer)、[ANativeWindow](https://developer.android.com/ndk/reference/group/a-native-window)、[EGL_ANDROID_image_native_buffer](https://registry.khronos.org/EGL/extensions/ANDROID/EGL_ANDROID_image_native_buffer.txt)、[GL_OES_EGL_image_external](https://registry.khronos.org/OpenGL/extensions/OES/OES_EGL_image_external.txt)。

## 本次验证记录

2026-12-12：使用 Android NDK r27c（27.2.12479018）/ API 26，arm64 与 amd64 的后端和 Go 测试程序构建通过；Linux 无图形会话的全量测试、竞态检查，以及 Windows amd64 / macOS arm64 交叉构建通过。

Android API 36 / x86_64 模拟器，Google SwiftShader 4.0.0.1（OpenGL ES 3.0，经 Android Emulator OpenGL ES Translator）：执行完整 Go 测试程序通过，包含原生 RGBA 色块读回、上下方向与黑边、Resize、导入重用、16 项缓存淘汰、Detach/Attach、注入 context-loss 后重建、导入各失败阶段回滚与 EGL 错误分类。真机、YUV 色彩、SurfaceView 透明 UI、真实后台和 GPU reset 未验证。
